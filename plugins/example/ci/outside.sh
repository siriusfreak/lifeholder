#!/usr/bin/env bash
# Builds and tests the example plugin from a Go module of its own (ADR 0001 §12, roadmap F7, F10b):
# the plugin's package is copied out of this repository and requires only github.com/siriusfreak/lifeholder/sdk, the SDK
# module (sdk/go.mod), through a replace directive; the core module is not required at all, so a
# plugin that reached past the SDK would not compile here. With LIFEHOLDER_TEST_DATABASE_URL set,
# its database tests run too, on the core's schema as this checkout's migrations/ hands it in
# (LIFEHOLDER_TEST_CORE_LEDGER, sdk/dbtest). The generator lhgen is built from this checkout, a
# tool the plugin does not require.
#
#   plugins/example/ci/outside.sh [WORKDIR]
set -euo pipefail

repo=$(cd "$(dirname "$0")/../../.." && pwd)
work=${1:-$(mktemp -d)}
mod=example.com/lhplugin
mkdir -p "$work/example"
cp "$repo"/plugins/example/*.go "$repo"/plugins/example/lifeholder.unit.yaml "$work/example/"
cp -R "$repo"/plugins/example/migrations "$work/example/"
go_version=$(sed -n 's/^go //p' "$repo/go.mod")
cat > "$work/go.mod" <<MOD
module $mod

go $go_version

// The SDK module the plugin imports, nothing of the core. A replace applies only in the main
// module; a published SDK is required by its tag instead.
require github.com/siriusfreak/lifeholder/sdk v0.0.0

replace github.com/siriusfreak/lifeholder/sdk => $repo/sdk
MOD
cd "$work"
# The plugin's requirements are the SDK's: start from its go.sum, let tidy drop the rest.
cp "$repo/sdk/go.sum" go.sum
go mod tidy
if grep -Eq '^[[:space:]]*lifeholder[[:space:]]' go.mod; then
	echo "the plugin's module requires the core module:" >&2
	cat go.mod >&2
	exit 1
fi
go vet ./...
go build ./...
# The generated manifest is current, written by the generator built from this checkout.
(cd "$repo" && go build -o "$work/lhgen" ./cmd/lhgen)
"$work/lhgen" unit -check ./example
rm -f "$work/lhgen"
LIFEHOLDER_TEST_CORE_LEDGER=$repo/migrations go test -count=1 ./...
echo "the example plugin builds and passes its tests from $mod, which requires only github.com/siriusfreak/lifeholder/sdk"
