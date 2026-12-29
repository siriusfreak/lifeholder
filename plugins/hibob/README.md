# HiBob time off

A plugin of the official build (roadmap X8, owner decision #15, ADR 0001): HiBob's time off reaches the workday log.
Page: [docs/plugins/hibob.md](../../docs/plugins/hibob.md).

- **What it is.** One `calendar.TimeOffSource` named `hibob` (rows stored as source `hibob`, as before the plugin) and
  one `mail.WorkdayRule` (HiBob's notice mails), both contributed to extension points of the core
  (`sdk/ports/calendar`, `sdk/ports/mail/workday`).
- **Feed and export.** HiBob's «Sync time off to calendar» feed (ICS, on a host under `HIBOB_FEED_HOSTS`) and its «My
  time off» export (CSV or XLSX) are read with the calendar's kit (`calendar.ParseICS`, `calendar.ParseExport`). The
  calendar fetches the feed itself (the URL is the person's sealed credential) and stores the uploaded export.
- **Time-off log.** `Reader` reads HiBob's time-off log (`/api/timeoff/employees/{id}/cycles-log/policy-types/{type}`,
  the session's policy type, Holiday and Sick, three years back) through a session another unit parsed: a
  `calendar.TimeOffSession` answering `calendar.APISession` with provider `hibob`. The official build has no such
  adapter, so the sync is off there (`WorkdaySources.session_sync` false). The credentials live only for one read
  and print as a placeholder; errors are fixed codes (`hibob_session_expired`, `hibob_unreachable`, …).
- **Notice mails.** «Your Holiday request for … has been approved» becomes vacation, sick or business-trip evidence; a
  cancelled or withdrawn leave revokes the days of an earlier approval; requests, declines and work-from-home say
  nothing.
- **Network.** The time-off log through the plugin's own client: `app.hibob.com` and `*.hibob.com` (its egress), and
  only the hosts `HIBOB_API_HOSTS` lists (default `app.hibob.com`), https, no redirects.
- **Configuration.** `HIBOB_FEED_HOSTS` (default `hibob.com`), `HIBOB_API_HOSTS` (default `app.hibob.com`).
  `LIFEHOLDER_DISABLE=hibob` leaves it out: HiBob feeds and exports are `not_configured`, notice mails are not
  read; stored rows stay.
- **Data.** No tables (the rows are the calendar's `workday_evidence`), no agent tools, no jobs.
- **Tests.** `go test ./plugins/hibob/...`: `plugintest`, the reader against a fake time-off log, the request mapping
  (refs shared with the export), the notice reader.
