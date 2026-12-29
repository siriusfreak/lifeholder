#!/usr/bin/env bash
# sdk-apidiff.sh BASE: the API of the SDK module (sdk/, module github.com/siriusfreak/lifeholder/sdk; ADR 0001 §8) against
# the git revision BASE, with golang.org/x/exp/cmd/apidiff.
#
#   - every change of the module is listed (stdout, and the job summary in CI);
#   - an incompatible change of a package whose package comment says "Stability: stable", or the
#     removal of such a package, fails: a stable package changes only additively within a major
#     version, a breaking change ships as a new package (sdk/ports/<m>/v2);
#   - experimental packages (all of them while the SDK is v0, owner decision 9) may break; their
#     incompatible changes are listed so a review sees them.
#
# A BASE without sdk/go.mod (before the flip, roadmap F10) has no module to compare: nothing to do.
set -euo pipefail

base_rev=${1:?usage: sdk-apidiff.sh BASE}
# The version of golang.org/x/exp the core's go.sum pins.
APIDIFF_VERSION=${APIDIFF_VERSION:-v0.0.0-20261113113407-e3970619a1a4}
repo=$(git rev-parse --show-toplevel)
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
work=$(mktemp -d)
cleanup() {
	git -C "$repo" worktree remove --force "$work/base" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

git -C "$repo" worktree add --detach --quiet "$work/base" "$base_rev"
if [ ! -f "$work/base/sdk/go.mod" ]; then
	echo "sdk-apidiff: $base_rev has no SDK module (sdk/go.mod): nothing to compare" | tee -a "$summary"
	exit 0
fi
GOBIN="$work/bin" GOFLAGS='' go install "golang.org/x/exp/cmd/apidiff@$APIDIFF_VERSION"
apidiff=$work/bin/apidiff

# packages DIR: "<import path> <stability>" of each package of the module at DIR.
#   The first line is taken with sed, not head: head exits early, the writer then dies of SIGPIPE
#   and pipefail turns that into a failure of the script.
packages() {
	(cd "$1" && go list -f '{{.ImportPath}} {{.Dir}}' ./...) | while read -r pkg dir; do
		s=$(find "$dir" -maxdepth 1 -name '*.go' ! -name '*_test.go' -exec sed -n 's#^// Stability: \([a-z]*\)$#\1#p' {} + | sed -n 1p)
		echo "$pkg ${s:-none}"
	done
}

(cd "$work/base/sdk" && "$apidiff" -m -w "$work/base.mod" github.com/siriusfreak/lifeholder/sdk)
(cd "$repo/sdk" && "$apidiff" -m "$work/base.mod" github.com/siriusfreak/lifeholder/sdk) > "$work/report.txt"
{
	echo "### SDK API against $base_rev"
	echo
	if [ -s "$work/report.txt" ]; then echo '```'; cat "$work/report.txt"; echo '```'; else echo "No change."; fi
} | tee -a "$summary"

packages "$work/base/sdk" > "$work/base.pkgs"
packages "$repo/sdk" > "$work/head.pkgs"
failed=0
while read -r pkg stability; do
	[ "$stability" = stable ] || continue
	if ! grep -q "^$pkg " "$work/head.pkgs"; then
		echo "FAIL: $pkg (Stability: stable) was removed" | tee -a "$summary"
		failed=1
		continue
	fi
	(cd "$work/base/sdk" && "$apidiff" -w "$work/pkg.api" "$pkg")
	out=$(cd "$repo/sdk" && "$apidiff" -incompatible "$work/pkg.api" "$pkg")
	if [ -n "$out" ]; then
		{
			echo "FAIL: incompatible changes in $pkg (Stability: stable): ship them as a new major (…/v2)"
			echo "$out"
		} | tee -a "$summary"
		failed=1
	fi
done < "$work/base.pkgs"
if [ "$failed" = 0 ]; then
	echo "sdk-apidiff: no incompatible change in a stable package ($(grep -c ' stable$' "$work/base.pkgs" || true) stable in $base_rev)"
fi
exit "$failed"
