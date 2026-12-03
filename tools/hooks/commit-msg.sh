#!/usr/bin/env bash
# Reject commit messages that are not Conventional Commits. Usage: commit-msg.sh <message-file>
set -euo pipefail

commit_msg=$(cat "$1")
pattern="^(feat|fix|docs|chore|refactor|test|ci|perf|style|build)(\(.+\))?: .+"
if ! echo "$commit_msg" | grep -qE "$pattern"; then
  cat >&2 <<MSG
ERROR: Commit message does not follow semantic commit format

Expected format: <type>(<scope>): <description>

Types: feat, fix, docs, chore, refactor, test, ci, perf, style, build

Examples:
  feat: add user authentication
  fix(parser): handle empty input
  docs: update README

Your message: $commit_msg
MSG
  exit 1
fi
