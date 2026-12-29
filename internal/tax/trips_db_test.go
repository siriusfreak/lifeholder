package tax

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeTripSources stands in for calendar, mail, documents, bank, payroll and the contracts register.
type fakeTripSources struct {
	spans []TripSpan
	mail  []MailPurchase
	out   []Outflow
	apps  []ApplicationSignal
	rents []RentContract
	wages map[int][]WageSummary
	fail  bool
}

func (f *fakeTripSources) Workdays(_ context.Context, s scope.Scope, _ int) ([]WorkdaySummary, error) {
	if f.fail {
		return nil, context.DeadlineExceeded
	}
	return []WorkdaySummary{{UserID: s.UserID, Trips: f.spans, Visibility: scope.Private}}, nil
}

func (f *fakeTripSources) MailPurchases(_ context.Context, s scope.Scope, _ MailPurchaseFilter) ([]MailPurchase, error) {
	out := make([]MailPurchase, len(f.mail))
	for i, m := range f.mail {
		m.OwnerID = s.UserID
		out[i] = m
	}
	return out, nil
}

func (f *fakeTripSources) DocumentPurchases(context.Context, scope.Scope, time.Time, time.Time, []uuid.UUID) ([]DocumentPurchase, error) {
	return nil, nil
}

func (f *fakeTripSources) InsuranceText(context.Context, scope.Scope, uuid.UUID) (string, error) {
	return "", nil
}

func (f *fakeTripSources) Outflows(_ context.Context, s scope.Scope, _ OutflowFilter) ([]Outflow, error) {
	out := make([]Outflow, len(f.out))
	for i, o := range f.out {
		o.OwnerID = s.UserID
		out[i] = o
	}
	return out, nil
}

func (f *fakeTripSources) ApplicationSignals(context.Context, scope.Scope, time.Time, time.Time) ([]ApplicationSignal, error) {
	if f.fail {
		return nil, errors.New("mail down")
	}
	return f.apps, nil
}

func (f *fakeTripSources) RentContracts(context.Context, scope.Scope) ([]RentContract, error) {
	return f.rents, nil
}

func (f *fakeTripSources) AnnualWages(_ context.Context, s scope.Scope, year int) ([]WageSummary, error) {
	var out []WageSummary
	for _, w := range f.wages[year] {
		w.UserID = s.UserID
		out = append(out, w)
	}
	return out, nil
}

func newTripsService(t *testing.T, d *dbtest.DB, src *fakeTripSources) (*Service, *recordingInserter) {
	t.Helper()
	ins := &recordingInserter{}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(today)
	pub := events.NewOutbox(catalog, ins, clk)
	svc := withModules(NewService(d, pub, Sources{Workdays: src, MailPurchases: src, DocPurchases: src, Outflows: src, Applications: src,
		Rents: src, Wages: src}, clk, discard)).WithPurchases(PurchaseOptions{Jobs: ins})
	return svc, ins
}

// The refresh builds the owner's register from the owner's sources; accepting puts the amounts
// into the return as confirmed items, private until the owner shares them; the spouse never reads
// a trip, a cost or an application, only a shared item.
func TestTripsRefreshAcceptShare(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a, b := h.A, h.B
	ctx := context.Background()
	hotel, ticket, credit := uuid.New(), uuid.New(), uuid.New()
	src := &fakeTripSources{
		spans: []TripSpan{{From: day(2025, 3, 3), To: day(2025, 3, 5), Days: 3, Title: "Kundentermin", Location: "Motel One, 20095 Hamburg"},
			{From: day(2025, 6, 2), To: day(2025, 6, 2), Days: 1, Title: "Workshop Wien", Location: "Wien"}},
		mail: []MailPurchase{
			{ID: hotel, Kind: "invoice", Merchant: "Motel One Hamburg", Currency: "EUR", Total: ptr(dec("238")), Date: ptr(day(2025, 3, 5)),
				Items: []PurchaseItem{{Desc: "2 Übernachtungen inkl. Frühstück"}}},
			{ID: ticket, Kind: "receipt", Merchant: "DB Fernverkehr AG", Currency: "EUR", Total: ptr(dec("119.80")),
				Date: ptr(day(2025, 2, 10)), Items: []PurchaseItem{{Desc: "Berlin Hbf - Hamburg Hbf"}}},
			{ID: uuid.New(), Kind: "receipt", Merchant: "REWE", Currency: "EUR", Total: ptr(dec("40")), Date: ptr(day(2025, 3, 4))},
		},
		out: []Outflow{{ID: credit, BookingDate: day(2025, 4, 15), Amount: dec("150"), Currency: "EUR", Name: "ACME GmbH",
			Purpose: "Reisekostenabrechnung Maerz"}},
		apps: []ApplicationSignal{{EmailID: uuid.New(), ReceivedOn: day(2025, 1, 20), Kind: ApplicationSent, Portal: "stepstone.de"},
			{EmailID: uuid.New(), ReceivedOn: day(2025, 1, 22), Kind: ApplicationSent, Portal: "linkedin.com"},
			{EmailID: uuid.New(), ReceivedOn: day(2025, 2, 5), Kind: ApplicationInterview, Portal: "personio.de"}},
	}
	svc, ins := newTripsService(t, d, src)
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	ov, err := svc.TripsOverview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Trips) != 2 {
		t.Fatalf("trips = %d", len(ov.Trips))
	}
	hh := ov.Trips[0]
	if hh.Destination != "Hamburg" || hh.RateKey != "" || len(hh.Costs) != 3 {
		t.Fatalf("Hamburg trip = %+v", hh.Trip)
	}
	// 14+28+14 = 56 meals; ticket 119.80; hotel 238 − 2 × 5.60 = 226.80 (breakfast in one price); the
	// 150 € credit reimburses travel first: 346.60 − 150 + 56 = 252.60 €.
	if !hh.Calc.Net.Equal(dec("252.60")) || !hh.Calc.ReimbTravel.Equal(dec("150")) || !hh.Calc.BreakfastCut.Equal(dec("11.20")) {
		t.Errorf("Hamburg calc = %+v", hh.Calc)
	}
	if wien := ov.Trips[1]; wien.RateKey != "Österreich" || !wien.Calc.Net.Equal(dec("33")) {
		t.Errorf("Wien = %s net %s, want Österreich 33 (2025 partial rate)", wien.RateKey, wien.Calc.Net)
	}
	if ov.Application.Detected != 2 || ov.Application.Interviews != 1 || !ov.Application.Amount.Equal(dec("5")) {
		t.Errorf("applications = %+v", ov.Application)
	}
	if !ov.HasClaim || ov.TripsClaim.Status != ClaimSuggested {
		t.Errorf("trips claim = %+v", ov.TripsClaim)
	}
	if len(ins.args) == 0 {
		t.Error("the refresh queued no evaluation")
	}
	// A second refresh is idempotent.
	st, err := svc.RefreshTrips(ctx, a, 2025)
	if err != nil || st.Costs != 0 || st.Applications != 0 {
		t.Errorf("second refresh = %+v, %v", st, err)
	}

	// Nothing in the return until the owner accepts.
	items := func(s scope.Scope) []Item {
		t.Helper()
		var out []Item
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			y, err := findYear(ctx, tx, 2025, false)
			if isNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			out, err = listItems(ctx, tx, y.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if its := items(a); len(its) != 0 {
		t.Fatalf("items before accepting: %+v", its)
	}
	// One trip by hand; accepting the year takes the other (still suggested) along.
	accepted := TripAccepted
	if _, err := svc.UpdateTrip(ctx, a, ov.Trips[0].ID, TripInput{Status: &accepted}); err != nil {
		t.Fatal(err)
	}
	acc := ClaimAccepted
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimTrips, "", ClaimInput{Status: &acc}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimApplication, "", ClaimInput{Status: &acc}); err != nil {
		t.Fatal(err)
	}
	mine := items(a)
	sum := decimal.Zero
	for _, it := range mine {
		if it.Visibility != scope.Private || it.Status != ItemConfirmed || it.Category != CatWKOther {
			t.Errorf("item %s = %+v", it.OriginKey, it)
		}
		sum = sum.Add(it.Deductible())
	}
	// 252.60 (Hamburg) + 33 (Wien) + 5 (two applications × 2.50) = 290.60 €.
	if !sum.Equal(dec("290.60")) {
		t.Errorf("items add up to %s, want 290.60: %+v", sum, mine)
	}
	if its := items(b); len(its) != 0 {
		t.Fatalf("the spouse sees private items: %+v", its)
	}
	// The spouse sees nothing of the register.
	if ov, err := svc.TripsOverview(ctx, b, 2025); err != nil || len(ov.Trips) != 0 || ov.Application.Detected != 0 || ov.HasClaim {
		t.Fatalf("spouse overview = %+v, %v", ov, err)
	}
	for _, table := range []string{"tax_trips", "tax_trip_costs", "tax_work_claims", "tax_applications"} {
		var n int
		if err := d.InScope(ctx, b, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
		}); err != nil || n != 0 {
			t.Errorf("spouse reads %d rows of %s (%v)", n, table, err)
		}
	}
	// Shared: the spouse sees the items, and the application one only as «Weitere Werbungskosten».
	share := true
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimTrips, "", ClaimInput{Share: &share}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimApplication, "", ClaimInput{Share: &share}); err != nil {
		t.Fatal(err)
	}
	theirs := items(b)
	if len(theirs) != len(mine) {
		t.Fatalf("spouse sees %d shared items, want %d", len(theirs), len(mine))
	}
	for _, it := range theirs {
		// Neither the description nor the origin of a shared application item tells the spouse it was a
		// job search (no "Bewerbung", no R103).
		if strings.HasPrefix(it.OriginKey, "application:") && (it.Description != "Weitere Werbungskosten" || it.Origin != originTrips) {
			t.Errorf("shared application item reads %q (%s)", it.Description, it.Origin)
		}
		if it.Origin == originApplication {
			t.Errorf("the spouse sees an R103 item: %+v", it)
		}
		if !noProofNeeded(it) {
			t.Errorf("R005 would ask a receipt for the trips item %q", it.Description)
		}
		if len(it.Evidence) != 0 {
			t.Errorf("a shared trips item carries evidence: %+v", it.Evidence)
		}
	}
	// The spouse's sheet shows the owner's Reisekosten lines from the shared items alone.
	sh, _, err := svc.Sheet(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range sh.Lines {
		if l.Field == "reise_summe" && l.Person != nil && *l.Person == a.UserID && l.Value != "0.00" {
			found = true
		}
	}
	if !found {
		t.Error("the spouse's sheet has no Reisekosten line of the owner")
	}
	// Excluding a trip takes its amount out of the item at once; dismissing the claim removes the items.
	excl := TripExcluded
	if _, err := svc.UpdateTrip(ctx, a, ov.Trips[1].ID, TripInput{Status: &excl}); err != nil {
		t.Fatal(err)
	}
	for _, it := range items(a) {
		if it.OriginKey == TripItemKey(a.UserID, "ausland") {
			t.Errorf("excluded Wien trip still in the return: %+v", it)
		}
	}
	dis := ClaimDismissed
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimTrips, "", ClaimInput{Status: &dis}); err != nil {
		t.Fatal(err)
	}
	for _, it := range items(a) {
		if strings.HasPrefix(it.OriginKey, "trips:") {
			t.Errorf("dismissed trips still in the return: %+v", it)
		}
	}
	// The spouse cannot edit the owner's trip.
	if _, err := svc.UpdateTrip(ctx, b, ov.Trips[0].ID, TripInput{Status: &accepted}); !isNotFound(err) {
		t.Errorf("spouse edit = %v, want not found", err)
	}
}

// A failing source never prunes; a calendar trip that disappears goes away while suggested and stays
// once decided; a cost the owner excluded is not offered again.
func TestTripsRefreshPrune(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a := h.A
	ctx := context.Background()
	src := &fakeTripSources{spans: []TripSpan{{From: day(2025, 5, 5), To: day(2025, 5, 5), Days: 1, Title: "Kunde"},
		{From: day(2025, 7, 7), To: day(2025, 7, 7), Days: 1, Title: "Kunde"}},
		mail: []MailPurchase{{ID: uuid.New(), Kind: "receipt", Merchant: "DB Fernverkehr", Currency: "EUR", Total: ptr(dec("49.90")),
			Date: ptr(day(2025, 5, 5))}}}
	svc, _ := newTripsService(t, d, src)
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	ov, _ := svc.TripsOverview(ctx, a, 2025)
	if len(ov.Trips) != 2 || len(ov.Trips[0].Costs) != 1 {
		t.Fatalf("register = %+v", ov.Trips)
	}
	excl := CostExcluded
	if _, err := svc.UpdateTripCost(ctx, a, ov.Trips[0].Costs[0].ID, CostInput{Status: &excl}, false); err != nil {
		t.Fatal(err)
	}
	// A manual trip on the same day does not get the receipt the owner excluded.
	if _, err := svc.CreateTrip(ctx, a, 2025, TripInput{StartOn: ptr(day(2025, 5, 5)), EndOn: ptr(day(2025, 5, 5)),
		Destination: ptr("Leipzig")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	ov, _ = svc.TripsOverview(ctx, a, 2025)
	for _, tr := range ov.Trips {
		if tr.Source == TripManual && len(tr.Costs) != 0 {
			t.Errorf("the excluded receipt came back on the manual trip: %+v", tr.Costs)
		}
		if tr.Source == TripFromCalendar && tr.StartOn.Equal(day(2025, 5, 5)) && (len(tr.Costs) != 1 || tr.Costs[0].Status != CostExcluded) {
			t.Errorf("the exclusion did not hold: %+v", tr.Costs)
		}
	}
	accepted := TripAccepted
	if _, err := svc.UpdateTrip(ctx, a, ov.Trips[2].ID, TripInput{Status: &accepted}); err != nil {
		t.Fatal(err)
	}
	src.fail = true
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	if ov, _ := svc.TripsOverview(ctx, a, 2025); len(ov.Trips) != 3 {
		t.Fatalf("a failing calendar pruned trips: %d", len(ov.Trips))
	}
	src.fail, src.spans = false, nil
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	ov, _ = svc.TripsOverview(ctx, a, 2025)
	if len(ov.Trips) != 2 || ov.Trips[0].Source != TripManual || ov.Trips[1].Status != TripAccepted {
		t.Fatalf("after the calendar dropped both: %+v", ov.Trips)
	}
	// Bad input is refused.
	if _, err := svc.CreateTrip(ctx, a, 2025, TripInput{StartOn: ptr(day(2025, 5, 6)), EndOn: ptr(day(2025, 5, 5))}); err == nil {
		t.Error("a trip ending before it starts was accepted")
	}
	if _, err := svc.CreateTrip(ctx, a, 2025, TripInput{StartOn: ptr(day(2025, 5, 5)), EndOn: ptr(day(2025, 5, 5)),
		RateKey: ptr("Atlantis")}); err == nil {
		t.Error("an unknown country key was accepted")
	}
}

// A refresh drops the application rows the mail scan no longer finds, but keeps the ones the
// person excluded or brought back by hand; a failing scan drops nothing.
func TestTripsRefreshPrunesApplications(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a := h.A
	ctx := context.Background()
	keep, gone, manual, back := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	sig := func(id uuid.UUID, dd int) ApplicationSignal {
		return ApplicationSignal{EmailID: id, ReceivedOn: day(2025, 1, dd), Kind: ApplicationSent, Portal: "example.org"}
	}
	src := &fakeTripSources{apps: []ApplicationSignal{sig(keep, 10), sig(gone, 11), sig(manual, 12), sig(back, 13)}}
	svc, _ := newTripsService(t, d, src)
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	ov, err := svc.TripsOverview(ctx, a, 2025)
	if err != nil || len(ov.Application.Items) != 4 {
		t.Fatalf("applications = %+v, %v", ov.Application.Items, err)
	}
	ids := map[uuid.UUID]uuid.UUID{}
	for _, ap := range ov.Application.Items {
		ids[ap.EmailID] = ap.ID
	}
	if _, err := svc.SetApplicationExcluded(ctx, a, ids[manual], true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetApplicationExcluded(ctx, a, ids[back], true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetApplicationExcluded(ctx, a, ids[back], false); err != nil {
		t.Fatal(err)
	}
	// The scan fails: nothing is dropped.
	src.fail = true
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	if ov, _ := svc.TripsOverview(ctx, a, 2025); len(ov.Application.Items) != 4 {
		t.Fatalf("a failing scan pruned applications: %d", len(ov.Application.Items))
	}
	// The stricter scan finds only one of them now.
	src.fail, src.apps = false, []ApplicationSignal{sig(keep, 10)}
	st, err := svc.RefreshTrips(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	ov, _ = svc.TripsOverview(ctx, a, 2025)
	got := map[uuid.UUID]bool{}
	for _, ap := range ov.Application.Items {
		got[ap.EmailID] = ap.Excluded
	}
	if len(got) != 3 || st.Pruned < 1 {
		t.Fatalf("after refresh = %v (pruned %d)", got, st.Pruned)
	}
	if _, ok := got[gone]; ok {
		t.Error("the mail the scan no longer finds stayed")
	}
	if ex, ok := got[manual]; !ok || !ex {
		t.Error("the row the person excluded was dropped or changed")
	}
	if ex, ok := got[back]; !ok || ex {
		t.Error("the row the person brought back was dropped or changed")
	}
}

// A new rent next to a new employer suggests a move with the Pauschale and the removal invoice.
func TestTripsMoveDetection(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a := h.A
	ctx := context.Background()
	oldEnd, newStart := day(2025, 3, 31), day(2025, 4, 1)
	removal := uuid.New()
	src := &fakeTripSources{
		rents: []RentContract{{ID: uuid.New(), FirstCharge: ptr(day(2020, 1, 1)), LastCharge: &oldEnd},
			{ID: uuid.New(), FirstCharge: &newStart}},
		wages: map[int][]WageSummary{2025: {{Employer: "Neue GmbH", PayslipMonths: []int{4, 5, 6}}},
			2024: {{Employer: "Alte AG", PayslipMonths: []int{1, 2}}}},
		out: []Outflow{{ID: removal, BookingDate: day(2025, 4, 3), Amount: dec("-1380"), Currency: "EUR", Name: "Umzüge Berlin GmbH",
			Purpose: "Rechnung Umzug 2025-117"}},
	}
	svc, _ := newTripsService(t, d, src)
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	ov, err := svc.TripsOverview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Moves) != 1 {
		t.Fatalf("moves = %+v", ov.Moves)
	}
	mv := ov.Moves[0]
	// The household has two members: 964 + 643 = 1607 €, plus the 1380 € invoice.
	if mv.Claim.Key != "2025-04-01" || !mv.Pauschale.Value.Equal(dec("1607")) || !mv.Removal.Equal(dec("1380")) ||
		!mv.Amount.Equal(dec("2987")) {
		t.Errorf("move = %+v", mv)
	}
	acc := ClaimAccepted
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimMove, "2025-04-01", ClaimInput{Status: &acc}); err != nil {
		t.Fatal(err)
	}
	var items []Item
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, 2025, false)
		if err != nil {
			return err
		}
		items, err = ownItemsOf(ctx, tx, y.ID, []string{originMove})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].Amount.Equal(dec("2987")) || items[0].Kz != "380" || items[0].Visibility != scope.Private {
		t.Errorf("move item = %+v", items)
	}
	// A move typed by hand in another year is refused; one in the year is created.
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimMove, "2024-12-01", ClaimInput{Status: &acc}); err == nil {
		t.Error("a move of another year was accepted")
	}
	if ov, err := svc.SetWorkClaim(ctx, a, 2025, ClaimMove, "2025-10-01", ClaimInput{Status: &acc}); err != nil || len(ov.Moves) != 2 {
		t.Errorf("manual move: %v, %d moves", err, len(ov.Moves))
	}
}

// The refresh skips payments the purchase register holds as Werbungskosten: an item's dedupe key
// carries "#<line>" and only one member of the purchase, and a line R013 still suggests has no item
// yet — all three must be found (review of f870d92, defect "dedupe never matches").
func TestTripsSkipPurchaseRegisterPayments(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	itemTx, memberTx, mailID, free := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, h.A, 2025)
		if err != nil {
			return err
		}
		if _, _, err := insertItem(ctx, tx, newItemRow{scope: h.A, visibility: "private", yearID: y.ID, person: uid(h.A.UserID),
			category: CatWKOther, desc: "DB Ticket", amount: dec("80"), share: decimal.NewFromInt(1), status: ItemConfirmed,
			origin: "rule:R013", originKey: "purchase:x:1", dedupeKey: "transaction:" + itemTx.String() + "#1"}); err != nil {
			return err
		}
		var pid uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO tax_purchases (owner_id, household_id, year, merchant, merchant_norm, paid_on,
			amount_orig, currency, line_source, fingerprint) VALUES (lh_user_id(), lh_household_id(), 2025, 'DB', 'db',
			'2025-05-10', 60, 'EUR', 'receipt', 'f') RETURNING id`).Scan(&pid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tax_purchase_members (owner_id, household_id, purchase_id, subject_kind, subject_id, role)
			VALUES (lh_user_id(), lh_household_id(), $1, 'transaction', $2, 'payment'),
			       (lh_user_id(), lh_household_id(), $1, 'mail_extraction', $3, 'receipt')`, pid, memberTx, mailID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO tax_purchase_lines (owner_id, household_id, purchase_id, line_no, description,
			category, text_hash) VALUES (lh_user_id(), lh_household_id(), $1, 1, 'Ticket', 'wk.other', repeat('a', 64))`, pid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var keys map[string]bool
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		var err error
		keys, err = wkDedupeKeys(ctx, tx, 2025)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []CostCandidate{{SourceKind: CostSourceTransaction, SourceID: itemTx},
		{SourceKind: CostSourceTransaction, SourceID: memberTx}, {SourceKind: CostSourceMail, SourceID: mailID}} {
		if !keys[costDedupeKey(c)] && !keys[c.SourceKind+":"+c.SourceID.String()] {
			t.Errorf("%s:%s not recognised as already in the register", c.SourceKind, c.SourceID)
		}
	}
	if keys["transaction:"+free.String()] {
		t.Error("an unrelated payment is skipped")
	}
}

// The same skip covers the register's other deductible families (integration of §9.34–§9.38): a
// removal firm the register holds as a §35a line, or a taxi it holds as Krankheitskosten, is not
// also a trips cost (§35a Abs. 5 S. 1, §33 Abs. 2 S. 2 EStG). A register line the owner marked
// private, or a rejected item, does not block the trips register.
func TestTripsSkipRegisterOtherFamilies(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	removalMail, taxiTx, privTx, rejTx := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, h.A, 2025)
		if err != nil {
			return err
		}
		if _, _, err := insertItem(ctx, tx, newItemRow{scope: h.A, visibility: "private", yearID: y.ID, person: uid(h.A.UserID),
			category: CatKrankheit, desc: "Taxi Klinik", amount: dec("40"), share: decimal.NewFromInt(1), status: ItemSuggested,
			origin: "rule:R090", originKey: "purchase:t:1", dedupeKey: "transaction:" + taxiTx.String() + "#1"}); err != nil {
			return err
		}
		if _, _, err := insertItem(ctx, tx, newItemRow{scope: h.A, visibility: "private", yearID: y.ID, person: uid(h.A.UserID),
			category: CatHandwerker, desc: "rejected", amount: dec("40"), share: decimal.NewFromInt(1), status: ItemRejected,
			origin: "rule:R040", originKey: "purchase:r:1", dedupeKey: "transaction:" + rejTx.String() + "#1"}); err != nil {
			return err
		}
		for _, p := range []struct {
			member   uuid.UUID
			kind     string
			category string
			decision string
		}{{removalMail, "mail_extraction", "35a.haushaltsnah", "pending"}, {privTx, "transaction", "35a.handwerker", "private"}} {
			var pid uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO tax_purchases (owner_id, household_id, year, merchant, merchant_norm, paid_on,
				amount_orig, currency, line_source, fingerprint) VALUES (lh_user_id(), lh_household_id(), 2025, 'Umzug', 'umzug',
				'2025-04-02', 1380, 'EUR', 'receipt', $1) RETURNING id`, p.member.String()).Scan(&pid); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO tax_purchase_members (owner_id, household_id, purchase_id, subject_kind, subject_id, role)
				VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, 'receipt')`, pid, p.kind, p.member); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO tax_purchase_lines (owner_id, household_id, purchase_id, line_no, description,
				category, decision, text_hash) VALUES (lh_user_id(), lh_household_id(), $1, 1, 'Umzug', $2, $3, repeat('b', 64))`,
				pid, p.category, p.decision); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var keys map[string]bool
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		var err error
		keys, err = wkDedupeKeys(ctx, tx, 2025)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []CostCandidate{{SourceKind: CostSourceMail, SourceID: removalMail},
		{SourceKind: CostSourceTransaction, SourceID: taxiTx}} {
		if !keys[costDedupeKey(c)] && !keys[c.SourceKind+":"+c.SourceID.String()] {
			t.Errorf("%s:%s held by the register as §35a/§33 is counted by the trips register too", c.SourceKind, c.SourceID)
		}
	}
	for _, id := range []uuid.UUID{privTx, rejTx} {
		if keys["transaction:"+id.String()] {
			t.Errorf("transaction:%s (private line / rejected item) blocks the trips register", id)
		}
	}
}

// A trip across the year end and a ticket bought in December count where they belong: the trip's
// January days and the December ticket each in their own year's register.
func TestTripsAcrossYearEnd(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	src := &fakeTripSources{}
	svc, _ := newTripsService(t, d, src)
	if _, err := svc.CreateTrip(ctx, h.A, 2025, TripInput{StartOn: ptr(day(2025, 12, 30)), EndOn: ptr(day(2026, 1, 2)),
		Destination: ptr("Leipzig")}); err != nil {
		t.Fatal(err)
	}
	ov25, err := svc.TripsOverview(ctx, h.A, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov25.Trips) != 1 {
		t.Fatalf("2025 trips = %d", len(ov25.Trips))
	}
	// A ticket for the trip paid in 2026 counts in 2026.
	tid := ov25.Trips[0].ID
	if _, err := svc.AddTripCost(ctx, h.A, &tid, nil, CostInput{Kind: ptr(CostTransport), On: ptr(day(2026, 1, 2)),
		Amount: ptr(dec("60"))}); err != nil {
		t.Fatal(err)
	}
	ov25, _ = svc.TripsOverview(ctx, h.A, 2025)
	ov26, err := svc.TripsOverview(ctx, h.A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov26.Trips) != 1 {
		t.Fatalf("2026 sees %d trips, want the one across the year end", len(ov26.Trips))
	}
	a, b := ov25.Accepted, ov26.Accepted
	if a.DaysArrDep != 1 || a.DaysFull != 1 || b.DaysArrDep != 1 || b.DaysFull != 1 {
		t.Errorf("days 2025 %d/%d, 2026 %d/%d", a.DaysArrDep, a.DaysFull, b.DaysArrDep, b.DaysFull)
	}
	if !a.Fahrt.IsZero() || !b.Fahrt.Equal(dec("60")) {
		t.Errorf("fahrt 2025 %s, 2026 %s, want 0/60", a.Fahrt, b.Fahrt)
	}
}
