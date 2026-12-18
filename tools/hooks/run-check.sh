#!/usr/bin/env bash
# Bound the whole check, including any tool compilation by 'go tool'.
set -u
name=$1
limit=$2
shift 2

# Keep one small record per failure. Do not persist arguments or tool output.
record_failure() (
	umask 077
	local common dir log
	common=$(git rev-parse --git-common-dir) || return 1
	[[ -n $common && -d $common ]] || return 1
	dir=$common/hook-failures
	log=$dir/checks.log
	[[ ! -L $dir ]] && mkdir -p "$dir" || return 1
	[[ ! -L $log && (! -e $log || -f $log) ]] || return 1
	printf '%s check=%s status=%s elapsed_seconds=%s\n' \
		"$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$name" "$status" "$elapsed" >>"$log"
)

# macOS users may have coreutils installed with or without the g prefix.
runner=
for candidate in gtimeout timeout; do
	if command -v "$candidate" >/dev/null && "$candidate" --version 2>/dev/null | grep -q 'GNU coreutils'; then
		runner=$candidate
		break
	fi
done

status=0
start=$SECONDS
if [[ -n $runner ]]; then
	"$runner" --kill-after=10s "${limit}s" "$@" || status=$?
else
	printf '%s has no deadline.\nInstall GNU coreutils to enable it.\n' "$name" >&2
	"$@" || status=$?
fi
elapsed=$((SECONDS - start))
if ((status == 0)); then
	exit 0
fi

if [[ -n $runner ]] && ((status == 124 && elapsed >= limit)); then
	printf '%s timed out after %ss.\nCheck free space and the Go cache.\n' "$name" "$elapsed" >&2
else
	printf '%s failed after %ss (exit %s).\nCheck the output above.\n' "$name" "$elapsed" "$status" >&2
fi
if record_failure 2>/dev/null; then
	printf 'See hook-failures/checks.log in .git.\n' >&2
else
	printf 'Could not save failure details.\n' >&2
fi
exit "$status"
