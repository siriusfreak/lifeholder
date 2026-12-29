#!/usr/bin/env bash
# `make visual`: a throwaway seeded instance, the screenshots and the overflow check, then teardown.
#   1. a scratch pgvector + MinIO pair (make test-db-up with the VISUAL_* names and ports)
#   2. the SPA built and embedded into a -tags dev binary through a go build overlay, so
#      internal/web/dist (the placeholder, or a bundle from make web-embed) is never touched
#   3. seed-tax-demo, the server on localhost:$VISUAL_HTTP_PORT, recent bookings (seed.ts)
#   4. shoot.ts into $VISUAL_OUT; the server and the containers this run created are removed on exit
#      (VISUAL_KEEP=1 keeps them running for a look in the browser; stop with Ctrl-C). Containers
#      that already exist under the VISUAL_* names are not reused: the run stops instead, so it never
#      removes another run's database or connects to a container mapped to an older port.
# The server and the seed get only the variables in the env file below (plus PATH, HOME, TMPDIR),
# not the caller's shell: no API keys, OTLP endpoint or OIDC settings leak into the scratch app.
# Run from the repository root. Ports default away from the test-db ones so it can run next to them.
set -euo pipefail

ROOT=$(git rev-parse --show-toplevel)
cd "$ROOT"

DB_NAME=${VISUAL_DB_NAME:-lifeholder-visual-db}
DB_PORT=${VISUAL_DB_PORT:-55640}
S3_NAME=${VISUAL_S3_NAME:-lifeholder-visual-s3}
S3_PORT=${VISUAL_S3_PORT:-59640}
HTTP_PORT=${VISUAL_HTTP_PORT:-18640}
METRICS_PORT=${VISUAL_METRICS_PORT:-19640}
OUT=${VISUAL_OUT:-$ROOT/web/test-results/visual/$(date +%Y%m%d-%H%M%S)}
# shoot.ts runs from web/: a relative VISUAL_OUT means the repository root, as for the server log.
case $OUT in /*) ;; *) OUT=$ROOT/$OUT ;; esac
BASE="http://localhost:$HTTP_PORT"
BUCKET=lifeholder-visual

WORK=$(mktemp -d "${TMPDIR:-/tmp}/lifeholder-visual.XXXXXX")
SERVER_PID=
CONTAINERS=

cleanup() {
	status=$?
	if [ -n "$SERVER_PID" ]; then kill "$SERVER_PID" 2>/dev/null || true; wait "$SERVER_PID" 2>/dev/null || true; fi
	if [ -n "$CONTAINERS" ]; then
		make --no-print-directory test-db-down TEST_DB_NAME="$DB_NAME" TEST_S3_NAME="$S3_NAME" >/dev/null 2>&1 || true
	fi
	rm -rf "$WORK"
	exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if lsof -nP -iTCP:"$HTTP_PORT" -sTCP:LISTEN >/dev/null 2>&1; then
	echo "port $HTTP_PORT is taken; set VISUAL_HTTP_PORT" >&2
	exit 1
fi
for c in "$DB_NAME" "$S3_NAME"; do
	if docker container inspect "$c" >/dev/null 2>&1; then
		echo "container $c already exists (another make visual, or one left behind); remove it with" >&2
		echo "  make test-db-down TEST_DB_NAME=$DB_NAME TEST_S3_NAME=$S3_NAME, or set VISUAL_DB_NAME/VISUAL_S3_NAME" >&2
		exit 1
	fi
done

echo "== scratch database :$DB_PORT and MinIO :$S3_PORT"
# Set before the start, so a run interrupted halfway still removes what it created.
CONTAINERS=1
make --no-print-directory test-db-up TEST_DB_NAME="$DB_NAME" TEST_DB_PORT="$DB_PORT" \
	TEST_S3_NAME="$S3_NAME" TEST_S3_PORT="$S3_PORT"
# Real S3 blobs (not BLOB_BACKEND=memory), so the files seed-tax-demo stores survive into the server.
for i in $(seq 1 30); do
	code=$(curl -s -o /dev/null -w '%{http_code}' --aws-sigv4 aws:amz:us-east-1:s3 \
		--user lifeholder:lifeholder-test -X PUT "http://localhost:$S3_PORT/$BUCKET" || true)
	case $code in 200 | 409) break ;; esac
	[ "$i" = 30 ] && { echo "MinIO bucket: HTTP $code" >&2; exit 1; }
	sleep 1
done

echo "== SPA build and dev binary"
make --no-print-directory web/node_modules
(cd web && npm run build)
# go:embed reads internal/web/dist. The overlay shows the compiler web/dist there instead and hides
# whatever the folder holds, so nothing on disk changes (an interrupt cannot leave it dirty either).
node -e '
const fs = require("node:fs"), path = require("node:path")
const [root, out] = process.argv.slice(1)
const files = (dir) => fs.readdirSync(dir, { recursive: true }).map((f) => path.join(dir, f))
	.filter((f) => fs.statSync(f).isFile())
const embed = path.join(root, "internal/web/dist"), built = path.join(root, "web/dist")
const replace = {}
for (const f of files(embed)) replace[f] = ""
for (const f of files(built)) replace[path.join(embed, path.relative(built, f))] = f
fs.writeFileSync(out, JSON.stringify({ Replace: replace }))
' "$ROOT" "$WORK/overlay.json"
go build -tags dev -overlay "$WORK/overlay.json" -o "$WORK/lifeholder-dev" ./cmd/lifeholder

# Same values as the test container's roles (Makefile TEST_DB_ENV); a fresh seal key per run.
cat >"$WORK/env" <<EOF
HTTP_ADDR=127.0.0.1:$HTTP_PORT
METRICS_ADDR=127.0.0.1:$METRICS_PORT
PUBLIC_ORIGIN=$BASE
LOG_LEVEL=warn
HOUSEHOLD_TZ=Europe/Berlin
DATABASE_URL=postgres://lifeholder_app:app@localhost:$DB_PORT/lifeholder?sslmode=disable
MIGRATE_DATABASE_URL=postgres://lifeholder_owner:owner@localhost:$DB_PORT/lifeholder?sslmode=disable
SYSTEM_DATABASE_URL=postgres://lifeholder_system:system@localhost:$DB_PORT/lifeholder?sslmode=disable
HOUSEHOLD_MEMBERS=anna@example.com,boris@example.com
DEV_AUTH_USER=anna@example.com
SEAL_KEYS=k1:$(openssl rand -base64 32)
SEAL_ACTIVE_KEY=k1
BLOB_BACKEND=s3
BLOB_SEAL=true
S3_ENDPOINT=localhost:$S3_PORT
S3_BUCKET=$BUCKET
S3_ACCESS_KEY=lifeholder
S3_SECRET_KEY=lifeholder-test
S3_USE_SSL=false
LLM_FAKE=true
FX_ECB_URL=off
FEES_ECB_URL=off
MCP_OAUTH_ENABLED=false
EMBED_URL=
SEARCH_EXPAND=false
EOF
# A command prefixed with "${app[@]}" sees only the env file's variables (plus PATH, HOME, TMPDIR).
# Every step execs the next, so a backgrounded one's $! is the server itself.
# shellcheck disable=SC2016 # $0 and $@ are the inner bash's
app=(env -i PATH="$PATH" HOME="$HOME" TMPDIR="${TMPDIR:-/tmp}"
	bash -c 'set -a; . "$0"; set +a; exec "$@"' "$WORK/env")

echo "== seed-tax-demo"
"${app[@]}" "$WORK/lifeholder-dev" seed-tax-demo --reset

echo "== server on $BASE (log: $OUT/server.log)"
mkdir -p "$OUT"
"${app[@]}" "$WORK/lifeholder-dev" >"$OUT/server.log" 2>&1 &
SERVER_PID=$!
for i in $(seq 1 60); do
	if curl -sf "$BASE/readyz" >/dev/null; then break; fi
	if ! kill -0 "$SERVER_PID" 2>/dev/null; then tail -20 "$OUT/server.log" >&2; exit 1; fi
	[ "$i" = 60 ] && { echo "server not ready after 60 s" >&2; tail -20 "$OUT/server.log" >&2; exit 1; }
	sleep 1
done

(cd web && node e2e/visual/seed.ts --base "$BASE" --tz Europe/Berlin)
# Background jobs (statement categorisation, document parsing) settle before the pictures.
sleep "${VISUAL_SETTLE:-5}"

echo "== screenshots and overflow check -> $OUT"
# shellcheck disable=SC2086 # VISUAL_ARGS is a list of flags
(cd web && node e2e/visual/shoot.ts --base "$BASE" --out "$OUT" ${VISUAL_ARGS:-})

if [ "${VISUAL_KEEP:-}" = 1 ]; then
	echo "kept running: $BASE (Ctrl-C stops the server and removes the containers)"
	wait "$SERVER_PID"
fi
