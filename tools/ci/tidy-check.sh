#!/usr/bin/env bash
# Fail when go.mod/go.sum or tools.go.mod/tools.go.sum are not tidy.
set -euo pipefail

status=0
go mod tidy -diff || status=1
go mod tidy -diff -modfile=tools.go.mod || status=1
if [ "$status" -ne 0 ]; then
  echo "help: run 'just tidy' and commit go.mod, go.sum, tools.go.mod and tools.go.sum" >&2
  exit 1
fi
