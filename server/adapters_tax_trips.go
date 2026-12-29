package server

import (
	"context"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/rent"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Adapters of the tax trips register (ARCHITECTURE.md §9.38). Every read is in the caller's scope.

// taxApplications is tax.ApplicationSource over mail/port.ApplicationMail: the caller's own
// application mails (id, day, kind, sender domain; never the subject or the text, §9.11). A mail's
// day is its day in the household zone loc (HOUSEHOLD_TZ).
type taxApplications struct {
	mail mailport.ApplicationMail
	loc  *time.Location
}

func (a taxApplications) ApplicationSignals(ctx context.Context, s scope.Scope, from, to time.Time) ([]tax.ApplicationSignal, error) {
	sigs, err := a.mail.ApplicationSignals(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]tax.ApplicationSignal, 0, len(sigs))
	for _, g := range sigs {
		out = append(out, tax.ApplicationSignal{EmailID: g.EmailID, Kind: g.Kind, Portal: g.Domain,
			ReceivedOn: clock.Day(g.ReceivedAt, a.loc)})
	}
	return out, nil
}

// taxRents is tax.RentSource over the contracts register: the rent contracts the caller sees with
// their first and last charge (a new rent next to an ended one is a move).
type taxRents struct{ subs *subscriptions.Service }

func (a taxRents) RentContracts(ctx context.Context, s scope.Scope) ([]tax.RentContract, error) {
	l, err := a.subs.Contracts(ctx, s, subscriptions.ContractFilter{Category: "rent"})
	if err != nil {
		return nil, err
	}
	out := make([]tax.RentContract, 0, len(l.Items))
	for _, x := range l.Items {
		out = append(out, tax.RentContract{ID: x.ID, FirstCharge: x.FirstCharge, LastCharge: x.LastCharge,
			Ended: x.Status == "cancelled" || x.CancelledOn != nil})
	}
	return out, nil
}

// taxReimbursements is tax.ReimbursementSource over mail/port.TripReimbursementMail: the caller's
// own employer expense statements (email id, days, place, amount; never the text, §9.11, §9.85).
type taxReimbursements struct {
	mail mailport.TripReimbursementMail
}

func (a taxReimbursements) TripReimbursements(ctx context.Context, s scope.Scope, from, to time.Time) ([]tax.MailReimbursement, error) {
	rs, err := a.mail.TripReimbursements(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]tax.MailReimbursement, 0, len(rs))
	for _, r := range rs {
		amt, err := decimal.NewFromString(r.Amount)
		if err != nil {
			continue
		}
		out = append(out, tax.MailReimbursement{EmailID: r.EmailID, From: r.From, To: r.To, Place: r.Place,
			Amount: amt, Currency: r.Currency})
	}
	return out, nil
}

var (
	_ tax.ApplicationSource   = taxApplications{}
	_ tax.RentSource          = taxRents{}
	_ tax.ReimbursementSource = taxReimbursements{}
)

// taxHousing is tax.HousingSource over the rent module (§9.74): the tenancies and Betriebskosten
// statements the caller sees. The landlord's IBAN only matches bookings inside tax; it is never stored.
type taxHousing struct{ rent *rent.Service }

func (a taxHousing) Housing(ctx context.Context, s scope.Scope) (tax.Housing, error) {
	ov, err := a.rent.Overview(ctx, s)
	if err != nil {
		return tax.Housing{}, err
	}
	var out tax.Housing
	for _, l := range ov.Leases {
		if l.Status == rent.LeaseDismissed {
			continue
		}
		hl := tax.HousingLease{ID: l.ID, Title: l.Title, AreaM2: l.AreaM2, StartOn: l.StartOn, EndOn: l.EndOn,
			LandlordIBAN: l.LandlordIBAN}
		prepay := decimal.Zero
		for _, p := range []*decimal.Decimal{l.PrepayOperating, l.PrepayHeating} {
			if p != nil {
				prepay = prepay.Add(*p)
			}
		}
		for _, st := range l.Steps {
			if st.Status == rent.StepDismissed {
				continue
			}
			switch {
			case st.Gross != nil:
				hl.Rents = append(hl.Rents, tax.HousingRent{From: st.From, Monthly: *st.Gross})
			case st.Net != nil:
				hl.Rents = append(hl.Rents, tax.HousingRent{From: st.From, Monthly: st.Net.Add(prepay)})
			}
		}
		slices.SortFunc(hl.Rents, func(x, y tax.HousingRent) int { return x.From.Compare(y.From) })
		out.Leases = append(out.Leases, hl)
	}
	for _, st := range ov.Statements {
		if st.Dismissed {
			continue
		}
		out.Statements = append(out.Statements, tax.HousingStatement{ID: st.ID, LeaseID: st.LeaseID, Title: st.Title,
			ReceivedOn: st.ReceivedOn, Balance: st.Balance})
	}
	return out, nil
}

var _ tax.HousingSource = taxHousing{}
