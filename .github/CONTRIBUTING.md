# Contributing to bz

This is a quick-start guide. See the [full contributing guide](https://albertocavalcante.github.io/bz/contributing/) for details.

## Quick Start

```bash
# Fork and clone
git clone https://github.com/YOUR-USERNAME/bz.git
cd bz

# Build
go build -o bz .

# Run tests
go test ./...

# Run linter
go tool -modfile=tools.go.mod golangci-lint run --config=tools/lint/golangci.toml
```

> [!NOTE]
> The pinned golangci-lint cannot load Go 1.27 export data. On a machine with a
> newer Go, run the linter with `GOTOOLCHAIN=<toolchain line of go.mod>` (for
> example `GOTOOLCHAIN=go1.26.12`). The lefthook pre-push hook does this itself.

The linter, test runner and other tools are pinned in `tools.go.mod`, which
Dependabot does not read. Bump them with `just update-tools`, fix any new lint
findings in the same PR, and run `just tidy` after adding a dependency so CI's
tidy check passes for both `go.mod` and `tools.go.mod`.

## Slow or failed Go hooks

The first push can compile the pinned linter before linting starts. If repeated pushes are
slow, check `go env GOCACHE` and free space on that volume. Clearing a live Go cache can
break another build. Keep the cache on a volume where it can be reused between pushes.

With GNU coreutils installed, the following deadlines cover the entire command, including
tool compilation. Without GNU `timeout` or `gtimeout`, the checks still run and warn that
the wrapper cannot enforce a deadline.

| Hook       | Check         | Deadline   |
| ---------- | ------------- | ---------- |
| Pre-commit | Go vet        | 5 minutes  |
| Pre-commit | Go tests      | 15 minutes |
| Pre-push   | Go build      | 5 minutes  |
| Pre-push   | Pinned linter | 10 minutes |

The linter also has its own five-minute analysis limit. A wrapper timeout normally exits
with 124. A process still running ten seconds after termination can be killed forcibly.

To inspect recent failures across worktrees, run
`tail "$(git rev-parse --git-common-dir)/hook-failures/checks.log"`. The log is created
on the first failure and records only the UTC timestamp, check name, exit status and
elapsed seconds. Delete it when you no longer need the history.

Run `tools/hooks/run-check-test.sh` to check failure handling. Install GNU coreutils
to include the timeout and child cleanup test.

## Commit Messages

This project uses [Conventional Commits](https://www.conventionalcommits.org/):

- `feat:` — New feature
- `fix:` — Bug fix
- `docs:` — Documentation
- `refactor:` — Code refactoring
- `test:` — Tests
- `chore:` — Maintenance

## Submitting a PR

1. Create a branch from `main`
2. Make your changes and add tests
3. Ensure `go test ./...` passes
4. Open a Pull Request

## Recovering an RC Release

The release workflow creates a draft for the RC tag, then publishes it after verifying all uploaded assets. If the run fails, inspect the release and its assets before retrying. If a failed upload or verification left an unpublished draft, delete only that draft and rerun the failed workflow with its existing tag. If the prerelease was already published, keep its tag and assets and use the next RC number for any replacement.

## Need Help?

- [Open a Discussion](https://github.com/albertocavalcante/bz/discussions) for questions
- [Open an Issue](https://github.com/albertocavalcante/bz/issues) for bugs or feature requests
