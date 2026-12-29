package subscriptions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// patreonBookings is a bank shape: «Patreon* Membership» 4.50 on the 6th and 8.00 on the
// 9th, March to November, on the shared account, one 8.00 charge with FX jitter and a one-off tip
// (19 charges, 4 amounts).
func patreonBookings(owner, account uuid.UUID) []finport.Booking {
	b := finport.Booking{Name: "Patreon* Membership", Purpose: "Patreon* Membership patreon.com"}
	out := append(monthlyBookings(owner, account, true, "2026-03-06", 9, "4.50", b),
		monthlyBookings(owner, account, true, "2026-03-09", 9, "8.00", b)...)
	out[12].Amount = amt("-8.17")
	tip := b
	tip.ID, tip.OwnerID, tip.AccountID, tip.Shared = uuid.New(), owner, account, true
	tip.BookingDate, tip.Amount, tip.Currency = d("2026-05-17"), amt("-3.00"), "EUR"
	return append(out, tip)
}

func displays(subs []Subscription) []string {
	out := make([]string, len(subs))
	for i, x := range subs {
		out[i] = x.Display
	}
	slices.Sort(out)
	return out
}

// The owner's several Patreon subscriptions stay several: two creators at the bank, a yearly
// membership in mail; each is named apart, by creator for the owner (from the owner's receipts)
// and by price for the spouse.
func TestPatreonSeveralCreators(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	bookings := patreonBookings(A.UserID, joint)
	// The owner's private receipt of the 4.50 creator, linked to its November charge.
	receipt := uuid.New()
	on := d("2026-11-06")
	f.pay.items = append(f.pay.items, mailport.Payable{ID: receipt, OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt",
		Merchant: "Patreon", Total: dec("4.50"), Currency: "EUR", OccurredOn: &on,
		Items: []mailport.PayableItem{{Desc: "Lernkanal – Supporter"}}})
	bookings[8].Payables = []finport.LinkedPayable{{ExtractionID: receipt, OwnerID: A.UserID}}
	f.bk.add(bookings...)
	// The yearly membership the bank does not show: two receipts in mail.
	for _, day := range []string{"2025-06-28", "2026-06-28"} {
		on := d(day)
		f.pay.items = append(f.pay.items, mailport.Payable{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private,
			Kind: "receipt", Merchant: "Patreon", Total: dec("52.80"), Currency: "EUR", OccurredOn: &on,
			EmailSubject: "Your annual membership to Beispielpodcast"})
	}
	// Patreon announces a price change without saying which creator.
	f.mail.sigs[A.UserID] = []mailport.SubscriptionSignal{{EmailID: uuid.New(), Kind: mailport.SignalPriceChange,
		Sender: "Patreon", SenderDomain: "patreon.com", Subject: "Changes to your membership", ReceivedAt: d("2026-11-10"),
		Amount: decPtr("7.00")}}

	res := f.refresh(t, A)
	subs := f.all(t, A)
	if res.Merged != 0 || len(subs) != 3 {
		t.Fatalf("%+v: %v", res, names(subs))
	}
	want := map[string]Cadence{"4.50": Monthly, "8.00": Monthly, "52.80": Yearly}
	for _, x := range subs {
		if want[x.Amount.StringFixed(2)] != x.Cadence {
			t.Fatalf("%s %s", x.Amount, x.Cadence)
		}
	}
	if got := displays(subs); !slices.Equal(got, []string{"Patreon · 8,00 € в месяц", "Patreon · Beispielpodcast", "Patreon · Lernkanal"}) {
		t.Fatalf("owner sees %q", got)
	}
	small := find(t, subs, "Patreon* Membership", "4.50")
	if small.Product != "Lernkanal" || small.ViaMerchant != "" {
		t.Errorf("product %q via %q", small.Product, small.ViaMerchant)
	}
	dt, err := f.svc.Get(ctx, A, small.ID)
	if err != nil || dt.Display != "Patreon · Lernkanal" || len(dt.Charges) != 9 {
		t.Fatalf("detail %q %d %v", dt.Display, len(dt.Charges), err)
	}
	if api := subToAPI(dt.Subscription, A); api.DisplayName != "Patreon · Lernkanal" || api.Product == nil {
		t.Errorf("api %+v", api.DisplayName)
	}
	// The mail cannot say which creator's price changed: no alert lands on either.
	if n := f.eventKinds(t, A)[KindPriceChanged]; n != 0 {
		t.Errorf("price change of an unknown creator raised %d", n)
	}
	sigs, err := f.svc.Signals(ctx, A)
	if err != nil || len(sigs) != 1 || sigs[0].SubscriptionID != nil {
		t.Fatalf("unlinked signal %+v %v", sigs, err)
	}

	// The spouse sees the shared bank subscriptions by price: never the owner's creators.
	spouse := f.all(t, B)
	if got := displays(spouse); !slices.Equal(got, []string{"Patreon · 4,50 € в месяц", "Patreon · 8,00 € в месяц"}) {
		t.Fatalf("spouse sees %q", got)
	}
	for _, x := range spouse {
		if x.Product != "" {
			t.Errorf("spouse sees the product %q", x.Product)
		}
	}
	sum, err := f.svc.Summary(ctx, B, ListAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range sum.Upcoming {
		if u.Name == "Patreon · Lernkanal" || u.Name == "Patreon* Membership" {
			t.Errorf("spouse's upcoming %q", u.Name)
		}
	}

	// Idempotent: a second run changes nothing.
	ids := map[uuid.UUID]bool{}
	for _, x := range subs {
		ids[x.ID] = true
	}
	if res := f.refresh(t, A); res.Detected != 0 || res.Merged != 0 || res.Unmerged != 0 {
		t.Fatalf("second run %+v", res)
	}
	for _, x := range f.all(t, A) {
		if !ids[x.ID] {
			t.Fatalf("new row %s", x.Name)
		}
	}
	// A person's name wins over the product.
	name := "Курцгезагт"
	if _, err := f.svc.Update(ctx, A, small.ID, Patch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if got := displays(f.all(t, A)); !slices.Contains(got, "Курцгезагт") {
		t.Errorf("renamed: %q", got)
	}
	// Manual merge stays possible (the person knows two are one).
	large := find(t, f.all(t, A), "Patreon* Membership", "8.00")
	if p, err := f.svc.Merge(ctx, A, small.ID, large.ID, false); err != nil || !p.Applied {
		t.Fatalf("manual merge %v", err)
	}
	if res := f.refresh(t, A); res.Unmerged != 0 || len(f.all(t, A)) != 2 {
		t.Fatalf("a person's merge undone: %+v", res)
	}
}

func decPtr(s string) *decimal.Decimal { v := dec(s); return &v }

// An earlier detection held two creators for one subscription: the next run splits them, the
// person's decision about it holds for both, and runs after that change nothing.
func TestPatreonRetroSplit(t *testing.T) {
	for _, status := range []Status{StatusActive, StatusIgnored} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			A := f.hh.A
			joint := uuid.New()
			f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
			bookings := patreonBookings(A.UserID, joint)
			f.bk.add(bookings...)
			// The lumped row of an earlier version, with every charge.
			var lumped uuid.UUID
			err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
				if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, status, origin, detect_key,
						name, merchant, amount, cadence, first_charge, last_charge, next_charge)
					VALUES ($1, $2, 'household', $3, 'bank', 'h|n:patreon membership', 'Patreon* Membership', 'Patreon* Membership',
						8.00, 'monthly', '2026-03-09', '2026-11-06', '2026-12-09') RETURNING id`,
					A.UserID, A.HouseholdID, string(status)).Scan(&lumped); err != nil {
					return err
				}
				for _, b := range bookings {
					if _, err := tx.Exec(ctx, `INSERT INTO subscription_charges (owner_id, household_id, visibility, subscription_id,
							source, transaction_id, charged_on, amount, currency) VALUES ($1, $2, 'household', $3, 'bank', $4, $5, $6, 'EUR')`,
						A.UserID, A.HouseholdID, lumped, b.ID, b.BookingDate, b.Amount.Neg()); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			res := f.refresh(t, A)
			subs := f.all(t, A)
			if res.Detected != 1 || len(subs) != 2 {
				t.Fatalf("%+v: %v", res, names(subs))
			}
			kept := false
			for _, x := range subs {
				if x.Status != status {
					t.Errorf("%s is %s, want %s", x.Amount, x.Status, status)
				}
				kept = kept || x.ID == lumped
				if dt, _ := f.svc.Get(ctx, A, x.ID); len(dt.Charges) != 9 {
					t.Errorf("%s has %d charges", x.Amount, len(dt.Charges))
				}
			}
			if !kept {
				t.Error("the stored row is gone")
			}
			if res := f.refresh(t, A); res.Detected != 0 || len(f.all(t, A)) != 2 {
				t.Fatalf("second run %+v", res)
			}
		})
	}
}

// A merge the detection made under an earlier rule (two creators at the bank) is undone; the
// creators stay apart afterwards.
func TestStaleAutoMergeUndone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	joint := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	f.bk.add(patreonBookings(A.UserID, joint)...)
	f.refresh(t, A)
	subs := f.all(t, A)
	if len(subs) != 2 {
		t.Fatalf("%v", names(subs))
	}
	a, b := subs[0], subs[1]
	// What an earlier version did: b absorbed into a, automatically.
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE subscriptions SET merged_into = $2, merged_at = now(), merged_manual = false WHERE id = $1`, b.ID, a.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.all(t, A)) != 1 {
		t.Fatal("setup")
	}
	res := f.refresh(t, A)
	if res.Unmerged != 1 || res.Merged != 0 || len(f.all(t, A)) != 2 {
		t.Fatalf("%+v: %v", res, names(f.all(t, A)))
	}
	if res := f.refresh(t, A); res.Unmerged != 0 || res.Merged != 0 {
		t.Fatalf("second run %+v", res)
	}
}

// A bank descriptor that is just the platform's name does not swallow the platform's yearly
// receipts in mail (another creator); receipts of the same price and days still merge into the bank
// subscription.
func TestPlatformMailBesideBank(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	priv := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"}}
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-03-06", 9, "4.50", finport.Booking{Name: "PATREON"})...)
	f.receipts(A.UserID, scope.Private, "Patreon", "2025-06-28", 2, "52.80")
	f.pay.items[1].OccurredOn = pd("2026-06-28")
	f.receipts(A.UserID, scope.Private, "Patreon", "2026-03-06", 9, "4.50")
	res := f.refresh(t, A)
	subs := f.all(t, A)
	if got := names(subs); res.Merged != 1 || !slices.Equal(got, []string{"bank:PATREON@4.50", "mail:Patreon@52.80"}) {
		t.Fatalf("%+v: %v", res, got)
	}
}

// A person's own amount or cadence on the kept subscription of an automatic merge (net of VAT,
// yearly instead of monthly) does not undo the merge on the next run.
func TestManualEditKeepsAutoMerge(t *testing.T) {
	for _, edit := range []string{"amount", "cadence"} {
		t.Run(edit, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			A := f.hh.A
			joint := uuid.New()
			f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
			f.bk.add(monthlyBookings(A.UserID, joint, true, "2026-01-14", 11, "59.50", finport.Booking{Name: "OPENAI *CHATGPT SUBSCR"})...)
			f.receipts(A.UserID, scope.Private, "OpenAI, LLC", "2026-01-14", 11, "59.50")
			if res := f.refresh(t, A); res.Merged != 1 {
				t.Fatalf("%+v: %v", res, names(f.all(t, A)))
			}
			bank := find(t, f.all(t, A), "OPENAI *CHATGPT SUBSCR", "")
			p := Patch{}
			if edit == "amount" {
				p.Amount = decPtr("180.00")
			} else {
				y := Yearly
				p.Cadence = &y
			}
			if _, err := f.svc.Update(ctx, A, bank.ID, p); err != nil {
				t.Fatal(err)
			}
			if res := f.refresh(t, A); res.Unmerged != 0 || len(f.all(t, A)) != 1 {
				t.Fatalf("%+v: %v", res, names(f.all(t, A)))
			}
		})
	}
}

// Re-splitting a confirmed row an earlier run held for two creators keeps the half that has
// stopped (cancelled on its last charge) with its charges: none vanish from the history.
func TestRetroSplitKeepsStoppedHalf(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	joint := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	b := finport.Booking{Name: "Patreon* Membership"}
	bookings := append(monthlyBookings(A.UserID, joint, true, "2025-12-01", 12, "5.00", b),
		monthlyBookings(A.UserID, joint, true, "2025-12-01", 6, "5.00", b)...)
	f.bk.add(bookings...)
	var lumped uuid.UUID
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, status, origin, detect_key,
				name, merchant, amount, cadence, first_charge, last_charge, next_charge)
			VALUES ($1, $2, 'household', 'active', 'bank', 'h|n:patreon membership', 'Patreon* Membership', 'Patreon* Membership',
				5.00, 'monthly', '2025-12-01', '2026-11-01', '2026-12-01') RETURNING id`, A.UserID, A.HouseholdID).Scan(&lumped); err != nil {
			return err
		}
		for _, b := range bookings {
			if _, err := tx.Exec(ctx, `INSERT INTO subscription_charges (owner_id, household_id, visibility, subscription_id,
					source, transaction_id, charged_on, amount, currency) VALUES ($1, $2, 'household', $3, 'bank', $4, $5, $6, 'EUR')`,
				A.UserID, A.HouseholdID, lumped, b.ID, b.BookingDate, b.Amount.Neg()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	res := f.refresh(t, A)
	subs := f.all(t, A)
	if res.Detected != 1 || len(subs) != 2 {
		t.Fatalf("%+v: %v", res, names(subs))
	}
	total := 0
	for _, x := range subs {
		dt, err := f.svc.Get(ctx, A, x.ID)
		if err != nil {
			t.Fatal(err)
		}
		total += len(dt.Charges)
		switch len(dt.Charges) {
		case 12:
			if x.ID != lumped || x.Status != StatusActive {
				t.Errorf("running half %s %s", x.ID, x.Status)
			}
		case 6:
			if x.Status != StatusCancelled || x.CancelledOn == nil || !x.CancelledOn.Equal(d("2026-05-01")) {
				t.Errorf("stopped half %s %v", x.Status, x.CancelledOn)
			}
		default:
			t.Errorf("%d charges", len(dt.Charges))
		}
	}
	if total != 18 {
		t.Fatalf("%d charges, want 18", total)
	}
	if res := f.refresh(t, A); res.Detected != 0 || len(f.all(t, A)) != 2 {
		t.Fatalf("second run %+v", res)
	}
}

// The platform rule (one matching two merges with neither) counts only pairs that could merge: the
// spouse's own subscription of one price does not keep the owner's bank and mail rows apart.
func TestPlatformRuleIgnoresBlockedPairs(t *testing.T) {
	f := newFixture(t)
	A, B := f.hh.A, f.hh.B
	priv, hers := uuid.New(), uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"},
		{ID: hers, OwnerID: B.UserID, Name: "Ihr Konto", Shared: true}}
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-03", 11, "13.49", finport.Booking{Name: "GOOGLE YOUTUBE"})...)
	f.receipts(A.UserID, scope.Private, "Google", "2026-01-03", 11, "13.49")
	f.bk.add(monthlyBookings(B.UserID, hers, true, "2026-01-04", 11, "13.49", finport.Booking{Name: "GOOGLE YOUTUBE"})...)
	f.refresh(t, B)
	res := f.refresh(t, A)
	if got := names(f.all(t, A)); res.Merged != 1 || !slices.Equal(got, []string{"bank:GOOGLE YOUTUBE@13.49", "bank:GOOGLE YOUTUBE@13.49"}) {
		t.Fatalf("%+v: %v", res, got)
	}
}

// The names built for the reader follow the language the UI shows (?lang=), not only the stored one
// (a language switch saves it best effort).
func TestDisplayNameFollowsLang(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	joint := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	f.bk.add(patreonBookings(A.UserID, joint)...)
	f.refresh(t, A)
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), A)))
		})
	}}, NewServer(f.svc), discard)
	get := func(path string) string {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if body := get("/api/subscriptions"); !strings.Contains(body, "Patreon · 8,00 € в месяц") {
		t.Errorf("stored language: %s", body)
	}
	if body := get("/api/subscriptions?lang=en"); !strings.Contains(body, "Patreon · €8.00 a month") ||
		strings.Contains(body, "в месяц") {
		t.Errorf("lang=en list: %s", body)
	}
	id := find(t, f.all(t, A), "Patreon* Membership", "4.50").ID
	active := StatusActive
	if _, err := f.svc.Update(context.Background(), A, id, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	if body := get("/api/subscriptions/summary?lang=en"); !strings.Contains(body, "Patreon · €4.50 a month") {
		t.Errorf("lang=en summary: %s", body)
	}
	if body := get("/api/subscriptions/" + id.String() + "?lang=en"); !strings.Contains(body, "Patreon · €4.50 a month") {
		t.Errorf("lang=en detail: %s", body)
	}
}
