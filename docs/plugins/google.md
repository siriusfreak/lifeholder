# Plugin `google`: Google accounts (OAuth)

The Google OAuth 2.0 / OpenID Connect client that mail links Google accounts with: `plugins/google` (manifest
[`lifeholder.unit.yaml`](../../plugins/google/lifeholder.unit.yaml)), linked into the official image by
`cmd/lifeholder/units.gen.go`. Setup of the OAuth client: [self-hosting.md](../self-hosting.md#google-gmail-drive-calendar).
Gmail, Drive and Calendar are plugins of their own that use the tokens of the linked account:
[gmail](gmail.md), [gdrive](gdrive.md), [gcalendar](gcalendar.md).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `mail` |
| Provides | `mail.AccountLink` (contribution, `sdk/ports/mail`) |
| Activation | `when_configured`: without `GOOGLE_CLIENT_ID` it is `not_configured`, Google linking is off and `gmail`, `gdrive`, `gcalendar` are `dependency` |
| Configuration | `GOOGLE_CLIENT_ID` (required), `GOOGLE_CLIENT_SECRET` (secret, required with the id), the test overrides `GOOGLE_OAUTH_AUTH_URL`, `GOOGLE_OAUTH_TOKEN_URL`, `GOOGLE_OAUTH_REVOKE_URL`: [configuration.md](../configuration.md#google-mail-drive-and-calendar) |
| Egress | `oauth2.googleapis.com` (token exchange, refresh, revocation; the consent page is the browser's) |
| Tables, ledger, tools, jobs | none: `google_accounts` stays core-owned (ADR 0003 §2), with mail |
| Redirect | `/api/google/callback`, served by mail (ADR 0001 §9: every deployer registered it) |

## How it fits

- Build reads the client and contributes `mail.AccountLink{Provider: "google"}`; mail's Bind hands it to
  `mail.Module.UseAccountProvider`. The provider implements `mail.AccountProvider`: the consent URL (offline access,
  `prompt=consent`, `include_granted_scopes`, PKCE S256), the code exchange with the id_token check (issuer, audience,
  expiry, verified email), the refreshing token source (`invalid_grant` wraps `mail.ErrNeedsReauth`) and revocation.
- Mail keeps everything with state: the linked accounts, the refresh tokens sealed as before (so accounts linked before
  the move keep syncing without a new consent), the signed OAuth state and the PKCE verifier (`GOOGLE_OAUTH_STATE_KEY`),
  the redirect (`GOOGLE_REDIRECT_URL`), the re-auth flag and banner, and the scopes per capability (`gmail`, `drive`,
  `calendar`; `google_accounts.scopes` keeps Google's spelling, ADR 0002 list 26).

## Not yet

- The Google settings card is still mail's (`web/src/modules/settings`): no plugin settings slot yet.
- A second identity provider (IMAP has none) would need `google_accounts` generalised (ADR 0002 list 26).

## Tests

`go test ./plugins/google/...`: the provider against a fake of Google's token endpoint (exchange, refresh, revoked
grant, revocation), the consent URL, the id_token checks and `sdk/plugintest` (manifest against code, egress,
configuration). `server`'s `TestGooglePlugins` composes the four Google plugins in the official build.
