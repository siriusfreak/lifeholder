# ntfy push channel

A plugin of the official build (roadmap X1, ADR 0001): a member's reminders as [ntfy](https://ntfy.sh) messages.

- **What it is.** The channel kind `ntfy` (a key of the vocabulary set `notify_channels.kind`), contributed to notify's
  extension point `notify.ChannelDriver` (`sdk/ports/notify`). notify plans, seals, schedules and records the pushes
  and keeps the channel rows; the plugin checks a target and sends it.
- **Target.** Server (a bare origin, `https://ntfy.sh` by default), topic (`[A-Za-z0-9_-]{1,64}`), optional access
  token (sent as `Authorization: Bearer`). The settings show the server and the topic's last three characters.
- **Format.** ntfy's JSON publish (`POST <server>` with `topic`, `title`, `message`, `click`, `tags`, `priority`);
  priority 4 on the day a deadline is due, 3 otherwise; a «mute this kind» `view` action when the push has a mute link.
- **Network.** `https://ntfy.sh` is the plugin's egress (`egress: [ntfy.sh]`, dialled by its own host client). A
  self-hosted server must be on `NOTIFY_ALLOWED_HOSTS` (plain `http` is allowed there) and is reached only through
  notify's client for those hosts. Neither follows redirects; every send checks the server again.
- **Configuration.** None of its own. `LIFEHOLDER_DISABLE=ntfy` leaves it out: no new ntfy channels, the stored ones
  send nothing until it is back.
- **Data.** No tables (the channels are notify's `notify_channels`), no agent tools, no jobs.
- **Tests.** `go test ./plugins/ntfy/...`: `plugintest` (manifest against code, the contribution, egress, tools
  golden `testdata/tools.golden`), the target checks and both send paths.
