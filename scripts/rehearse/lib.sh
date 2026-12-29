# shellcheck shell=bash
# Shared parts of the rehearsal kit (docs/operations/rehearsal.md), sourced by rehearse.sh and
# demo.sh: logging, cleanup, the scratch Postgres, and running a lifeholder build (a local binary
# or an image) against it. Written for bash 3.2 (macOS /bin/bash): no mapfile, no associative
# arrays.

set -euo pipefail
# The kit's own tools in the C locale: awk prints 1.5, not 1,5, under a German or Russian locale,
# and comm collates as `LC_ALL=C sort` sorted. The runs of the app get none of it (bin_exec).
export LC_ALL=C

KIT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$KIT_DIR/../.." && pwd)
PG_IMAGE=${PG_IMAGE:-pgvector/pgvector:0.8.7-pg18}
RUN_ID=${RUN_ID:-$(date -u +%Y%m%d%H%M%S)-$$}
KEEP=${KEEP:-}

# HTTP_ADDR of every run that must not serve: a port no listener accepts. A build starts exactly as
# in production (migrations, module start hooks, startup backfills), fails at its first listen and
# exits before its job workers start. A build without the subcommand it was asked for ends there
# too, instead of serving.
NO_LISTEN=127.0.0.1:65536

log() { printf '%s rehearse: %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
die() {
	log "error: $*"
	exit 2
}
need() { command -v "$1" >/dev/null 2>&1 || die "$1 is not installed${2:+ ($2)}"; }

now_ms() { perl -MTime::HiRes=time -e 'printf "%d\n", time * 1000'; }
rand_hex() { od -An -N16 -tx1 /dev/urandom | tr -d ' \n'; }
# clip N: the first N lines of stdin and a count of the rest. It reads all of its input, unlike
# head, so a longer excerpt cannot kill the pipeline before it with SIGPIPE (set -o pipefail).
clip() { awk -v n="$1" 'NR <= n { print } END { if (NR > n) printf "... %d more lines\n", NR - n }'; }
sha256() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

# --- cleanup: commands run in reverse order at exit, whatever ends the script ---

CLEANUP=()
defer() { CLEANUP+=("$1"); }
run_cleanup() {
	local rc=$? i
	set +e
	for ((i = ${#CLEANUP[@]} - 1; i >= 0; i--)); do
		eval "${CLEANUP[$i]}" >/dev/null 2>&1
	done
	exit "$rc"
}
trap run_cleanup EXIT
trap 'exit 130' INT TERM

# A private scratch folder for env files, blobs and throwaway keys; never the report folder.
SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/lh-rehearse.XXXXXX")
chmod 700 "$SCRATCH"
defer "rm -rf '$SCRATCH'"

# --- builds: each side is a local binary or an image ---

# side_set NAME BIN IMAGE: NAME_KIND=bin|image, NAME_REF=path|image; dies on neither or both.
side_set() {
	local name=$1 bin=$2 image=$3
	if [ -n "$bin" ] && [ -n "$image" ]; then
		die "$name: give a binary or an image, not both"
	fi
	if [ -n "$bin" ]; then
		[ -x "$bin" ] || die "$name: $bin is not an executable file"
		bin=$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")
		printf -v "${name}_KIND" bin
		printf -v "${name}_REF" '%s' "$bin"
	elif [ -n "$image" ]; then
		printf -v "${name}_KIND" image
		printf -v "${name}_REF" '%s' "$image"
	else
		die "$name: no build given"
	fi
}

side_kind() { eval "printf '%s' \"\$${1}_KIND\""; }
side_ref() { eval "printf '%s' \"\$${1}_REF\""; }

# side_describe NAME: one line for the report (path or image, its sha256 or digest).
side_describe() {
	local kind ref
	kind=$(side_kind "$1")
	ref=$(side_ref "$1")
	# shellcheck disable=SC2016 # Markdown code spans, not expansions
	if [ "$kind" = bin ]; then
		printf 'binary `%s`, sha256 `%s`' "$(basename "$ref")" "$(sha256 "$ref")"
	else
		printf 'image `%s`, `%s`' "$ref" \
			"$(docker image inspect -f '{{if .RepoDigests}}{{index .RepoDigests 0}}{{else}}{{.Id}}{{end}}' "$ref" 2>/dev/null || echo '?')"
	fi
}

any_image() {
	local s
	for s in "$@"; do
		[ "$(side_kind "$s")" = image ] && return 0
	done
	return 1
}

pull_images() {
	local s ref
	for s in "$@"; do
		[ "$(side_kind "$s")" = image ] || continue
		ref=$(side_ref "$s")
		docker image inspect "$ref" >/dev/null 2>&1 || {
			log "pulling $ref"
			docker pull -q "$ref" >/dev/null || die "cannot pull $ref"
		}
	done
}

# --- the scratch Postgres: the production image, the four roles of deploy/db-init.sql ---

PGC=lh-rehearse-$RUN_ID-pg
NET=lh-rehearse-$RUN_ID
PG_PORT=
OWNER_PW=$(rand_hex)
APP_PW=$(rand_hex)
SYSTEM_PW=$(rand_hex)
BACKUP_PW=$(rand_hex)

# pg_start: a fresh server bound to 127.0.0.1 for the host side (binaries, the schema check) and
# on an internal Docker network for images, which therefore reach nothing but the database.
pg_start() {
	need docker
	docker info >/dev/null 2>&1 || die "the Docker engine does not answer (docker info)"
	docker image inspect "$PG_IMAGE" >/dev/null 2>&1 || docker pull -q "$PG_IMAGE" >/dev/null
	# Explicit checks: a step function runs in an `||` context, where set -e does not stop it.
	docker network create --internal "$NET" >/dev/null || die "docker network create $NET"
	defer "docker network rm '$NET'"
	docker run -d --name "$PGC" -p 127.0.0.1::5432 \
		-e POSTGRES_PASSWORD="$(rand_hex)" -e POSTGRES_DB=lifeholder \
		--label lifeholder.rehearsal="$RUN_ID" "$PG_IMAGE" >/dev/null || die "docker run $PG_IMAGE"
	[ -n "$KEEP" ] || defer "docker rm -f -v '$PGC'"
	docker network connect "$NET" "$PGC" || die "docker network connect"
	local i
	for i in $(seq 1 120); do
		# Over TCP: the image's init phase runs a server on the socket only.
		if docker exec "$PGC" pg_isready -q -h 127.0.0.1 -U postgres -d lifeholder 2>/dev/null; then
			break
		fi
		[ "$i" = 120 ] && {
			docker logs "$PGC" >&2
			die "Postgres did not start"
		}
		sleep 1
	done
	PG_PORT=$(docker port "$PGC" 5432/tcp | head -n1 | sed 's/.*://')
	[ -z "$KEEP" ] || log "KEEP: $PGC stays up on 127.0.0.1:$PG_PORT (docker exec -it $PGC psql -U postgres -d lifeholder); remove it with: docker rm -f -v $PGC; docker network rm $NET"
	[ -n "$PG_PORT" ] || die "no published port of $PGC"
	docker exec -i -e LIFEHOLDER_OWNER_PASSWORD="$OWNER_PW" -e LIFEHOLDER_APP_PASSWORD="$APP_PW" \
		-e LIFEHOLDER_SYSTEM_PASSWORD="$SYSTEM_PW" -e LIFEHOLDER_BACKUP_PASSWORD="$BACKUP_PW" \
		"$PGC" psql -X -q -U postgres -d lifeholder -v ON_ERROR_STOP=1 <"$REPO_ROOT/deploy/db-init.sql" >/dev/null ||
		die "deploy/db-init.sql failed"
}

# psql_q [psql args...]: the superuser on the scratch database, unaligned, stops on errors.
# shellcheck disable=SC2120 # rehearse.sh passes -c
psql_q() { docker exec -i "$PGC" psql -X -q -At -U postgres -d lifeholder -v ON_ERROR_STOP=1 "$@"; }
# shellcheck disable=SC2119
psql_file() { psql_q <"$KIT_DIR/sql/$1"; }

dsn() { # dsn ROLE PASSWORD HOST:PORT
	printf 'postgres://%s:%s@%s/lifeholder?sslmode=disable' "$1" "$2" "$3"
}

# --- running a build ---

SEAL_KEY=$(head -c 32 /dev/urandom | base64 | tr -d '\n')
SEAL_KEYS_THROWAWAY=rehearsal:${REHEARSE_THROWAWAY_SEAL_KEY:-$SEAL_KEY}
HOUSEHOLD_MEMBERS_VALUE=
BLOBS=$SCRATCH/blobs
BLOB_VOLUME=lh-rehearse-$RUN_ID-blobs
APP_ENV_FILE=${APP_ENV:-}

# Names the kit sets itself or that would give a run a way out (keys, passwords, tokens): an
# APP_ENV file must not carry them.
reserved_name() {
	case "$1" in
	DATABASE_URL | MIGRATE_DATABASE_URL | SYSTEM_DATABASE_URL | HTTP_ADDR | METRICS_ADDR | PUBLIC_ORIGIN | \
		AUTH_MODE | OIDC_* | LIFEHOLDER_DEMO* | HOUSEHOLD_MEMBERS | SEAL_* | BLOB_* | S3_* | \
		LLM_PRIMARY_PROVIDER | LLM_FAKE | HTTP_PROXY | HTTPS_PROXY | NO_PROXY | OTEL_* | DEV_AUTH_USER) return 0 ;;
	*KEY* | *SECRET* | *PASSWORD* | *TOKEN* | *CREDENTIAL*) return 0 ;;
	esac
	return 1
}

check_app_env() {
	[ -n "$APP_ENV_FILE" ] || return 0
	[ -r "$APP_ENV_FILE" ] || die "APP_ENV: cannot read $APP_ENV_FILE"
	local line name n=0
	while IFS= read -r line || [ -n "$line" ]; do
		n=$((n + 1))
		case "$line" in '' | '#'*) continue ;; esac
		name=${line%%=*}
		# The line number only: a malformed line may be a pasted value.
		case "$name" in '' | [0-9]* | *[!A-Za-z0-9_]*) die "APP_ENV line $n: not KEY=VALUE" ;; esac
		[ "$name" != "$line" ] || die "APP_ENV line $n: not KEY=VALUE"
		if reserved_name "$name"; then
			die "APP_ENV: $name is set by the kit or looks like a secret; only non-secret settings belong there"
		fi
	done <"$APP_ENV_FILE"
}

# Throwaway secrets, as SEAL_KEYS: a plugin configured by a non-secret id and a secret (google:
# GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET) stops the start on the id alone, and APP_ENV refuses
# the secret. When APP_ENV names such an id, every run gets a random secret beside it, so the
# plugin and the ones that require it start configured, as on the installation. Nothing reaches the
# provider: outbound HTTP goes to a proxy that is not there, and the throwaway seal key opens no
# stored refresh token. THROWAWAY_PAIRS lists ID:SECRET names.
THROWAWAY_PAIRS="GOOGLE_CLIENT_ID:GOOGLE_CLIENT_SECRET"
THROWAWAY_SECRET=rehearsal-$(head -c 24 /dev/urandom | base64 | tr -d '\n/+=')

# throwaway_secrets: the SECRET=value lines for the ids APP_ENV sets (not blank: the plugins trim
# the id, and a secret beside a blank one stops the start).
throwaway_secrets() {
	[ -n "$APP_ENV_FILE" ] || return 0
	local pair
	for pair in $THROWAWAY_PAIRS; do
		if grep -q "^${pair%%:*}=.*[^[:space:]]" "$APP_ENV_FILE"; then echo "${pair#*:}=$THROWAWAY_SECRET"; fi
	done
}

# MIGRATE_OPTIONS: session settings of the migrating connection, as an installation puts them into
# MIGRATE_DATABASE_URL's options (`-c lifeholder.chunks_tsv=rewrite`, the table rewrite of I2's
# chunks.tsv migration; `-c maintenance_work_mem=1GB`). Only `-c name=value` words: no value with
# a space, quote or URL character.
MIGRATE_OPTIONS=${MIGRATE_OPTIONS:-}
check_migrate_options() {
	[ -n "$MIGRATE_OPTIONS" ] || return 0
	local w expect=c
	# shellcheck disable=SC2086 # the words, split on purpose
	for w in $MIGRATE_OPTIONS; do
		if [ "$expect" = c ]; then
			[ "$w" = -c ] || die "MIGRATE_OPTIONS: -c name=value words only"
			expect=setting
			continue
		fi
		case "$w" in
		[a-z_]*=?*) ;;
		*) die "MIGRATE_OPTIONS: -c name=value words only" ;;
		esac
		case "${w%%=*}" in *[!a-z0-9_.]*) die "MIGRATE_OPTIONS: a setting name of a-z, 0-9, _ and ." ;; esac
		case "${w#*=}" in *[!A-Za-z0-9_.:-]*) die "MIGRATE_OPTIONS: a value of letters, digits and _ . : -" ;; esac
		expect=c
	done
	[ "$expect" = c ] || die "MIGRATE_OPTIONS: -c without a setting"
}

# migrate_options: MIGRATE_OPTIONS as the options parameter of a DSN ("" when unset).
migrate_options() {
	[ -n "$MIGRATE_OPTIONS" ] || return 0
	local w out=''
	# The words joined by %20 and every = as %3D (pgx refuses a second = in a query value): after
	# the check, the only characters to escape.
	# shellcheck disable=SC2086 # the words, split on purpose
	for w in $MIGRATE_OPTIONS; do
		case "$w" in *=*) w=${w%%=*}%3D${w#*=} ;; esac
		out=${out:+$out%20}$w
	done
	printf '&options=%s' "$out"
}

# app_env KIND MODE: the environment of one run, KEY=VALUE per line. MODE is boot (start and
# stop before serving), serve, verify, diff or seed (the demo household).
app_env() {
	local kind=$1 mode=$2 host
	if [ "$kind" = image ]; then host=$PGC:5432; else host=127.0.0.1:$PG_PORT; fi
	echo "DATABASE_URL=$(dsn lifeholder_app "$APP_PW" "$host")"
	# Every run gets the options: only the migrations read their settings, and a build with nothing
	# left to apply ignores them.
	echo "MIGRATE_DATABASE_URL=$(dsn lifeholder_owner "$OWNER_PW" "$host")$(migrate_options)"
	echo "SYSTEM_DATABASE_URL=$(dsn lifeholder_system "$SYSTEM_PW" "$host")"
	echo "SEAL_KEYS=$SEAL_KEYS_THROWAWAY"
	echo "SEAL_ACTIVE_KEY=rehearsal"
	echo "BLOB_BACKEND=fs"
	case "$kind:$mode" in
	# A diff runs as the operator (image_args): the image's blob folder is not theirs.
	image:diff) echo "BLOB_FS_DIR=/tmp/lifeholder-blobs" ;;
	image:*) echo "BLOB_FS_DIR=/var/lib/lifeholder/blobs" ;;
	*) echo "BLOB_FS_DIR=$BLOBS" ;;
	esac
	# No model: nothing leaves for an LLM API, whatever the dump's settings say.
	echo "LLM_PRIMARY_PROVIDER=none"
	echo "LOG_LEVEL=info"
	echo "PARSE_SANDBOX=off"
	echo "SHUTDOWN_DRAIN=1s"
	echo "SHUTDOWN_TIMEOUT=60s"
	# Outbound HTTP through a proxy that is not there (clients built on http.DefaultTransport).
	echo "HTTP_PROXY=http://127.0.0.1:9"
	echo "HTTPS_PROXY=http://127.0.0.1:9"
	if [ "$mode" = seed ]; then
		echo "AUTH_MODE=demo"
		echo "LIFEHOLDER_DEMO=1"
		echo "LIFEHOLDER_DEMO_MEMBERS=${DEMO_MEMBERS:-2}"
		echo "PUBLIC_ORIGIN=http://127.0.0.1:8080"
	else
		# The proxy mode with an issuer nobody answers for: keys are fetched on the first request
		# only, and the rehearsal sends none.
		echo "AUTH_MODE=proxy"
		echo "OIDC_ISSUER=http://127.0.0.1:9/rehearsal"
		echo "PUBLIC_ORIGIN=http://127.0.0.1:8080"
		echo "HOUSEHOLD_MEMBERS=${HOUSEHOLD_MEMBERS_VALUE:-rehearsal@example.com}"
	fi
	case "$mode:$kind" in
	serve:image)
		echo "HTTP_ADDR=:8080"
		echo "METRICS_ADDR=:9090"
		;;
	serve:bin)
		echo "HTTP_ADDR=127.0.0.1:0"
		echo "METRICS_ADDR=127.0.0.1:0"
		;;
	*)
		echo "HTTP_ADDR=$NO_LISTEN"
		echo "METRICS_ADDR=$NO_LISTEN"
		;;
	esac
	if [ -n "$APP_ENV_FILE" ]; then
		grep -v -e '^[[:space:]]*$' -e '^[[:space:]]*#' "$APP_ENV_FILE" || true
	fi
	throwaway_secrets
}

# with_seal MODE: true when this run gets the operator's seal keys (REHEARSE_SEAL_KEYS): verify
# only, which reads sealed values (the settle incomes) but starts no job and calls nobody. Runs
# that start the job workers keep the throwaway key, so no stored credential opens.
with_seal() { [ "$1" = verify ] && [ -n "${REHEARSE_SEAL_KEYS:-}" ]; }

blob_storage() {
	local s
	mkdir -p "$BLOBS"
	for s in "$@"; do
		if [ "$(side_kind "$s")" = image ]; then
			docker volume create "$BLOB_VOLUME" >/dev/null || die "docker volume create"
			defer "docker volume rm -f '$BLOB_VOLUME'"
			return 0
		fi
	done
}

# image_args SIDE MODE ENVFILE: docker run arguments of an image run (no name, no detach).
image_args() {
	local mode=$2
	printf '%s\n' --network "$NET" --env-file "$3" -v "$BLOB_VOLUME:/var/lib/lifeholder/blobs" \
		--label "lifeholder.rehearsal=$RUN_ID"
	# The image's own platform (an amd64 image on an arm64 machine runs emulated, without a warning).
	printf '%s\n' --platform "$(docker image inspect -f '{{.Os}}/{{.Architecture}}' "$(side_ref "$1")")"
	if [ "$mode" = diff ]; then
		# The snapshots are the operator's files (mode 600): read them as the operator.
		printf '%s\n' -v "$OUT:/rehearse:ro" --user "$(id -u):$(id -g)"
	fi
	if with_seal "$mode"; then printf '%s\n' -e SEAL_KEYS -e SEAL_ACTIVE_KEY; fi
}

# bin_exec SIDE MODE [ARGS...]: replaces the calling subshell with the binary, under an
# environment of only what the kit sets: no API key or token of the operator's shell gets in.
bin_exec() {
	local side=$1 mode=$2 envfile keep_path=$PATH keep_home=$HOME keep_tmp=${TMPDIR:-/tmp} seal_keys='' seal_active='' v line
	shift 2
	envfile=$SCRATCH/env-$side-$mode
	app_env bin "$mode" >"$envfile"
	if with_seal "$mode"; then
		seal_keys=$REHEARSE_SEAL_KEYS
		seal_active=${REHEARSE_SEAL_ACTIVE_KEY:-}
	fi
	for v in $(compgen -e); do unset "$v" 2>/dev/null || true; done
	export PATH="$keep_path" HOME="$keep_home" TMPDIR="$keep_tmp"
	while IFS= read -r line; do export "${line?}"; done <"$envfile"
	if [ -n "$seal_keys" ]; then export SEAL_KEYS="$seal_keys" SEAL_ACTIVE_KEY="$seal_active"; fi
	cd "$SCRATCH"
	exec "$(side_ref "$side")" "$@"
}

# run_app SIDE MODE [ARGS...]: one run in the foreground; its stdout and stderr are the caller's.
run_app() {
	local side=$1 mode=$2 envfile args=() a
	shift 2
	if [ "$(side_kind "$side")" = bin ]; then
		(bin_exec "$side" "$mode" "$@") </dev/null
		return
	fi
	envfile=$SCRATCH/env-$side-$mode
	app_env image "$mode" >"$envfile"
	while IFS= read -r a; do args+=("$a"); done < <(image_args "$side" "$mode" "$envfile")
	(
		if with_seal "$mode"; then
			export SEAL_KEYS="$REHEARSE_SEAL_KEYS" SEAL_ACTIVE_KEY="${REHEARSE_SEAL_ACTIVE_KEY:-}"
		fi
		exec docker run --rm "${args[@]}" "$(side_ref "$side")" "$@" </dev/null
	)
}

# path_for SIDE FILE: FILE (under $OUT) as the side's run sees it.
path_for() {
	if [ "$(side_kind "$1")" = image ]; then
		printf '/rehearse/%s' "${2#"$OUT"/}"
	else
		printf '%s' "$2"
	fi
}

# log_has FILE MSG [ADDR]: the JSON log in FILE has a record with that msg (and addr).
log_has() {
	local file=$1 msg=$2 addr=${3:-}
	if [ -n "$addr" ]; then
		jq -e --arg m "$msg" --arg a "$addr" -R 'fromjson? | select(.msg == $m and (.addr // "") == $a)' "$file" >/dev/null 2>&1
	else
		jq -e --arg m "$msg" -R 'fromjson? | select(.msg == $m)' "$file" >/dev/null 2>&1
	fi
}

# boot SIDE LOG: the build starts on the scratch database and stops before serving. Success is the
# refused listen on NO_LISTEN after everything before it worked.
boot() {
	local side=$1 out=$2 rc=0
	run_app "$side" boot >"$out" 2>&1 || rc=$?
	if [ "$rc" -ne 0 ] && log_has "$out" listen "$NO_LISTEN" && ! log_has "$out" "startup failed"; then
		return 0
	fi
	[ "$rc" -eq 0 ] && log "$side exited 0 before listening: unexpected"
	return 1
}

# serve SIDE LOG: the build starts for real (HTTP, job workers), answers /readyz, and stops on
# SIGTERM with exit 0. Its job workers run for those seconds without any credential.
SERVE_TIMEOUT=${SERVE_TIMEOUT:-180}
# shellcheck disable=SC2034 # SERVE_VERSION is read by rehearse.sh
SERVE_VERSION=
# shellcheck disable=SC2034
serve() {
	local side=$1 out=$2 kind ref i ready=
	kind=$(side_kind "$side")
	ref=$(side_ref "$side")
	SERVE_VERSION=
	if [ "$kind" = bin ]; then
		(bin_exec "$side" serve) </dev/null >"$out" 2>&1 &
		local pid=$! addr rc=0
		defer "kill -KILL $pid"
		for ((i = 0; i < SERVE_TIMEOUT; i++)); do
			if log_has "$out" "lifeholder serving"; then
				ready=1
				break
			fi
			kill -0 "$pid" 2>/dev/null || break
			sleep 1
		done
		if [ -n "$ready" ]; then
			addr=$(jq -r -R 'fromjson? | select(.msg == "lifeholder serving") | .addr' "$out" | head -n1)
			SERVE_VERSION=$(jq -r -R 'fromjson? | select(.msg == "lifeholder serving") | .version // empty' "$out" | head -n1)
			curl -fsS --max-time 10 "http://$addr/readyz" >/dev/null 2>&1 || ready=
		fi
		kill -TERM "$pid" 2>/dev/null || true
		# The shutdown has SHUTDOWN_TIMEOUT (60 s); a build that outlives it is killed and fails.
		for ((i = 0; i < 90; i++)); do
			kill -0 "$pid" 2>/dev/null || break
			sleep 1
		done
		kill -KILL "$pid" 2>/dev/null && log "$side did not stop on SIGTERM"
		wait "$pid" || rc=$?
		[ -n "$ready" ] && [ "$rc" -eq 0 ]
	else
		local name=lh-rehearse-$RUN_ID-serve-$side args=() a envfile=$SCRATCH/env-$side-serve code
		app_env image serve >"$envfile"
		while IFS= read -r a; do args+=("$a"); done < <(image_args "$side" serve "$envfile")
		defer "docker rm -f '$name'"
		docker run -d --name "$name" "${args[@]}" "$ref" >/dev/null || return 1
		for ((i = 0; i < SERVE_TIMEOUT; i++)); do
			docker logs "$name" >"$out" 2>&1 || true
			if log_has "$out" "lifeholder serving"; then
				ready=1
				break
			fi
			[ "$(docker inspect -f '{{.State.Running}}' "$name")" = true ] || break
			sleep 1
		done
		if [ -n "$ready" ]; then
			SERVE_VERSION=$(jq -r -R 'fromjson? | select(.msg == "lifeholder serving") | .version // empty' "$out" | head -n1)
			# The image's busybox: the internal network has no published ports.
			docker exec "$name" wget -q -O /dev/null http://127.0.0.1:8080/readyz >/dev/null 2>&1 || ready=
		fi
		docker stop -t 70 "$name" >/dev/null 2>&1 || true
		docker logs "$name" >"$out" 2>&1 || true
		code=$(docker inspect -f '{{.State.ExitCode}}' "$name")
		docker rm -f "$name" >/dev/null 2>&1 || true
		[ -n "$ready" ] && [ "$code" = 0 ]
	fi
}
