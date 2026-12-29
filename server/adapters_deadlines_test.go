package server

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The voluntary-return dates of VZ today-4 .. last year are listed unless that year is stored as
// filed, whatever the oldest stored year; tax deadlines have no owner (the household's).
func TestTaxUpcomingVoluntaryYears(t *testing.T) {
	from := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 400)
	spouse := uuid.New()
	years := []tax.Year{
		{ID: uuid.New(), OwnerID: spouse, Year: 2021, Status: tax.StatusFiled, Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: spouse, Year: 2022, Status: tax.StatusOpen, Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: spouse, Year: 2026, Status: tax.StatusOpen, Visibility: scope.Household},
	}
	got := taxUpcoming(years, nil, from, to)
	var vol []int
	for _, u := range got {
		if u.OwnerID != uuid.Nil {
			t.Errorf("tax deadline attributed to %v: %+v", u.OwnerID, u)
		}
		if u.Kind == string(tax.DeadlineVoluntary) {
			vol = append(vol, u.Year)
		}
	}
	// VZ 2022 → 31.12.2026 (stored, open); 2023 → 02.01.2028 is beyond the horizon.
	if !slices.Equal(vol, []int{2022}) {
		t.Errorf("voluntary years = %v in %+v", vol, got)
	}
	if got := taxUpcoming(years[:1], nil, from, to); len(got) == 0 || got[0].Year != 2022 || got[0].Due.Format(time.DateOnly) != "2026-12-31" {
		t.Errorf("only 2021 stored = %+v", got)
	}
	filed := slices.Clone(years)
	filed[1].Status = tax.StatusFiled
	for _, u := range taxUpcoming(filed, nil, from, to) {
		if u.Kind == string(tax.DeadlineVoluntary) && u.Year == 2022 {
			t.Errorf("filed year listed: %+v", u)
		}
	}
}

// Open mail invoices with a stated due date are deadlines of their owner, private (merchant and
// amount come from mail): pay_by, or debit_on for a direct debit. An invoice whose «pay by» to-do
// exists, a document, one without a due date or due outside the window is not listed.
func TestInvoiceUpcoming(t *testing.T) {
	from := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 120)
	me := uuid.New()
	day := func(s string) *time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return &d
	}
	amt := decimal.RequireFromString("1741.51")
	klarna, debit := uuid.New(), uuid.New()
	invs := []finport.OpenInvoice{
		{ExtractionID: klarna, Merchant: " Moonshot AI ", Amount: amt, Currency: "EUR", DueOn: day("2026-12-22")},
		{ExtractionID: debit, Merchant: "Stadtwerke", Amount: amt, Currency: "EUR", DueOn: day("2026-12-15"), DirectDebit: true},
		{ExtractionID: uuid.New(), Merchant: "has a to-do", Amount: amt, DueOn: day("2026-12-20"), PayByTask: true},
		{ExtractionID: uuid.New(), Merchant: "scanned", Amount: amt, DueOn: day("2026-12-20"), Document: true},
		{ExtractionID: uuid.New(), Merchant: "no due date", Amount: amt, Date: day("2026-12-01")},
		{ExtractionID: uuid.New(), Merchant: "debited already", Amount: amt, DueOn: day("2026-12-05"), DirectDebit: true},
		{ExtractionID: uuid.New(), Merchant: "far ahead", Amount: amt, DueOn: day("2027-06-01")},
	}
	got := invoiceUpcoming(invs, me, from, to)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	want := []struct {
		id         uuid.UUID
		kind, name string
		due        string
	}{{klarna, "pay_by", "Moonshot AI", "2026-12-22"}, {debit, "debit_on", "Stadtwerke", "2026-12-15"}}
	for i, w := range want {
		u := got[i]
		if u.SourceID != w.id || u.Kind != w.kind || u.Label != w.name || u.Due.Format(time.DateOnly) != w.due ||
			u.Category != tasks.CatInvoice || u.SourceKind != "mail_extraction" || u.OwnerID != me || u.Visibility != scope.Private {
			t.Errorf("item %d = %+v, want %+v", i, u, w)
		}
		if tasks.CategoryOf(u.SourceKind) != u.Category {
			t.Errorf("category of %q = %q, a «pay by» to-do of it would not cover it", u.SourceKind, tasks.CategoryOf(u.SourceKind))
		}
	}
}
