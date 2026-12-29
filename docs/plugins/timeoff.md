# Plugin `timeoff`: time off from feeds and exports

The generic time-off source of the calendar (roadmap X8) for HR systems without a plugin of their own: `plugins/timeoff`
(manifest [`lifeholder.unit.yaml`](../../plugins/timeoff/lifeholder.unit.yaml)), linked into the official image by
`cmd/lifeholder/units.gen.go`. HiBob has its own: [hibob.md](hibob.md).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `calendar` |
| Provides | `calendar.TimeOffSource` (contribution) |
| Vocabulary | `workday_evidence.source: timeoff`, `workday_log.source: timeoff` |
| Configuration | `TIMEOFF_FEED_HOSTS` (no default: no feeds): [configuration.md](../configuration.md) |
| Egress, tables, tools, jobs | none |

- **Export.** CSV (comma, semicolon or tab) or XLSX with a policy/type, a start date and an end date column; duration,
  part of day and status are read when present. Upload the file to `POST /api/uploads` and call
  `CalendarService.ImportHiBobFile{upload_token, source: "timeoff"}`. The web's import card still sends HiBob exports
  only (`source` empty).
- **Feed.** `SetHiBobFeed` accepts a feed on a host `TIMEOFF_FEED_HOSTS` lists; this source reads it.
- Rows answer `source_key: timeoff` (the proto enum has no value for it, `UNSPECIFIED`).
- **Left out** (`LIFEHOLDER_DISABLE=timeoff`): exports with `source: "timeoff"` and feeds on its hosts answer
  `not_configured`; the rows already stored stay and keep deciding their days in the workday log.
