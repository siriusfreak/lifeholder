# gls: GLS parcel tracking

A carrier plugin ([ADR 0001](../../docs/adr/0001-plugin-sdk.md)): it tracks GLS parcels through
GLS' official Track & Trace V1 API (GLS Developer Portal, Basic auth; a free account allows 500
calls a day) and contributes the adapter to the shipments module's extension point
`shipments.Adapter`. `system_status` lists it as `shipments.gls_api`.

| | |
|---|---|
| Unit | `gls`, plugin, [lifeholder.unit.yaml](lifeholder.unit.yaml) |
| Requires | `shipments` |
| Activation | when configured: without credentials the plugin is absent and GLS is read from mail |
| Egress | `api.gls-group.eu` |
| Tables, tools, routes | none |
| Linked by | `cmd/lifeholder/units.gen.go` (`github.com/siriusfreak/lifeholder/plugins/gls/register`) |

## Configuration

| Variable | Alias (before R2 wave 5) | Default | |
|---|---|---|---|
| `GLS_USER`, `GLS_PASSWORD` | `SHIPMENTS_GLS_USER`, `SHIPMENTS_GLS_PASSWORD` | | the API credentials (the password is secret); both or neither, one alone stops the start |
| `GLS_BASE_URL` | `SHIPMENTS_GLS_BASE_URL` | `https://api.gls-group.eu/public/v1` | an https URL on a host of the egress |

Only the tracking number leaves the house. Whether a private account gets production access is
unconfirmed (research of 2026-11-22).

## Tests

`go test ./plugins/gls/...`: the adapter against a fake with a synthetic fixture, and the plugin
built alone with `sdk/plugintest`.
