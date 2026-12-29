package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// receipts adds n monthly mail receipts of the owner (no booking linked) from start.
func (f *fixture) receipts(owner uuid.UUID, vis scope.Visibility, merchant, start string, n int, amount string) {
	for i := range n {
		on := addMonths(d(start), i)
		f.pay.items = append(f.pay.items, mailport.Payable{ID: uuid.New(), OwnerID: owner, Visibility: vis, Kind: "receipt",
			Merchant: merchant, Total: dec(amount), Currency: "EUR", OccurredOn: &on})
	}
}

func (f *fixture) all(t *testing.T, s scope.Scope) []Subscription {
	t.Helper()
	subs, err := f.svc.List(context.Background(), s, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return subs
}

func names(subs []Subscription) []string {
	out := make([]string, len(subs))
	for i, x := range subs {
		out[i] = string(x.Origin) + ":" + x.Name + "@" + x.Amount.StringFixed(2)
	}
	sort.Strings(out)
	return out
}

func find(t *testing.T, subs []Subscription, name, amount string) Subscription {
	t.Helper()
	for _, x := range subs {
		if x.Name == name && (amount == "" || x.Amount.StringFixed(2) == amount) {
			return x
		}
	}
	t.Fatalf("no %s %s in %v", name, amount, names(subs))
	return Subscription{}
}

// Duplicates: each bank subscription absorbs its mail twin, Odysso Prime stays apart from
// Apple at the same amount and day, and the spouse sees the shared bank subscription without the
// owner's mail.
func TestMergeDuplicates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	priv, joint := uuid.New(), uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto", IBANTail: "1234"},
		{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", IBANTail: "4321", Shared: true}}
	pp := finport.Booking{Name: "PayPal Europe S.a.r.l. et Cie S.C.A", CreditorID: "LU96ZZZ0000000000000000058", MandateRef: "PP-1"}
	viaPP := func(purpose string) finport.Booking { b := pp; b.Purpose = purpose; return b }
	f.bk.add(monthlyBookings(A.UserID, joint, true, "2026-01-14", 11, "59.50", finport.Booking{Name: "OPENAI *CHATGPT SUBSCR"})...)
	for _, g := range []struct {
		start, amount, descriptor, sender string
	}{{"2026-01-07", "13.49", "GOOGLE YOUTUBE SU", "Google"}, {"2026-01-21", "6.49", "DISNEY PLUS", "Disney"},
		{"2026-01-17", "24.49", "MICROSOFT XBOX", "Microsoft"}} {
		f.bk.add(monthlyBookings(A.UserID, priv, false, g.start, 11, g.amount,
			viaPP("1000000000001 PP.0000.PP . "+g.descriptor+", Ihr Einkauf bei "+g.descriptor))...)
		f.receipts(A.UserID, scope.Private, g.sender, g.start, 11, g.amount)
	}
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-12", 11, "7.49",
		viaPP("1000000000002 PP.0000.PP . ITUNESAPPST APPLE, Ihr Einkauf bei ITUNESAPPST APPLE"))...)
	f.receipts(A.UserID, scope.Private, "Apple", "2026-01-12", 11, "7.49")
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-12", 11, "7.49", finport.Booking{Name: "Odysso Prime M"})...)
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-05", 11, "11.99", finport.Booking{Name: "DROPBOX*SUBSCRIPTION"})...)
	f.receipts(A.UserID, scope.Private, "Dropbox International", "2026-01-05", 11, "11.99")
	// What finance really gives for a PayPal booking whose purpose names no merchant: «PayPal».
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-23", 11, "10.99",
		finport.Booking{Name: pp.Name, MerchantKey: "paypal", MerchantName: "PayPal", Purpose: "1000000000003 PP.0000.PP"})...)
	f.receipts(A.UserID, scope.Private, "OpenAI, LLC", "2026-01-14", 11, "59.50")
	f.receipts(A.UserID, scope.Private, "Audible GmbH", "2026-01-23", 11, "10.99")
	mailID := uuid.New()
	f.mail.sigs[A.UserID] = []mailport.SubscriptionSignal{{EmailID: mailID, Kind: mailport.SignalRenewal, Sender: "OpenAI, LLC",
		SenderDomain: "openai.com", Subject: "Your ChatGPT Plus subscription renews", ReceivedAt: d("2026-11-03")}}

	res := f.refresh(t, A)
	subs := f.all(t, A)
	want := []string{"bank:DISNEY PLUS · PayPal@6.49", "bank:DROPBOX*SUBSCRIPTION@11.99",
		"bank:GOOGLE YOUTUBE SU · PayPal@13.49", "bank:ITUNESAPPST APPLE · PayPal@7.49", "bank:MICROSOFT XBOX · PayPal@24.49",
		"bank:OPENAI *CHATGPT SUBSCR@59.50", "bank:Odysso Prime M@7.49", "bank:PayPal@10.99"}
	if got := names(subs); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after merging %+v:\n got %v\nwant %v", res, got, want)
	}
	if res.Merged != 7 {
		t.Errorf("merged %d, want 7 (OpenAI, Google, Disney, Microsoft, Apple, Dropbox, Audible behind PayPal)", res.Merged)
	}
	// The anonymous PayPal series is named, for its owner, by the receipts it absorbed.
	if audible := find(t, subs, "PayPal", "10.99"); audible.ViaMerchant != "Audible GmbH" || audible.MergedCount != 1 {
		t.Errorf("PayPal 10.99 via %q merged %d", audible.ViaMerchant, audible.MergedCount)
	}
	chatgpt := find(t, subs, "OPENAI *CHATGPT SUBSCR", "")
	if chatgpt.Visibility != scope.Household || chatgpt.MergedCount != 1 {
		t.Fatalf("chatgpt %s merged %d", chatgpt.Visibility, chatgpt.MergedCount)
	}
	odysso := find(t, subs, "Odysso Prime M", "")
	if odysso.MergedCount != 0 {
		t.Error("Odysso Prime absorbed Apple")
	}
	da, err := f.svc.Get(ctx, A, chatgpt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(da.Merged) != 1 || da.Merged[0].Name != "OpenAI, LLC" || da.Merged[0].Origin != OriginMail || len(da.Charges) != 11 {
		t.Fatalf("owner's detail: merged %v, %d charges", names(da.Merged), len(da.Charges))
	}
	if len(da.Signals) != 1 || da.Signals[0].Kind != mailport.SignalRenewal {
		t.Fatalf("owner's mail signal on the merged subscription: %+v", da.Signals)
	}
	for _, c := range da.Charges {
		if c.Source != "bank" {
			t.Fatalf("a merged receipt counted next to its booking: %+v", c)
		}
	}

	// Privacy (§9.11): the spouse sees the shared bank subscription, never the owner's mail.
	bs := f.all(t, B)
	if len(bs) != 1 || bs[0].ID != chatgpt.ID || bs[0].MergedCount != 0 {
		t.Fatalf("spouse sees %v (merged %d)", names(bs), bs[0].MergedCount)
	}
	db, err := f.svc.Get(ctx, B, chatgpt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(db.Signals) != 0 || len(db.Merged) != 0 || len(db.Charges) != 11 {
		t.Fatalf("spouse's detail: %d signals, merged %v, %d charges", len(db.Signals), names(db.Merged), len(db.Charges))
	}
	if _, err := f.svc.Get(ctx, B, da.Merged[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reads the owner's mail subscription: %v", err)
	}
	if s, err := f.svc.Signals(ctx, B); err != nil || len(s) != 0 {
		t.Errorf("spouse's signals %v %v", s, err)
	}

	// Idempotent: the next run neither merges again nor brings a duplicate back.
	res = f.refresh(t, A)
	if res.Merged != 0 || res.Detected != 0 || strings.Join(names(f.all(t, A)), "|") != strings.Join(want, "|") {
		t.Fatalf("second run %+v: %v", res, names(f.all(t, A)))
	}
	// The spouse's run leaves the owner's rows alone.
	if res := f.refresh(t, B); res.Merged != 0 {
		t.Errorf("spouse's run merged %d", res.Merged)
	}
}

// A confirmed mail subscription found before its bank twin: the bank one takes its status and the
// person's edits (both private), stays merged across runs, splits back exactly and stays split;
// a manual merge joins them again.
func TestMergeStatusEditsSplit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	priv := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"}}
	f.receipts(A.UserID, scope.Private, "Amazon Web Services", "2026-01-02", 11, "3.57")
	f.refresh(t, A)
	mail := find(t, f.all(t, A), "Amazon Web Services", "")
	active, name, tax := StatusActive, "AWS Hosting", TaxWerbungskosten
	if _, err := f.svc.Update(ctx, A, mail.ID, Patch{Status: &active, Name: &name, TaxKind: &tax}); err != nil {
		t.Fatal(err)
	}
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-02", 11, "3.57", finport.Booking{Name: "AWS EMEA"})...)
	if res := f.refresh(t, A); res.Merged != 1 {
		t.Fatalf("merged %+v", res)
	}
	subs := f.all(t, A)
	if len(subs) != 1 {
		t.Fatalf("subscriptions %v", names(subs))
	}
	bank := subs[0]
	// The name stays the bank's: a private bank subscription follows its account and may become
	// shared, so a private subscription's words never move into it.
	if bank.Origin != OriginBank || bank.Status != StatusActive || bank.Name != "AWS EMEA" || bank.NameManual ||
		bank.TaxKind != TaxWerbungskosten {
		t.Fatalf("survivor %+v", bank)
	}
	if sum, _ := f.svc.Summary(ctx, A, ListAll); sum.Active != 1 || sum.Monthly.StringFixed(2) != "3.57" {
		t.Errorf("counted once in the totals: %+v", sum)
	}
	if ts, _ := f.svc.TaxSubscriptions(ctx, A, 2026); len(ts) != 1 || ts[0].Paid.StringFixed(2) != "39.27" {
		t.Errorf("tax counts the bank charges once: %+v", ts)
	}
	f.refresh(t, A)
	if len(f.all(t, A)) != 1 {
		t.Fatal("the duplicate came back")
	}

	// Split: the mail one is back as it was, and the detection keeps them apart.
	if err := f.svc.Split(ctx, A, mail.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Split(ctx, A, mail.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("second split: %v", err)
	}
	f.refresh(t, A)
	subs = f.all(t, A)
	if len(subs) != 2 {
		t.Fatalf("after split %v", names(subs))
	}
	back := subs[0]
	if back.ID == bank.ID {
		back = subs[1]
	}
	if back.ID != mail.ID || back.Status != StatusActive || back.MergedInto != nil || back.Name != "AWS Hosting" {
		t.Fatalf("split off %+v", back)
	}
	// The survivor gives back what it took over: its status and the tax mark (counted once).
	for _, x := range subs {
		if x.ID == bank.ID && (x.Status != StatusSuggested || x.TaxKind != "" || x.Name != "AWS EMEA") {
			t.Fatalf("survivor after split: %s %q %q", x.Status, x.TaxKind, x.Name)
		}
	}
	if ts, _ := f.svc.TaxSubscriptions(ctx, A, 2026); len(ts) != 1 || ts[0].ID != mail.ID {
		t.Errorf("tax entries after split: %+v", ts)
	}

	// Manual merge: preview first, nothing changes; then merge.
	p, err := f.svc.Merge(ctx, A, mail.ID, bank.ID, true)
	if err != nil || p.Applied || p.Survivor.ID != bank.ID || p.Absorbed.ID != mail.ID || p.Status != StatusActive {
		t.Fatalf("preview %+v %v", p, err)
	}
	if len(f.all(t, A)) != 2 {
		t.Fatal("a preview merged")
	}
	if p, err = f.svc.Merge(ctx, A, mail.ID, bank.ID, false); err != nil || !p.Applied || p.Absorbed.MergedInto == nil {
		t.Fatalf("merge %+v %v", p, err)
	}
	if subs := f.all(t, A); len(subs) != 1 || subs[0].ID != bank.ID {
		t.Fatalf("after manual merge %v", names(subs))
	}
	if _, err := f.svc.Merge(ctx, A, mail.ID, bank.ID, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("merging a merged one: %v", err)
	}
	f.refresh(t, A)
	if dt, _ := f.svc.Get(ctx, A, bank.ID); len(dt.Merged) != 1 || len(dt.Charges) != 11 {
		t.Fatalf("after re-detection: merged %v, %d charges", names(dt.Merged), len(dt.Charges))
	}
}

// A cancelled or ignored subscription is never revived by a merge; the detection does not bury a
// running one under it.
func TestMergeNoResurrection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	priv := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"}}
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-05", 11, "19.99", finport.Booking{Name: "NETFLIX.COM",
		MerchantKey: "netflix", MerchantName: "Netflix", CategoryKey: "subscriptions.streaming"})...)
	f.refresh(t, A)
	bank := find(t, f.all(t, A), "Netflix", "")
	cancelled := StatusCancelled
	if _, err := f.svc.Update(ctx, A, bank.ID, Patch{Status: &cancelled}); err != nil {
		t.Fatal(err)
	}
	f.receipts(A.UserID, scope.Private, "Netflix Abo", "2026-01-05", 11, "19.99")
	f.refresh(t, A)
	subs := f.all(t, A)
	if len(subs) != 2 {
		t.Fatalf("a running mail subscription buried under a cancelled one: %v", names(subs))
	}
	mail := find(t, subs, "Netflix Abo", "")
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, mail.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.Merge(ctx, A, mail.ID, bank.ID, false)
	if err != nil || p.Survivor.ID != bank.ID || p.Survivor.Status != StatusCancelled {
		t.Fatalf("merge into a cancelled one %+v %v", p.Survivor.Status, err)
	}
}

// One merchant through PayPal first, then directly: one subscription with every charge.
func TestMergePaymentRouteChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	priv := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"}}
	f.clock.Set(time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC))
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-05", 5, "19.99", finport.Booking{Name: "PAYPAL *NETFLIX"})...)
	f.refresh(t, A)
	if subs := f.all(t, A); len(subs) != 1 || subs[0].Name != "NETFLIX · PayPal" {
		t.Fatalf("paypal route %v", names(subs))
	}
	f.clock.Set(t0)
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-06-05", 6, "19.99", finport.Booking{Name: "NETFLIX.COM",
		MerchantKey: "netflix", MerchantName: "Netflix"})...)
	if res := f.refresh(t, A); res.Merged != 1 {
		t.Fatalf("merged %+v: %v", res, names(f.all(t, A)))
	}
	subs := f.all(t, A)
	if len(subs) != 1 || subs[0].Name != "Netflix" || subs[0].Status != StatusSuggested {
		t.Fatalf("route change %v %s", names(subs), subs[0].Status)
	}
	dt, err := f.svc.Get(ctx, A, subs[0].ID)
	if err != nil || len(dt.Charges) != 11 || len(dt.Merged) != 1 {
		t.Fatalf("charges %d merged %d %v", len(dt.Charges), len(dt.Merged), err)
	}
}

// The spouse cannot merge what they cannot see; nobody hides a shared subscription in a private one.
func TestMergePermissions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	priv, joint := uuid.New(), uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"},
		{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	f.bk.add(monthlyBookings(A.UserID, joint, true, "2026-01-14", 11, "59.50", finport.Booking{Name: "OPENAI *CHATGPT SUBSCR"})...)
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-05", 11, "19.99", finport.Booking{Name: "NETFLIX.COM",
		MerchantKey: "netflix", MerchantName: "Netflix"})...)
	f.refresh(t, A)
	subs := f.all(t, A)
	shared, private := find(t, subs, "OPENAI *CHATGPT SUBSCR", ""), find(t, subs, "Netflix", "")
	if _, err := f.svc.Merge(ctx, B, shared.ID, private.ID, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse merges a private subscription: %v", err)
	}
	p, err := f.svc.Merge(ctx, A, shared.ID, private.ID, true)
	if err != nil || p.Survivor.ID != shared.ID {
		t.Fatalf("the shared one must stay visible: %+v %v", p.Survivor.Name, err)
	}
	if _, err := f.svc.Merge(ctx, A, shared.ID, shared.ID, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("merge with itself: %v", err)
	}
}

func TestMergeHTTP(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	priv := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"}}
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-02", 11, "3.57", finport.Booking{Name: "AWS EMEA"})...)
	f.receipts(A.UserID, scope.Private, "Amazon Web Services", "2026-01-02", 11, "3.57")
	f.refresh(t, A)
	subs := f.all(t, A)
	if len(subs) != 1 {
		t.Fatalf("auto merge %v", names(subs))
	}
	bankID := subs[0].ID
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), A)))
		})
	}}, NewServer(f.svc), discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do("GET", "/api/subscriptions/"+bankID.String(), "")
	var detail struct {
		Subscription struct {
			MergedCount int `json:"merged_count"`
		} `json:"subscription"`
		Merged []struct {
			ID         string `json:"id"`
			MergedInto string `json:"merged_into"`
		} `json:"merged"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &detail) != nil || len(detail.Merged) != 1 ||
		detail.Merged[0].MergedInto != bankID.String() || detail.Subscription.MergedCount != 1 {
		t.Fatalf("detail %d %s", rec.Code, rec.Body)
	}
	mailID := detail.Merged[0].ID
	if rec := do("POST", "/api/subscriptions/"+mailID+"/split", ""); rec.Code != 204 {
		t.Fatalf("split %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/subscriptions/"+mailID+"/split", ""); rec.Code != 400 {
		t.Errorf("split again %d", rec.Code)
	}
	rec = do("POST", "/api/subscriptions/"+mailID+"/merge", `{"other_id":"`+bankID.String()+`","dry_run":true}`)
	var p struct {
		Survivor struct {
			ID string `json:"id"`
		} `json:"survivor"`
		Status  string `json:"status"`
		Charges int    `json:"charges"`
		Applied bool   `json:"applied"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Survivor.ID != bankID.String() || p.Applied ||
		p.Status != "suggested" {
		t.Fatalf("preview %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/subscriptions/"+mailID+"/merge", `{"other_id":"`+bankID.String()+`"}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"applied":true`) {
		t.Fatalf("merge %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/subscriptions/"+mailID+"/merge", `{"other_id":"`+uuid.NewString()+`"}`); rec.Code != 404 {
		t.Errorf("unknown other %d", rec.Code)
	}
}

// The deploy's run on start must not be swallowed by the previous version's run of the same hour.
func TestPeriodicArgsVersioned(t *testing.T) {
	cur, _ := json.Marshal(PeriodicArgs{Version: detectVersion})
	old, _ := json.Marshal(PeriodicArgs{})
	if string(cur) == string(old) || detectVersion < 2 {
		t.Fatalf("periodic args %s vs %s", cur, old)
	}
}

// Review: a member's private mail subscription is never absorbed into the spouse's subscription of
// the same brand and price (two accounts), and nothing of it moves there.
func TestMergeNeverIntoSpouses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	hers := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: hers, OwnerID: B.UserID, Name: "Konto", Shared: true}}
	f.bk.add(monthlyBookings(B.UserID, hers, true, "2026-01-01", 11, "10.99", finport.Booking{Name: "Spotify AB",
		MerchantKey: "spotify", MerchantName: "Spotify"})...)
	f.refresh(t, B)
	f.receipts(A.UserID, scope.Private, "Spotify", "2026-01-03", 11, "10.99")
	f.refresh(t, A)
	var mine Subscription
	for _, x := range f.all(t, A) {
		if x.Origin == OriginMail {
			mine = x
		}
	}
	if mine.ID == uuid.Nil {
		t.Fatalf("A's own Spotify: %v", names(f.all(t, A)))
	}
	active, tax := StatusActive, TaxWerbungskosten
	if _, err := f.svc.Update(ctx, A, mine.ID, Patch{Status: &active, TaxKind: &tax}); err != nil {
		t.Fatal(err)
	}
	if res := f.refresh(t, A); res.Merged != 0 {
		t.Fatalf("merged into the spouse's subscription: %+v", res)
	}
	for _, x := range f.all(t, B) {
		if x.Status != StatusSuggested || x.TaxKind != "" || x.MergedCount != 0 {
			t.Fatalf("spouse's row took over: %s %q %d", x.Status, x.TaxKind, x.MergedCount)
		}
	}
	if ts, _ := f.svc.TaxSubscriptions(ctx, A, 2026); len(ts) != 1 || ts[0].OwnerID != A.UserID {
		t.Errorf("A's tax entry: %+v", ts)
	}
}

// Review: a private PayPal series merged into a shared direct one keeps every charge for its
// owner (detail and tax), the spouse sees only the shared ones, and the household's alerts never
// read the private ones.
func TestMergePrivateRouteIntoShared(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	priv, joint := uuid.New(), uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"},
		{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	f.clock.Set(time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC))
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-05", 5, "19.99", finport.Booking{Name: "PAYPAL *NETFLIX"})...)
	f.refresh(t, A)
	f.clock.Set(t0)
	f.bk.add(monthlyBookings(A.UserID, joint, true, "2026-06-05", 6, "19.99", finport.Booking{Name: "NETFLIX.COM",
		MerchantKey: "netflix", MerchantName: "Netflix"})...)
	if res := f.refresh(t, A); res.Merged != 1 {
		t.Fatalf("merged %+v: %v", res, names(f.all(t, A)))
	}
	x := find(t, f.all(t, A), "Netflix", "")
	tax, active := TaxWerbungskosten, StatusActive
	if _, err := f.svc.Update(ctx, A, x.ID, Patch{Status: &active, TaxKind: &tax}); err != nil {
		t.Fatal(err)
	}
	if dt, _ := f.svc.Get(ctx, A, x.ID); len(dt.Charges) != 11 {
		t.Errorf("owner sees %d of 11 charges", len(dt.Charges))
	}
	if ts, _ := f.svc.TaxSubscriptions(ctx, A, 2026); len(ts) != 1 || ts[0].Charges != 11 || ts[0].Paid.StringFixed(2) != "219.89" {
		t.Errorf("tax lost private charges: %+v", ts)
	}
	if dt, _ := f.svc.Get(ctx, B, x.ID); len(dt.Charges) != 6 {
		t.Errorf("spouse sees %d charges, want the 6 shared", len(dt.Charges))
	}
	err := f.svc.db.InScope(ctx, A, func(tx pgx.Tx) error {
		cs, err := listHouseholdCharges(ctx, tx, x.ID)
		if err == nil && len(cs) != 6 {
			t.Errorf("household alerts read %d charges, want the 6 shared", len(cs))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Review: receipts from before the bank account was connected still count once the mail
// subscription is merged into the bank one; the months both show count once.
func TestMergeKeepsReceiptsBeforeBank(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	priv := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: priv, OwnerID: A.UserID, Name: "Girokonto"}}
	f.receipts(A.UserID, scope.Private, "Amazon Web Services", "2026-01-02", 11, "3.57")
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-06-02", 6, "3.57", finport.Booking{Name: "AWS EMEA"})...)
	if res := f.refresh(t, A); res.Merged != 1 {
		t.Fatalf("merged %+v: %v", res, names(f.all(t, A)))
	}
	x := find(t, f.all(t, A), "AWS EMEA", "")
	dt, _ := f.svc.Get(ctx, A, x.ID)
	bank, mail := 0, 0
	for _, c := range dt.Charges {
		if c.Source == "bank" {
			bank++
		} else {
			mail++
		}
	}
	if bank != 6 || mail != 5 {
		t.Errorf("charges: %d bank, %d mail; want 6 and the 5 months before the bank", bank, mail)
	}
}

// Review: words of a private subscription (notes, terms) never move into a bank subscription,
// which may become shared with its account; the spouse never reads them.
func TestMergeNotesStayPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	acc := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: acc, OwnerID: A.UserID, Name: "Girokonto"}}
	f.receipts(A.UserID, scope.Private, "Amazon Web Services", "2026-01-02", 11, "3.57")
	f.refresh(t, A)
	mail := find(t, f.all(t, A), "Amazon Web Services", "")
	notes := "secret mail note"
	if _, err := f.svc.Update(ctx, A, mail.ID, Patch{Notes: &notes}); err != nil {
		t.Fatal(err)
	}
	f.bk.add(monthlyBookings(A.UserID, acc, false, "2026-01-02", 11, "3.57", finport.Booking{Name: "AWS EMEA"})...)
	if res := f.refresh(t, A); res.Merged != 1 {
		t.Fatalf("merged %+v", res)
	}
	if x := find(t, f.all(t, A), "AWS EMEA", ""); x.Notes != "" {
		t.Fatalf("notes moved into the bank subscription: %q", x.Notes)
	}
	// The account is shared later.
	f.bk.accs[0].Shared = true
	for i := range f.bk.all {
		f.bk.all[i].Shared = true
	}
	f.refresh(t, A)
	for _, x := range f.all(t, B) {
		if strings.Contains(x.Notes, "secret") {
			t.Fatalf("spouse reads %q on %s", x.Notes, x.Name)
		}
	}
}
