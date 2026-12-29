package shipments

import (
	"context"
	"slices"
	"time"
)

// MailOnlyCarrier is a carrier without a configured adapter (DHL without its plugin's key, GLS
// without API credentials, every carrier no other adapter covers): numbers are detected and linked to the
// carrier's tracking page, and statuses come from shop and carrier mails. A direct or aggregator
// adapter replaces one behind the same port (§9.9).
type MailOnlyCarrier struct{ id CarrierID }

// NewMailOnly returns the carrier.
func NewMailOnly(id CarrierID) MailOnlyCarrier { return MailOnlyCarrier{id: id} }

var _ Carrier = MailOnlyCarrier{}

// ID implements Carrier.
func (c MailOnlyCarrier) ID() CarrierID { return c.id }

// Detect implements Carrier.
func (c MailOnlyCarrier) Detect(number string) bool { return detects(c.id, number) }

// Track implements Carrier.
func (c MailOnlyCarrier) Track(context.Context, string) (Status, []Event, error) {
	return Status{}, nil, ErrMailOnly
}

// Carriers indexes the configured adapters by id.
type Carriers map[CarrierID]Carrier

// NewCarriers registers the configured adapters (each replaces the mail-only adapter of its id;
// nil and unknown ids are skipped, a later one of the same id wins) and a mail-only adapter for
// everyone else. NewCarriers(nil) is every carrier from mail.
func NewCarriers(adapters ...Carrier) Carriers {
	cs := Carriers{}
	for _, id := range AllCarriers {
		cs[id] = NewMailOnly(id)
	}
	for _, c := range adapters {
		if c != nil && c.ID().Valid() {
			cs[c.ID()] = c
		}
	}
	return cs
}

// minPoller is a carrier that must not be asked about one parcel more often than its interval.
type minPoller interface{ MinPollInterval() time.Duration }

// horizoner is a carrier with a shorter polling horizon than the service's.
type horizoner interface{ PollHorizon() time.Duration }

// stater is a carrier API that reports its health (system_status).
type stater interface{ State() GateState }

// APITrackedIDs lists the carriers polled through an API, in display order.
func (cs Carriers) APITrackedIDs() []CarrierID {
	var out []CarrierID
	for _, id := range AllCarriers {
		if cs.APITracked(id) {
			out = append(out, id)
		}
	}
	return out
}

// States reports each carrier adapter once (DHL and Deutsche Post share one) in the carriers'
// display order: the built-in adapters and extra (an overlay's), configured ones with their gate's
// state, the rest as not_configured. A service that is an AlternativeTo another is listed only
// while configured, and then the other is not listed as not_configured (GLS counts as configured
// with its official API or such an alternative). A configured adapter of no listed service comes last.
func (cs Carriers) States(extra ...AdapterService) []GateState {
	listed := listedServices(extra)
	got := map[string]GateState{}
	var unlisted []GateState
	for _, id := range AllCarriers {
		s, ok := cs.Get(id).(stater)
		if !ok {
			continue
		}
		st := s.State()
		if _, dup := got[st.Service]; dup {
			continue
		}
		got[st.Service] = st
		if !slices.ContainsFunc(listed, func(l AdapterService) bool { return l.Name == st.Service }) {
			unlisted = append(unlisted, st)
		}
	}
	standsIn := map[string]bool{}
	for _, l := range listed {
		if _, ok := got[l.Name]; ok && l.AlternativeTo != "" {
			standsIn[l.AlternativeTo] = true
		}
	}
	var out []GateState
	for _, l := range listed {
		if st, ok := got[l.Name]; ok {
			out = append(out, st)
			continue
		}
		if l.AlternativeTo != "" || standsIn[l.Name] {
			continue
		}
		out = append(out, GateState{Service: l.Name, State: GateNotConfigured})
	}
	return append(out, unlisted...)
}

// Get returns the carrier for id (mail-only for unknown ids, which the DB constraint excludes).
func (cs Carriers) Get(id CarrierID) Carrier {
	if c, ok := cs[id]; ok {
		return c
	}
	return NewMailOnly(id)
}

// APITracked reports whether id is polled through an API in this configuration.
func (cs Carriers) APITracked(id CarrierID) bool {
	_, mailOnly := cs.Get(id).(MailOnlyCarrier)
	return !mailOnly
}
