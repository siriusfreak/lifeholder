# track17: parcel tracking through 17TRACK

A carrier plugin ([ADR 0001](../../docs/adr/0001-plugin-sdk.md)): 17TRACK is a multi-carrier
tracking service, used for the carriers without a direct adapter (DPD and UPS by default). It
contributes one fallback adapter to the shipments module's extension point `shipments.Adapter`:
each of its carriers gives way to a direct adapter of the same carrier (a carrier plugin's, or an
overlay's), and when every one did, `system_status` shows `shipments.17track_api` as `unused`.

| | |
|---|---|
| Unit | `track17`, plugin, [lifeholder.unit.yaml](lifeholder.unit.yaml) (the id cannot start with a digit; the service keeps the name `17track`) |
| Requires | `shipments` |
| Activation | when configured: without `TRACK17_API_KEY` the plugin is absent |
| Egress | `api.17track.net` |
| Tables, tools, routes | none |
| Linked by | `cmd/lifeholder/units.gen.go` (`github.com/siriusfreak/lifeholder/plugins/track17/register`) |

## Configuration

| Variable | Alias (before R2 wave 5) | Default | |
|---|---|---|---|
| `TRACK17_API_KEY` | `SHIPMENTS_17TRACK_API_KEY` | | the API key (secret) |
| `TRACK17_CARRIERS` | `SHIPMENTS_17TRACK_CARRIERS` | `dpd,ups` | carriers, comma-separated; `dhl` and `deutsche_post` are refused |
| `TRACK17_BASE_URL` | `SHIPMENTS_17TRACK_BASE_URL` | `https://api.17track.net/track/v2.2` | an https URL on a host of the egress |

Only the tracking number and 17TRACK's carrier code leave the house. Each registered number
spends one unit of the prepaid quota (registrations are remembered per process; a repeated one is
free), so only parcels with news in the last week are registered, and they are read every 4 h.

## Tests

`go test ./plugins/track17/...`: the client against a fake with synthetic fixtures, and the plugin
built alone with `sdk/plugintest`.
