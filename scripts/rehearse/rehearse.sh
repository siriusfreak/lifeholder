#!/usr/bin/env bash
# The rehearsal of a schema-changing release on a restored dump (ADR 0011 §3 step 4,
# docs/operations/rehearsal.md): restore with the four roles, verify A with the old build,
# migrate with the new one as lifeholder_owner, check the schema, verify B, diff A..B against the
# allowlists, start the old build again (verify C, A..C, serve), start the new one, write a report.
#
#   DUMP=<pg_dump -Fc file, or its .age>  OLD=<image> | OLD_BIN=<binary>  NEW=<image> | NEW_BIN=<binary>
#   [ALLOW="<allowlist.yaml> ..."] [OUT=<dir>] [OLD_VERIFY=<image> | OLD_VERIFY_BIN=<binary>]
#   [AGE_IDENTITY=<file>] [APP_ENV=<file>] [MIGRATE_OPTIONS="-c name=value ..."] [VERIFY_AT=<date>]
#   [SERVE_CHECKS=0] [KEEP=1]
#   scripts/rehearse/rehearse.sh
#
# `make rehearse` passes the same names. Exit status: 0 pass, 1 a check failed, 2 the rehearsal
# could not run.

# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

DUMP=${DUMP:-}
ALLOW=${ALLOW:-}
VERIFY_ARGS=${VERIFY_ARGS:-verify}
# One "today" for the three snapshots (verify --at): due dates and estimates depend on the day, and
# verify --diff refuses snapshots of different days, which a rehearsal past midnight would take.
# Empty (VERIFY_AT=) leaves verify's own default.
VERIFY_AT=${VERIFY_AT-$(date +%F)}
SERVE_CHECKS=${SERVE_CHECKS:-1}
DUMP_NOTE=${REHEARSE_DUMP_NOTE:-}
OUT=${OUT:-${XDG_CACHE_HOME:-$HOME/.cache}/lifeholder/rehearsals/$RUN_ID}

[ -n "$DUMP" ] || die "DUMP is required: a pg_dump -Fc file (or the .age of one); make rehearse-demo builds a synthetic one"
[ -r "$DUMP" ] || die "DUMP: cannot read $DUMP"
side_set OLD "${OLD_BIN:-}" "${OLD:-}"
side_set NEW "${NEW_BIN:-}" "${NEW:-}"
if [ -n "${OLD_VERIFY_BIN:-}${OLD_VERIFY:-}" ]; then
	side_set OV "${OLD_VERIFY_BIN:-}" "${OLD_VERIFY:-}"
else
	# shellcheck disable=SC2034 # read through side_kind
	OV_KIND=$OLD_KIND
	OV_REF=$OLD_REF
fi
case "$DUMP" in *.age)
	need age "for an encrypted dump"
	[ -n "${AGE_IDENTITY:-}" ] && [ -r "${AGE_IDENTITY:-}" ] || die "AGE_IDENTITY: the identity that decrypts $DUMP"
	;;
esac
seen=' '
for f in $ALLOW; do
	[ -r "$f" ] || die "ALLOW: cannot read $f"
	# They travel with the report under their own names.
	case "$seen" in *" $(basename "$f") "*) die "ALLOW: two files named $(basename "$f")" ;; esac
	seen="$seen$(basename "$f") "
done
if [ -n "${REHEARSE_SEAL_KEYS:-}" ] && [ -z "${REHEARSE_SEAL_ACTIVE_KEY:-}" ]; then
	die "REHEARSE_SEAL_KEYS needs REHEARSE_SEAL_ACTIVE_KEY"
fi
need docker
need jq
need curl
need perl
check_app_env
check_migrate_options

umask 077
mkdir -p "$OUT/logs" "$OUT/catalogue" "$OUT/allow"
OUT=$(cd "$OUT" && pwd)
STEPS=$OUT/steps.tsv
: >"$STEPS"
log "report folder: $OUT"

# --- steps ---

FAILED=
ABORTED=
NOTE=

# step NAME FUNCTION [NEEDS...]: runs it unless a step it needs did not pass; records the result,
# seconds and NOTE (set by the function: return 0 pass, 3 skip, anything else fail).
step() {
	local name=$1 fn=$2 t0 t1 rc=0 need
	shift 2
	if [ -n "$ABORTED" ]; then
		printf '%s\tSKIP\t\tafter %s failed\n' "$name" "$ABORTED" >>"$STEPS"
		return 0
	fi
	for need in "$@"; do
		if ! grep -q "^$need"$'\t'PASS "$STEPS"; then
			printf '%s\tSKIP\t\tneeds %s\n' "$name" "$need" >>"$STEPS"
			return 0
		fi
	done
	NOTE=
	log "$name"
	t0=$(now_ms)
	"$fn" || rc=$?
	t1=$(now_ms)
	local secs
	secs=$(awk -v ms=$((t1 - t0)) 'BEGIN { printf "%.1f", ms / 1000 }')
	if [ "$rc" -eq 0 ]; then
		printf '%s\tPASS\t%s\t%s\n' "$name" "$secs" "$NOTE" >>"$STEPS"
	elif [ "$rc" -eq 3 ]; then
		printf '%s\tSKIP\t%s\t%s\n' "$name" "$secs" "$NOTE" >>"$STEPS"
	else
		printf '%s\tFAIL\t%s\t%s\n' "$name" "$secs" "$NOTE" >>"$STEPS"
		FAILED=1
		log "$name failed${NOTE:+: $NOTE}"
	fi
	return 0
}
# critical NAME FUNCTION: a step nothing after it can do without.
critical() {
	step "$@"
	if [ "$(tail -n1 "$STEPS" | cut -f2)" = FAIL ]; then ABORTED=$1; fi
}
step_ms() { awk -F'\t' -v s="$1" '$1 == s { print $3 * 1000 }' "$STEPS"; }

restore() {
	pg_start
	blob_storage OLD NEW OV
	pull_images OLD NEW OV
	local log=$OUT/logs/restore.log rc=0
	: >"$log"
	# As the superuser and without --no-owner: the objects keep the owners and grants of production.
	if [ "${DUMP%.age}" != "$DUMP" ]; then
		age -d -i "$AGE_IDENTITY" "$DUMP" 2>>"$log" |
			docker exec -i "$PGC" pg_restore -U postgres -d lifeholder --single-transaction --no-password >>"$log" 2>&1 || rc=$?
	else
		docker exec -i "$PGC" pg_restore -U postgres -d lifeholder --single-transaction --no-password \
			<"$DUMP" >>"$log" 2>&1 || rc=$?
	fi
	if [ "$rc" -ne 0 ]; then
		NOTE="the restore failed (logs/restore.log; the kit restores pg_dump -Fc dumps)"
		return 1
	fi
	psql_q -c 'ANALYZE' >/dev/null
	if ! {
		HOUSEHOLD_MEMBERS_VALUE=$(psql_file members.sql | tr -d '[:space:]') &&
			psql_file roles.sql >"$OUT/catalogue/roles.tsv" &&
			ledgers >"$OUT/catalogue/restored-ledgers.tsv"
	}; then
		NOTE="the restored copy cannot be read (no users table?)"
		return 1
	fi
	local users
	users=$(printf '%s' "$HOUSEHOLD_MEMBERS_VALUE" | tr ',' '\n' | grep -c . || true)
	NOTE="$(wc -c <"$DUMP" | tr -d ' ') bytes, $users users"
}

old_boot() {
	if ! boot OLD "$OUT/logs/old-boot.log"; then
		NOTE="the old build does not start on the restored copy (logs/old-boot.log)"
		return 1
	fi
	ledgers >"$OUT/catalogue/old-boot-ledgers.tsv" || return 1
	local n
	n=$(comm -13 "$OUT/catalogue/restored-ledgers.tsv" "$OUT/catalogue/old-boot-ledgers.tsv" | grep -c . || true)
	[ "$n" -eq 0 ] || NOTE="the old build applied $n migrations: the dump is older than OLD"
}

# ledgers: every applied version as ledger|version, in the byte order comm wants.
ledgers() { psql_file ledgers.sql | LC_ALL=C sort; }

# catalogue LABEL: counts, sizes, policies, grants, owners, ledgers and the schema.
catalogue() {
	local c=$OUT/catalogue/$1 q
	for q in counts policies grants owners; do
		psql_file "$q.sql" >"$c-$q.tsv" 2>>"$OUT/logs/catalogue.log" || {
			NOTE="sql/$q.sql failed (logs/catalogue.log)"
			return 1
		}
	done
	ledgers >"$c-ledgers.tsv" 2>>"$OUT/logs/catalogue.log" || {
		NOTE="sql/ledgers.sql failed (logs/catalogue.log)"
		return 1
	}
	# pg_dump 18 brackets a plain dump with \restrict <random key>; drop it, or every run differs.
	docker exec "$PGC" pg_dump -U postgres -d lifeholder --schema-only 2>>"$OUT/logs/catalogue.log" |
		grep -v -e '^\\restrict ' -e '^\\unrestrict ' >"$c-schema.sql" || {
		NOTE="pg_dump --schema-only failed (logs/catalogue.log)"
		return 1
	}
	NOTE="$(grep -c . <"$c-counts.tsv") tables"
}
catalogue_before() { catalogue before; }
catalogue_after() { catalogue after; }

owners() {
	local n
	n=$(cat "$OUT/catalogue/before-owners.tsv" "$OUT/catalogue/after-owners.tsv" | grep -c . || true)
	if [ "$n" -gt 0 ]; then
		NOTE="$n objects not owned by lifeholder_owner (catalogue/*-owners.tsv)"
		return 1
	fi
}

# snapshot SIDE NAME: `lifeholder verify` of that build into verify-NAME.json.
snapshot() {
	local side=$1 name=$2 out=$OUT/verify-$2.json err=$OUT/logs/verify-$2.log rc=0 args
	set -f
	# shellcheck disable=SC2206
	args=($VERIFY_ARGS)
	set +f
	[ -z "$VERIFY_AT" ] || args+=(--at "$VERIFY_AT")
	run_app "$side" verify "${args[@]}" >"$out" 2>"$err" || rc=$?
	if log_has "$out" listen "$NO_LISTEN" || log_has "$err" listen "$NO_LISTEN"; then
		if [ "$side" = NEW ]; then
			NOTE="the new build has no \`$VERIFY_ARGS\` command"
		else
			NOTE="the old build has no \`$VERIFY_ARGS\` command: give OLD_VERIFY(_BIN), a build with it and the old schema"
		fi
		return 1
	fi
	if [ "$rc" -ne 0 ]; then
		NOTE="exit $rc (logs/verify-$name.log)"
		return 1
	fi
	if [ "$(jq -s length "$out" 2>/dev/null)" != 1 ]; then
		NOTE="stdout of verify is not one JSON document (verify-$name.json)"
		return 1
	fi
	NOTE="$(wc -c <"$out" | tr -d ' ') bytes"
}
# old_reboot: the rollback start (ADR 0011 §3.4 step 7): the old build starts on the migrated copy,
# its own start-up writes included, before snapshot C is taken. Needs no job worker, so it runs
# with SERVE_CHECKS=0 too.
old_reboot() {
	if ! boot OLD "$OUT/logs/old-reboot.log"; then
		NOTE="the old build does not start on the migrated copy (logs/old-reboot.log)"
		return 1
	fi
	local n
	n=$(jq -R 'fromjson? | select(.msg == "migration applied" or .msg == "river migration applied")' -c "$OUT/logs/old-reboot.log" | grep -c . || true)
	[ "$n" -eq 0 ] || NOTE="the old build applied $n migrations on the migrated copy"
}

verify_a() { snapshot OV a; }
verify_b() { snapshot NEW b; }
verify_c() { snapshot OV c; }

migrate() {
	if ! boot NEW "$OUT/logs/new-boot.log"; then
		NOTE="the new build does not start on the copy (logs/new-boot.log)"
		return 1
	fi
	local n
	n=$(jq -R 'fromjson? | select(.msg == "migration applied" or .msg == "river migration applied")' -c "$OUT/logs/new-boot.log" | grep -c . || true)
	NOTE="$n migrations applied"
}

schema_check() {
	if ! command -v go >/dev/null 2>&1; then
		NOTE="no Go toolchain: SchemaRLSCheck not run"
		return 3
	fi
	local rc=0
	(cd "$REPO_ROOT" && REHEARSE_APP_DSN=$(dsn lifeholder_app "$APP_PW" "127.0.0.1:$PG_PORT") \
		REHEARSE_SYSTEM_DSN=$(dsn lifeholder_system "$SYSTEM_PW" "127.0.0.1:$PG_PORT") \
		go test -count=1 -run '^TestRehearsalSchema$' -v ./scripts/rehearse/schemacheck) >"$OUT/logs/schema-check.log" 2>&1 || rc=$?
	if [ "$rc" -ne 0 ]; then
		NOTE="$(grep -c -E 'schemacheck_test\.go:[0-9]+: ' "$OUT/logs/schema-check.log" || true) findings (logs/schema-check.log)"
		return 1
	fi
	if grep -q -- '--- SKIP' "$OUT/logs/schema-check.log"; then
		NOTE="skipped (logs/schema-check.log)"
		return 1
	fi
}

# vdiff NAME A B: the new build's `verify --diff` of two snapshots with every allowlist.
vdiff() {
	local name=$1 a=$OUT/verify-$2.json b=$OUT/verify-$3.json out=$OUT/diff-$1.txt rc=0 args f
	args=(verify --diff "$(path_for NEW "$a")" "$(path_for NEW "$b")")
	# No allowlist, no --allow: then every difference counts.
	for f in "$OUT"/allow/*; do
		[ -e "$f" ] || continue
		args+=(--allow "$(path_for NEW "$f")")
	done
	run_app NEW diff "${args[@]}" >"$out" 2>"$OUT/logs/diff-$name.log" || rc=$?
	if log_has "$out" listen "$NO_LISTEN" || log_has "$OUT/logs/diff-$name.log" listen "$NO_LISTEN"; then
		NOTE="the new build has no \`verify --diff\`"
		return 1
	fi
	if log_has "$out" "startup failed" || log_has "$OUT/logs/diff-$name.log" "startup failed"; then
		NOTE="verify --diff did not run: the build started as a server and failed (diff-$name.txt)"
		return 1
	fi
	case "$rc" in
	0) NOTE="no difference outside the allowlists" ;;
	1)
		NOTE="differences outside the allowlists (diff-$name.txt)"
		return 1
		;;
	*)
		NOTE="verify --diff failed with exit $rc (logs/diff-$name.log)"
		return 1
		;;
	esac
}
diff_ab() { vdiff a-b a b; }
diff_ac() { vdiff a-c a c; }

OLD_VERSION=
NEW_VERSION=
old_serves() {
	[ "$SERVE_CHECKS" != 0 ] || {
		NOTE="SERVE_CHECKS=0"
		return 3
	}
	if ! serve OLD "$OUT/logs/old-serve.log"; then
		NOTE="the old build does not serve on the migrated copy (logs/old-serve.log)"
		return 1
	fi
	OLD_VERSION=$SERVE_VERSION
	NOTE="/readyz 200, clean stop${OLD_VERSION:+, version $OLD_VERSION}"
}
new_serves() {
	[ "$SERVE_CHECKS" != 0 ] || {
		NOTE="SERVE_CHECKS=0"
		return 3
	}
	if ! serve NEW "$OUT/logs/new-serve.log"; then
		NOTE="the new build does not serve on the migrated copy (logs/new-serve.log)"
		return 1
	fi
	NEW_VERSION=$SERVE_VERSION
	NOTE="/readyz 200, clean stop${NEW_VERSION:+, version $NEW_VERSION}"
}

# The allowlists travel with the report (and an image reads them from there). None given: the
# diffs get no --allow and every difference counts; the kit writes no allowlist of its own, so it
# depends on no detail of the format.
for f in $ALLOW; do cp "$f" "$OUT/allow/$(basename "$f")"; done

# A failed migration is not the end: goose commits file by file, so the copy is now what an
# installation is left with after a failed upgrade, and whether the old build still starts on it is
# the rollback question. Only what needs the new build started is skipped.
critical restore restore
critical old-boot old_boot
step catalogue-before catalogue_before
step verify-a verify_a
step migrate migrate
step catalogue-after catalogue_after catalogue-before
step schema-check schema_check
step owners owners catalogue-before catalogue-after
step verify-b verify_b migrate
step diff-a-b diff_ab verify-a verify-b
step old-reboot old_reboot
step verify-c verify_c
step diff-a-c diff_ac verify-a verify-c
step old-serves old_serves
step new-serves new_serves migrate

# --- report ---

REPORT=$OUT/report.md
VERDICT=PASS
[ -z "$FAILED" ] || VERDICT=FAIL
C=$OUT/catalogue

# table_changes BEFORE AFTER: a row for every table whose row count changed, that appeared or went,
# that was rewritten (a new file node) or grew by more than 10 % and 1 MiB (an UPDATE of every row).
table_changes() {
	awk -F'|' 'NR == FNR { rows[$1] = $2; size[$1] = $3; node[$1] = $4; next }
		{ seen[$1] = 1
		  if (!($1 in rows)) { printf "| `%s` | new | %s | | %s | |\n", $1, $2, $3; next }
		  d = $2 - rows[$1]; grow = (size[$1] > 0) ? ($3 - size[$1]) / size[$1] : 0
		  rw = ($4 != node[$1]) ? "rewritten" : ""
		  if (d != 0 || rw != "" || (grow > 0.1 && $3 - size[$1] > 1048576))
		    printf "| `%s` | %s | %s | %+d | %s -> %s | %s |\n", $1, rows[$1], $2, d, size[$1], $3, rw }
		END { for (t in rows) if (!(t in seen)) printf "| `%s` | %s | dropped | | | |\n", t, rows[t] }' "$1" "$2"
}

# changes FILE_BEFORE FILE_AFTER: "+n -m" lines.
changes() {
	local plus minus
	plus=$(diff "$1" "$2" | grep -c '^>' || true)
	minus=$(diff "$1" "$2" | grep -c '^<' || true)
	printf '+%s -%s' "$plus" "$minus"
}

{
	echo "# Rehearsal report"
	echo
	echo "Counts, durations and the names of tables, policies and migrations only: no value from the data. The"
	echo "snapshots (\`verify-*.json\`), the diffs and the logs next to this file hold the dump's own figures: keep"
	echo "them where the dump was allowed to be, and delete them with it."
	echo
	echo "- Verdict: **$VERDICT**"
	echo "- Run: $RUN_ID (UTC), Postgres image \`$PG_IMAGE\`"
	echo "- Dump: \`$(basename "$DUMP")\`, $(wc -c <"$DUMP" | tr -d ' ') bytes, sha256 \`$(sha256 "$DUMP")\`${DUMP_NOTE:+; $DUMP_NOTE}"
	echo "- Old: $(side_describe OLD)${OLD_VERSION:+, version \`$OLD_VERSION\`}"
	if [ "$OV_REF" != "$OLD_REF" ]; then echo "- Old snapshots by: $(side_describe OV)"; fi
	echo "- New: $(side_describe NEW)${NEW_VERSION:+, version \`$NEW_VERSION\`}"
	if [ "$(side_describe OLD)" = "$(side_describe NEW)" ]; then
		echo "- Old and new are the same build: any difference is a \`verify\` that is not deterministic"
	fi
	if [ -n "$ALLOW" ]; then
		for f in $ALLOW; do echo "- Allowlist: \`$f\`, sha256 \`$(sha256 "$f")\`"; done
	else
		echo "- Allowlist: none (every difference counts)"
	fi
	echo "- Snapshots as of: ${VERIFY_AT:-the day each was taken (VERIFY_AT empty)}"
	[ -z "$APP_ENV_FILE" ] || echo "- Extra settings: \`$(basename "$APP_ENV_FILE")\` ($(grep -c -v -e '^[[:space:]]*$' -e '^[[:space:]]*#' "$APP_ENV_FILE" || true) names)"
	# shellcheck disable=SC2016 # Markdown code spans, not expansions
	[ -z "$MIGRATE_OPTIONS" ] || printf -- '- Migration options: `%s`\n' "$MIGRATE_OPTIONS"
	[ -z "${REHEARSE_SEAL_KEYS:-}" ] || echo "- Seal keys: the operator's, for the verify runs only"
	[ -z "$(throwaway_secrets)" ] || echo "- Throwaway secrets: $(throwaway_secrets | cut -d= -f1 | paste -sd, -) (random, beside the ids \`APP_ENV\` sets)"
	echo
	echo "## Steps"
	echo
	echo "| Step | Result | Seconds | Note |"
	echo "|---|---|---|---|"
	awk -F'\t' '{ printf "| %s | %s | %s | %s |\n", $1, $2, $3, $4 }' "$STEPS"

	if [ -s "$OUT/logs/new-boot.log" ]; then
		echo
		echo "## Migrations of the new build"
		echo
		echo "| Migration | ms | Other fields |"
		echo "|---|---|---|"
		jq -r -R 'fromjson? | select(.msg == "migration applied" or .msg == "river migration applied")
			| "| `\(.source // ("river " + ((.version // "?") | tostring)))` | \(.duration_ms // "") | \(del(.time, .level, .msg, .source, .duration_ms, .version) | to_entries | map("\(.key)=\(.value)") | join(" ")) |"' \
			"$OUT/logs/new-boot.log" | awk '{ print } END { if (NR == 0) print "| none | | |" }'
		total=$(jq -R 'fromjson? | select(.msg == "migration applied") | .duration_ms // 0' "$OUT/logs/new-boot.log" | awk '{ s += $1 } END { print s + 0 }')
		echo
		echo "Migrations: $total ms; the whole start until the refused listen: $(step_ms migrate | awk '{ printf "%d", $1 }') ms (module start hooks and startup backfills are the difference)."
	fi

	if [ -s "$C/before-ledgers.tsv" ] && [ -s "$C/after-ledgers.tsv" ]; then
		echo
		echo "## Ledger versions"
		echo
		echo "Applied by the new build:"
		echo
		comm -13 "$C/before-ledgers.tsv" "$C/after-ledgers.tsv" | awk -F'|' '{ printf "- `%s` %s\n", $1, $2 } END { if (NR == 0) print "- none" }'
		gone=$(comm -23 "$C/before-ledgers.tsv" "$C/after-ledgers.tsv" | grep -c . || true)
		[ "$gone" -eq 0 ] || echo "- **$gone versions disappeared** (catalogue/before-ledgers.tsv)"
	fi

	if [ -s "$C/before-counts.tsv" ] && [ -s "$C/after-counts.tsv" ]; then
		echo
		echo "## Tables"
		echo
		echo "$(grep -c . <"$C/before-counts.tsv") tables before, $(grep -c . <"$C/after-counts.tsv") after. Tables whose rows changed, new and dropped ones,"
		echo "rewritten ones (a new file node: the migration that did it is the one to time) and those that grew by more"
		echo "than 10 % and 1 MiB (an UPDATE of every row):"
		echo
		echo "| Table | Rows before | Rows after | Δ | Bytes | Rewrite |"
		echo "|---|---|---|---|---|---|"
		table_changes "$C/before-counts.tsv" "$C/after-counts.tsv" | sort
		echo
		echo "Policies and RLS switches: $(changes "$C/before-policies.tsv" "$C/after-policies.tsv") lines; grants: $(changes "$C/before-grants.tsv" "$C/after-grants.tsv") lines;"
		echo "schema (\`pg_dump --schema-only\`): $(changes "$C/before-schema.sql" "$C/after-schema.sql") lines."
		for kind in policies grants; do
			if ! diff -q "$C/before-$kind.tsv" "$C/after-$kind.tsv" >/dev/null; then
				echo
				echo "<details><summary>$kind</summary>"
				echo
				echo '```diff'
				{ diff "$C/before-$kind.tsv" "$C/after-$kind.tsv" || true; } | grep -e '^<' -e '^>' | sed -e 's/^</-/' -e 's/^>/+/' | clip 200
				echo '```'
				echo "</details>"
			fi
		done
		if ! diff -q "$C/before-schema.sql" "$C/after-schema.sql" >/dev/null; then
			echo
			echo "<details><summary>schema</summary>"
			echo
			echo '```diff'
			{ diff -u "$C/before-schema.sql" "$C/after-schema.sql" || true; } | tail -n +3 | clip 400
			echo '```'
			echo "</details>"
		fi
	fi

	if grep -q -E 'schemacheck_test\.go:[0-9]+: ' "$OUT/logs/schema-check.log" 2>/dev/null; then
		echo
		echo "## Schema check findings"
		echo
		grep -E 'schemacheck_test\.go:[0-9]+: ' "$OUT/logs/schema-check.log" | sed -E 's/^[[:space:]]*schemacheck_test\.go:[0-9]+: /- /' | clip 100
	fi

	echo
	echo "## Files"
	echo
	echo "- \`steps.tsv\`, \`logs/\`: every step and the output of every run"
	echo "- \`catalogue/\`: before (the old build started) and after (the new build migrated): counts, policies, grants, owners, ledgers, schema"
	echo "- \`verify-a.json\` (old, restored), \`verify-b.json\` (new, migrated), \`verify-c.json\` (old again, migrated)"
	echo "- \`diff-a-b.txt\` (the upgrade), \`diff-a-c.txt\` (the rollback), \`allow/\`: the allowlists they used"
} >"$REPORT"

log "$VERDICT: $REPORT"
[ -n "$KEEP" ] && log "KEEP: the scratch Postgres $PGC is still up on 127.0.0.1:$PG_PORT"
[ "$VERDICT" = PASS ]
