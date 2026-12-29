# Plugin `hibob`: HiBob time off

HiBob is an HR system; its time off marks days of the workday log (vacation, sick, business trip, home office). The
plugin is the calendar's time-off source for it: `plugins/hibob` (manifest
[`lifeholder.unit.yaml`](../../plugins/hibob/lifeholder.unit.yaml)), linked into the official image by
`cmd/lifeholder/units.gen.go`. Roadmap X8; publishing the reader of HiBob's time-off log is owner decision #15.

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `calendar`, `mail` |
| Provides | `calendar.TimeOffSource` and `mail.WorkdayRule` (contributions) |
| Activation | always |
| Configuration | `HIBOB_FEED_HOSTS` (default `hibob.com`; the calendar read it before R2 wave 6, same name), `HIBOB_API_HOSTS` (default `app.hibob.com`): [configuration.md](../configuration.md) |
| Egress | `app.hibob.com`, `*.hibob.com` (the time-off log only; the feed is fetched by the calendar) |
| Tables, ledger, tools, jobs | none: the rows are the calendar's `workday_evidence`, source key `hibob` |

## How it fits

- **The port.** `calendar.TimeOffSource` (`internal/calendar/timeoff_source.go`, `sdk/ports/calendar`): a name, the
  key its rows store, the feed hosts it claims and up to three readers (a fetched feed, an uploaded export, an API
  behind a parsed session). The calendar's Bind collects every contribution (`Service.UseTimeOffSources`); the feed
  URLs it accepts are the union of the sources' hosts, a feed is read by the source of its host, an export by the
  source the import names (`ImportHiBobFile.source`, default `hibob`).
- **Feed and export.** Through the calendar's kit (`calendar.ParseICS`, `calendar.ParseExport`): the refs are the ones
  stored before the plugin, so a re-import upserts onto the existing rows.
- **Session sync.** A `calendar.TimeOffSession` of another unit parses what the person pastes and answers
  `calendar.APISession(TimeOffCredentials{Provider: "hibob", …})`; the calendar rate-limits the sync and hands the
  credentials to this plugin's `Reader`, which reads the time-off log and maps each request to the export's rows
  (`HiBobRef`, `SplitHalfDays`). The official build contributes no such adapter; a distribution may.
- **Mail.** `MailRule` joins the mail scan's workday rules (after the built-in desk bookings, before travel
  bookings). Its preselection is the time-off mail signal `MailSignal` (`hibob.notices`: every mail from `hibob.com`
  or `hibob.io`, since R2 wave 7). It reads what `internal/mail` read before: the same kinds, days and revokes,
  method `rule`.
- Without the plugin: feeds on HiBob hosts are refused, an export import answers `not_configured`, notice mails are no
  longer read (a mail scanned meanwhile stays «nothing» until the scan version is raised); stored rows and days stay.
