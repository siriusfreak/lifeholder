// Package shipments tracks orders and parcels (§9.9): numbers added by hand or handed over by the
// mail module (port.Recorder) from shop mails (Amazon, Zalando, Otto, eBay) and carrier mails.
// Carriers sit behind the Carrier port, and their APIs are carrier plugins that contribute an
// Adapter (adapters.go): DHL and Deutsche Post through the DHL Shipment Tracking – Unified API
// (plugins/dhl; every 2 h, quota aware, until delivered or 30 days old), GLS through its Track &
// Trace API with credentials (plugins/gls), others through 17TRACK with a key (plugins/track17) or
// an overlay's optional adapter (AdapterFactory, kit.go); Hermes, DPD, GLS, UPS, Amazon Logistics
// and FedEx are detected and linked to their tracking pages, with statuses from mail. Status changes are published as shipment.status_changed and
// shipment.delivered; the agent reads parcels through the list_shipments tool.
package shipments
