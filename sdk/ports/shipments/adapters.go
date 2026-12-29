package shipments

// UntilRestart is the switch-off of an adapter whose refusal needs new configuration (a rejected
// key): Gate.Disable for this long lasts until the process restarts, and system_status shows no
// end of it.
const UntilRestart = forever

// Adapter is a carrier unit's contribution to shipments (ADR 0001 §4): its service and the carriers
// it tracks through a carrier's API. A carrier plugin contributes it from its Build (the
// first-party ones: plugins/dhl, plugins/gls, plugins/track17); the composition root reads every
// contribution in shipments' bind (Module.BindAdapters). A direct adapter of a carrier wins over
// an overlay's optional one and over a fallback (an aggregator); every carrier no adapter covers
// is read from mail.
type Adapter struct {
	// Service names the adapter in system_status (shipments.<name>_api). The services dhl, gls and
	// 17track are listed while their unit is absent, as not_configured.
	Service AdapterService
	// Carriers are the carriers it answers for: DHL's adapter for dhl and deutsche_post, an
	// aggregator for each carrier it is set for.
	Carriers []Carrier
	// Fallback marks an aggregator (17TRACK): it gives way to every direct adapter of the same
	// carrier, the overlay's included, and is unused when it gave way for all of its carriers.
	Fallback bool
	// UnusedReason is system_status' reason for a fallback that carries no carrier (fixed words,
	// never response content).
	UnusedReason string
}
