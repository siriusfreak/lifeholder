# lifeholder — developer entry points. `make help` lists them.

SHELL := /bin/bash
.DEFAULT_GOAL := help

# Local overrides of this checkout (REGISTRY, ...), never committed (.gitignore). Adapters of your
# own go into a distribution that builds its own image (ADR 0010 §1).
-include local.mk

# Build tags are not supported: refuse GO_TAGS rather than build an image without what it expects.
ifneq ($(strip $(GO_TAGS)),)
$(error GO_TAGS=$(GO_TAGS): build tags are not supported; downstream distributions build their own image (ADR 0010 §1))
endif

# --- test database (pgvector, roles from deploy/db-init.sql) ---
PG_IMAGE        ?= pgvector/pgvector:0.8.7-pg18
TEST_DB_NAME    ?= lifeholder-test-db
TEST_DB_PORT    ?= 55432
# Every checkout's `go test ./...` runs one process per package against this one server.
TEST_DB_MAX_CONNS ?= 400
# Throwaway credentials for the local test container only; never reuse them for a real install.
TEST_DB_ENV     := -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=lifeholder \
                   -e LIFEHOLDER_OWNER_PASSWORD=owner -e LIFEHOLDER_APP_PASSWORD=app \
                   -e LIFEHOLDER_SYSTEM_PASSWORD=system -e LIFEHOLDER_BACKUP_PASSWORD=backup
# Not exported globally: `make test` must run DB tests only when the caller's environment points at
# a database (they skip otherwise); `make test-db` sets it for its own run.
TEST_DATABASE_URL := postgres://postgres:postgres@localhost:$(TEST_DB_PORT)/lifeholder?sslmode=disable
# MinIO next to the test DB, so the S3 blob adapter is exercised by `make test-db` too.
TEST_S3_NAME    ?= lifeholder-test-s3
TEST_S3_IMAGE   ?= chainguard/minio:latest
TEST_S3_PORT    ?= 59000
TEST_S3_ENV     := LIFEHOLDER_TEST_S3_ENDPOINT=localhost:$(TEST_S3_PORT) LIFEHOLDER_TEST_S3_BUCKET=lifeholder-test \
                   LIFEHOLDER_TEST_S3_ACCESS_KEY=lifeholder LIFEHOLDER_TEST_S3_SECRET_KEY=lifeholder-test

# --- images ---
# No default registry: `make images REGISTRY=ghcr.io/<you>` (or set it in local.mk).
REGISTRY ?=
IMAGE    ?= $(REGISTRY)/lifeholder
TAG      ?= $(shell date +%Y%m%d%H%M)
TAG      := $(TAG)
# The build stamped into the binary (main.version, handed to server.Main; system_status «build»): tag and short commit;
# without git (or outside a checkout) the tag alone.
GIT_SHA  := $(shell git rev-parse --short HEAD 2>/dev/null)
REVISION := $(shell git rev-parse HEAD 2>/dev/null)
VERSION  := $(TAG)$(if $(GIT_SHA),-$(GIT_SHA))
# `images` pushes PLATFORMS, linux/amd64 when unset; `images-multiarch` pushes MULTIARCH_PLATFORMS.
# No provenance/SBOM attestations: the pushed tag is a plain image (or a plain index of images).
PLATFORMS           ?=
MULTIARCH_PLATFORMS ?= linux/amd64,linux/arm64
# `image-load` builds for the local Docker engine's own platform and loads the result as LOCAL_IMAGE.
LOCAL_IMAGE         ?= lifeholder:local
IMAGE_ARGS = --build-arg VERSION=$(VERSION) --build-arg REVISION=$(REVISION)
BUILDX     = docker buildx build --provenance=false --sbom=false $(IMAGE_ARGS)

# Every api/<module>.yaml except common.yaml is a module spec.
API_SPECS   := $(filter-out api/common.yaml,$(wildcard api/*.yaml))
API_MODULES := $(basename $(notdir $(API_SPECS)))

# --- protobuf (buf) ---
# buf lives in its own module (tools/buf/go.mod): as a tool of the main go.mod its ~90 modules would
# raise versions the app shares with it (grpc, otel, cel-go, x/net). The protoc plugins it runs are
# tools of the main go.mod (protoc-gen-go, protoc-gen-connect-go) and web/package.json (protoc-gen-es).
BUF          := go tool -modfile=tools/buf/go.mod buf
PROTO_FILES  := $(shell find proto -name '*.proto' 2>/dev/null)
# buf generate output (buf.gen.yaml, and buf.gen.sdk.yaml for the SDK's proto packages); committed
# like the oapi-codegen output.
PROTO_GEN    := gen/go web/src/gen sdk/gen
# `make proto-breaking` compares proto/ with this input (CI: the PR's base branch).
BUF_AGAINST  ?= .git\#branch=main,subdir=proto

.PHONY: help gen gen-go gen-ts gen-proto gen-units gen-sdk gen-check proto-lint proto-breaking proto-deps build test tidy-check test-db-up test-db-down test-db \
        web-install web-plugins web-test web-build web-embed lint e2e visual visual-shoot registry-login images images-multiarch image-load \
        require-registry run-dev rehearse rehearse-demo sdk-apidiff

help:
	@echo "gen           regenerate API code: oapi-codegen + openapi-typescript, buf generate for proto/, lhgen sdk"
	@echo "gen-units     lhbuild: the build profile lifeholder.units.yaml -> cmd/lifeholder/units.gen.go, build/units.json"
	@echo "gen-check     gen, then fail if generated code differs from the committed one"
	@echo "proto-lint    buf lint + buf format check over proto/"
	@echo "proto-breaking buf breaking against BUF_AGAINST (default: main)"
	@echo "proto-deps    buf dep update (rewrites proto/buf.lock; needs the network to buf.build)"
	@echo "build         go build ./... and the SDK module (github.com/siriusfreak/lifeholder/sdk/...)"
	@echo "test          go test -race ./... and the SDK module (DB tests run only when LIFEHOLDER_TEST_DATABASE_URL is set in your env)"
	@echo "sdk-apidiff   the SDK module's API against SDK_APIDIFF_BASE (default main): fails on breaking changes of stable packages"
	@echo "test-db-up    start (or reuse) pgvector on :$(TEST_DB_PORT) with deploy/db-init.sql and MinIO on :$(TEST_S3_PORT)"
	@echo "test-db-down  remove those containers"
	@echo "test-db       test-db-up + test with DB and S3 tests enabled (containers stay up for the next run)"
	@echo "web-plugins   copy each plugins/<id>/web to web/src/plugins/<id> (also part of gen)"
	@echo "web-test      vitest"
	@echo "web-build     tsc + vite build into web/dist"
	@echo "web-embed     web-build, then copy web/dist into internal/web/dist for a single-binary run"
	@echo "lint          go vet + biome ci + tsc"
	@echo "e2e           playwright against BASE_URL (default http://localhost:5173)"
	@echo "visual        seeded scratch instance: key screenshots (1440/390, light/dark) + overflow check, then teardown"
	@echo "visual-shoot  the same screenshots and check against a running app at VISUAL_BASE"
	@echo "images        build and push \$$REGISTRY/lifeholder:{latest,TAG} for PLATFORMS (default linux/amd64)"
	@echo "images-multiarch  the same for $(MULTIARCH_PLATFORMS)"
	@echo "image-load    build for this machine's platform into the local Docker engine as $(LOCAL_IMAGE)"
	@echo "run-dev       docker compose deps + Go server on :8080 + Vite on :5173"
	@echo "rehearse      a release on a restored dump: DUMP=<file> OLD=<image>|OLD_BIN=<binary> NEW=<image>|NEW_BIN=<binary> [ALLOW=<yaml>...]"
	@echo "rehearse-demo the same on a synthetic dump the old build seeds itself: OLD_BIN=... NEW_BIN=... (docs/operations/rehearsal.md)"

# ---------- code generation ----------

gen: gen-go gen-ts gen-proto web-plugins gen-units gen-sdk

# The generated aliases (lhgen sdk, cmd/lhgen/facades.go): internal/<m>(/port) over what moved into
# sdk/ports, the deprecated internal/platform ones, the SDK's remaining facades. After gen-proto: they
# load the packages that import the generated protos.
gen-sdk:
	go run ./cmd/lhgen sdk

# The build profile (ADR 0001 §8): lhbuild writes the blank imports of its packs and plugins into
# cmd/lifeholder/units.gen.go (and server/units_gen_test.go, so the server's tests compose the same
# units) and describes them in build/units.json. Edit lifeholder.units.yaml, never those files.
gen-units:
	go run ./cmd/lhbuild

# A module's Go code is internal/<m>, or packs/<p>/<m> for a pack's own module (pension and health
# in packs/de since K12): its api/gen.go goes next to it. Only a pack folder that already has an
# api/ counts, so a pack folder that merely shares a module's name (packs/de/tax, ADR 0004 §7)
# does not take the core module's generated code.
gen-go:
	go tool oapi-codegen -config api/codegen/common.cfg.yaml api/common.yaml
	@set -e; for m in $(API_MODULES); do \
		dir=internal/$$m; for p in packs/*/$$m; do if [ -d "$$p/api" ]; then dir=$$p; fi; done; \
		mkdir -p $$dir/api; \
		echo "oapi-codegen api/$$m.yaml -> $$dir/api/gen.go"; \
		go tool oapi-codegen -config api/codegen/module.cfg.yaml -o $$dir/api/gen.go api/$$m.yaml; \
	done

# Module specs reference common.yaml; openapi-typescript bundles those refs into each module file.
gen-ts: web/node_modules
	cd web && npx openapi-typescript ../api/common.yaml -o src/api/gen/common.ts
	@set -e; for m in $(API_MODULES); do \
		(cd web && npx openapi-typescript ../api/$$m.yaml -o src/api/gen/$$m.ts); \
	done

# buf refuses a module without .proto files; until the first one lands there is nothing to generate,
# and removing the output keeps it in step (as buf.gen.yaml `clean: true` would).
gen-proto: web/node_modules
ifeq ($(strip $(PROTO_FILES)),)
	@echo "buf generate: no .proto files under proto/, nothing to generate"
	rm -rf $(PROTO_GEN)
else
	$(BUF) generate
	rm -rf sdk/gen
	$(BUF) generate --template buf.gen.sdk.yaml
endif

# CI: generated code is committed; this fails when someone forgot `make gen`, and (proto-lint) when
# proto/ breaks a lint rule or is not buf-formatted.
# `git add -N` makes brand-new generated files visible to `git diff`. The SDK facade and the plugins'
# unit_gen.go are checked against their sources too (lhgen sdk -check, lhgen unit -check), and the
# build profile's files against lifeholder.units.yaml (lhbuild -check).
GEN_CHECK_PATHS = internal packs sdk web/src/api/gen web/src/plugins $(wildcard $(PROTO_GEN))
gen-check: proto-lint gen
	git add -N $(GEN_CHECK_PATHS)
	git diff --exit-code -- internal packs sdk web/src/api/gen web/src/plugins $(PROTO_GEN)
	go run ./cmd/lhgen sdk -check
	go run ./cmd/lhgen unit -check $(dir $(wildcard plugins/*/lifeholder.unit.yaml))
	go run ./cmd/lhbuild -check

proto-lint:
ifeq ($(strip $(PROTO_FILES)),)
	@echo "buf lint: no .proto files under proto/"
else
	$(BUF) lint proto
	$(BUF) format -d --exit-code proto
endif

# Wire and JSON compatibility (buf.yaml breaking: FILE + WIRE_JSON). Skipped while proto/ or the
# base has no proto files yet: buf cannot compare with an empty module. Any other failure to read
# the base fails the target.
proto-breaking:
ifeq ($(strip $(PROTO_FILES)),)
	@echo "buf breaking: no .proto files under proto/"
else
	@if out=$$($(BUF) ls-files '$(BUF_AGAINST)' 2>&1); then \
		echo "buf breaking proto --against '$(BUF_AGAINST)'"; \
		$(BUF) breaking proto --against '$(BUF_AGAINST)'; \
	elif echo "$$out" | grep -q 'had no .proto files'; then \
		echo "buf breaking: $(BUF_AGAINST) has no .proto files yet, nothing to compare"; \
	else \
		echo "$$out" >&2; exit 1; \
	fi
endif

proto-deps:
	cd proto && go tool -modfile=../tools/buf/go.mod buf dep update

web/node_modules: web/package-lock.json
	cd web && npm ci
	@touch web/node_modules

# ---------- Go ----------

# The SDK is a module of its own (sdk/go.mod, ADR 0001 §8, roadmap F10), which this one requires and
# replaces with its folder: ./... stops at sdk/, so the Go targets name its packages by import path,
# in this module's build list (the versions the binary links).
SDK_PKGS := github.com/siriusfreak/lifeholder/sdk/...

build:
	go build ./... $(SDK_PKGS)

test:
	go test -race ./... $(SDK_PKGS)

tidy-check:
	go mod tidy -diff
	cd sdk && go mod tidy -diff

# The SDK's API against BASE (default main): incompatible changes fail in packages marked
# "Stability: stable" and are listed for the experimental ones (.github/scripts/sdk-apidiff.sh).
SDK_APIDIFF_BASE ?= main
sdk-apidiff:
	.github/scripts/sdk-apidiff.sh $(SDK_APIDIFF_BASE)

# Idempotent: reuses a running container, restarts a stopped one, creates it otherwise.
test-db-up:
	@if ! docker start $(TEST_DB_NAME) >/dev/null 2>&1; then \
		docker run -d --name $(TEST_DB_NAME) -p $(TEST_DB_PORT):5432 $(TEST_DB_ENV) \
			-v $(CURDIR)/deploy/db-init.sql:/docker-entrypoint-initdb.d/10-db-init.sql:ro \
			$(PG_IMAGE) -c fsync=off -c full_page_writes=off -c synchronous_commit=off \
			-c max_connections=$(TEST_DB_MAX_CONNS) >/dev/null; \
	fi
	@if ! docker start $(TEST_S3_NAME) >/dev/null 2>&1; then \
		docker run -d --name $(TEST_S3_NAME) -p $(TEST_S3_PORT):9000 \
			-e MINIO_ROOT_USER=lifeholder -e MINIO_ROOT_PASSWORD=lifeholder-test \
			$(TEST_S3_IMAGE) server /data >/dev/null; \
	fi
	@echo "waiting for postgres on :$(TEST_DB_PORT)..."
	@for i in $$(seq 1 60); do \
		if docker exec $(TEST_DB_NAME) psql -U postgres -d lifeholder -h 127.0.0.1 -tAc \
		      "select 1 from pg_roles where rolname='lifeholder_app'" 2>/dev/null | grep -q 1; then \
			echo "ready: LIFEHOLDER_TEST_DATABASE_URL=$(TEST_DATABASE_URL)"; \
			mc=$$(docker exec $(TEST_DB_NAME) psql -U postgres -h 127.0.0.1 -tAc "show max_connections" 2>/dev/null); \
			if [ -n "$$mc" ] && [ "$$mc" -lt $(TEST_DB_MAX_CONNS) ] 2>/dev/null; then \
				echo "note: max_connections=$$mc; recreate the container (test-db-down, test-db-up) for $(TEST_DB_MAX_CONNS)"; fi; \
			exit 0; fi; \
		sleep 1; \
	done; docker logs $(TEST_DB_NAME); exit 1

test-db-down:
	-docker rm -f $(TEST_DB_NAME) $(TEST_S3_NAME)

test-db: test-db-up
	LIFEHOLDER_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' $(TEST_S3_ENV) go test -race ./... $(SDK_PKGS)

# ---------- web ----------

web-install: web/node_modules

# The plugins' web folders (ADR 0001 §10, ADR 0010 §1): plugins/<id>/web is copied to
# web/src/plugins/<id>, where the web registry finds its manifest (index.ts) and the boundary lint
# treats it as the plugin's unit; its imports are written as from there (../../app/module.ts).
# A copy whose plugin has no web folder any more is removed; README.md stays. The copy is
# committed, so `npm` alone (CI's web job, an editor) sees the cards: edit plugins/<id>/web, never
# the copy, and run this (or `make gen`); gen-check fails when the two differ. The Dockerfile makes
# the same copy, so an image also takes a plugins/<id>/web that has no committed copy.
PLUGIN_WEB := $(wildcard plugins/*/web)
web-plugins:
	@set -e; \
	for d in web/src/plugins/*/; do \
		[ -d "$$d" ] || continue; id=$$(basename "$$d"); \
		if [ ! -d "plugins/$$id/web" ]; then echo "rm web/src/plugins/$$id"; rm -rf "web/src/plugins/$$id"; fi; \
	done; \
	for src in $(PLUGIN_WEB); do \
		id=$$(basename "$$(dirname "$$src")"); \
		rm -rf "web/src/plugins/$$id"; mkdir -p "web/src/plugins/$$id"; \
		cp -R "$$src/." "web/src/plugins/$$id/"; \
	done

web-test: web/node_modules web-plugins
	cd web && npm test

web-build: web/node_modules web-plugins
	cd web && npm run build

# Replaces the committed placeholder in internal/web/dist; restore it with
# `git checkout internal/web/dist` before committing.
web-embed: web-build
	cp -R web/dist/. internal/web/dist/

lint: web/node_modules web-plugins proto-lint
	go vet ./... $(SDK_PKGS)
	cd web && npx biome ci .
	cd web && npm run typecheck

e2e: web/node_modules web-plugins
	cd web && npx playwright test

# Local visual safety net (not CI; docs/development.md "Visual check"). Output in web/test-results/visual.
visual:
	web/e2e/visual/run.sh

VISUAL_BASE ?= http://localhost:5173
visual-shoot: web/node_modules
	cd web && node e2e/visual/shoot.ts --base $(VISUAL_BASE) \
		--out $(abspath $(or $(VISUAL_OUT),web/test-results/visual/$(shell date +%Y%m%d-%H%M%S))) $(VISUAL_ARGS)

# ---------- images / run ----------

require-registry:
	@if [ -z "$(REGISTRY)" ]; then \
		echo "REGISTRY is not set: make $(MAKECMDGOALS) REGISTRY=<registry host[/namespace]>, e.g. REGISTRY=ghcr.io/<you>" >&2; \
		echo "(or set it in local.mk; image-load needs no registry)" >&2; \
		exit 1; \
	fi

registry-login: require-registry
	docker login $(firstword $(subst /, ,$(REGISTRY)))

images: require-registry
	$(BUILDX) --platform $(or $(PLATFORMS),linux/amd64) --output type=registry \
		-t $(IMAGE):latest -t $(IMAGE):$(TAG) .

images-multiarch: require-registry
	$(BUILDX) --platform $(MULTIARCH_PLATFORMS) --output type=registry \
		-t $(IMAGE):latest -t $(IMAGE):$(TAG) .

image-load:
	$(BUILDX) --load -t $(LOCAL_IMAGE) .

# Local stack: Postgres + MinIO in compose, the Go server with env from configs/env/platform.env,
# and the Vite dev server proxying /api to :8080. Ctrl-C stops both processes.
run-dev: web/node_modules web-plugins
	docker compose up -d --wait db minio
	@test -f configs/env/platform.env || { echo "copy configs/env/platform.env.example to configs/env/platform.env"; exit 1; }
	set -a; source configs/env/platform.env; set +a; \
		trap 'kill 0' EXIT; \
		go run -tags dev ./cmd/lifeholder & \
		(cd web && npm run dev) & \
		wait

# ---------- rehearsal (ADR 0011 §3, docs/operations/rehearsal.md) ----------

# A schema-changing release on a restored dump in a scratch Postgres (PG_IMAGE, the four roles of
# deploy/db-init.sql): verify with the old build, migrate with the new one, schema checks, verify
# again, the allowlisted diff, the old build started again; a report in OUT. Every other name
# (DUMP, OLD, NEW, OLD_BIN, NEW_BIN, ALLOW, OUT, ...) reaches the script from make's command line.
rehearse:
	PG_IMAGE='$(PG_IMAGE)' scripts/rehearse/rehearse.sh

# The same on a synthetic dump: the old build migrates a fresh database and seeds the demo
# household into it (seed-demo, DEMO_MEMBERS 1-3), which is dumped as production dumps.
rehearse-demo:
	PG_IMAGE='$(PG_IMAGE)' scripts/rehearse/demo.sh
