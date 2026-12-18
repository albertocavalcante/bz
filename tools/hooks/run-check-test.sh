#!/usr/bin/env bash
set -euo pipefail

script=$(cd "$(dirname "$0")" && pwd)/run-check.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_COMMON_DIR GIT_PREFIX
git init -q "$tmp/repo"
cd "$tmp/repo"
log=.git/hook-failures/checks.log

expect_failure() {
	local want=$1 status=0
	shift
	"$script" test "$@" 2>"$tmp/stderr" || status=$?
	if [[ $status != "$want" ]]; then
		cat "$tmp/stderr" >&2
		printf 'Expected exit %s, got %s\n' "$want" "$status" >&2
		exit 1
	fi
}

"$script" test 5 true 2>"$tmp/stderr"
[[ ! -e $log ]]
expect_failure 42 5 sh -c 'echo private-output >&2; exit 42' private-command-data
grep -q 'private-output' "$tmp/stderr"
grep -Eq 'Z check=test status=42 elapsed_seconds=[0-9]+$' "$log"
if grep -q 'private-' "$log"; then exit 1; fi

# Exercise the real deadline only where GNU coreutils is installed.
if ! grep -q 'no deadline' "$tmp/stderr"; then
	# The child shell expands its own argument.
	# shellcheck disable=SC2016
	expect_failure 124 1 sh -c '(sleep 2; touch "$1") & wait' sh "$tmp/child-survived"
	grep -q 'timed out' "$tmp/stderr"
	grep -q 'status=124 ' "$log"
	sleep 2
	[[ ! -e $tmp/child-survived ]]
else
	echo 'GNU timeout unavailable. Skipped the deadline test.' >&2
fi

# A different implementation of timeout must not prevent the check running.
mkdir "$tmp/bin"
printf '#!/bin/sh\nexit 2\n' >"$tmp/bin/gtimeout"
cp "$tmp/bin/gtimeout" "$tmp/bin/timeout"
chmod +x "$tmp/bin/gtimeout" "$tmp/bin/timeout"
PATH="$tmp/bin:$PATH" expect_failure 1 5 false
grep -q 'no deadline' "$tmp/stderr"
grep -q 'status=1 ' "$log"

# A logging error must never mask the original result.
for code in 1 0; do
	printf '#!/bin/sh\nexit %s\n' "$code" >"$tmp/bin/git"
	chmod +x "$tmp/bin/git"
	PATH="$tmp/bin:$PATH" expect_failure 42 5 sh -c 'exit 42'
	grep -q 'Could not save' "$tmp/stderr"
done

mv .git/hook-failures "$tmp/logs"
cp "$tmp/logs/checks.log" "$tmp/before"
ln -s "$tmp/logs" .git/hook-failures
expect_failure 1 5 false
grep -q 'Could not save' "$tmp/stderr"
rm .git/hook-failures
mkdir .git/hook-failures
ln -s "$tmp/logs/checks.log" "$log"
expect_failure 1 5 false
grep -q 'Could not save' "$tmp/stderr"
cmp "$tmp/before" "$tmp/logs/checks.log"
