package server

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/permits"
	"github.com/siriusfreak/lifeholder/internal/rent"
	"github.com/siriusfreak/lifeholder/packs/de/pension"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Sources of the emergency binder from the identity documents (§9.40), the pension (§9.43) and
// the rent (§9.41) modules. Each reads that module's own page in the caller's scope, so its
// visibility rules hold unchanged: holders, trips, pension rows and bank proposals never leave
// their owner; a permit or tenancy of the other member arrives only when it is shared. The binder
// keeps its opt-in: these are candidates, nothing is added until the person marks it.

// PermitsOverview is what the binder reads of permits.
type PermitsOverview interface {
	Overview(ctx context.Context, sc scope.Scope) (permits.Overview, error)
}

// PensionOverview is what the binder reads of pension.
type PensionOverview interface {
	Overview(ctx context.Context, sc scope.Scope) (pension.Overview, error)
}

// RentOverview is what the binder reads of rent.
type RentOverview interface {
	Overview(ctx context.Context, sc scope.Scope) (rent.Overview, error)
}

// permitTitles name a document when the person gave it no title.
var permitTitles = map[permits.Kind]string{
	permits.KindPassport: "Reisepass", permits.KindIDCard: "Personalausweis",
	permits.KindResidencePermit: "Aufenthaltserlaubnis", permits.KindBlueCard: "Blaue Karte EU",
	permits.KindSettlementPermit: "Niederlassungserlaubnis", permits.KindEUPermanent: "Daueraufenthalt-EU",
	permits.KindFiktion: "Fiktionsbescheinigung", permits.KindDrivingLicence: "Führerschein",
	permits.KindHealthCard: "Gesundheitskarte",
}

// emergencyPermits lists the confirmed identity documents and residence titles: kind, the number's
// tail, issue day and the day it stops being valid. Never the holder's notes, the source document,
// a proposal or a PIN letter (it carries the eID PIN).
type emergencyPermits struct{ p PermitsOverview }

func (emergencyPermits) Prefix() string { return emergency.PrefixPermit }

func (a emergencyPermits) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	o, err := a.p.Overview(ctx, s)
	if err != nil {
		return nil, err
	}
	var out []emergency.Candidate
	add := func(d permits.Document) {
		if d.Status != permits.StatusConfirmed || d.Kind == permits.KindPINLetter {
			return
		}
		title := d.Title
		if title == "" {
			title = permitTitles[d.Kind]
		}
		if title == "" {
			title = "Dokument"
		}
		// Whose document: two passports in one binder are told apart by the holder's name.
		if d.HolderName != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(d.HolderName)) {
			title += " — " + d.HolderName
		}
		until := d.ExpiresOn
		if d.TitleValidUntil != nil {
			until = d.TitleValidUntil
		}
		if d.Unlimited {
			until = nil
		}
		shared := d.Visibility == scope.Household
		fs := []emergency.Field{emField("doc_type", string(d.Kind)), emField("start", emDate(d.IssuedOn)),
			emField("end", emDate(until)), emShared(shared)}
		if d.NumberTail != "" {
			fs = append(fs, emField("reference", "…"+d.NumberTail))
		}
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixPermit, d.ID.String()),
			Section: emergency.SectionDocuments, Title: title, OwnerID: d.OwnerID, Shared: shared, Fields: fs})
	}
	for _, v := range o.Documents {
		add(v.Document)
	}
	for _, v := range o.Shared {
		add(v.Document)
	}
	return out, nil
}

// emergencyPensionModule offers the Deutsche Rentenversicherung once the caller has a DRV letter
// (with its date), and each bAV / Riester / Rürup / private product the caller has not dismissed:
// provider, kind and the expected monthly pension. No Entgeltpunkte, no contributions, no
// Versicherungsverlauf. Pension rows are private, so only the caller's own come back.
type emergencyPensionModule struct{ p PensionOverview }

func (emergencyPensionModule) Prefix() string { return emergency.PrefixPension }

func (a emergencyPensionModule) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	o, err := a.p.Overview(ctx, s)
	if err != nil {
		return nil, err
	}
	var out []emergency.Candidate
	var last *time.Time
	for _, st := range o.Statements {
		// A letter set aside for review may be the spouse's (§9.43); only confirmed ones count.
		if st.Status != pension.StatusParsed && st.Status != pension.StatusManual {
			continue
		}
		if last == nil || st.IssuedOn.After(*last) {
			d := st.IssuedOn
			last = &d
		}
	}
	if last != nil {
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixPension, "drv"),
			Section: emergency.SectionPension, Title: "Deutsche Rentenversicherung", OwnerID: s.UserID,
			Fields: []emergency.Field{emField("provider", "Deutsche Rentenversicherung"),
				emField("phone", "0800 1000 4800"), emField("website", "www.deutsche-rentenversicherung.de"),
				emField("doc_date", emDate(last))}})
	}
	for _, p := range o.Products {
		if p.Status == pension.StatusDismissed {
			continue
		}
		title := p.Name
		if title == "" {
			title = p.Provider
		}
		fs := []emergency.Field{emField("provider", p.Provider), emField("category", p.Kind)}
		if p.ExpectedMonthly != nil && p.ExpectedMonthly.IsPositive() {
			fs = append(fs, emField("amount", emMoney(*p.ExpectedMonthly, "EUR")), emField("cadence", "monthly"))
		}
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixPension, "product-"+p.ID.String()),
			Section: emergency.SectionPension, Title: title, OwnerID: s.UserID, Fields: fs})
	}
	return out, nil
}

// emergencyRent lists the running tenancies: landlord, the landlord's address, the IBAN's tail,
// start, end and the current rent (gross when known). No Mietspiegel values, requests, letters or
// bank proposals; a shared tenancy reaches the spouse as it does on the rent page.
type emergencyRent struct {
	r   RentOverview
	now func() time.Time
	loc *time.Location
}

func (emergencyRent) Prefix() string { return emergency.PrefixRent }

func (a emergencyRent) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	o, err := a.r.Overview(ctx, s)
	if err != nil {
		return nil, err
	}
	today := a.now().In(a.loc)
	var out []emergency.Candidate
	for _, v := range o.Leases {
		l := v.Lease
		if l.Status != rent.LeaseActive {
			continue
		}
		title := l.Title
		for _, alt := range []string{l.PropertyAddress, l.Landlord} {
			if title == "" {
				title = alt
			}
		}
		shared := l.Visibility == scope.Household
		fs := []emergency.Field{emField("provider", l.Landlord), emField("address", l.LandlordAddress),
			emField("iban_tail", ibanTail(l.LandlordIBAN)), emField("start", emDate(l.StartOn)),
			emField("end", emDate(l.EndOn)), emField("category", "rent"), emShared(shared)}
		if amt := currentRent(l.Steps, today); amt != nil {
			fs = append(fs, emField("amount", emMoney(*amt, "EUR")), emField("cadence", "monthly"))
		}
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixRent, l.ID.String()),
			Section: emergency.SectionHousing, Title: title, OwnerID: l.OwnerID, Shared: shared, Fields: fs})
	}
	return out, nil
}

// currentRent is the newest confirmed step in force today: the gross rent when known, else the net.
func currentRent(steps []rent.Step, today time.Time) *decimal.Decimal {
	ss := slices.Clone(steps)
	slices.SortFunc(ss, func(a, b rent.Step) int { return b.From.Compare(a.From) })
	for _, st := range ss {
		if st.Status != rent.StepConfirmed || st.From.After(today) {
			continue
		}
		if st.Gross != nil && st.Gross.IsPositive() {
			return st.Gross
		}
		if st.Net != nil && st.Net.IsPositive() {
			return st.Net
		}
	}
	return nil
}
