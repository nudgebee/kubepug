# Contributing

Thanks for taking the time to contribute. This repo is a downstream fork of [kubepug/kubepug](https://github.com/kubepug/kubepug) maintained by [Nudgebee](https://nudgebee.com). For changes that aren't specific to Nudgebee's use cases, please consider opening the PR against upstream first; we sync from upstream regularly.

## Development

Requirements: Go 1.26+, `make`.

```
make build      # builds ./output/kubepug
make test       # runs unit tests with race detector
make lint       # runs golangci-lint (pinned in .github/workflows/lint.yml)
make snapshot   # builds a multi-arch snapshot via goreleaser
```

The data.json file used to detect deprecations is fetched at runtime from `https://kubepug.xyz/data/data.json` by default. To regenerate it locally, see `generator/`.

## Submitting changes

1. Fork the repo and create a feature branch off `main`.
2. Keep commits focused; squash if needed before merge.
3. Open a PR against `main`. CI (`build`, `lint`) must pass.
4. For bug fixes, include a regression test where practical.

## Releasing

Releases are cut by pushing a `vX.Y.Z` tag to `main`. The `release.yaml` workflow builds binaries (signed with cosign), publishes the container image to `ghcr.io/nudgebee/kubepug`, and attaches everything to the GitHub release.

## Reporting issues

Use the templates under [Issues](https://github.com/nudgebee/kubepug/issues/new/choose).

## Security

See [SECURITY.md](SECURITY.md) for vulnerability disclosure.
