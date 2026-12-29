# syntax=docker/dockerfile:1
# One image: UI build -> Go build (UI embedded via go:embed) -> small runtime.
# Build stages run on $BUILDPLATFORM and cross-compile, so building linux/amd64 on an arm64 Mac
# does not run npm/go under QEMU.

# --- the plugins' web folders ---
# plugins/<id>/web goes to web/src/plugins/<id> (ADR 0001 §10, ADR 0010 §1), as `make web-plugins`
# does: the public tree commits that copy, a distribution's plugins bring theirs here. Only the web
# folders leave this stage, so a change to a plugin's Go code does not rebuild the UI.
FROM --platform=$BUILDPLATFORM node:26.13.1-alpine3.24 AS plugin-web
COPY plugin[s] /in/plugins/
RUN mkdir -p /out && for d in /in/plugins/*/web; do \
      [ -d "$d" ] || continue; id="$(basename "$(dirname "$d")")"; cp -R "$d" "/out/$id"; \
    done

# --- UI ---
FROM --platform=$BUILDPLATFORM node:26.13.1-alpine3.24 AS ui
WORKDIR /web
COPY web/package.json web/package-lock.json ./
# No install scripts: the only package with one is fsevents (macOS-only, skipped on Linux), and
# none is needed for a production build; this keeps future dependencies from running code here.
RUN npm ci --ignore-scripts
COPY web/ ./
COPY --from=plugin-web /out/ ./src/plugins/
RUN npm run build

# --- Go ---
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine3.24 AS go
# Set by BuildKit from --platform. No defaults: a default wins over BuildKit's value, and an arm64
# image would get an amd64 binary.
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
# The SDK is a module of its own that go.mod replaces with sdk/ (ADR 0001 §8, roadmap F10): its
# go.mod comes along, or the download cannot read the replacement.
COPY go.mod go.sum ./
COPY sdk/go.mod sdk/go.sum sdk/
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# The binary's main package (cmd/lifeholder: main.go and units.gen.go, the blank imports of the build
# profile lifeholder.units.yaml, written by lhbuild) and the server it runs (server/: the composition
# root, ADR 0001 §8).
COPY cmd/ cmd/
COPY server/ server/
COPY gen/ gen/
COPY internal/ internal/
COPY api/ api/
COPY migrations/ migrations/
# Country packs (packs/<cc>: Go code and embedded catalogues) and language data (data/lang/<tag>);
# data/ may not exist yet, an unmatched COPY wildcard is skipped.
COPY packs/ packs/
COPY dat[a] data/
# The SDK (sdk/: the platform's packages and the published ports, ADR 0001 §8), which the core and
# the plugins import, and the in-repo plugins a build profile links (plugins/<id>). A distribution
# builds its own image with its plugins from its own Dockerfile (ADR 0010 §1).
COPY sdk/ sdk/
COPY plugin[s] plugins/
# Replace the placeholder bundle with the real one before compiling.
RUN rm -rf internal/web/dist && mkdir -p internal/web/dist
COPY --from=ui /web/dist/ internal/web/dist/
# VERSION is stamped into main.version, which main hands to server.Main (logged at start, OTel
# service version, MCP server version, system_status «build»); make images passes <tag>-<short
# commit>. Declared here, next to their only use, so a new version does not invalidate the layers
# above.
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -buildvcs=false -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/lifeholder ./cmd/lifeholder

# --- runtime ---
FROM alpine:3.24.4
# tzdata: Europe/Berlin deadlines; ca-certificates: LLM APIs, Google, banks, the OIDC provider's JWKS.
# /var/lib/lifeholder: a writable data directory (blobs of BLOB_BACKEND=fs); a named volume
# mounted there starts out owned by the app user.
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 lifeholder \
 && install -d -o 10001 -g 10001 -m 0750 /var/lib/lifeholder /var/lib/lifeholder/blobs
COPY --from=go /out/lifeholder /usr/local/bin/lifeholder
# The licence and the third-party notices travel with the binary (MIT; Apache-2.0 §4(d), OFL).
COPY LICENSE NOTICE web/public/fonts/LICENSE-*.txt /usr/share/licenses/lifeholder/
USER 10001:10001
EXPOSE 8080 9090
ENTRYPOINT ["/usr/local/bin/lifeholder"]
# OCI labels last: VERSION and REVISION change on every build and would otherwise invalidate the
# layers above.
ARG VERSION=dev
# Full commit id (make passes git rev-parse HEAD).
ARG REVISION=""
LABEL org.opencontainers.image.title="lifeholder" \
      org.opencontainers.image.description="Self-hosted household records: finance, documents, mail, tax" \
      org.opencontainers.image.source="https://github.com/siriusfreak/lifeholder" \
      org.opencontainers.image.url="https://github.com/siriusfreak/lifeholder" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
