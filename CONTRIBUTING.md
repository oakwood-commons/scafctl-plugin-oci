# Contributing to scafctl-plugin-oci

Thank you for your interest in contributing! This document provides guidelines.

## Code of Conduct

See our [Code of Conduct](CODE_OF_CONDUCT.md).

## Getting Started

### Developer Certificate of Origin (DCO) & Commit Signing

All commits must be:
1. **GPG/SSH signed** (`-S`) -- verifies commit author identity
2. **DCO signed-off** (`-s`) -- certifies you have the right to submit

Sign commits with both `-s` and `-S`:

~~~bash
git commit -s -S -m "feat: add new feature"
~~~

### Prerequisites

- Go 1.27.5+ (matches the `go` directive in `go.mod`)
- [scafctl](https://github.com/oakwood-commons/scafctl)
- golangci-lint

### Setup

~~~bash
git clone https://github.com/oakwood-commons/scafctl-plugin-oci.git
cd scafctl-plugin-oci
go mod download
scafctl run action build
scafctl run action test
~~~

## Development Workflow

1. Create a branch from `main`
2. Make your changes
3. Ensure formatting passes: `scafctl run action format-check`
4. Ensure tests pass: `scafctl run action test`
5. Ensure lint passes: `scafctl run action lint`
6. Validate solutions: `scafctl validate -f actions.yaml` and `scafctl validate -f examples/solution.yaml`
7. Commit with conventional commit messages (`git commit -s -S`)
8. Open a Pull Request (required CI checks: `CI / DCO`, `CI / Lint`, `CI / Test`, `CI / Validate`)

Or run the full local CI pipeline in one command:

~~~bash
scafctl run action ci
~~~

## Conventional Commits

Use [conventional commits](https://www.conventionalcommits.org/en/v1.0.0/):

~~~text
feat: add new capability
fix: correct input validation
docs: update README
test: add benchmark tests
chore: update dependencies
~~~

## Testing

- Write table-driven tests
- Use testify/assert and testify/require for assertions
- Include benchmarks for new features
- Target 70%+ coverage on new code
