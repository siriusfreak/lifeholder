# Webhook push channel

A plugin of the official build (roadmap X1, ADR 0001): a member's reminders as a signed JSON `POST` to a URL of their
own.

- **What it is.** The channel kind `webhook` (a key of the vocabulary set `notify_channels.kind`), contributed to
  notify's extension point `notify.ChannelDriver` (`sdk/ports/notify`). notify plans, seals, schedules and records the
  pushes and keeps the channel rows; the plugin checks a target and writes the payload.
- **Target.** A URL (at most 500 bytes, https, or plain http on a listed host) and an optional secret (at most 200
  bytes). The settings show the URL's host.
- **Payload.** `{"reason", "event_kind", "title", "message", "due", "link", "sent_at", "topic", "mute_link"}`
  (`topic` only with `mute_link`, which a «minimal» channel never carries), `User-Agent: lifeholder-notify`. With a
  secret: `X-Lifeholder-Timestamp` (Unix seconds) and `X-Lifeholder-Signature: sha256=<hex HMAC-SHA256 over
  "<timestamp>.<body>">`.
- **Network.** No egress of its own: the host must be on `NOTIFY_ALLOWED_HOSTS`, checked when the channel is added
  and at every send, and is reached only through notify's client for those hosts, which follows no redirect.
- **Configuration.** None of its own. `LIFEHOLDER_DISABLE=webhook` leaves it out: no new webhooks, the stored ones
  send nothing until it is back.
- **Data.** No tables, no agent tools, no jobs.
- **Tests.** `go test ./plugins/webhook/...`: `plugintest` (manifest against code, the contribution, egress, tools
  golden `testdata/tools.golden`), the target checks, signature, payload and retry codes.
