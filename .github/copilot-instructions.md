# scafctl-plugin-oci - AI Agent Instructions

<!-- copilot-review:start -->
For pull request code review, follow the review contract in [`REVIEW.md`](../REVIEW.md) at the repo root. It is the single source of truth; do not duplicate it here.
<!-- copilot-review:end -->

## Overview

scafctl provider plugin implementing the **oci** provider for daemonless OCI image and artifact operations. See [`AGENTS.md`](../AGENTS.md) for package layout and invariants.

## Key Patterns

- **Plugin SDK**: Uses `github.com/oakwood-commons/scafctl-plugin-sdk`
- **Entry point**: `cmd/scafctl-plugin-oci/main.go` calls `sdkplugin.Serve(&oci.Plugin{})`
- **Provider impl**: `internal/oci/` implements the `ProviderPlugin` interface in-process using `go-containerregistry`

## MCP Preference

If this workspace has the scafctl MCP server configured, prefer MCP tools over shell commands for scafctl-specific discovery and expression checks (`list_providers`, `get_provider_schema`, `validate_expression`, `inspect_solution`, `dry_run_solution`). Fall back to CLI commands for local builds, catalog installation, and test execution.

## Provider Semantics

- `GetProviderDescriptor` defines the public contract: name (`oci`), description, `CapabilityFrom` and `CapabilityAction`, `WriteOperations`, `Schema`, and `OutputSchemas`.
- `OutputSchemas` must include an entry for every declared capability.
- `ExecuteProvider` implements that contract in-process without shelling out to external container runtimes or CLI tools.
- `DescribeWhatIf` describes the planned operation without network, filesystem, or process side effects.
- `ConfigureProvider` stores host configuration (`BinaryName` and registry auth settings) without heavy I/O.

Use `.github/instructions/scafctl-provider.instructions.md` for provider-specific implementation guidance.

## Conventions

- **Commits**: Use [conventional commits](https://www.conventionalcommits.org/en/v1.0.0/)
- **Signing**: All commits must be GPG/SSH signed (`-S`) and include DCO sign-off (`-s`)
- **Errors**: Return errors with `fmt.Errorf("context: %w", err)`, do not panic for recoverable failures

## Build & Test Commands

~~~bash
scafctl run action build         # Build dist/scafctl-plugin-oci(.exe on Windows)
scafctl run action test          # Run tests with -race
scafctl run action test-cover    # Run tests with atomic coverage
scafctl run action format-check  # Verify gofmt -s formatting
scafctl run action lint          # Run golangci-lint
scafctl run action lint-fix      # Run golangci-lint with auto-fix
scafctl run action bench         # Run Go benchmarks
scafctl run action clean         # Remove build and coverage artifacts
scafctl run action ci            # Full local CI pipeline
~~~

## Local Testing & CI Validation

Install a local build into the catalog and validate/run the bundled example solution:

~~~bash
scafctl run action build
scafctl build plugin --force --name oci --kind provider --version 99.0.0 --platform "$(go env GOOS)/$(go env GOARCH)=dist/scafctl-plugin-oci$(go env GOEXE)"
scafctl validate -f actions.yaml
scafctl validate -f examples/solution.yaml
~~~

Pull requests run `oakwood-commons/.github/.github/workflows/go-ci.yml@v1`, reporting `CI / DCO`, `CI / Lint`, `CI / Test`, and `CI / Validate` (plus `Benchmark Comparison` when Go files change). Tagged `v*` releases run `oakwood-commons/.github/.github/workflows/plugin-release.yml@v1` using built-in `GITHUB_TOKEN`, keyless Cosign signing, and catalog index verification.

## Critical Rules

- **No shell-out or hardcoded paths**: Perform OCI operations in-process and use SDK interfaces and host config paths
- **Test coverage**: Every new file must have tests. Target 70%+ patch coverage
- **Git safety**: Never run git commit or push unless explicitly asked
