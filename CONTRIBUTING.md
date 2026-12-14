# Contributing to AGR CLI

[中文版](CONTRIBUTING-zh.md)

Thank you for your interest in contributing to AGR CLI! This document provides guidelines and instructions for contributing.

## Table of Contents

- [Code of Conduct](#code-of-conduct)
- [How to Contribute](#how-to-contribute)
  - [Reporting Bugs](#reporting-bugs)
  - [Suggesting Features](#suggesting-features)
  - [Submitting Design Proposals](#submitting-design-proposals)
  - [Submitting Pull Requests](#submitting-pull-requests)
- [Development Setup](#development-setup)
- [Coding Guidelines](#coding-guidelines)
- [Commit Messages and Pull Request Titles](#commit-messages-and-pull-request-titles)
- [Review Process](#review-process)

## Code of Conduct

This project follows the [CNCF Code of Conduct](CODE_OF_CONDUCT.md). By participating, you are expected to uphold this code. Please report unacceptable behavior to the project maintainers.

## How to Contribute

### Reporting Bugs

Before creating a bug report, please check existing issues to avoid duplicates.

When filing a bug report, please include:

1. **Title**: A clear and descriptive title
2. **Environment**: OS, Go version, AGR CLI version
3. **Steps to Reproduce**: Detailed steps to reproduce the issue
4. **Expected Behavior**: What you expected to happen
5. **Actual Behavior**: What actually happened
6. **Logs/Screenshots**: Any relevant logs or screenshots
7. **Additional Context**: Any other relevant information

Use the bug report template when creating an issue.

### Suggesting Features

We welcome feature suggestions! When proposing a new feature:

1. **Check Existing Issues**: Search for similar feature requests first
2. **Create an Issue**: Use the feature request template
3. **Describe the Feature**: Explain the feature clearly
4. **Use Cases**: Describe the use cases and benefits
5. **Alternatives**: List any alternatives you've considered

### Submitting Design Proposals

For significant changes or new features, we recommend submitting a design proposal first:

1. **Create a Design Document**: Write a design document covering:
   - Problem statement
   - Proposed solution
   - Technical design details
   - API changes (if any)
   - Migration plan (if applicable)
   - Testing strategy

2. **Submit as an Issue**: Create an issue with the `design-proposal` label

3. **Discussion**: Engage with maintainers and community feedback

4. **Approval**: Wait for maintainer approval before implementation

### Submitting Pull Requests

1. **Fork the Repository**: Fork and clone the repository

2. **Create a Branch**: Create a feature branch from `main`
   ```bash
   git checkout -b feature/your-feature-name
   ```

3. **Make Changes**: Implement your changes following our coding guidelines

4. **Write Tests**: Add or update tests as needed

5. **Run Tests**: Ensure all tests pass
   ```bash
   make test
   ```

6. **Commit Changes**: Follow our commit message guidelines

7. **Push Changes**: Push to your fork
   ```bash
   git push origin feature/your-feature-name
   ```

8. **Create PR**: Open a pull request with:
   - Clear title and description
   - Reference to related issues
   - Summary of changes
   - Testing performed

## Development Setup

### Prerequisites

- Go 1.25 or later
- Make

### Building from Source

```bash
# Clone the repository
git clone https://github.com/TencentCloudAgentRuntime/ags-cli.git
cd ags-cli

# Build
make build

# Run tests
make test

# Install locally
make install
```

### Project Structure

```
ags-cli/
├── cmd/agr/       # CLI entrypoint
├── cmd/internal/  # Maintainer utilities
├── internal/      # Internal packages
├── api/           # Upstream API metadata and temporary patches
└── tests/         # Live CLI and lifecycle coverage
```

### Temporary API patches

`api/ags/v20250920/api.json` is the canonical tccli upstream file and must not
be edited locally. When an approved public AGS contract is temporarily missing
from upstream, record only the delta in `api.patch.json` using RFC 6902 JSON
Patch. Keep the patch as `[]` when no delta is needed.

When changing the effective contract or its source/disclosure basis, backend code alone is not sufficient
evidence. Confirm the same public service, API version, endpoint, and resource
namespace; verify the authoritative shape and deployed behavior or obtain
API-owner approval; and confirm that early public disclosure is allowed.
Unchanged evidence may be referenced instead of repeating its review.

- Use `add` for new actions, objects, or members. Append members with `/-`.
- Guard every `replace` or `remove` with an immediately preceding `test` on the
  same path.
- Update `mapping.yaml`, generated API metadata, help, and tests when the
  effective contract changes.

Before submitting a patch change, run:

```bash
go run ./cmd/internal/apipatch check-all
go run ./cmd/internal/apipatch coverage
go run ./cmd/internal/apipatch render > /tmp/ags-effective-api.json
go run ./cmd/internal/cobragen check
```

Every effective contract delta must map to registered scenario/assertion IDs in
`e2e-coverage.yaml`. Choose verification by the change's impact, not merely by
the presence of a non-empty patch. Schema metadata, local diagnostics, and
documentation changes that affect neither real API behavior nor the verification
evidence chain require tests appropriate to their impact, not an automatic live run.

See [Patch verification](PATCH-VERIFICATION.md) for when an exact-head strict
`make api-patch-e2e` report, API contract review, or independent reproduction is
required, including cleanup and reuse of unchanged evidence. A qualified maintainer
may also serve as the API reviewer; this does not add a separate reviewer or
approval-count requirement. Static coverage does not prove runtime correctness;
empty patches do not count as live E2E passes.

After downloading a refreshed upstream file without replacing the checked-in
copy, classify the patch lifecycle with:

```bash
go run ./cmd/internal/apipatch rebase --upstream /tmp/ags-upstream-api.json
```

`OBSOLETE` means the matching operations should be removed, `PARTIAL` means
only some operations remain necessary, and `CONFLICT` requires manual review.
When upstream absorbs an operation, update the canonical `api.json` and remove
that operation in the same change, then rerun the checks above and review any
generated CLI diff.

#### Single-branch development

All changes, including API patches, target `main`. The long-lived `preview`
branch and its synchronization workflow have been retired. Normal repository
review and CI requirements apply; additional patch verification follows the
change's impact as described above.

The default channel is **stable** and uses the unpatched `api.json`, `mapping.yaml`
and `help.json`. Preview uses all three corresponding `*.patch.json`
overlays. Keep empty overlays as `[]`; missing files fail validation. Official
fields entering the base are available to stable immediately. `agr api call`
remains an explicit raw passthrough, outside resource-command validation.

```bash
go run ./cmd/internal/apipatch check-all
go run ./cmd/internal/cobragen          # generates both projections; removes stale generated variants
go run ./cmd/internal/cobragen check
go build -o /tmp/agr ./cmd/agr
/tmp/agr version
AGR_UNSTABLE_PREVIEW=1 /tmp/agr version
go run ./cmd/internal/apigen --channel preview coverage
go run ./cmd/internal/apipatch coverage
bash scripts/ci-tests.sh unit
bash scripts/ci-tests.sh scenarios     # includes tests/channels with local HTTP fixtures
```

`cobragen` emits shared API metadata and both channel indexes in
`internal/apimeta`. Enable experimental features only via
`AGR_UNSTABLE_PREVIEW=1`. Stable help, schema, completions and errors must never
advertise them. Preview has no stability SLA. Verify the single text notice
on stderr (except completion), JSON `Meta.Channel` and `Warnings`, and the
`(preview)` suffix on the control-plane User-Agent. Register
preview-only workflows as `command.Def` values through the domain's `Defs()`
and `previewCommands()` in `internal/commands/registry.go`.
Preview must retain all stable command paths. A handwritten definition overrides
the mapped API command with the same ID.

Patch additions must target new keys. Replacements/removals require an adjacent
`test` guard. Metadata arrays are replaced as a whole. Update API, mapping and
help together when changing existing fields. Promotion and withdrawal both
require regeneration and `check`; never delete handwritten files to clean
outputs. New workflow-only API contracts belong in `internal/apimeta/workflow.go`,
not the official snapshot. Both channels use signed JSON transport for all
control-plane calls, including after promotion.

CI runs each test shard once per OS. The archived `patch-e2e` runner sets
`AGR_UNSTABLE_PREVIEW=1` for the candidate CLI. Both `vX.Y.Z` and `vX.Y.Z-preview.N`
use the same build and default to stable mode. Preview tags produce GitHub
prereleases and skip Homebrew updates. Check the runtime channel with `agr version`.
Record each stable/preview version in both `CHANGELOG.md` and `CHANGELOG-zh.md`.

## Coding Guidelines

### Go Style

- Follow [Effective Go](https://golang.org/doc/effective_go) guidelines
- Use `gofmt` for formatting
- Run `go vet` before committing
- Keep functions focused and concise

### Error Handling

- Always handle errors explicitly
- Provide meaningful error messages
- Use wrapped errors for context

### Documentation

- Document all exported functions and types
- Keep comments up to date with code changes
- Include examples where helpful

## Commit Messages and Pull Request Titles

Follow the [Conventional Commits](https://www.conventionalcommits.org/) specification for commit messages. Pull request titles must use the same first-line format. Pull requests are squash merged, so the pull request title becomes the commit title on the default branch.

```
<type>(<scope>)!: <description>

[optional body]

[optional footer(s)]
```

The scope and breaking-change marker (`!`) are optional.

### Types

- `feat`: New feature
- `fix`: Bug fix
- `docs`: Documentation changes
- `style`: Code style changes (formatting, etc.)
- `refactor`: Code refactoring
- `test`: Adding or updating tests
- `chore`: Maintenance tasks

### Examples

```
feat(run): add support for Ruby language

fix(instance): resolve timeout handling issue

docs(readme): update installation instructions
```

## Review Process

1. **Automated Checks**: The required status checks are `CI Gate` and `gitleaks`. `CI Gate` aggregates pull request title and workflow validation, formatting, tests, linting, changelog and generated-output validation, overlay smoke tests, and release-readiness validation.
2. **Code Review**: At least one maintainer approval required.
3. **Testing**: Adequate test coverage expected
4. **Documentation**: Update docs if needed
5. **Merge**: Maintainers will merge approved PRs

### Review Timeline

- Initial response: Within 3 business days
- Review completion: Depends on PR complexity

## Questions?

If you have questions, feel free to:

- Open a discussion issue
- Reach out to maintainers

Thank you for contributing to AGR CLI!
