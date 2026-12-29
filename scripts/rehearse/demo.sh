#!/usr/bin/env bash
# The rehearsal on a synthetic dump (docs/operations/rehearsal.md): a fresh database migrated by
# the old build, its demo household from `lifeholder seed-demo`, dumped as production dumps
# (pg_dump -Fc as lifeholder_backup), then rehearse.sh with that dump.
#
#   OLD_BIN=<binary> | OLD=<image>  NEW_BIN=<binary> | NEW=<image>  [DEMO_MEMBERS=1..3] [ALLOW=...]
#   [OUT=<dir>] [OLD_VERIFY(_BIN)=...] [SERVE_CHECKS=0] [KEEP=1]   scripts/rehearse/demo.sh
#
# `make rehearse-demo` passes the same names. The dump is deleted at the end unless KEEP=1.

# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

DEMO_MEMBERS=${DEMO_MEMBERS:-2}
case "$DEMO_MEMBERS" in 1 | 2 | 3) ;; *) die "DEMO_MEMBERS: 1 to 3" ;; esac
side_set OLD "${OLD_BIN:-}" "${OLD:-}"
side_set NEW "${NEW_BIN:-}" "${NEW:-}"
[ -z "${DUMP:-}" ] || die "DUMP is for make rehearse; rehearse-demo builds its own"
need docker
need jq
# The seed run gets APP_ENV too: check it before, not only in rehearse.sh afterwards.
check_app_env
check_migrate_options
OUT=${OUT:-${XDG_CACHE_HOME:-$HOME/.cache}/lifeholder/rehearsals/$RUN_ID-demo}
umask 077
mkdir -p "$OUT/logs"
OUT=$(cd "$OUT" && pwd)
DEMO_DUMP=$OUT/demo-$RUN_ID.dump
[ -n "$KEEP" ] || defer "rm -f '$DEMO_DUMP'"

log "the demo household ($DEMO_MEMBERS members) on a database the old build migrates"
# Its own server goes after the dump, KEEP or not.
KEEP='' pg_start
blob_storage OLD
pull_images OLD
if ! run_app OLD seed seed-demo --members "$DEMO_MEMBERS" >"$OUT/logs/demo-seed.log" 2>&1; then
	tail -n 20 "$OUT/logs/demo-seed.log" >&2
	die "seed-demo of the old build failed ($OUT/logs/demo-seed.log)"
fi
# As production dumps: the read-only BYPASSRLS role, custom format.
docker exec "$PGC" pg_dump -U lifeholder_backup -d lifeholder -Fc >"$DEMO_DUMP"
# This server is done; the rehearsal starts its own.
docker rm -f -v "$PGC" >/dev/null
log "dump: $(wc -c <"$DEMO_DUMP" | tr -d ' ') bytes"

# The rehearsal opens what the seed sealed with the same throwaway key.
export REHEARSE_THROWAWAY_SEAL_KEY=$SEAL_KEY
export DUMP=$DEMO_DUMP OUT
export REHEARSE_DUMP_NOTE="synthetic: \`seed-demo --members $DEMO_MEMBERS\` of the old build"
rc=0
"$KIT_DIR/rehearse.sh" || rc=$?
exit "$rc"
