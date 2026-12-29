# dhl: DHL and Deutsche Post parcel tracking

A carrier plugin ([ADR 0001](../../docs/adr/0001-plugin-sdk.md)): it tracks DHL and Deutsche Post
parcels through the DHL Shipment Tracking - Unified API (developer.dhl.com; one free developer key
covers DHL Paket, Express, eCommerce and Deutsche Post letters) and contributes the adapter to the
shipments module's extension point `shipments.Adapter`. The shipments module keeps everything else:
the parcels, the polling cadence, the jobs (`shipments.track`, `shipments.poll`), the health source
and `system_status` (`shipments.dhl_api`).

| | |
|---|---|
| Unit | `dhl`, plugin, [lifeholder.unit.yaml](lifeholder.unit.yaml) |
| Requires | `identity` (the household's address), `shipments` |
| Activation | when configured: without `DHL_API_KEY` the plugin is absent, both carriers are read from mail and `shipments.dhl_api` is `not_configured` |
| Egress | `api-eu.dhl.com` |
| Tables, tools, routes | none |
| Linked by | `cmd/lifeholder/units.gen.go` (`github.com/siriusfreak/lifeholder/plugins/dhl/register`) |

## Configuration

| Variable | Alias (before R2 wave 5) | Default | |
|---|---|---|---|
| `DHL_API_KEY` | `SHIPMENTS_DHL_API_KEY` | | the API key (secret) |
| `DHL_DAILY_LIMIT` | `SHIPMENTS_DHL_DAILY_LIMIT` | `250` | the key's daily quota, 1 to 100000, counted per household day |
| `DHL_RECIPIENT_POSTCODE` | `SHIPMENTS_RECIPIENT_PLZ`, `SHIPMENTS_DHL_RECIPIENT_PLZ` | | the postcode sent when the household's address has none |
| `DHL_BASE_URL` | `SHIPMENTS_DHL_BASE_URL` | `https://api-eu.dhl.com` | an https URL on a host of the egress |

A wrong value (a quota out of range, an address off the egress) stops the start, naming the key.

## What leaves the house

Per call: the tracking number, the language of the status texts (`de`) and the recipient's
postcode: the postcode of the household's address (Settings → Household, read in the parcel's
scope), else `DHL_RECIPIENT_POSTCODE`, else none. Without a postcode DHL cuts its answers down for
data protection (no places, no Packstation). Calls are spaced by 5 s and stop for the day at the
quota; a rejected key switches the adapter off until restart.

## Tests

`go test ./plugins/dhl/...`: the adapter against a fake of the API (status mapping, errors,
quota, pickup points, postcode), and the plugin built alone with `sdk/plugintest` (manifest,
egress, tools golden, configuration errors, the household's postcode over the configured one).
