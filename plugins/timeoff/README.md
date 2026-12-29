# Time off from feeds and exports

A plugin of the official build (roadmap X8, ADR 0001): the generic time-off source for HR systems other than HiBob.
Page: [docs/plugins/timeoff.md](../../docs/plugins/timeoff.md).

- **What it is.** One `calendar.TimeOffSource` named `timeoff`; its rows and the days they decide store the key
  `timeoff`, which the plugin registers in the vocabularies `workday_evidence.source` and `workday_log.source`.
- **Export.** A CSV or XLSX of approved leave with a policy (type) column, start and end dates, and optionally
  duration, part of day and status (English or German headers), read with the calendar's kit
  (`calendar.ParseExport`). Uploaded through the generic upload endpoint (`POST /api/uploads`) and imported with
  `ImportHiBobFile{upload_token, source: "timeoff"}`.
- **Feed.** An ICS feed on a host `TIMEOFF_FEED_HOSTS` lists (none by default, so no feeds), fetched by the calendar.
- **Configuration.** `TIMEOFF_FEED_HOSTS`. `LIFEHOLDER_DISABLE=timeoff` leaves it out.
- **Data.** No tables, no egress of its own, no agent tools, no jobs.
- **Tests.** `go test ./plugins/timeoff/...`.
