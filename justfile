# bz - Bazel module management CLI

set shell := ["bash", "-uc"]

# ─────────────────────────────────────────────────────────────────────────────
# Default
# ─────────────────────────────────────────────────────────────────────────────

# Default: show available recipes
default:
    @just --list

# ─────────────────────────────────────────────────────────────────────────────
# Build & Test
# ─────────────────────────────────────────────────────────────────────────────

# Build the binary
build:
    go build -o bz .

# Build with version info
build-release version="dev":
    #!/usr/bin/env bash
    set -euo pipefail
    commit="$(git rev-parse --short HEAD)"
    date="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    ldflags="-s -w -X github.com/albertocavalcante/bz/cmd.version={{version}} -X github.com/albertocavalcante/bz/cmd.commit=${commit} -X github.com/albertocavalcante/bz/cmd.date=${date}"
    go build -ldflags "$ldflags" -o bz .

# Run tests
test:
    go test -race ./...

# Run tests with coverage
test-coverage:
    go test -race -coverprofile=coverage.out ./...
    go tool cover -html=coverage.out -o coverage.html

# Run tests with gotestsum
test-sum:
    go tool -modfile=tools.go.mod gotestsum --format pkgname-and-test-fails -- ./...

# Run tests with gotestsum and race detector
test-sum-race:
    go tool -modfile=tools.go.mod gotestsum --format pkgname-and-test-fails -- -race ./...

# Run benchmarks
bench:
    go test -bench=. -benchmem ./...

# ─────────────────────────────────────────────────────────────────────────────
# Linting & Formatting
# ─────────────────────────────────────────────────────────────────────────────

# Run linters. The pinned golangci-lint cannot load Go 1.27 export data; on a
# machine with a newer Go run with GOTOOLCHAIN=<toolchain line of go.mod>.
lint:
    go tool -modfile=tools.go.mod golangci-lint run --config=tools/lint/golangci.toml

# Lint and fix
lint-fix:
    go tool -modfile=tools.go.mod golangci-lint run --config=tools/lint/golangci.toml --fix

# Format code (via linter formatters)
fmt:
    go tool -modfile=tools.go.mod golangci-lint run --config=tools/lint/golangci.toml --fix

# Lint GitHub Actions (actionlint also runs shellcheck on run: scripts)
lint-actions:
    go tool -modfile=tools.go.mod actionlint
    go tool -modfile=tools.go.mod ghalint run -c tools/lint/ghalint.yaml

# Scan for called vulnerabilities (pinned govulncheck)
vuln:
    go tool -modfile=tools.go.mod govulncheck ./...

# ─────────────────────────────────────────────────────────────────────────────
# Dependencies
# ─────────────────────────────────────────────────────────────────────────────

# Fail if go.mod or tools.go.mod is not tidy
tidy-check:
    tools/ci/tidy-check.sh

# Tidy dependencies
tidy:
    go mod tidy
    go mod tidy -modfile=tools.go.mod

# Download dependencies
deps:
    go mod download

# Verify dependencies
verify:
    go mod verify

# Sync tool dependencies
sync-tools:
    go mod tidy -modfile=tools.go.mod

# Update every tool in tools.go.mod to its latest version (Dependabot does not
# read tools.go.mod)
update-tools:
    go get -modfile=tools.go.mod tool
    go mod tidy -modfile=tools.go.mod

# Setup development environment
setup:
    #!/usr/bin/env bash
    set -euo pipefail
    go mod tidy
    go mod tidy -modfile=tools.go.mod
    if command -v lefthook &>/dev/null; then
        lefthook install
    else
        echo "Note: lefthook not installed. Install with: brew install lefthook"
    fi
    echo "Development environment ready."

# ─────────────────────────────────────────────────────────────────────────────
# Install
# ─────────────────────────────────────────────────────────────────────────────

# Install to ~/.local/bin (atomic)
install: build
    #!/usr/bin/env bash
    set -euo pipefail
    dest="${HOME}/.local/bin/bz"
    mkdir -p "$(dirname "$dest")"
    tmp=$(mktemp)
    cp bz "$tmp"
    chmod 755 "$tmp"
    mv "$tmp" "$dest"
    echo "Installed to $dest"

# Install to specific path (atomic)
install-to path: build
    #!/usr/bin/env bash
    set -euo pipefail
    dest="{{path}}"
    mkdir -p "$(dirname "$dest")"
    tmp=$(mktemp)
    cp bz "$tmp"
    chmod 755 "$tmp"
    mv "$tmp" "$dest"
    echo "Installed to $dest"

# Install to GOPATH/bin (atomic)
install-go: build
    #!/usr/bin/env bash
    set -euo pipefail
    dest="${GOPATH:-$HOME/go}/bin/bz"
    mkdir -p "$(dirname "$dest")"
    tmp=$(mktemp)
    cp bz "$tmp"
    chmod 755 "$tmp"
    mv "$tmp" "$dest"
    echo "Installed to $dest"

# ─────────────────────────────────────────────────────────────────────────────
# Documentation
# ─────────────────────────────────────────────────────────────────────────────

# Install docs dependencies
docs-install:
    cd docs && bun install

# Build docs for production
docs-build:
    cd docs && bun run build

# Serve docs locally (dev mode with hot reload)
docs-dev:
    cd docs && bun run dev

# Preview production build locally
docs-preview:
    cd docs && bun run preview

# Build and serve docs (production build)
docs: docs-build docs-preview

# Clean docs build artifacts
docs-clean:
    rm -rf docs/dist docs/.astro docs/node_modules

# ─────────────────────────────────────────────────────────────────────────────
# Development
# ─────────────────────────────────────────────────────────────────────────────

# Clean build artifacts
clean:
    rm -f bz coverage.out coverage.html
    go clean

# Run the binary
run *args:
    go run . {{args}}

# Watch and rebuild on changes (requires watchexec)
watch:
    watchexec -e go -r -- just build

# Run all checks (CI simulation)
check: lint test

# Run what CI runs, on this machine's OS only
ci: tidy-check build-all lint vuln lint-actions test-sum-race
    dprint check

# Compile every package without writing the binary
build-all:
    go build ./...

# ─────────────────────────────────────────────────────────────────────────────
# Open in Browser / Editor
# ─────────────────────────────────────────────────────────────────────────────

# Open repository in browser
open:
    open https://github.com/albertocavalcante/bz

# Open GitHub Actions
actions:
    open https://github.com/albertocavalcante/bz/actions

# Open GitHub Issues
issues:
    open https://github.com/albertocavalcante/bz/issues

# Open Pull Requests
prs:
    open https://github.com/albertocavalcante/bz/pulls

# Open Releases
releases:
    open https://github.com/albertocavalcante/bz/releases

# Open docs in browser
docs-open:
    open https://albertocavalcante.github.io/bz/

# Open in VSCode
code:
    code .

# Open in Cursor
cursor:
    cursor .

# Open in Zed
zed:
    zed .

# ─────────────────────────────────────────────────────────────────────────────
# CI / Workflows
# ─────────────────────────────────────────────────────────────────────────────

# Watch CI status
ci-watch:
    gh run watch

# List recent workflow runs
ci-list:
    gh run list --limit 10

# Trigger docs deployment manually
docs-deploy:
    gh workflow run docs.yml

# ─────────────────────────────────────────────────────────────────────────────
# Release
# ─────────────────────────────────────────────────────────────────────────────

# Create a 0.1.0 release candidate tag
release $RELEASE_TAG:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ ! "$RELEASE_TAG" =~ ^v0\.1\.0-rc\.[123456789][0123456789]*$ ]]; then
        printf 'Expected a v0.1.0 release candidate tag such as v0.1.0-rc.1, got %s\n' "$RELEASE_TAG" >&2
        exit 1
    fi
    git tag -a "$RELEASE_TAG" -m "Release $RELEASE_TAG"
    echo "Created tag $RELEASE_TAG"
    echo "Run 'git push origin $RELEASE_TAG' to trigger release workflow"

# List tags
tags:
    git tag -l --sort=-v:refname | head -10
