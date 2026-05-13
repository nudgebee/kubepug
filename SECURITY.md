# Security Policy

## Reporting a vulnerability

If you discover a security vulnerability in this fork of kubepug, please email **security@nudgebee.com** with details. Do not file a public issue.

We aim to acknowledge reports within 3 business days and to ship a fix or mitigation within a reasonable window depending on severity.

If the vulnerability also affects [upstream kubepug](https://github.com/kubepug/kubepug), please consider notifying the upstream maintainers in parallel.

## Supported versions

Only the latest tagged release receives fixes. Older releases are not supported.

## Release artifact verification

Binaries and container images from this fork are signed with [cosign](https://github.com/sigstore/cosign) using keyless signing via Sigstore.

**Verify a release binary:**

```
cosign verify-blob \
  --certificate kubepug_<os>_<arch>.tar.gz.pem \
  --signature kubepug_<os>_<arch>.tar.gz.sig \
  --certificate-identity-regexp 'https://github.com/nudgebee/kubepug/.*' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
  kubepug_<os>_<arch>.tar.gz
```

**Verify the container image:**

```
cosign verify ghcr.io/nudgebee/kubepug:<tag> \
  --certificate-identity-regexp 'https://github.com/nudgebee/kubepug/.*' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com'
```
