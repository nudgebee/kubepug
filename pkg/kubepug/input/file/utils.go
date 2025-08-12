package fileinput

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kubepug/kubepug/pkg/results"
	log "github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"sigs.k8s.io/yaml"
)

// FileStruct defines a type that will receive a common format of objects regardless of the input format (yaml, json)
type FileStruct struct {
	Kind       string `yaml:"kind"`
	APIVersion string `yaml:"apiVersion"`
	Metadata   struct {
		Name        string            `yaml:"name"`
		Namespace   string            `yaml:"namespace"`
		Annotations map[string]string `yaml:"annotations,omitempty"`
	} `yaml:"metadata"`
	Items []FileStruct `yaml:"items,omitempty"`
}

// FileItems is a map which key is the Group/Version/Kind from K8s and value are the items found in
// the input files
type FileItems map[string][]results.Item

const lastAppliedConfigAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// GetFileItems converts a bunch of input files into a map of Items
func GetFileItems(location string) (fileItems FileItems, err error) {
	fileItems = make(FileItems)
	// First we get the list of files

	if location == "-" {
		fileItems.yamlToMap(nil, "-", false)
		return fileItems, nil
	}

	var filesInfo []os.FileInfo

	fileLocation, err := os.Stat(location)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("input location %s does not exist", location)
	}

	if fileLocation.IsDir() {
		entries, err := os.ReadDir(location) // Too lazy to refactor right now :P
		if err != nil {
			return nil, fmt.Errorf("error to read input location %s: %w", location, err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return nil, fmt.Errorf("error converting filedir to fileinfo: %w", err)
			}
			filesInfo = append(filesInfo, info)
		}
	} else {
		filesInfo = append(filesInfo, fileLocation)
	}

	// Then we loop each of them and feed the fileItems struct
	for _, file := range filesInfo {
		fileItems.yamlToMap(file, location, fileLocation.IsDir())
	}

	return fileItems, nil
}

// Yaml to Map takes a YAML and insert its items into the FileItems Map
func (fileItems FileItems) yamlToMap(file os.FileInfo, location string, isDir bool) {
	if isDir {
		location = fmt.Sprintf("%s/%s", location, file.Name())
	}

	var err error
	var yamlFiles []byte
	if location == "-" {
		reader := bufio.NewReader(os.Stdin)
		yamlFiles, err = io.ReadAll(reader)
		if err != nil {
			log.Warningf("Unable to read from STDIN: %s", err)
			return
		}
		location = "STDIN" // Changing here just to be beautified in the list
	} else {
		yamlFiles, err = os.ReadFile(location)
		if err != nil {
			log.Warningf("Unable to read manifest file, skipping: %s", err)
			return
		}
	}

	yamlObjects := bytes.Split(yamlFiles, []byte("---"))

	for _, yamlObject := range yamlObjects {
		var obj FileStruct
		err := yaml.Unmarshal(yamlObject, &obj)
		if err != nil {
			log.Warningf("Found invalid yaml: %v. Skipping to next", err)
			continue
		}
		if len(obj.Items) > 0 {
			for item := range obj.Items {
				fileItems.addObject(&obj.Items[item], location)
			}
		} else {
			fileItems.addObject(&obj, location)
		}
	}
}

func (fileItems FileItems) addObject(obj *FileStruct, location string) {
	var group, version, objIndex string

	gv := strings.Split(obj.APIVersion, "/")
	if len(gv) > 1 {
		group = gv[0]
		version = gv[1]
		objIndex = fmt.Sprintf("%s/%s/%s", group, version, obj.Kind)
	} else {
		version = gv[0]
		objIndex = fmt.Sprintf("%s/%s", version, obj.Kind)
	}

	if version == "" || obj.Kind == "" {
		log.Infof("YAML file does not contain apiVersion or Kind: %s  Skipping to next", location)
		return
	}

	item := results.Item{
		ObjectName: obj.Metadata.Name,
		Namespace:  obj.Metadata.Namespace,
		Location:   location,
		Scope:      "OBJECT",
	}

	// Add current API version objects
	if items, ok := fileItems[objIndex]; !ok {
		fileItems[objIndex] = []results.Item{item}
	} else {
		items = append(items, item)
		fileItems[objIndex] = items
	}

	// Also check for last-applied-configuration annotation
	if obj.Metadata.Annotations != nil {
		if lastAppliedConfig, exists := obj.Metadata.Annotations[lastAppliedConfigAnnotation]; exists && lastAppliedConfig != "" {
			lastAppliedGroup, lastAppliedVersion, lastAppliedKind, found := extractLastAppliedConfigFromString(lastAppliedConfig)
			if found {
				// Only add if different from current API version
				if lastAppliedGroup != group || lastAppliedVersion != version || lastAppliedKind != obj.Kind {
					var lastAppliedObjIndex string
					if lastAppliedGroup != "" {
						lastAppliedObjIndex = fmt.Sprintf("%s/%s/%s", lastAppliedGroup, lastAppliedVersion, lastAppliedKind)
					} else {
						lastAppliedObjIndex = fmt.Sprintf("%s/%s", lastAppliedVersion, lastAppliedKind)
					}

					lastAppliedItem := results.Item{
						ObjectName: obj.Metadata.Name,
						Namespace:  obj.Metadata.Namespace,
						Location:   fmt.Sprintf("%s (from last-applied-configuration)", location),
						Scope:      "OBJECT",
					}

					if lastAppliedItems, ok := fileItems[lastAppliedObjIndex]; !ok {
						fileItems[lastAppliedObjIndex] = []results.Item{lastAppliedItem}
					} else {
						lastAppliedItems = append(lastAppliedItems, lastAppliedItem)
						fileItems[lastAppliedObjIndex] = lastAppliedItems
					}
				}
			}
		}
	}
}

// extractLastAppliedConfigFromString parses the last-applied-configuration JSON string
func extractLastAppliedConfigFromString(configJSON string) (group, version, kind string, found bool) {
	var config map[string]interface{}
	if err := json.Unmarshal([]byte(configJSON), &config); err != nil {
		log.Debugf("failed to parse last-applied-configuration JSON: %v", err)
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
		log.Debugf("failed to parse apiVersion %s: %v", apiVersion, err)
		return "", "", "", false
	}

	return gv.Group, gv.Version, configKind, true
}
