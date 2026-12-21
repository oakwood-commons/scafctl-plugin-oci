# AGENTS.md

Agent guide for `oakwood-commons/scafctl-plugin-oci`, a scafctl provider plugin exposing the `oci` provider for daemonless OCI image and artifact operations.

## Commands

Repository tasks live in root `actions.yaml`. Run them with `scafctl run action <name>`:

~~~bash
scafctl run action build         # Build dist/scafctl-plugin-oci(.exe on Windows) (CGO_ENABLED=0)
scafctl run action test          # Run unit tests with -race and -shuffle=on
scafctl run action test-cover    # Run tests with atomic coverage into cover/cover.out
scafctl run action format-check  # Fail if any Go file needs gofmt -s
scafctl run action lint          # Run golangci-lint run ./...
scafctl run action lint-fix      # Run golangci-lint run --fix ./...
scafctl run action bench         # Run benchmarks with memory allocation stats
scafctl run action clean         # Remove dist/, cover/, coverage.out
scafctl run action ci            # Full local gate: format-check, lint, test, build
~~~

Validate solution definitions after editing `actions.yaml` or `examples/solution.yaml`:

~~~bash
scafctl validate -f actions.yaml
scafctl validate -f examples/solution.yaml
~~~

To test `examples/solution.yaml` against a locally built binary before publishing:

~~~bash
scafctl run action build
scafctl build plugin --force --name oci --kind provider --version 99.0.0 --platform "$(go env GOOS)/$(go env GOARCH)=dist/scafctl-plugin-oci$(go env GOEXE)"
scafctl validate -f examples/solution.yaml
scafctl run solution -f examples/solution.yaml
~~~

## Package Layout

- `cmd/scafctl-plugin-oci/main.go`: Plugin entrypoint calling `sdkplugin.Serve(&oci.Plugin{})`.
- `internal/oci/provider.go`: `oci.Plugin` implementation of `ProviderPlugin`, input/output schemas, `DescribeWhatIf`, and image inspection/mutation operations.
- `internal/oci/artifact.go`: `push-artifact` assembly for custom OCI 1.1 artifacts with raw-file layers and custom config blobs.
- `internal/oci/mirror.go`: `copy` operation, platform narrowing, skip-if-exists verification, referrer mirroring, and transient retry handling.
- `internal/oci/auth.go`: Layered registry credential chain (explicit settings, host auth broker, CLI credential store, Docker/Podman config, anonymous).
- `internal/oci/tar.go`: Tarball layer creation from files, directories, and existing archives with path sanitization and mode overrides.
- `internal/oci/*_test.go`: Unit tests, in-memory registry integration tests, and benchmarks.
- `actions.yaml`: Root scafctl Solution defining local and CI tasks.
- `examples/solution.yaml`: Self-contained runnable example solution exercising the `oci` provider offline.
- `examples/*.yaml`: Additional OCI inspection, copy, mutation, multi-arch index, and artifact publishing examples.
- `.github/workflows/ci.yaml`: Calls `oakwood-commons/.github/.github/workflows/go-ci.yml@v1` (`CI / DCO`, `CI / Lint`, `CI / Test`, `CI / Validate`).
- `.github/workflows/release.yaml`: Calls `oakwood-commons/.github/.github/workflows/plugin-release.yml@v1` using built-in `GITHUB_TOKEN`.
- `.github/workflows/benchmark.yaml`: Pull-request `Benchmark Comparison` workflow.

## Key Invariants

- **Provider contract coherence**: `GetProviders`, `GetProviderDescriptor`, `ExecuteProvider`, `DescribeWhatIf`, `ConfigureProvider`, `ExecuteProviderStream`, `ExtractDependencies`, and `StopProvider` must agree on `ProviderName` (`"oci"`), operations, `WriteOperations`, and `Capabilities` (`CapabilityFrom`, `CapabilityAction`). Every declared capability MUST have a matching entry in `OutputSchemas`.
- **Daemonless, in-process execution**: Perform all OCI operations in-process via `go-containerregistry` without shelling out to external container runtimes or CLI tools, and sanitize tar/filesystem paths against traversal.
- **Side-effect-free and redacted WhatIf**: `DescribeWhatIf` must perform no network, filesystem, or process mutations and must never expose raw credentials or tokens.
- **Formatting, lint, and vulnerability hygiene**: Keep all Go code `gofmt -s` clean, pass `golangci-lint` (`.golangci.yml`), `go mod tidy` with zero diff, and `govulncheck ./...` with zero reachable vulnerabilities.
- **Testing**: Write table-driven tests using `testify`, keep tests `-race`-clean, and maintain 70%+ coverage on new or changed code.

## Commits and PRs

- Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/).
- Every commit must include both DCO sign-off (`-s`) and a cryptographic signature (`-S`): `git commit -s -S`.
- Keep all code, comments, docs, and examples strictly public open-source content.
- Required pull request checks are `CI / DCO`, `CI / Lint`, `CI / Test`, and `CI / Validate`.
- Follow `REVIEW.md` for code review criteria.
