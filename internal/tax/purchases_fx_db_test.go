package tax

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeFX plays the fx module: a fixed table, filtered to the asked currencies.
type fakeFX struct {
	quotes map[string][]fxport.Quote
	calls  int
}

func (f *fakeFX) Table(_ context.Context, _ scope.Scope, ccys []string, _, _ time.Time) (fxport.Table, error) {
	f.calls++
	out := map[string][]fxport.Quote{}
	for _, c := range ccys {
		if q, ok := f.quotes[fxport.Normalize(c)]; ok {
			out[c] = q
		}
	}
	return fxport.NewTable(out), nil
}

// TestRefreshForeignPurchaseFX (§9.72): a USD invoice dated on a holiday without an EUR booking is
// stored at the last earlier ECB fixing with the rate and its day; an EUR booking linked later
// replaces it on the next refresh (and the rate goes); a currency without a fixing still waits;
// an amount the owner entered wins over both.
func TestRefreshForeignPurchaseFX(t *testing.T) {
	f := newRegisterFixture(t)
	fx := &fakeFX{quotes: map[string][]fxport.Quote{
		"USD": {{Day: day(2024, 12, 31), PerEUR: dec("1.0389")}, {Day: day(2025, 1, 2), PerEUR: dec("1.0321")}},
	}}
	f.svc.sources.FX = fx
	A := f.hh.A
	inv := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "invoice", Merchant: "Code Host",
		Currency: "USD", Total: ptr(dec("40.00")), Date: dp(day(2025, 1, 1)), Items: []PurchaseItem{item("Team plan", "40.00")}}
	ru := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Shop RU",
		Currency: "RUB", Total: ptr(dec("500.00")), Date: dp(day(2025, 1, 6)), Items: []PurchaseItem{item("Book", "500.00")}}
	f.src.mail = []MailPurchase{inv, ru}

	f.refresh(t, A, 2025)
	byMerchant := func() map[string]Purchase {
		out := map[string]Purchase{}
		for _, p := range f.purchases(t, A, 2025) {
			out[p.Merchant] = p
		}
		return out
	}
	ps := byMerchant()
	p := ps["Code Host"]
	if p.AmountEUR == nil || !p.AmountEUR.Equal(dec("38.50")) || p.FXSource != fxSourceECB || !p.FXRate.Equal(dec("1.0389")) ||
		p.FXRateDay == nil || !p.FXRateDay.Equal(day(2024, 12, 31)) || slices.Contains(p.Flags, FlagNeedsFX) {
		t.Fatalf("converted at the 31 Dec fixing: %+v", p)
	}
	if len(p.Lines) != 1 || p.Lines[0].AmountEUR == nil || !p.Lines[0].AmountEUR.Equal(dec("38.50")) {
		t.Errorf("line amount %+v", p.Lines)
	}
	if r := ps["Shop RU"]; r.AmountEUR != nil || !slices.Contains(r.Flags, FlagNeedsFX) || r.FXRateDay != nil {
		t.Errorf("RUB has no fixing and waits: %+v", r)
	}
	// Unchanged input, unchanged register.
	if st := f.refresh(t, A, 2025); st.Changed() {
		t.Errorf("second refresh changed %+v", st)
	}

	// The card charge in euros is linked later: it gives the amount, the rate goes.
	o := Outflow{ID: uuid.New(), OwnerID: A.UserID, AccountID: uuid.New(), AccountKind: AccountCard, BookingDate: day(2025, 1, 3),
		Amount: dec("-39.10"), Currency: "EUR", Name: "Code Host", MerchantName: "Code Host", MerchantKey: "code-host",
		CategoryKey: "shopping.online"}
	f.src.out = []Outflow{o}
	f.link(t, A, inv, o, scope.Private)
	f.refresh(t, A, 2025)
	p = byMerchant()["Code Host"]
	if p.AmountEUR == nil || !p.AmountEUR.Equal(dec("39.10")) || p.FXSource != "booking" || !p.FXRate.IsZero() || p.FXRateDay != nil {
		t.Fatalf("the EUR booking must win: %+v", p)
	}
	if p.Lines[0].AmountEUR == nil || !p.Lines[0].AmountEUR.Equal(dec("39.10")) {
		t.Errorf("line follows the booking: %v", p.Lines[0].AmountEUR)
	}
	// Unlinked again: back to the rate.
	f.unlink(t, A, inv)
	f.src.out = nil
	f.refresh(t, A, 2025)
	p = byMerchant()["Code Host"]
	if p.FXSource != fxSourceECB || !p.AmountEUR.Equal(dec("38.50")) {
		t.Fatalf("back to the rate: %+v", p)
	}
	// The owner enters the statement's amount on the line: it survives every refresh.
	ctx := context.Background()
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error { return purStore.SetLineAmount(ctx, tx, p.Lines[0].ID, dec("39.00")) }); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A, 2025)
	p = byMerchant()["Code Host"]
	if !p.Lines[0].AmountEUR.Equal(dec("39.00")) || !p.Lines[0].AmountUser {
		t.Errorf("user amount kept: %+v", p.Lines[0])
	}
	if src, _, _ := lineFXToAPI(p, p.Lines[0]); src == nil || *src != "user" {
		t.Errorf("api source %v", src)
	}
	if src, rate, d := lineFXToAPI(p, PurchaseLine{AmountEUR: p.AmountEUR}); src == nil || *src != "ecb" || rate == nil || *rate != "1.0389" ||
		d == nil || !d.Equal(day(2024, 12, 31)) {
		t.Errorf("api ecb %v %v %v", src, rate, d)
	}
}

// TestRecheckPurchaseFX: purchases that waited for an EUR amount queue their year's refresh once a
// fixing exists (the start-up and daily recheck); nothing is queued while none does.
func TestRecheckPurchaseFX(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	inv := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "invoice", Merchant: "Code Host",
		Currency: "USD", Total: ptr(dec("12.00")), Date: dp(day(2025, 6, 9)), Items: []PurchaseItem{item("Plan", "12.00")}}
	f.src.mail = []MailPurchase{inv}
	f.refresh(t, A, 2025) // no fx wired: stored as needs_fx (how older versions stored them)
	if p := f.purchases(t, A, 2025); len(p) != 1 || p[0].AmountEUR != nil {
		t.Fatalf("needs_fx first: %+v", p)
	}
	ctx := context.Background()
	if years, err := f.svc.RecheckPurchaseFX(ctx, A); err != nil || years != nil {
		t.Fatalf("no fx source: %v %v", years, err)
	}
	fx := &fakeFX{quotes: map[string][]fxport.Quote{"GBP": {{Day: day(2025, 6, 9), PerEUR: dec("0.84")}}}}
	f.svc.sources.FX = fx
	before := f.jobsOf("tax.purchases_refresh")
	if years, err := f.svc.RecheckPurchaseFX(ctx, A); err != nil || len(years) != 0 || f.jobsOf("tax.purchases_refresh") != before {
		t.Fatalf("no USD fixing yet: %v %v", years, err)
	}
	fx.quotes["USD"] = []fxport.Quote{{Day: day(2025, 6, 9), PerEUR: dec("1.1410")}}
	years, err := f.svc.RecheckPurchaseFX(ctx, A)
	if err != nil || !slices.Equal(years, []int{2025}) || f.jobsOf("tax.purchases_refresh") != before+1 {
		t.Fatalf("recheck: %v %v, %d jobs", years, err, f.jobsOf("tax.purchases_refresh")-before)
	}
	f.refresh(t, A, 2025)
	p := f.purchases(t, A, 2025)[0]
	if p.FXSource != fxSourceECB || !p.AmountEUR.Equal(dec("10.52")) {
		t.Fatalf("converted: %+v", p)
	}
	// Converted: the next recheck has nothing to do.
	before = f.jobsOf("tax.purchases_refresh")
	if years, err := f.svc.RecheckPurchaseFX(ctx, A); err != nil || len(years) != 0 || f.jobsOf("tax.purchases_refresh") != before {
		t.Errorf("second recheck: %v %v", years, err)
	}
	// The spouse has nothing waiting.
	if years, err := f.svc.RecheckPurchaseFX(ctx, f.hh.B); err != nil || len(years) != 0 {
		t.Errorf("spouse: %v %v", years, err)
	}
}

// TestPurchaseFXRateCheck: the database refuses a rate without the ECB source.
func TestPurchaseFXRateCheck(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	f.src.mail = []MailPurchase{{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Shop",
		Currency: "EUR", Total: ptr(dec("10.00")), Date: dp(day(2025, 3, 2)), Items: []PurchaseItem{item("Cable", "10.00")}}}
	f.refresh(t, A, 2025)
	id := f.purchases(t, A, 2025)[0].ID
	ctx := context.Background()
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_purchases SET fx_rate = 1.1, fx_rate_day = '2025-03-02' WHERE id = $1`, id)
		return err
	})
	if err == nil {
		t.Error("a rate without fx_source ecb must be refused")
	}
}
