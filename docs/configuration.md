# Configuration reference

lifeholder is configured with environment variables only; there is no configuration file. The
process reads them once at start, validates all of them, and refuses to start with a list of
every problem it found. Values are trimmed; an empty value is the same as an unset one.

`configs/env/platform.env.example` is a commented starting point for local runs. For the
surrounding setup (database roles, storage, sign-in, Google, Enable Banking) see
[self-hosting.md](self-hosting.md).

Conventions in the tables below:

- **Required** variables have no default; the process does not start without them.
- Durations use Go syntax: `90s`, `15m`, `2h`. Booleans accept `true`/`false` (also `1`/`0`).
- "Dev builds" are binaries built with `-tags dev` (`make run-dev`, `go run -tags dev`). Settings
  marked dev-only are refused by release builds.
- "Test override" variables point an integration at a fake server in tests. Leave them unset in
  production.

Contents: [Process and HTTP](#process-and-http) · [Database](#database) · [Sign-in](#sign-in-oidc) ·
[MCP](#mcp-server) · [Secret sealing](#secret-sealing) · [Blob storage](#blob-storage) ·
[LLM](#llm) · [Documents](#documents) · [Google, mail, Drive, calendar](#google-mail-drive-and-calendar) ·
[Banks](#banks-finance) · [Brokers](#brokers-invest) · [Parcels](#parcels-shipments) ·
[Agent and rate limits](#agent-and-rate-limits) · [Search and embeddings](#search-and-embeddings) ·
[Web search](#web-search) · [Notifications](#notifications) · [Exchange rates and fees](#exchange-rates-and-fees) ·
[Observability](#observability) · [Database bootstrap](#database-bootstrap-deploydb-initsql) ·
[Build settings](#build-settings-make) · [Development and tests](#development-and-tests)

## Process and HTTP

| Variable | Default | Description |
|---|---|---|
| `PUBLIC_ORIGIN` | **required** | The origin users open, `scheme://host[:port]` without a path, e.g. `https://lifeholder.example.com`. Every state-changing request must carry it (or one of `ALLOWED_ORIGINS`) as `Origin` (CSRF check), and it is the base of the sign-in, OAuth and bank redirect URLs. Use the exact name users type: `http://localhost:5173` and `http://127.0.0.1:5173` are different origins. With an `https` origin on a real host name (not `localhost` or an IP address) every response carries `Strict-Transport-Security: max-age=31536000` (one year, this host only, no `includeSubDomains`). |
| `ALLOWED_ORIGINS` | | Comma-separated further browser origins of the same installation (e.g. a second host name) that the CSRF check accepts next to `PUBLIC_ORIGIN`. Each is normalised like a browser's `Origin` header; one with a path, query or fragment is refused. Links and redirect URLs keep using `PUBLIC_ORIGIN` alone. |
| `TRUSTED_PROXIES` | `127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7` | The reverse proxies whose `X-Forwarded-For` is believed: comma-separated CIDRs or single addresses, or `none` (the client is always the TCP peer). The client address is found by walking the header from the peer leftwards to the first address that is not in this list; a peer outside the list is the client whatever the header says, and its header is ignored (one warning in the log). That address is sent to the bank as the present user's (PSD2), recorded when a share link is opened, and keys the MCP failed-sign-in limit (an IPv6 client by its /64). List exactly the addresses your proxy connects from: a range that also holds clients lets them choose their own address. |
| `HTTP_ADDR` | `:8080` | Listen address of the app (web app, `/api`, Connect RPC, `/mcp`, `/healthz`, `/readyz`). With `DEV_AUTH_USER` it must be a loopback address. |
| `METRICS_ADDR` | `:9090` | Listen address of Prometheus `/metrics`. Keep it off the public network. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. Logs are JSON on stdout. |
| `HOUSEHOLD_TZ` | the enabled pack's zone: `Europe/Berlin` for `de`; `UTC` without a pack | IANA time zone of the installation: "today", the LLM budget day, the DHL quota day, carrier timestamps without an offset and scheduled jobs. One zone for every household. Also the time zone a household's settings start with (Settings → Household). |
| `HOUSEHOLD_COUNTRY` | `DE` | ISO 3166-1 alpha-2 country a household's settings start with (Settings → Household, where the owner changes them). Filled into every household whose country is still empty, at every start; a household that has one keeps it. |
| `HOUSEHOLD_REGION` | `DE-BE` for `DE`, else the country | ISO 3166-2 region within `HOUSEHOLD_COUNTRY` a household's settings start with (`DE-BY`, or the country code for a country without regions). Given alone, it names the country too. |
| `LIFEHOLDER_PACKS` | the countries of the households | The country packs to enable ([ADR 0004](adr/0004-country-packs.md) §4): pack ids separated by commas or spaces (`de`), or `none` for an installation without packs (weekends-only calendar, no country rules). Unset: the packs of the existing households' countries, where a household whose country is still empty counts as `DE` (every installation from before packs is German); on a fresh database, the pack of `HOUSEHOLD_COUNTRY`. A pack the build does not contain stops the start (the official image contains `de`). A household whose country has no enabled pack runs on the country-neutral defaults. Packs are chosen at the start only. |
| `LIFEHOLDER_MULTI_COUNTRY` | `0` | `1` lets more than one pack run at once (experimental: one country per installation until households choose their own pack). Without it, two packs, listed or from the households' countries, stop the start. |
| `LIFEHOLDER_DISABLE` | | Optional units this installation leaves out ([ADR 0001](adr/0001-plugin-sdk.md) §6): unit ids separated by commas or white space, case-insensitive (`rent,pension`). Optional today: `tax` and its registers (`taxworkroom`, `taxpurchases`, `taxinsurance`, `taxextras`, `taxunterhalt`, `taxbescheid`, `taxtrips`), `health`, `inventory`, `cases`, `prices`, `dunning`, `rent`, `pension`, `permits`, `emergency`, `fees`, `retention`, `utilities`, `settle`, and the plugins (the carriers `dhl`, `gls`, `track17`). A unit that requires a disabled one is disabled too (disabling `tax` disables its registers, `inventory`, `rent` and `pension`); each disabled unit logs one `unit disabled` line. An unknown name, a unit that may not be disabled, or a unit that may not be disabled whose hard dependency is listed stops the start before configuration and migrations. A disabled unit's REST paths answer 404, its RPC services the unknown-service 404, and its tools, jobs, handlers and rules are not registered; its data stays in the database. `lifeholder verify` composes every unit regardless. |
| `LIFEHOLDER_LOCALES` | | The interface languages members may choose, BCP 47 tags separated by commas or spaces (`en,ru`); empty offers every language the build has texts for (below). `en` is always offered. A tag without texts in this build stops the start. |
| `LIFEHOLDER_LOCALE_COVERAGE` | `80` | The percentage of the interface texts a language needs before members may choose it (above 0, at most 100). |
| `SHUTDOWN_TIMEOUT` | `90s` | Budget of the whole shutdown sequence after SIGTERM (readiness off, drain, event streams closed, HTTP shutdown, jobs stopped). |
| `SHUTDOWN_DRAIN` | `5s` | Pause between `/readyz` turning 503 and closing the event streams, so the proxy stops routing new requests here. |
| `PARSE_SANDBOX` | on | PDF and image parsing runs in worker processes with memory and CPU limits. `off` parses in the main process (a way back if the limits prove too tight on your system). |

## Database

Three connection URLs, one per role created by `deploy/db-init.sql`. All must be
`postgres://` or `postgresql://` URLs.

| Variable | Default | Description |
|---|---|---|
| `DATABASE_URL` | **required** | App traffic as `lifeholder_app`. Row-level security applies to every query. |
| `MIGRATE_DATABASE_URL` | **required** | Migrations as `lifeholder_owner`, the schema owner. River's and the app's migrations run with it at every start. Must not be the same URL as `DATABASE_URL`: the app role must not own the schema. A migration with two paths reads a session setting of this connection, given as `options` in the URL: `lifeholder.chunks_tsv` (`trigger`, the default, or `rewrite`) for `20270204070100_search_chunks_tsv.sql`, e.g. `...&options=-c%20lifeholder.chunks_tsv%3Drewrite` (write `%20`, not `+`). |
| `SYSTEM_DATABASE_URL` | **required** | A small pool as `lifeholder_system` (`BYPASSRLS`) for fan-out jobs that enumerate rows across members, never for user requests. |

## Sign-in (OIDC)

lifeholder keeps no passwords; people sign in with an OpenID Connect provider. `AUTH_MODE` picks
who runs the login:

- `proxy` (the default): a reverse proxy in front of the app runs the OIDC login and forwards the
  user's access token as `Authorization: Bearer`.
- `login`: the app runs the login itself (authorization code flow with PKCE, state and nonce) and
  keeps a server-side session behind a `__Host-` cookie (HttpOnly, Secure, SameSite=Lax). It
  needs an `https` `PUBLIC_ORIGIN` (or `http://localhost`). Register `PUBLIC_ORIGIN/auth/callback`
  as the client's redirect URI and `PUBLIC_ORIGIN/` as its post-logout redirect URI. Sign-out
  ends the session and, when the provider lists an `end_session_endpoint`, signs out there too.
- `dev`: dev builds only, every request is `DEV_AUTH_USER` (the default when that is set).
- `demo`: a sandbox with synthetic data, in every build. `/auth/demo` lists the household members
  and signs in as the one picked, with no provider and no password; the session is the `login`
  mode's (cookie, store, `OIDC_SESSION_TTL`). Bearer tokens are refused (401), whoever signed them.
  The web app shows a "Demo mode — synthetic data" banner on every page. It starts only with
  `LIFEHOLDER_DEMO=1` as well, without `OIDC_ISSUER`, with an `https` (or `http://localhost`)
  `PUBLIC_ORIGIN`, and when every `HOUSEHOLD_MEMBERS` address is an invented one (`example.com`,
  `example.org`, `example.net` or a `.example`, `.test`, `.invalid` or `.localhost` domain), and it
  logs a warning at start. Never the default. See [the demo](#demo).

In `proxy` and `login` mode, a request with a Bearer token is verified the same way: the signature
(RS*, PS* or ES* only, keys from the provider's JWKS), `iss`, `aud`, `exp`, `iat`, the client
(when the token names one in `azp` or `client_id`, it must be `OIDC_CLIENT_ID`; a token that
names none is judged by `aud` alone) and the required role. People are bound to household members
by e-mail on their first sign-in. Identity headers such as `X-Auth-Request-*` are never trusted.

| Variable | Default | Description |
|---|---|---|
| `AUTH_MODE` | `proxy` (`dev` when `DEV_AUTH_USER` is set) | `proxy`, `login`, `dev` or `demo`, see above. |
| `LIFEHOLDER_DEMO` | | `1` marks a demo installation; required by `AUTH_MODE=demo` and refused without it. |
| `OIDC_ISSUER` | required in `proxy` and `login` | Issuer URL exactly as in the tokens' `iss` (a trailing `/` is removed). |
| `OIDC_AUDIENCE` | `lifeholder` | Value that must be in the token's `aud`. |
| `OIDC_CLIENT_ID` | `OIDC_AUDIENCE` | The app's client: what `azp`/`client_id` must equal when a token names its client, and the client the app signs in with in `login` mode. |
| `OIDC_CLIENT_SECRET` | | `login` mode: the client secret of a confidential client, sent as HTTP Basic or in the form, whichever the provider lists. Unset: a public client (PKCE alone). |
| `OIDC_REQUIRED_ROLE` | `lifeholder` | Role that must be among the token's roles. `none` turns the role check off: then `HOUSEHOLD_MEMBERS` alone decides who gets in. |
| `OIDC_ROLES_CLAIM` | `realm_access.roles` | Where the roles are: a top-level claim name (`roles`, `groups`, or a URL-named claim), or a dotted path into nested objects. The claim may be a list of strings, one space-separated string, or an object whose keys are the roles. The default is Keycloak's layout. |
| `OIDC_JWKS_URL` | the `jwks_uri` of `OIDC_ISSUER/.well-known/openid-configuration` | URL of the issuer's signing keys. Unset, the app reads the issuer's discovery document on first use and retries it, so it starts even while the provider is down (requests then answer 503); the issuer must then be reachable from the app. Keys are refreshed hourly and on an unknown key id. |
| `OIDC_SCOPES` | `openid email profile` | `login` mode: space-separated scopes of the sign-in; must include `openid`. |
| `OIDC_SESSION_TTL` | `12h` | `login` mode: absolute lifetime of a session from sign-in, `5m` to `720h`. There are no refresh tokens: a role or account removed at the provider takes effect when the session ends. |
| `OIDC_PROVIDER_NAME` | the issuer's host name | `login` mode: the provider's name on the sign-in page. |
| `AUTH_PROXY_LOGOUT_URL` | `/oauth2/logout` | `proxy` mode: where «Sign out» goes, a path on this origin or an `http(s)` URL (oauth2-proxy uses `/oauth2/sign_out`). |
| `HOUSEHOLD_MEMBERS` | **required** (demo: the first `LIFEHOLDER_DEMO_MEMBERS` of `anna@example.com`, `boris@example.com`, `clara@example.com`) | Comma-separated e-mail addresses of the household members, e.g. `alex@example.com,sam@example.com`. A member's first sign-in with this e-mail, marked verified by the IdP, binds their subject; any other account gets 403. The first address gets the household's owner role. Removing an address later stops only future first sign-ins; a bound member keeps access until removed in the database. |
| `DEV_AUTH_USER` | | Dev builds only. Signs every request in as this member (one of `HOUSEHOLD_MEMBERS`) without a token. Refused next to `OIDC_ISSUER`, with an `AUTH_MODE` other than `dev`, on a non-loopback `HTTP_ADDR` and inside Kubernetes. |

The web app reads `GET /api/auth/config` (no session needed) to learn the mode and its sign-in and
sign-out URLs. `login` mode serves `/auth/login`, `/auth/callback` and `/auth/logout`; `demo` mode
serves `/auth/demo` and `/auth/logout`; in `proxy` mode those paths belong to the web app.

### Demo

| Variable | Default | Description |
|---|---|---|
| `LIFEHOLDER_DEMO_MEMBERS` | `2` | Demo mode only: the size of the demo household, `1` to `3`. With `HOUSEHOLD_MEMBERS` unset the members are the first this many of Anna, Boris and Clara (`@example.com`); it is also the default of `lifeholder seed-demo --members`. |
| `LLM_PRIMARY_PROVIDER=fake` | | Demo mode only: a scripted model answers every LLM call instead of a provider, without a key and without a network call (see [LLM](#llm)). |

`lifeholder seed-demo [--members 1|2|3] [--reset]` creates the synthetic household in a demo
installation and refuses to run anywhere else (`AUTH_MODE=demo` and `LIFEHOLDER_DEMO=1`, and no
member with a real-looking address in the database; the demo server refuses such a database too). It runs the
migrations like the server, is
idempotent (a second run changes nothing) and `--reset` empties every member's data first. The
server then works through the jobs the seed queued: document extraction, categorisation,
subscription detection and the tax register fill in during the first minute or two. With `HOUSEHOLD_COUNTRY=NL` the seed writes the Dutch demo household
instead (a Rabobank account, a Belastingdienst assessment in a tax case, a Wet van Dam contract, to-dos; see
[the Dutch pack](packs/nl.md)).

## MCP server

External MCP clients reach the household's agent tools at `/mcp`, with a personal token made in the
app or by signing in through OIDC.

| Variable | Default | Description |
|---|---|---|
| `MCP_OAUTH_ENABLED` | on when `OIDC_ISSUER` is set | OIDC sign-in for MCP clients, with the issuer, role and keys of the `OIDC_*` settings. `false` turns it off (personal tokens only); `true` makes a missing `OIDC_ISSUER` fatal. Off under `DEV_AUTH_USER` unless set to `true`. |
| `MCP_OAUTH_AUDIENCE` | `lifeholder-mcp` | `aud` the MCP client's access tokens must carry. |
| `MCP_OAUTH_CLIENT_ID` | `lifeholder-mcp` | Public OIDC client MCP clients sign in with; the token's `azp` must equal it. |

Failed authentications at `/mcp` (an unknown token or a rejected sign-in) are limited per client
address (see `TRUSTED_PROXIES`; an IPv6 client counts by its /64): a burst of 30, then one per
second. Rate limits of MCP tokens and of the assistant: see
[Agent and rate limits](#agent-and-rate-limits).

## Secret sealing

OAuth refresh tokens, bank sessions, broker tokens, feed URLs and the per-object keys of the blob
encryption are sealed with AES-256-GCM under these keys.

| Variable | Default | Description |
|---|---|---|
| `SEAL_KEYS` | **required** | Comma-separated `<id>:<base64 of 32 bytes>` entries; ids are `[A-Za-z0-9_-]`, at most 32 characters. Generate a key with `openssl rand -base64 32`. |
| `SEAL_ACTIVE_KEY` | **required** | Id of the key new seals use; must be in `SEAL_KEYS`. |

Rotation: add a new entry in front (`k2:...,k1:...`), set `SEAL_ACTIVE_KEY=k2`, restart. Keep the
old key as long as anything sealed with it exists, including in backups. **Losing every key makes
the stored tokens and all blobs unreadable.**

## Blob storage

Original mails, scans, statements and uploads.

| Variable | Default | Description |
|---|---|---|
| `BLOB_BACKEND` | `s3` | `s3` for any S3-compatible store; `fs` for files in a local directory (`BLOB_FS_DIR`), for a single-host install; `memory` keeps files in memory and loses them on restart (dev builds only). |
| `BLOB_FS_DIR` | required for `fs` | Absolute path of the blob directory, created with mode 0700 when missing; the app checks at start that it can write there. Each object is one file `<dir>/<first two hex digits>/<uuid>`, written to a temporary file and renamed into place. Back it up together with the database. |
| `BLOB_SEAL` | `true` | Envelope encryption of every object by the app before upload. Keep it on outside throwaway setups. |
| `S3_ENDPOINT` | required for `s3` | `host:port` without a scheme, e.g. `minio:9000` or `s3.eu-central-1.amazonaws.com`. |
| `S3_BUCKET` | required for `s3` | Bucket name. The bucket must exist. |
| `S3_ACCESS_KEY` | required for `s3` | Access key id. |
| `S3_SECRET_KEY` | required for `s3` | Secret key. |
| `S3_REGION` | `us-east-1` | Region sent in signatures. |
| `S3_USE_SSL` | `true` | HTTPS to the endpoint. `false` for a plain local MinIO. |
| `S3_PATH_STYLE` | `true` | Path-style bucket addressing (`host/bucket/key`), which MinIO and most self-hosted stores need. |
| `S3_CA_FILE` | | Path of a PEM file with extra root certificates for the endpoint (a private CA). |

## LLM

The app knows two LLM providers: Anthropic's Claude (`anthropic`) and any OpenAI-compatible Chat
Completions endpoint (`openai_compat`). Either can be the primary; the other configured one, if
any, is the second backend. The second backend stands in when the primary fails, and it is the
first choice for the mail of members who opted in to it in Settings. Private mail, documents and
tax data reach the second backend only for members who allowed that in Settings.

With no provider configured (or `LLM_PRIMARY_PROVIDER=none`) the app still starts: extraction, mail
triage by a model, the assistant and search expansion are off, the chat answers that no model is
configured, and modules that can work without a model (rules, manual review, file imports) do so.

Module defaults name Claude models. On an OpenAI-compatible primary, a model id that provider does
not serve runs as its `OPENAI_COMPAT_MODEL`.

| Variable | Default | Description |
|---|---|---|
| `LLM_PRIMARY_PROVIDER` | the first configured of `anthropic`, `openai_compat` | `anthropic`, `openai_compat`, `none`, or `fake` in demo mode. The named provider must be configured. The old id `tokenfactory` is still accepted for `openai_compat`. `fake` is a scripted model for the demo: it reads dates, amounts and deadlines from a document's own text, categorises bookings by keywords, answers the tax classifiers deterministically, gives other structured tasks the smallest valid answer and the assistant a fixed reply; it is refused outside demo mode. |
| `ANTHROPIC_API_KEY` | | Anthropic API key; sets up the `anthropic` provider. |
| `LLM_MODEL_AGENT` | `claude-sonnet-5-5` | Model of the chat agent and of the shared extractor (documents, tax, and finance categorisation unless `FINANCE_LLM_MODEL` is set). |
| `LLM_EFFORT` | `low` | Claude effort level: `low`, `medium`, `high`, `xhigh` or `max` (checked even without Anthropic, so a typo fails at start). |
| `LLM_DAILY_BUDGET_USD` | `0` | Daily LLM spend limit in USD **per household** and household day (`HOUSEHOLD_TZ`); LLM jobs of a household that reached it wait for the next day, other households are not affected. `0` means unlimited. |
| `OPENAI_COMPAT_BASE_URL` | | Base URL of the OpenAI-compatible API (the part before `/chat/completions`, usually ending in `/v1`). With `OPENAI_COMPAT_MODEL` it sets up the `openai_compat` provider. |
| `OPENAI_COMPAT_MODEL` | | Its default model id. |
| `OPENAI_COMPAT_API_KEY` | | Its API key, sent as a Bearer token; optional (a local server may need none). |
| `ANTHROPIC_PRICE_IN_USD_PER_MTOK`, `ANTHROPIC_PRICE_OUT_USD_PER_MTOK` | `0` | Input and output price in USD per million tokens of Claude models the built-in list does not price (the list covers `claude-opus-5-5`, `claude-sonnet-5-5` and `claude-haiku-5-5`). |
| `OPENAI_COMPAT_PRICE_IN_USD_PER_MTOK`, `OPENAI_COMPAT_PRICE_OUT_USD_PER_MTOK` | `0` | The same for every model of the OpenAI-compatible provider. Unpriced calls count nothing against `LLM_DAILY_BUDGET_USD`; with a budget set, the app warns at start about a provider without prices. |
| `LLM_PRICES` | | Per-model prices over the defaults, comma-separated `provider:model=in/out[/cache_read[/cache_write]]` in USD per million tokens; model `*` sets the provider's flat price; cache prices default to the input price. Example: `anthropic:claude-opus-5-5=4/20/0.2/5,openai_compat:*=0.2/0.6`. |
| `TAX_CLASSIFY_ENABLED` | `false` (`true` in dev builds) | LLM classification of purchase lines for the tax purchase register. |
| `TAX_CLASSIFY_MODEL` | `claude-haiku-5-5` | Model of that classification. |
| `TAX_CLASSIFY_MAX_LINES_PER_DAY` | `1500` | Most lines one member gets classified per day. |
| `LLM_FAKE` | | Dev builds only: `true` answers every LLM call with a canned extraction, no key needed. |

## Documents

| Variable | Default | Description |
|---|---|---|
| `DOCUMENTS_MAX_UPLOAD_MB` | `50` | Upload limit in MiB, 1 to 500. |
| `DOCUMENTS_LLM_FALLBACK` | `true` | Global switch for the second LLM backend on documents. When `true`, a document goes there only if the primary fails and its owner opted in. `false`: never. |

## Google, mail, Drive and calendar

One Google OAuth client links Gmail, Drive and Calendar. Without it, Google linking is off and the
rest of the app works. Setup: [self-hosting.md](self-hosting.md#google-gmail-drive-calendar). Since R2 wave 6 the
client and the Google APIs are plugins: `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` and the `GOOGLE_OAUTH_*_URL`
overrides are the keys of [`google`](plugins/google.md), `MAIL_GMAIL_BASE_URL` of [`gmail`](plugins/gmail.md); Drive
and Calendar are [`gdrive`](plugins/gdrive.md) and [`gcalendar`](plugins/gcalendar.md). The names are unchanged;
`GOOGLE_REDIRECT_URL`, `GOOGLE_OAUTH_STATE_KEY` and the rest stay mail's, drive's and calendar's.

| Variable | Default | Description |
|---|---|---|
| `GOOGLE_CLIENT_ID` | | OAuth client id of a "Web application" client. Set both or neither. |
| `GOOGLE_CLIENT_SECRET` | | Its client secret. |
| `GOOGLE_REDIRECT_URL` | `PUBLIC_ORIGIN` + `/api/google/callback` | Redirect URI registered with the client. |
| `GOOGLE_OAUTH_STATE_KEY` | random per process | Base64 of at least 32 bytes; signs the OAuth state and derives the PKCE verifier. Unset: a link started before a restart fails. Generate with `openssl rand -base64 32`. |
| `MAIL_SYNC_INTERVAL` | `90s` | Period of the incremental Gmail sync, 30s to 1h. How far back mail and bank data are read is the household setting "Load data since" in the app. |
| `MAIL_LLM_MODEL` | `claude-haiku-5-5` | Model of the primary provider that classifies and extracts mail. |
| `MAIL_LLM_FALLBACK` | `true` | Global switch for the second LLM backend on mail. When `true`, the mail of members who opted in is sorted there first, with the primary as its stand-in; everyone else's mail stays on the primary. `false`: the primary only. |
| `MAIL_SECONDARY_MODEL` | `OPENAI_COMPAT_MODEL` | Model of the second backend for mail triage. Pick a non-reasoning model that honours JSON output; each call is cut off after 90 s. The older name `MAIL_TF_MODEL` is still read. |
| `MAIL_BACKFILL_DAYS` | | Deprecated and ignored (a warning is logged); remove it. |
| `DRIVE_POLL_INTERVAL` | `3m` | How often watched Drive folders are checked, 1m to 1h. |
| `DRIVE_DEFAULT_FOLDER` | `From_BrotherDevice` | Folder name a new Drive watch starts with (the default is the folder Brother scanners use for "Scan to Google Drive"); at most 200 characters on one line. Saved watches keep their folder. |
| `CALENDAR_POLL_INTERVAL` | `15m` | How often calendars are synced, 5m to 6h. |
| `HIBOB_FEED_HOSTS` | `hibob.com` | Comma-separated host suffixes a HiBob time-off calendar feed URL (ICS) for the workday log may point at. A key of the plugin `hibob` since R2 wave 6 ([its page](plugins/hibob.md)), same name. |
| `HIBOB_API_HOSTS` | `app.hibob.com` | Hosts (exact) a session may name for HiBob's time-off log; plugin `hibob`. |
| `TIMEOFF_FEED_HOSTS` | | Hosts another HR system's time-off feed (ICS) may be on; plugin `timeoff` ([its page](plugins/timeoff.md)). None: no such feeds. |
| `GOOGLE_OAUTH_AUTH_URL`, `GOOGLE_OAUTH_TOKEN_URL`, `GOOGLE_OAUTH_REVOKE_URL`, `MAIL_GMAIL_BASE_URL` | Google's | Test overrides (absolute http(s) URLs). The token, revocation and Gmail hosts must be in their plugin's egress (`oauth2.googleapis.com`, `gmail.googleapis.com`), else the start stops naming the key. |

## Banks (finance)

The `ENABLEBANKING_*` names are the keys of the plugin `enablebanking` ([its page](plugins/enablebanking.md)) since
R2 wave 5; they are unchanged.

| Variable | Default | Description |
|---|---|---|
| `ENABLEBANKING_APP_ID` | | Enable Banking application id. Set both or neither: without them the plugin is `not_configured`, bank linking is off and statements come from file imports only. Setup: [self-hosting.md](self-hosting.md#enable-banking-bank-accounts). |
| `ENABLEBANKING_KEY_PATH` | | Path of the application's private key (PEM, PKCS#1 or PKCS#8), read at start. |
| `ENABLEBANKING_BASE_URL` | `https://api.enablebanking.com` | Test override. Its host must be in the plugin's egress (`api.enablebanking.com`), else the start stops. |
| `FINANCE_MAX_UPLOAD_MB` | `10` | Statement upload limit in MiB, 1 to 100. |
| `FINANCE_LLM_MODEL` | `LLM_MODEL_AGENT` | Model of the categorisation batches. |

The bank redirect URL is always `PUBLIC_ORIGIN` + `/api/bank/callback`. A bank list or link that names no country is
for the household's country (Settings → Household), not always `DE`.

## Brokers (invest)

| Variable | Alias | Default | Description |
|---|---|---|---|
| `INVEST_IBKR_SYNC_TIME` | | `06:05` | Daily time (`HH:MM`, `HOUSEHOLD_TZ`) of the Interactive Brokers Flex sync (invest's job). |
| `IBKR_FLEX_URL` | `INVEST_IBKR_FLEX_URL` | IBKR's Flex Web Service | Test override; an `https://` URL on a host of the plugin's egress (`*.interactivebrokers.com`), else the start stops. |

Flex tokens are entered per person in the app, not in the environment. The brokers are plugins since wave 6 of R2:
`ibkr` (the Flex client), `traderepublic` (the Transaktionsexport reader) and `equateplus` (the employee share
plans), each on without configuration ([ibkr](plugins/ibkr.md), [traderepublic](plugins/traderepublic.md),
[equateplus](plugins/equateplus.md)). `LIFEHOLDER_DISABLE` takes their ids: a disabled broker refuses new links,
syncs and imports (`not_configured`), and what it imported stays.

## Parcels (shipments)

Without any key, parcels are still detected in shop and carrier mails, linked to the carrier's
tracking page and updated from mail. The carriers' APIs are plugins (`dhl`, `gls`, `track17`,
[ADR 0001](adr/0001-plugin-sdk.md)): each is built only when configured, and the names they read
before R2 wave 5 (`SHIPMENTS_*`) still work as aliases (the new name wins when both are set).

| Variable | Default | Description |
|---|---|---|
| `SHIPMENTS_POLL_INTERVAL` | `2h` | How often an active parcel is polled when its status has no cadence of its own, 15m to 24h. |
| `SHIPMENTS_POLL_CADENCE` | `out_for_delivery=1h,in_transit=3h,ready_for_pickup=6h,pending=6h,exception=6h` | Poll interval per status, `status=duration` pairs (15m to 24h each) over these defaults. |
| `SHIPMENTS_RECIPIENT_PLZ` | | Five-digit German postcode of the installation. It goes into the address of a household's settings when they are filled the first time, it is the DHL plugin's fallback when the household's address has no postcode, and an overlay's optional carrier adapter may send it. The old name `SHIPMENTS_DHL_RECIPIENT_PLZ` is still accepted; setting both to different values is an error. |
| `SHIPMENTS_REFUND_ALERT_DAYS` | `21` | A return without a refund (mail or booking) this many days after it started opens a to-do, 3 to 90. |

**DHL** (plugin `dhl`, [plugins/dhl](../plugins/dhl/README.md)):

| Variable | Alias | Default | Description |
|---|---|---|---|
| `DHL_API_KEY` | `SHIPMENTS_DHL_API_KEY` | | Key of the DHL "Shipment Tracking - Unified" API (developer.dhl.com): live statuses for DHL and Deutsche Post. Without it the plugin is not configured. |
| `DHL_DAILY_LIMIT` | `SHIPMENTS_DHL_DAILY_LIMIT` | `250` | The key's daily quota (1 to 100000); polling stops for the household day when it is used up. |
| `DHL_RECIPIENT_POSTCODE` | `SHIPMENTS_RECIPIENT_PLZ`, `SHIPMENTS_DHL_RECIPIENT_PLZ` | | The postcode sent with a call when the household's address (Settings → Household) has none. The household's address wins: DHL answers with places and the Packstation only with the recipient's postcode. |
| `DHL_BASE_URL` | `SHIPMENTS_DHL_BASE_URL` | `https://api-eu.dhl.com` | The API's address: an https URL on a host the plugin's egress lists, else the start stops. |

**GLS** (plugin `gls`, [plugins/gls](../plugins/gls/README.md)):

| Variable | Alias | Default | Description |
|---|---|---|---|
| `GLS_USER`, `GLS_PASSWORD` | `SHIPMENTS_GLS_USER`, `SHIPMENTS_GLS_PASSWORD` | | GLS Track & Trace API credentials (GLS developer portal). Set both or neither. |
| `GLS_BASE_URL` | `SHIPMENTS_GLS_BASE_URL` | `https://api.gls-group.eu/public/v1` | The API's address, on a host of the egress. |

**17TRACK** (plugin `track17`, [plugins/track17](../plugins/track17/README.md)):

| Variable | Alias | Default | Description |
|---|---|---|---|
| `TRACK17_API_KEY` | `SHIPMENTS_17TRACK_API_KEY` | | 17TRACK API key for the carriers below (polling only). |
| `TRACK17_CARRIERS` | `SHIPMENTS_17TRACK_CARRIERS` | `dpd,ups` | Carriers tracked through 17TRACK unless a direct adapter covers them; `dhl` and `deutsche_post` are not allowed (they have the DHL plugin). |
| `TRACK17_BASE_URL` | `SHIPMENTS_17TRACK_BASE_URL` | `https://api.17track.net/track/v2.2` | The API's address, on a host of the egress. |

## Agent and rate limits

| Variable | Default | Description |
|---|---|---|
| `AGENT_MAX_STEPS` | `10` | Model calls per chat turn, 2 to 30. The chat model is `LLM_MODEL_AGENT`. |
| `MCP_RATE_PER_MINUTE` | `60` | Requests per minute of one MCP token, 1 to 600. |
| `MCP_RATE_BURST` | `20` | Burst of one MCP token, 1 to 200. |
| `MCP_WRITE_PER_HOUR` | `60` | Changing tool calls per hour of one MCP token, 1 to 1000. |
| `AGENT_RATE_PER_MINUTE` | `120` | Tool calls per minute of one member, over MCP and the in-app assistant together, 1 to 1200. |
| `AGENT_RATE_BURST` | `40` | Burst of one member, 1 to 400. |
| `AGENT_WRITE_PER_HOUR` | `120` | Changing tool calls per hour of one member, 1 to 2000. |

## Search and embeddings

Search is hybrid: PostgreSQL full-text search plus vector search over embeddings from a
[text-embeddings-inference](https://github.com/huggingface/text-embeddings-inference) server,
by default with `BAAI/bge-m3` (1024 dimensions). Without `EMBED_URL`, search is full-text only.

| Variable | Default | Description |
|---|---|---|
| `EMBED_URL` | | Base URL of the TEI server, e.g. `http://tei:80`. |
| `EMBED_MODEL` | `BAAI/bge-m3` | Name of the model the server runs. Every stored vector records it, so after a change the index embeds again instead of mixing two models' vectors. |
| `EMBED_DIM` | `1024` | Vector size of that model; every answer is checked against it. The index column is `halfvec(1024)`, so any other value is refused at start: pick a 1024-dimension model. |
| `SEARCH_EMBED_BATCH_SIZE` | `16` | Passages per embedding request. |
| `SEARCH_EMBED_BATCH_TOKENS` | `1024` | Estimated tokens per embedding request. |
| `SEARCH_EMBED_BATCH_TIMEOUT` | `90s` | Timeout of one embedding request (a request that runs out is retried in halves). |
| `SEARCH_EMBED_RUN_BUDGET` | `3m` | How long one backlog run embeds before it yields. |
| `SEARCH_EMBED_CONCURRENCY` | `1` | Embedding requests in flight per process; leave TEI cores for query embeddings. |
| `SEARCH_QUERY_EMBED_TIMEOUT` | `3s` | A query embedding slower than this makes that search full-text only. |
| `SEARCH_EXPAND` | `true` | Queries of the search palette are also searched as German, English and Russian keywords that the LLM derives from the query text alone (primary provider only, cached per user for 24 h, skipped over budget, off without an LLM). |
| `SEARCH_LLM_MODEL` | `MAIL_LLM_MODEL`, else `claude-haiku-5-5` | Model of that expansion (on an OpenAI-compatible primary, its `OPENAI_COMPAT_MODEL` unless it serves this id). |
| `SEARCH_EXPAND_TIMEOUT` | `4s` | Timeout of one expansion call. |

## Web search

| Variable | Default | Description |
|---|---|---|
| `TAVILY_API_KEY` | | Tavily API key. Unset: the agent has no web search tool. |

## Notifications

| Variable | Default | Description |
|---|---|---|
| `NOTIFY_ALLOWED_HOSTS` | | Comma-separated hosts (`host` or `host:port`) that webhooks and self-hosted ntfy servers may use; listed hosts may also use plain `http`. `https://ntfy.sh` is always allowed. |

The push channels are plugins of the official build: `ntfy` ([plugins/ntfy](../plugins/ntfy/README.md)) and `webhook`
([plugins/webhook](../plugins/webhook/README.md)). Each is a unit `LIFEHOLDER_DISABLE` may name: a disabled channel kind
cannot be added, and the stored channels of that kind are kept and send nothing (their deliveries fail with `bad_kind`)
until it is enabled again. `NOTIFY_ALLOWED_HOSTS` stays notify's own: the hosts on it are reached through notify's
client, which dials them and nothing else; the ntfy plugin dials `ntfy.sh` itself (its manifest's egress).

## Exchange rates and fees

| Variable | Default | Description |
|---|---|---|
| `FX_ECB_URL` | `https://www.ecb.europa.eu/stats/eurofxref` | Base of the ECB euro reference rate files (the full history once, then the last 90 days daily; nothing about the household is sent). `off` stops syncing; stored rates still convert. |
| `FEES_ECB_URL` | | `off` disables the FX-markup check of the fee audit. |

## Observability

| Variable | Default | Description |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | | OTLP/HTTP base URL of a collector, e.g. `http://otel-collector:4318` (traces go to `/v1/traces`). Unset: no trace export. |
| `OTEL_SERVICE_NAME` | `lifeholder` | Service name on the traces. |

Metrics are always served at `METRICS_ADDR`; `/healthz` (process alive) and `/readyz` (serving)
are on `HTTP_ADDR` without authentication.

## Database bootstrap (`deploy/db-init.sql`)

Read by `psql` when the superuser runs the bootstrap script, not by the app:

| Variable | Description |
|---|---|
| `LIFEHOLDER_OWNER_PASSWORD` | Password of `lifeholder_owner`. |
| `LIFEHOLDER_APP_PASSWORD` | Password of `lifeholder_app`. |
| `LIFEHOLDER_SYSTEM_PASSWORD` | Password of `lifeholder_system`. |
| `LIFEHOLDER_BACKUP_PASSWORD` | Password of `lifeholder_backup` (read-only, for `pg_dump`). |

## Build settings (make)

Variables of the `Makefile`, not of the running app (see [development.md](development.md#images)).
A file `local.mk` at the top of the checkout, when present, is included first and may set them; it
is ignored by git.

| Variable | Default | Description |
|---|---|---|
| `REGISTRY` | | Registry to push to, e.g. `ghcr.io/<you>`; `make images`, `images-multiarch` and `registry-login` stop without it. `image-load` needs none. |
| `TAG` | the build time, `YYYYMMDDHHMM` | Tag pushed next to `latest`. |
| `PLATFORMS` | `linux/amd64` | Platforms of `make images`. |
| `MULTIARCH_PLATFORMS` | `linux/amd64,linux/arm64` | Platforms of `make images-multiarch`. |
| `LOCAL_IMAGE` | `lifeholder:local` | Name `make image-load` loads the image as. |

The Dockerfile takes the build arguments `VERSION` (shown in the system status) and `REVISION` (the
OCI revision label). An image with adapters of its own is built from a distribution
([ADR 0010](adr/0010-private-overlay.md)), not with build tags.

## Development and tests

Read by the test suite only (see [development.md](development.md#tests)):

| Variable | Default | Description |
|---|---|---|
| `LIFEHOLDER_TEST_DATABASE_URL` | | Superuser URL of the test server; database tests skip when unset. |
| `LIFEHOLDER_TEST_OWNER_PASSWORD`, `LIFEHOLDER_TEST_APP_PASSWORD`, `LIFEHOLDER_TEST_SYSTEM_PASSWORD` | `owner`, `app`, `system` | Role passwords on the test server. |
| `LIFEHOLDER_TEST_DB_SLOTS` | `(max_connections - 13) / 10` | Test processes that may hold test databases at once. |
| `LIFEHOLDER_TEST_S3_ENDPOINT`, `LIFEHOLDER_TEST_S3_BUCKET`, `LIFEHOLDER_TEST_S3_ACCESS_KEY`, `LIFEHOLDER_TEST_S3_SECRET_KEY` | bucket `lifeholder` | The S3 contract tests run against a real store only when the endpoint is set. |
| `LIFEHOLDER_HISTORY_BENCH` | | `1` runs the timing-sensitive change-history benchmark. |
| `PARSEBOX_TEST_EXECUTABLE` | | Runs the parse-sandbox limit tests against another worker binary (Linux). |
