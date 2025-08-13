package k8sinput

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"

	"github.com/kubepug/kubepug/pkg/errors"
	"github.com/kubepug/kubepug/pkg/results"
	"github.com/kubepug/kubepug/pkg/store"
	"github.com/kubepug/kubepug/pkg/utils"
	"github.com/sirupsen/logrus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// K8sInput defines a struct that will be used when comparing APIs against a K8s Cluster
type K8sInput struct {
	K8sconfig *genericclioptions.ConfigFlags
	Store     store.DefinitionStorer

	Client          dynamic.Interface
	DiscoveryClient discovery.DiscoveryInterface

	// We will have a IncludeGroup and a IgnoreGroup configs to tune false positives and false negatives
	// If there is an IncludeGroup, only the resources on this group will be parsed
	IncludePrefixGroup []string
	// If an API is inside the IgnoreGroup it will be bypassed
	IgnoreExactGroup []string
}

var deprecatedAPIReplacements = map[string]schema.GroupVersionResource{
	"extensions/v1beta1/Ingress": {
		Group:    "networking.k8s.io",
		Version:  "v1",
		Resource: "ingresses",
	},
}

var apisvcgvr = schema.GroupVersionResource{
	Group:    "apiregistration.k8s.io",
	Version:  "v1",
	Resource: "apiservices",
}

func (f *K8sInput) IgnoreAPIService() error {
	apisvcList, err := f.Client.Resource(apisvcgvr).List(context.TODO(), metav1.ListOptions{})
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsForbidden(err) {
		return fmt.Errorf("failed to get apiservices: %w", err)
	}

	if apierrors.IsForbidden(err) {
		logrus.Debugf("Skipping apiservices due to insufficient permissions: %v", err)
		return nil
	}

	for _, d := range apisvcList.Items {
		_, foundSvc, errSvc := unstructured.NestedString(d.Object, "spec", "service", "name")
		// No services fields or group field found, move on!
		if errSvc != nil || !foundSvc {
			logrus.Infof("local service %s found, skipping", d.GetName())
			continue
		}

		group, foundGrp, err := unstructured.NestedString(d.Object, "spec", "group")
		// No services fields or group field found, move on!
		if err != nil || !foundGrp {
			logrus.Warningf("failed to parse the apiservice %s, this will be skipped and may generate inconsistency. err: %s", d.GetName(), err)
			continue
		}
		f.IgnoreExactGroup = append(f.IgnoreExactGroup, group)
	}
	return nil
}

// GetDeprecated retrieves the map of FileItems and compares with Kubepug store,
// returning the set of Deprecated results
func (f *K8sInput) GetDeprecations() (deprecated, deleted []results.ResultItem, err error) {
	if err := f.IgnoreAPIService(); err != nil {
		return deprecated, deleted, err
	}

	apiresources, err := f.DiscoveryClient.ServerPreferredResources()
	if err != nil {
		if !discovery.IsGroupDiscoveryFailedError(err) {
			return deprecated, deleted, err
		}
		logrus.Warningf("failed to discovery some apiresources, they will be skipped: %s", err)
	}

	for _, reslist := range apiresources {
		deprecatedRes, deletedRes, err := f.getResourceDeprecation(reslist)
		if err != nil {
			return deprecated, deleted, err
		}
		deprecated = append(deprecated, deprecatedRes...)
		deleted = append(deleted, deletedRes...)
	}

	return deprecated, deleted, nil
}

func (f *K8sInput) getResourceDeprecation(resources *metav1.APIResourceList) (deprecated, deleted []results.ResultItem, err error) {
	if resources == nil {
		return nil, nil, nil
	}
	gv, err := schema.ParseGroupVersion(resources.GroupVersion)
	if err != nil {
		logrus.Warningf("couldn't parse group %s, skipping", resources.GroupVersion)
		return nil, nil, nil
	}

	if !utils.ShouldParse(gv.Group, f.IgnoreExactGroup, f.IncludePrefixGroup) {
		logrus.Info("Ignoring group", gv.Group)
		return nil, nil, nil
	}

	for i := range resources.APIResources {
		replacement, err := f.checkForReplacement(gv.Group, gv.Version, resources.APIResources[i].Kind)
		if err != nil {
			return nil, nil, err
		}

		// If there is a proper API replacement, we can just skip
		if replacement != "" {
			logrus.Infof("found replacement %s for %s/%s/%s, skipping", replacement, gv.Group, gv.Version, resources.APIResources[i].Kind)
			continue
		}

		apiResult, err := f.Store.GetAPIDefinition(context.Background(), gv.Group, gv.Version, resources.APIResources[i].Kind)
		if err != nil {
			if !errors.IsErrAPINotFound(err) {
				return deprecated, deleted, err
			}
		}

		items, rawObjects, err := getResourcesWithRawObjects(f.Client, gv.Group, gv.Version, resources.APIResources[i].Name)
		if err != nil {
			return deprecated, deleted, err
		}

		if len(items) == 0 {
			continue
		}

		// Check if current API is deprecated/deleted
		if apiResult.DeprecationVersion != "" || apiResult.DeletedVersion != "" {
			result := results.CreateItem(gv.Group, gv.Version, resources.APIResources[i].Kind, items)
			result.Description = apiResult.Description
			if apiResult.Replacement != nil {
				result.Replacement = apiResult.Replacement
			}

			result.K8sVersion = apiResult.DeprecationVersion
			if apiResult.DeletedVersion != "" {
				result.K8sVersion = apiResult.DeletedVersion
				deleted = append(deleted, result)
			} else {
				deprecated = append(deprecated, result)
			}
		}

		// Always check last applied configuration for deprecated APIs (regardless of current API status)
		lastAppliedDeprecated, lastAppliedDeleted, err := f.checkLastAppliedConfigDeprecation(rawObjects)
		if err != nil {
			return deprecated, deleted, err
		}
		deprecated = append(deprecated, lastAppliedDeprecated...)
		deleted = append(deleted, lastAppliedDeleted...)
	}
	return deprecated, deleted, nil
}

func getResources(dynClient dynamic.Interface, group, version, resource string) ([]results.Item, error) {
	gvr := schema.GroupVersionResource{Group: group, Version: version, Resource: resource}
	list, err := dynClient.Resource(gvr).List(context.TODO(), metav1.ListOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err) {
		return make([]results.Item, 0), nil
	}

	if apierrors.IsForbidden(err) {
		logrus.Debugf("Skipping %s/%s/%s due to insufficient permissions: %v", group, version, resource, err)
		return make([]results.Item, 0), nil
	}

	if err != nil {
		return nil, fmt.Errorf("failed to List objects of type %s/%s/%s. \nError: %v", group, version, resource, err)
	}

	items := results.ListObjects(list.Items)

	return items, nil
}

// getResourcesWithRawObjects returns both processed results.Item and raw unstructured objects
func getResourcesWithRawObjects(dynClient dynamic.Interface, group, version, resource string) ([]results.Item, []unstructured.Unstructured, error) {
	gvr := schema.GroupVersionResource{Group: group, Version: version, Resource: resource}
	list, err := dynClient.Resource(gvr).List(context.TODO(), metav1.ListOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err) {
		return make([]results.Item, 0), make([]unstructured.Unstructured, 0), nil
	}

	if apierrors.IsForbidden(err) {
		logrus.Debugf("Skipping %s/%s/%s due to insufficient permissions: %v", group, version, resource, err)
		return make([]results.Item, 0), make([]unstructured.Unstructured, 0), nil
	}

	if err != nil {
		return nil, nil, fmt.Errorf("failed to List objects of type %s/%s/%s. \nError: %v", group, version, resource, err)
	}

	items := results.ListObjects(list.Items)

	return items, list.Items, nil
}

const lastAppliedConfigAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// extractLastAppliedConfig extracts and parses the last-applied-configuration annotation
// from a Kubernetes object, returning the API version information if different from current
func extractLastAppliedConfig(obj unstructured.Unstructured) (group, version, kind string, found bool) {
	annotations := obj.GetAnnotations()
	if annotations == nil {
		return "", "", "", false
	}

	lastAppliedConfig, exists := annotations[lastAppliedConfigAnnotation]
	if !exists || lastAppliedConfig == "" {
		return "", "", "", false
	}

	// Parse the JSON annotation
	var config map[string]interface{}
	if err := json.Unmarshal([]byte(lastAppliedConfig), &config); err != nil {
		logrus.Debugf("failed to parse last-applied-configuration for %s/%s: %v", obj.GetNamespace(), obj.GetName(), err)
		return "", "", "", false
	}

	// Extract apiVersion and kind
	apiVersion, ok := config["apiVersion"].(string)
	if !ok {
		return "", "", "", false
	}

	configKind, ok := config["kind"].(string)
	if !ok {
		return "", "", "", false
	}

	// Parse the apiVersion into group and version
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		logrus.Debugf("failed to parse apiVersion %s: %v", apiVersion, err)
		return "", "", "", false
	}

	return gv.Group, gv.Version, configKind, true
}

// checkLastAppliedConfigDeprecation checks if the last applied configuration uses deprecated APIs
func (f *K8sInput) checkLastAppliedConfigDeprecation(items []unstructured.Unstructured) (deprecated, deleted []results.ResultItem, err error) {
	// Group objects by their last applied API version
	lastAppliedAPIs := make(map[string][]results.Item)

	for _, obj := range items {
		group, version, kind, found := extractLastAppliedConfig(obj)
		if !found {
			continue
		}

		// Check if the last applied API differs from current API
		currentGroup := obj.GetObjectKind().GroupVersionKind().Group
		currentVersion := obj.GetObjectKind().GroupVersionKind().Version
		currentKind := obj.GetObjectKind().GroupVersionKind().Kind

		// If they're the same, skip (already checked by regular logic)
		if group == currentGroup && version == currentVersion && kind == currentKind {
			continue
		}

		// Create a key for grouping
		key := fmt.Sprintf("%s/%s/%s", group, version, kind)

		name := obj.GetName()
		namespace := obj.GetNamespace()
		var item results.Item
		if namespace != "" {
			item = results.Item{Scope: "OBJECT", ObjectName: name, Namespace: namespace}
		} else {
			item = results.Item{Scope: "GLOBAL", ObjectName: name}
		}

		lastAppliedAPIs[key] = append(lastAppliedAPIs[key], item)
	}

	// Check each unique last applied API for deprecation
	for key, objItems := range lastAppliedAPIs {
		gvkParts := strings.Split(key, "/")
		if len(gvkParts) != 3 {
			continue
		}

		group, version, kind := gvkParts[0], gvkParts[1], gvkParts[2]

		if !utils.ShouldParse(group, f.IgnoreExactGroup, f.IncludePrefixGroup) {
			continue
		}

		apiDef, err := f.Store.GetAPIDefinition(context.Background(), group, version, kind)
		if err != nil {
			if !errors.IsErrAPINotFound(err) {
				return deprecated, deleted, err
			}
			continue
		}

		if apiDef.DeprecationVersion == "" && apiDef.DeletedVersion == "" {
			continue
		}

		result := results.CreateItem(group, version, kind, objItems)
		result.Description = fmt.Sprintf("(Found in last-applied-configuration) %s", apiDef.Description)

		if apiDef.Replacement != nil {
			result.Replacement = apiDef.Replacement
		}

		result.K8sVersion = apiDef.DeprecationVersion
		if apiDef.DeletedVersion != "" {
			result.K8sVersion = apiDef.DeletedVersion
			deleted = append(deleted, result)
		} else {
			deprecated = append(deprecated, result)
		}
	}

	return deprecated, deleted, nil
}

// Before checking for the API, we need to verify if it already have a proper replacement on the server.
// The example here is on Ingress API. It formerly existed on a different group (extensions/v1beta1) and
// was migrated to networking.k8s.io/v1, so at some moment a server would have two preferred resources, one for extensions
// and one for networking.k8s.io. In this case, even querying extensions/v1beta1 would return objects and generate a false positive
// so we need to verify if the replacement also exists.
func (f *K8sInput) checkForReplacement(group, version, kind string) (string, error) {
	keyForReplacement := fmt.Sprintf("%s/%s/%s", group, version, kind)
	if replacement, ok := deprecatedAPIReplacements[keyForReplacement]; ok {
		apiresources, err := f.DiscoveryClient.ServerResourcesForGroupVersion(replacement.GroupVersion().String())
		if err != nil {
			if !discovery.IsGroupDiscoveryFailedError(err) {
				return "", err
			}
			logrus.Warningf("failed to get resources for groupversion %s, this can generate a false positive", replacement.GroupVersion().String())
		}
		if apiresources != nil {
			for i := range apiresources.APIResources {
				if apiresources.APIResources[i].Name == replacement.Resource {
					return fmt.Sprintf("%s/%s", replacement.GroupVersion().String(), apiresources.APIResources[i].Kind), nil
				}
			}
		}
	}
	// No replacement was found
	return "", nil
}
