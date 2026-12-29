# Plugin `gcalendar`: Google Calendar

The Calendar v3 client of the calendar module: `plugins/gcalendar` (manifest
[`lifeholder.unit.yaml`](../../plugins/gcalendar/lifeholder.unit.yaml)), linked by `cmd/lifeholder/units.gen.go`.
It uses the tokens of the account linked through [google](google.md) (capability `calendar`:
`calendar.events.readonly` for the primary calendar, `calendar.app.created` for its own "Lifeholder" calendar).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `calendar`, `google` |
| Provides | `calendar.EventsLink` (contribution, `sdk/ports/calendar`) |
| Activation | always (with `google`; `dependency` without it) |
| Configuration | none of its own; `CALENDAR_POLL_INTERVAL` stays calendar's |
| Egress | `www.googleapis.com` |
| Tables, ledger, tools, jobs | none: events, the workday classification, the sync jobs and the approved `calendar.create_event` writes are calendar's |

The client pages the primary calendar with sync tokens (410 is `calendar.ErrSyncTokenExpired`, and calendar runs a
full sync), turns Google's events into calendar's (all-day dates, timed events by the Berlin days they touch), and
creates the "Lifeholder" calendar and its all-day events idempotently by a private `lhId` property. Without the plugin
(`LIFEHOLDER_DISABLE=gcalendar`) a sync or a calendar write is cancelled, not retried; the stored days stay.

Tests: `go test ./plugins/gcalendar/...`.
