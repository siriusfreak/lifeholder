# Plugin `gmail`: Gmail

The Gmail API client as mail's mailbox: `plugins/gmail` (manifest [`lifeholder.unit.yaml`](../../plugins/gmail/lifeholder.unit.yaml)),
linked by `cmd/lifeholder/units.gen.go`. It reads with the tokens of the account linked through [google](google.md).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `mail`, `google` |
| Provides | `mail.MailboxLink` (contribution, `sdk/ports/mail`), provider id `gmail` |
| Activation | always (with `google`; `dependency` without it) |
| Configuration | `MAIL_GMAIL_BASE_URL` (test override, default `https://gmail.googleapis.com/`) |
| Egress | `gmail.googleapis.com` |
| Tables, ledger, tools, jobs | none: the emails (`emails.provider = 'gmail'`), the sync jobs, classification, the inbox actions and the `gmail` health source are mail's |

The client is the module's whole view of Gmail (`mail.Mailbox`): read messages and history, list and create labels,
add or remove labels on one message (removing `INBOX` archives it). There is no send, draft, trash, delete or filter
code path; mail's `TestGmailMethodSet` pins the port. A 404 is `ErrMessageGone` (history: `ErrHistoryGone`), a 429 or
a rate-limit 403 a `jobs.RateLimitError`, anything else content-free. With `LIFEHOLDER_DISABLE=gmail` linked accounts
stay linked and their stored mail stays; the sync skips them and inbox actions fail.

Tests: `go test ./plugins/gmail/...` (the client against an httptest Gmail, the error mapping, `sdk/plugintest`).
