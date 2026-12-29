# Self-hosting lifeholder

This guide sets up lifeholder for real use: your own database, storage, sign-in, LLM key and the
integrations you want. To look around first, use [the demo](#the-demo): a synthetic household that
needs no account anywhere. Every variable named here is described in
[configuration.md](configuration.md).

lifeholder keeps the most private data a household has. Run it where you control the machine, keep
it behind TLS and a login, and preferably reachable only from your home network or a VPN.

## Contents

1. [The demo](#the-demo)
2. [What you need](#what-you-need)
3. [Database](#database)
4. [Object storage](#object-storage)
5. [Keys](#keys)
6. [Sign-in](#sign-in)
7. [Reverse proxy and TLS](#reverse-proxy-and-tls)
8. [LLM provider](#llm-provider)
9. [Embeddings (TEI)](#embeddings-tei)
10. [Google: Gmail, Drive, Calendar](#google-gmail-drive-calendar)
11. [Enable Banking: bank accounts](#enable-banking-bank-accounts)
12. [Other integrations](#other-integrations)
13. [Running the app](#running-the-app)
14. [Backups and restore](#backups-and-restore)
15. [Upgrades](#upgrades)
16. [Monitoring](#monitoring)
17. [Checklist](#checklist)

## The demo

The demo is lifeholder with an invented household and nothing real attached: no identity
provider, no bank, mailbox or LLM key. It is the way to look at the app before setting it up, and a
sandbox for trying things (every change is allowed; it is all thrown away).

```bash
docker compose --profile demo up --build      # first start builds the image, a few minutes
# then open http://localhost:8088 (localhost, not 127.0.0.1: the CSRF check compares the origin)
docker compose --profile demo down            # stop; the data was on tmpfs and is gone
```

`DEMO_MEMBERS=1` (or `3`) in front of `docker compose` sets the size of the household; the default
is two. The profile starts two containers of its own, `demo-db` (PostgreSQL with pgvector, its data
directory on tmpfs) and `demo` (the app on `127.0.0.1:8088`), and leaves the `db` service of a
real setup alone. The `demo` container runs `lifeholder seed-demo` and then the server.

What it has:

- **Members.** Anna, Boris and Clara Beispiel (`anna@example.com`, ...), the first one to three of
  them. Anna is the owner. With two or more, Anna and Boris file a joint tax return; Clara has her
  own private data only (the tax module reads a household as one or two people today).
- **Money.** Bank accounts with bookings from 1 January of the tax year until today: salaries, rent,
  electricity, groceries, streaming, insurance, transfers to a joint account, a savings plan;
  Klarna and Amazon orders with their receipts matched to the bookings; a Trade Republic account
  with an ETF savings plan.
- **Paperwork.** PDF letters (an electricity bill with a payment deadline, a tenancy agreement, a
  doctor's invoice, insurance policies), an electricity contract with meter readings,
  subscriptions (found in the bookings, and a few added by hand), tasks.
- **Taxes.** The last finished year the tax module supports: wage certificates, work equipment
  bought by mail order (one refunded, one delivered in the next year, one paid in US dollars), a
  painter's invoice, insurances, a donation; the purchase register filled in.

Everything is invented: names, firms, IBANs, numbers. Mail is not part of the demo (it needs a
Gmail account).

How it behaves:

- **Sign-in.** `http://localhost:8088` sends you to `/auth/demo`, which lists the members; pick one.
  There is no password. "Switch member" in the banner (or "Sign out" in the profile menu) goes back
  to the list. Each member sees their own private data and the household's shared data, as in a
  real installation: sign in as Boris to see the household from his side.
- **Banner.** Every page says "Demo mode — synthetic data".
- **No model.** `LLM_PRIMARY_PROVIDER=fake` puts a scripted model in place of an LLM. Documents are
  read from their own text (dates, amounts, deadlines), bookings are categorised by keywords, the
  tax classifiers answer by fixed rules, and the assistant replies with a fixed note that no model
  is connected. No LLM call leaves the machine; the exchange-rate job still fetches the ECB's
  reference rates. To try the real assistant, start the demo with `DEMO_LLM_PROVIDER=anthropic` and
  `ANTHROPIC_API_KEY` set in the shell (an OpenAI-compatible endpoint needs its variables added to the
  `demo` service in `docker-compose.yml`).
- **First minute.** The seed queues the work real use would; the server then extracts the
  documents, categorises the bookings, detects subscriptions and fills in the tax register. Pages
  fill in over the first minute or two.
- **Fresh start.** Database and files are on tmpfs: `down` and `up` again starts over. Inside a
  running demo, `docker compose exec demo lifeholder seed-demo --reset` re-creates the household.

Running the demo without compose: any build of the binary or image has it. Give the app a database
of its own (never one with real data) and these settings next to the database, `SEAL_*` and blob
ones:

```bash
AUTH_MODE=demo
LIFEHOLDER_DEMO=1                 # both, or the app refuses to start
LIFEHOLDER_DEMO_MEMBERS=2         # 1 to 3; HOUSEHOLD_MEMBERS then defaults to the demo's people
LLM_PRIMARY_PROVIDER=fake         # optional: or a real provider's key
PUBLIC_ORIGIN=http://localhost:8088

lifeholder seed-demo              # once (a second run changes nothing; --reset starts over)
lifeholder                        # the server
```

Demo mode is for a sandbox only. Anyone who can reach the port can sign in as any member, so the
app accepts it only together with `LIFEHOLDER_DEMO=1`, never next to `OIDC_ISSUER`, only with
invented member addresses (`example.com`, `.test` and the like), and it logs a warning at every
start. Bearer tokens are refused in demo mode, and neither the demo server nor `seed-demo` starts on a
database that has a member with a real-looking address (one a real installation used): the demo's
people would otherwise join that household. Keep the port on localhost, or behind your own access
control if you show the demo to others.

## What you need

| Component | Required | Notes |
|---|---|---|
| A Linux host or cluster for containers | yes | `docker build` builds the image for the host's architecture (`amd64` or `arm64`); `make images` builds `linux/amd64`. The app itself needs about 256 MB of memory at rest and up to 1.5 GB while it parses large documents. |
| PostgreSQL 18 with pgvector (0.8 or later) and `pg_trgm` | yes | Superuser access once, to run `deploy/db-init.sql`. The image `pgvector/pgvector:0.8.7-pg18` has both extensions. |
| Object storage | yes | An S3-compatible store (MinIO, Garage, SeaweedFS, Ceph RGW, AWS S3 or similar), or a local directory for a single-host install (`BLOB_BACKEND=fs`). |
| An OpenID Connect provider | yes | Keycloak works out of the box; other providers work with `OIDC_ROLES_CLAIM` (or `OIDC_REQUIRED_ROLE=none`). With `AUTH_MODE=login` the app runs the sign-in itself and needs no auth proxy. |
| A reverse proxy with TLS | yes | Terminates TLS. In the default `AUTH_MODE=proxy` it also runs the OIDC login. |
| An LLM provider | recommended | Anthropic Claude or any OpenAI-compatible endpoint as the primary, the other as the second backend. Without one the app runs, but extraction, model-based mail triage and the assistant are off. |
| text-embeddings-inference with `BAAI/bge-m3` | recommended | Semantic search and nearest-neighbour categorisation. Runs on CPU: plan for 4 cores and 3 to 6 GB of memory. |
| A Google Cloud project | optional | Gmail, Drive (scanner folder) and Calendar. |
| An Enable Banking application | optional | Live bank accounts (PSD2). Without it, import statement files. |
| DHL, GLS, 17TRACK, Tavily keys; an ntfy server | optional | Parcel statuses, web search for the agent, push notifications. |

Germany is the only country pack today: tax rules, letters, deadlines and bank formats assume a
household resident in Germany.

## Database

lifeholder uses four roles, created by `deploy/db-init.sql`:

| Role | Used for | Rights |
|---|---|---|
| `lifeholder_owner` | `MIGRATE_DATABASE_URL`: River and goose migrations at every start | owns the database and the `public` schema; subject to row-level security |
| `lifeholder_app` | `DATABASE_URL`: every request and job | data access through default privileges; row-level security always applies |
| `lifeholder_system` | `SYSTEM_DATABASE_URL`: enumerating rows for fan-out jobs | `BYPASSRLS`, but only the columns and tables granted to it explicitly |
| `lifeholder_backup` | `pg_dump` | `BYPASSRLS`, read-only by default |

1. Create the database (`createdb lifeholder`, or `POSTGRES_DB=lifeholder` in the official image).
2. Run the bootstrap as the superuser, once, with the four passwords in the environment:

   ```bash
   export LIFEHOLDER_OWNER_PASSWORD=... LIFEHOLDER_APP_PASSWORD=... \
          LIFEHOLDER_SYSTEM_PASSWORD=... LIFEHOLDER_BACKUP_PASSWORD=...
   psql -h db.example.internal -U postgres -d lifeholder -f deploy/db-init.sql
   ```

   It creates the `vector` and `pg_trgm` extensions and the roles, makes `lifeholder_owner` the owner
   of the database, and sets default privileges. With the `pgvector/pgvector` image you can mount the
   file into `/docker-entrypoint-initdb.d/` and pass the four variables to the container; it then
   runs on the first start of an empty data directory. Running it again is safe: it resets the
   passwords and repeats the grants, which is also how you rotate a password.
3. Point the three URLs at the roles, e.g.
   `DATABASE_URL=postgres://lifeholder_app:<password>@db.example.internal:5432/lifeholder?sslmode=require`.

Managed PostgreSQL services often refuse `BYPASSRLS` roles or extensions to non-superusers; such a
service works only if it allows what `db-init.sql` does.

## Object storage

Create a bucket (for example `lifeholder`) and an access key that may read, write and delete objects
in it, and nothing else. Set `S3_ENDPOINT` (`host:port`, no scheme), `S3_BUCKET`, `S3_ACCESS_KEY`,
`S3_SECRET_KEY`, and `S3_USE_SSL`, `S3_PATH_STYLE`, `S3_REGION` and `S3_CA_FILE` as your store needs.

On a single host you can keep the files in a directory instead: `BLOB_BACKEND=fs` and
`BLOB_FS_DIR=/var/lib/lifeholder/blobs` (an absolute path on a persistent volume, writable by the
app's user; the image creates that directory for uid 10001). Back the directory up together with
the database.

Keep `BLOB_SEAL=true`: every object is then encrypted by the app with its own key, sealed under
`SEAL_KEYS`, before it is uploaded. Turn on bucket versioning if your store has it; it protects
against accidental deletes.

## Keys

Generate the sealing key and the Google OAuth state key, and store them in your password manager or
secret store, outside the host:

```bash
echo "SEAL_KEYS=k1:$(openssl rand -base64 32)"
echo "SEAL_ACTIVE_KEY=k1"
echo "GOOGLE_OAUTH_STATE_KEY=$(openssl rand -base64 32)"
```

`SEAL_KEYS` protects the OAuth refresh tokens, bank sessions, broker tokens and the key of every
blob. **A database backup without these keys cannot be restored to anything useful.** Rotate by
adding a new key in front and switching `SEAL_ACTIVE_KEY` (see
[configuration.md](configuration.md#secret-sealing)); never delete a key while data or backups
sealed with it exist.

## Sign-in

lifeholder does not keep passwords. Two ways to sign in (`AUTH_MODE`; the third, `demo`, is for
[the demo](#the-demo) only):

- **`proxy`** (the default): a reverse proxy in front of the app runs the OIDC login, and every
  request it forwards carries the user's **access token** as `Authorization: Bearer <token>`.
- **`login`**: the app runs the OIDC login itself (authorization code flow with PKCE) and keeps a
  server-side session behind a secure cookie; no auth proxy is needed. Register
  `<PUBLIC_ORIGIN>/auth/callback` as the client's redirect URI and `<PUBLIC_ORIGIN>/` as its
  post-logout redirect URI; `PUBLIC_ORIGIN` must be `https`. A confidential client sets
  `OIDC_CLIENT_SECRET`; a public one needs none. Sessions last `OIDC_SESSION_TTL` (12 h by default)
  from sign-in: a role taken away at the provider takes effect when the session ends.

In both modes the app verifies every token itself: the signature (from the issuer's JWKS, found
through its discovery document unless `OIDC_JWKS_URL` is set), `iss`, `aud`, the client, expiry and
the required role. It never trusts identity headers such as `X-Auth-Request-*`. Without
`OIDC_JWKS_URL` the app must be able to reach `<OIDC_ISSUER>/.well-known/openid-configuration`.

The access token must contain:

- `iss` equal to `OIDC_ISSUER`;
- `aud` containing `OIDC_AUDIENCE` (default `lifeholder`); when the token names its client in `azp`
  or `client_id`, that must be `OIDC_CLIENT_ID` (defaults to the audience);
- `email` and `email_verified: true`;
- the role `OIDC_REQUIRED_ROLE` (default `lifeholder`) in the claim `OIDC_ROLES_CLAIM` (default
  `realm_access.roles`, Keycloak's layout; `roles` or `groups` for many other providers). With
  `OIDC_REQUIRED_ROLE=none` there is no role check and `HOUSEHOLD_MEMBERS` alone decides.

Household members are the e-mail addresses in `HOUSEHOLD_MEMBERS`. On a member's first sign-in, a
verified token with that e-mail binds the account's subject to the member; from then on the subject
is what counts. Anyone else gets "not a household member". To take access away, remove the role or
disable the account in the IdP: removing the address from `HOUSEHOLD_MEMBERS` only prevents a first
sign-in.

### Keycloak

1. Create a realm role `lifeholder` and give it to each member (directly or through a group). Make
   sure each member's e-mail is set and verified.
2. Create a confidential OpenID Connect client `lifeholder` with the standard flow. Its valid
   redirect URI is the auth proxy's callback, for example
   `https://lifeholder.example.com/oauth2/callback`, or with `AUTH_MODE=login` the app's own
   `https://lifeholder.example.com/auth/callback` (and `https://lifeholder.example.com/` as the
   post-logout redirect URI).
3. Add an **Audience** mapper to the client that includes the client audience `lifeholder` in the
   access token. Keycloak's access tokens do not name the client in `aud` by default.
4. Set `OIDC_ISSUER=https://idp.example.com/realms/<realm>` (with `/auth` before `/realms` on old
   Keycloak versions). The keys are found through the realm's discovery document.

### MCP clients

External MCP clients (for example Claude Code or Claude Desktop) use `/mcp`. They authenticate
either with a personal token created in the app (on the agents page of the system section), or by
signing in through OIDC.
For OIDC (on by default when `OIDC_ISSUER` is set), create a **public** client `lifeholder-mcp` with
the authorisation-code flow and PKCE and the loopback redirect URIs of your MCP clients. Give it an
audience mapper for `lifeholder-mcp`; its tokens must carry the member's realm role, as the web
client's do. The app publishes OAuth protected-resource metadata at
`/.well-known/oauth-protected-resource/mcp`. An MCP sign-in only works for a member who has signed
in to the web app once.

## Reverse proxy and TLS

The app serves plain HTTP (and h2c) on `HTTP_ADDR` (`:8080`) and metrics on `METRICS_ADDR`
(`:9090`). Put a reverse proxy in front of it that:

- **terminates TLS** for the name in `PUBLIC_ORIGIN`, which must match exactly what users open;
- **runs the OIDC login** (in `AUTH_MODE=proxy`) and forwards the access token as `Authorization: Bearer` on every
  request, including the web app's own calls. Envoy Gateway's OIDC `SecurityPolicy` with
  `forwardAccessToken: true` does this, and so does any proxy that forwards the access token. A
  proxy that forwards only the ID token does not work. When a session expires, the app answers 401
  and the web app reloads the page to sign in again;
- **lets these paths through without the proxy's login**, unchanged, `Authorization` header
  included, because they carry their own credentials:

  | Path | What |
  |---|---|
  | `/mcp`, `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/mcp` | MCP clients, with their own bearer token |
  | `/share/<token>` and below | share links for outside recipients (expiring, optionally password-protected) |
  | `/ics/<file>` | calendar feeds, with a secret token in the file name |

  Match `/share/<token>` as a pattern (for example `/share/[^/]+(/.*)?`), not as the prefix
  `/share`, which would also take the web app's own `/share` page past the login. Everything else,
  `/api/google/callback` and `/api/bank/callback` included, stays behind the login: the app binds
  the OAuth `state` to the signed-in member. Optionally, also let `GET /sw.js`, `/manifest.json`
  and `/icon.svg` through: browsers fetch these static files of the installable web app on their
  own, and behind the login every such background fetch from a signed-out tab starts a new login
  and leaves its cookies behind;
- **does not buffer server-sent events**: `/api/events/stream` and the chat stream stay open for a
  long time with a heartbeat every 25 seconds. Disable response buffering for them and allow idle
  times of more than a minute;
- **allows uploads** of at least `DOCUMENTS_MAX_UPLOAD_MB` (50 MiB by default), and gives slow
  uploads up to 5 minutes;
- **sets `X-Forwarded-For`**. The app believes that header only from the addresses in
  `TRUSTED_PROXIES` (by default loopback and the private ranges), read from the right up to the
  first address outside the list: that is the client, passed to the bank as the present user's
  address (PSD2), recorded when a share link is opened and used to limit failed MCP sign-ins. Set
  `TRUSTED_PROXIES` to exactly the addresses your proxy connects from (a pod network, say), so a
  client cannot choose its own address; with a proxy outside the default ranges, set it or every
  request seems to come from the proxy;
- **never exposes the metrics port** and needs no route to it.

The app sets its own security headers (CSP and others); do not add a CSP at the proxy that is
looser or conflicts with it.

## LLM provider

Two providers are built in: Anthropic Claude (`ANTHROPIC_API_KEY`) and any OpenAI-compatible
endpoint (`OPENAI_COMPAT_BASE_URL` and `OPENAI_COMPAT_MODEL`, plus `OPENAI_COMPAT_API_KEY` if the
server needs one, which also covers a local server). With both configured, Claude is the primary
unless `LLM_PRIMARY_PROVIDER=openai_compat`; the other one is the second backend. On Claude the
models default to `claude-sonnet-5-5` for the agent and extraction and `claude-haiku-5-5` for bulk
mail triage and search expansion; on an OpenAI-compatible primary those Claude ids run as
`OPENAI_COMPAT_MODEL`. Set `LLM_DAILY_BUDGET_USD` to cap spending per household and day: that
household's LLM jobs then wait for the next day. Calls of a provider without prices
(`OPENAI_COMPAT_PRICE_*`, `LLM_PRICES`) count nothing against the budget.

The second backend stands in when the primary fails, and it is the first choice for the mail of
members who opt in. Each member decides in Settings whether their private mail, documents and tax
data may go there. Without any provider the app still runs: documents, mail and bookings are
stored and sorted by rules, and the model-based features are off.

**What the provider sees.** To classify, extract and answer, lifeholder sends the text of mails,
documents, bookings and other records to the provider you configure. Their terms and
data-processing agreement apply; read them. Before a prompt leaves the server, identifiers are
masked: IBANs, card numbers, tax and social-security numbers, ID-document numbers and phone numbers,
except where a task needs the value: the transcription of a scanned document keeps IBANs, tax,
social-security and ID-document numbers, because later steps parse them from it. Each member can
switch masking off per class, and sees a log of their LLM calls: the task, provider, model, tokens
and what was masked, never the content.

## Embeddings (TEI)

Semantic search uses [text-embeddings-inference](https://github.com/huggingface/text-embeddings-inference)
with the multilingual model `BAAI/bge-m3`, 1024 dimensions; the schema stores vectors of exactly that
size. On CPU:

```bash
docker run -d --name tei -p 127.0.0.1:8081:80 -v tei-data:/data \
  ghcr.io/huggingface/text-embeddings-inference:cpu-1.9.4 --model-id BAAI/bge-m3 --port 80
```

or `docker compose --profile embed up -d tei` from this repository. The first start downloads about
2 GB of weights into the volume. Set `EMBED_URL` to its address (`http://tei:80` inside a compose
network). The backlog of existing records is embedded in the background at low priority; the
`SEARCH_EMBED_*` variables tune that against a small CPU. Without `EMBED_URL`, search is full-text
only.

## Google: Gmail, Drive, Calendar

You need your own Google Cloud project and OAuth client; lifeholder has no central one.

1. In the [Google Cloud console](https://console.cloud.google.com/), create a project and enable the
   **Gmail API**, **Google Drive API** and **Google Calendar API**.
2. Configure the OAuth consent screen (Google Auth Platform):
   - *Internal* user type if all members are in one Google Workspace organisation: no verification is
     needed.
   - *External* otherwise. Add the members' Google accounts as **test users**.
3. Add the scopes lifeholder asks for:

   | Scope | Used for | Google's class |
   |---|---|---|
   | `https://www.googleapis.com/auth/gmail.modify` | read mail, apply `lh/*` labels | restricted |
   | `https://www.googleapis.com/auth/drive.readonly` | read the watched scanner folder | restricted |
   | `https://www.googleapis.com/auth/calendar.events.readonly` | read events | sensitive |
   | `https://www.googleapis.com/auth/calendar.app.created` | calendars the app creates, and their events | sensitive |

   lifeholder also asks for `openid` and `email` (non-sensitive), to know which Google account
   was linked. Each member grants only the capabilities they link (mail, Drive, Calendar).
4. Create an OAuth client of type **Web application** with the authorised redirect URI
   `<PUBLIC_ORIGIN>/api/google/callback`, and set `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` and
   `GOOGLE_OAUTH_STATE_KEY`.

Limits of an unverified app with restricted scopes, as Google documents them at the time of writing
(check the current rules):

- Users see an "unverified app" warning and must continue through it.
- An external app in **Testing** status works only for its listed test users (at most 100), and
  Google expires its refresh tokens after **7 days**: every member would have to link again every
  week.
- Moving the app to **In production** without verification keeps the warning screen and a cap on
  the number of users, but the tokens no longer expire after 7 days. Google's own guidance exempts
  apps for personal use by a few people from verification; verifying restricted scopes for a wider
  audience requires a security assessment.

Each member then links their account in the app under Settings, Connections, and picks the Drive
folder their scanner writes to and the calendars to sync. How far back mail and bank data are read
is the household setting "Load data since".

## Enable Banking: bank accounts

[Enable Banking](https://enablebanking.com) is an aggregator for PSD2 account access. Each
installation needs its own application.

1. Sign up for the Enable Banking Control Panel and register an application for the
   **production** environment. Register a key pair with it. The Control Panel can generate one; keep
   the private key file (PEM) safe, it is the application's credential.
2. Add `<PUBLIC_ORIGIN>/api/bank/callback` to the application's allowed redirect URLs.
3. Without a contract, the application runs in **restricted mode**: it can reach only the accounts
   you link to it in the Control Panel yourself. Link each member's bank accounts there first.
   lifeholder reports "not linked in the Control Panel" when a bank refuses for that reason.
4. Mount the private key into the container read-only (for example at
   `/etc/lifeholder/enablebanking/private.pem`, readable by uid 10001) and set
   `ENABLEBANKING_APP_ID` (the application id) and `ENABLEBANKING_KEY_PATH`.

Banks grant consent for a limited time; the app reminds the member before it ends and asks them to
renew it. Without Enable Banking, import CAMT.053, MT940 or a bank's CSV export instead.

## Other integrations

- **Parcels.** `SHIPMENTS_DHL_API_KEY` from developer.dhl.com (the "Shipment Tracking - Unified" API,
  free tier 250 calls a day) gives live statuses for DHL and Deutsche Post. Add GLS credentials or a
  17TRACK key for other carriers. Without keys, statuses come from mail only.
- **Interactive Brokers.** Each person enters their Flex Web Service token and Flex query id in the
  app. The daily sync time is `INVEST_IBKR_SYNC_TIME`. The brokers (`ibkr`, `traderepublic`, `equateplus`) are
  plugins that `LIFEHOLDER_DISABLE` can leave out.
- **Web search for the agent.** `TAVILY_API_KEY`.
- **Push notifications.** ntfy (`https://ntfy.sh` by default) or a generic webhook, set up per member
  in the app. A self-hosted ntfy server or a webhook host must be listed in `NOTIFY_ALLOWED_HOSTS`.
  Both channels are plugins (`ntfy`, `webhook`) that `LIFEHOLDER_DISABLE` can leave out.
- **Exchange rates.** The ECB's public reference rates are fetched daily; nothing about the
  household is sent. `FX_ECB_URL=off` stops it.

All outgoing connections go to the public internet over HTTPS (the LLM provider, Google, Enable
Banking, carriers, IBKR, Tavily, the ECB and the IdP's JWKS), plus the database, the object store and
TEI. A firewall can allow exactly those.

## Running the app

Build the image from a release tag of this repository (and pin that tag; do not run a moving
`latest`):

```bash
docker build --build-arg VERSION=<tag> -t lifeholder:<tag> .
```

Put the variables into an env file that is readable only by the service user, and start one
instance. The host names in the example below (`db`, `minio`, `tei`) assume the containers share
a Docker network; use your own addresses otherwise:

```bash
docker run -d --name lifeholder --restart unless-stopped \
  --network lifeholder \
  --env-file /etc/lifeholder/lifeholder.env \
  -v /etc/lifeholder/enablebanking:/etc/lifeholder/enablebanking:ro \
  -p 127.0.0.1:8080:8080 \
  lifeholder:<tag>
```

A minimal env file:

```bash
PUBLIC_ORIGIN=https://lifeholder.example.com
DATABASE_URL=postgres://lifeholder_app:...@db:5432/lifeholder?sslmode=require
MIGRATE_DATABASE_URL=postgres://lifeholder_owner:...@db:5432/lifeholder?sslmode=require
SYSTEM_DATABASE_URL=postgres://lifeholder_system:...@db:5432/lifeholder?sslmode=require
OIDC_ISSUER=https://idp.example.com/realms/home
HOUSEHOLD_MEMBERS=alex@example.com,sam@example.com
SEAL_KEYS=k1:...
SEAL_ACTIVE_KEY=k1
S3_ENDPOINT=minio:9000
S3_BUCKET=lifeholder
S3_ACCESS_KEY=...
S3_SECRET_KEY=...
S3_USE_SSL=false
ANTHROPIC_API_KEY=...
HOUSEHOLD_TZ=Europe/Berlin
LLM_DAILY_BUDGET_USD=5
EMBED_URL=http://tei:80
```

Notes:

- **One instance.** Background jobs (River) and the event streams assume a single process.
- The container runs as uid 10001 and works with a read-only root filesystem if `/tmp` is writable
  (the data export writes its archive there).
- **Probes:** `/healthz` (the process is alive) and `/readyz` (it serves; 503 while starting and
  during shutdown). Give the container more time to stop than `SHUTDOWN_TIMEOUT` (90 s by default).
- At start the app logs its configuration without secrets, runs the migrations and seeds the
  household members. A configuration error stops it with the full list of problems.

## Backups and restore

Back up three things together: the **database**, the **bucket**, and the **keys** (`SEAL_KEYS` and
the other secrets in your env file). Each is of little use without the others, and together they hold
every member's mail, bank and tax data, so encrypt the backups and keep them as safe as the live
system.

**Database.** Dump with the `lifeholder_backup` role. The owner role cannot dump the data: the
tables force row-level security even for their owner, so `pg_dump` as `lifeholder_owner` stops at
the first such table. Use a `pg_dump` at least as new as the server:

```bash
PGPASSWORD=... pg_dump -h db -U lifeholder_backup -d lifeholder -Fc \
  | age -r <your age public key> > lifeholder-$(date -u +%Y%m%dT%H%M%SZ).dump.age
```

(or `gpg --encrypt`; keep the private key off the server).

**Blobs.** Take the database dump first, then copy the bucket (`mc mirror`, `rclone sync`, your
store's replication). Objects written after the dump are harmless extras; an object the dump
references but the copy lacks would be a missing file. The objects are encrypted with keys sealed in
the database, so the copy is not readable on its own.

**Restore.**

1. Start an empty PostgreSQL of the same major version with pgvector, create the database, and run
   `deploy/db-init.sql` as above.
2. Decrypt the dump (`age -d -i <your age identity file> lifeholder-<stamp>.dump.age > lifeholder.dump`)
   and restore it as the superuser:
   `pg_restore -h db -U postgres -d lifeholder lifeholder.dump`. Expect only "already exists" notices
   for the extensions.
3. Restore the bucket contents.
4. Start the app with the **same `SEAL_KEYS`**. If the dump is older than the app version, the
   migrations bring the schema forward on start.

To restore over an existing installation, stop the app first and use
`pg_restore --clean --if-exists`. Practise a restore into a throwaway container once, and again
after changing roles or the PostgreSQL version: compare a few row counts (documents, transactions)
with the source.

The in-app export (a member's data in open formats) is for hand-over and for reading without the
app; it is not a backup.

## Upgrades

1. Read the release notes for changed or removed variables and manual steps.
2. Back up (database, bucket, keys). When the release notes list migrations, try the upgrade on a copy of
   that backup first: [the rehearsal](operations/rehearsal.md) restores it into a scratch Postgres,
   migrates it with the new image and compares what both images compute (`make rehearse`).
3. Replace the image with the new tag and restart. On start the owner role runs River's migrations
   and then the app's goose migrations before the app serves. Watch the log until `/readyz` turns
   ready.

Deprecated variables are logged at start; remove them when convenient. There is no automatic
downgrade: migrations only move forward when the app starts. To go back, restore the backup taken
before the upgrade and run the old image.

## Monitoring

- **Metrics:** Prometheus format at `METRICS_ADDR` `/metrics`: HTTP, jobs, database, document
  parsing, LLM tokens and cost, ingest lag.
- **Logs:** JSON on stdout with trace ids; personal data is kept out of log messages.
- **Traces:** OpenTelemetry over OTLP/HTTP when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.
- **In the app:** the system health page shows which source or job is failing, when each last
  succeeded, and the day's LLM spend against the budget.

## Checklist

- [ ] TLS in front, `PUBLIC_ORIGIN` exactly the name users open.
- [ ] Reachable only from your network or a VPN, unless you have a reason and a hardened login.
- [ ] Metrics port not exposed.
- [ ] `TRUSTED_PROXIES` names exactly the proxy in front of the app.
- [ ] Strong, distinct passwords for the four database roles; the app never uses the superuser.
- [ ] `SEAL_KEYS` and the env file backed up outside the host.
- [ ] Encrypted database dumps and bucket copies, and one restore tried.
- [ ] MFA for members at the IdP; the required role given only to household members.
- [ ] `LLM_DAILY_BUDGET_USD` set, and an LLM provider whose terms you accept for this data.
- [ ] A pinned image tag, and a plan for upgrades.
