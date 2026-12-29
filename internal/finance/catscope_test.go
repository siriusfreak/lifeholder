package finance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// setTx changes a booking's categorisation state directly (as the pipeline would have left it).
func (f *fixture) setTx(t *testing.T, s scope.Scope, id uuid.UUID, q string, args ...any) {
	t.Helper()
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE transactions SET `+q+` WHERE id = $1`, append([]any{id}, args...)...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) state(t *testing.T, s scope.Scope, id uuid.UUID) (cat, src string, review bool) {
	t.Helper()
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT COALESCE(category_key, ''), COALESCE(category_source, ''), needs_review
			FROM transactions WHERE id = $1`, id).Scan(&cat, &src, &review)
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestCategoryScope(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-10-01", "-50.00", "REWE Markt GmbH", "old"),
		raw("2026-11-02", "-10.00", "REWE Markt GmbH", "a"), raw("2026-11-03", "-20.00", "REWE Markt GmbH", "b"),
		raw("2026-11-04", "-30.00", "REWE Markt GmbH", "c"), raw("2026-11-05", "-40.00", "REWE Markt GmbH", "d"),
		raw("2026-11-06", "-7.00", "PayPal Europe S.a.r.l.", "PP.1 Einkauf bei Shop"))
	t5, t1, t2, t3, t4 := f.find(t, A, giro.ID, "-50.00"), f.find(t, A, giro.ID, "-10.00"), f.find(t, A, giro.ID, "-20.00"),
		f.find(t, A, giro.ID, "-30.00"), f.find(t, A, giro.ID, "-40.00")
	for _, x := range []Transaction{t1, t3, t5} {
		f.setTx(t, A, x.ID, `merchant_key = 'rewe', merchant_name = 'REWE', category_key = 'shopping', category_source = 'llm',
			category_confidence = 0.8, needs_review = false`)
	}
	f.setTx(t, A, t2.ID, `merchant_key = 'rewe', merchant_name = 'REWE', needs_review = true`)
	f.setTx(t, A, t4.ID, `merchant_key = 'rewe', merchant_name = 'REWE', category_key = 'housing', category_source = 'user'`)
	pp := f.find(t, A, giro.ID, "-7.00")
	f.setTx(t, A, pp.ID, `merchant_key = 'paypal', merchant_name = 'PayPal', needs_review = true`)
	// A matched checkpoint locks the October booking (§9.56).
	mustReconcile(t, NewReconcileService(f.svc, nil), A, ReconcileInput{AccountID: giro.ID, AsOf: rday("2026-10-01"),
		Statement: dd("-50.00")})

	p, err := f.svc.PreviewCategoryScope(ctx, A, t1.ID, "groceries", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Key == nil || p.Key.Field != FieldMerchant || p.Key.Value != "rewe" || p.Future != 1 || p.Retro != 2 || p.Locked != 1 ||
		p.Protected != 1 || p.Auto != 2 || p.NoAuto || p.ExistingRule != nil {
		t.Fatalf("preview = %+v key %+v", p, p.Key)
	}

	// Only this one: nothing learned, no rule, the others stay.
	r, err := f.svc.CategorizeScoped(ctx, A, t1.ID, ScopeInput{Category: "groceries", Scope: ScopeOne})
	if err != nil || r.Rule != nil || r.Applied != 0 || r.Transaction.CategoryKey != "groceries" {
		t.Fatalf("one = %+v %v", r, err)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM finance_merchants WHERE owner_id = lh_user_id()`); n != 0 {
		t.Fatalf("one learned %d merchants", n)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM finance_rules`); n != 0 {
		t.Fatalf("one made %d rules", n)
	}
	if cat, _, _ := f.state(t, A, t3.ID); cat != "shopping" {
		t.Fatalf("t3 changed by «one»: %s", cat)
	}

	// This merchant from now on: a rule, taking the review queue only.
	r, err = f.svc.CategorizeScoped(ctx, A, t3.ID, ScopeInput{Category: "groceries", Scope: ScopeMerchant})
	if err != nil || r.Rule == nil || r.Rule.Status != RuleActive || r.Applied != 1 {
		t.Fatalf("merchant = %+v %v", r, err)
	}
	if cat, src, rev := f.state(t, A, t2.ID); cat != "groceries" || src != "user_rule" || rev {
		t.Fatalf("queued t2 = %s %s %v", cat, src, rev)
	}
	if cat, _, _ := f.state(t, A, t5.ID); cat != "shopping" {
		t.Fatalf("t5 = %s", cat)
	}

	// Retroactive on a new booking: the same rule takes the new category, re-categorises what it
	// may (t2), never what a person set (t1, t3, t4) nor the locked October booking.
	f.ingest(t, A, giro, raw("2026-11-07", "-60.00", "REWE Markt GmbH", "e"))
	t6 := f.find(t, A, giro.ID, "-60.00")
	f.setTx(t, A, t6.ID, `merchant_key = 'rewe', merchant_name = 'REWE', category_key = 'shopping', category_source = 'llm'`)
	p, err = f.svc.PreviewCategoryScope(ctx, A, t6.ID, "groceries.supermarket", "")
	if err != nil || p.ExistingRule == nil || p.Retro != 1 || p.Locked != 1 {
		t.Fatalf("preview 2 = %+v %v", p, err)
	}
	r, err = f.svc.CategorizeScoped(ctx, A, t6.ID, ScopeInput{Category: "groceries.supermarket", Scope: ScopeRetroactive})
	if err != nil || r.Applied != 1 || r.Locked != 1 || r.Rule.CategoryKey != "groceries.supermarket" {
		t.Fatalf("retro = %+v %v", r, err)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM finance_rules`); n != 1 {
		t.Fatalf("%d rules, want the one updated", n)
	}
	for id, want := range map[uuid.UUID]string{t1.ID: "groceries", t2.ID: "groceries.supermarket", t3.ID: "groceries",
		t4.ID: "housing", t5.ID: "shopping"} {
		if cat, _, _ := f.state(t, A, id); cat != want {
			t.Errorf("%s = %s, want %s", id, cat, want)
		}
	}

	// A payment intermediary takes «one» only; the spouse cannot touch a private booking.
	if p, err := f.svc.PreviewCategoryScope(ctx, A, pp.ID, "shopping", ""); err != nil || p.Key == nil || !p.Key.Intermediary {
		t.Fatalf("intermediary preview = %+v %v", p, err)
	}
	if _, err := f.svc.CategorizeScoped(ctx, A, pp.ID, ScopeInput{Category: "shopping", Scope: ScopeMerchant}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("intermediary merchant scope: %v", err)
	}
	if _, err := f.svc.CategorizeScoped(ctx, f.hh.B, t1.ID, ScopeInput{Category: "shopping"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse on private booking: %v", err)
	}
	if _, err := f.svc.CategorizeScoped(ctx, A, t1.ID, ScopeInput{Category: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad category: %v", err)
	}
}

func TestNeverGuessAutomatically(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	ga := f.account(t, A, "DE89370400440532013000", scope.Private)
	gb := f.account(t, B, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, ga, raw("2026-11-02", "-10.00", "REWE Markt GmbH", "Kartenzahlung"))
	f.ingest(t, B, gb, raw("2026-11-02", "-10.00", "REWE Markt GmbH", "Kartenzahlung"))
	first := f.find(t, A, ga.ID, "-10.00")
	f.setTx(t, A, first.ID, `merchant_key = 'rewe', merchant_name = 'REWE'`)
	// Set it with a correction of «only this».
	no := true
	r, err := f.svc.CategorizeScoped(ctx, A, first.ID, ScopeInput{Category: "shopping", Scope: ScopeOne, NeverAuto: &no})
	if err != nil || !r.NoAuto {
		t.Fatalf("never auto = %+v %v", r, err)
	}
	list, err := f.svc.ListNoAuto(ctx, A)
	if err != nil || len(list) != 1 || list[0].Field != FieldMerchant || list[0].Value != "rewe" || list[0].Label != "REWE" {
		t.Fatalf("list = %+v %v", list, err)
	}
	if l, _ := f.svc.ListNoAuto(ctx, B); len(l) != 0 {
		t.Fatalf("spouse sees %+v", l)
	}
	// The next REWE booking is not guessed for A (the directory knows REWE); B's is.
	f.ingest(t, A, ga, raw("2026-11-09", "-11.00", "REWE Markt GmbH", "Kartenzahlung"))
	for _, s := range []scope.Scope{A, B} {
		if _, err := f.categorizer(nil, nil).Run(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	next := f.find(t, A, ga.ID, "-11.00")
	if cat, src, rev := f.state(t, A, next.ID); cat != "" || src != "" || !rev {
		t.Fatalf("A's next REWE = %q %q review %v", cat, src, rev)
	}
	if got := f.find(t, B, gb.ID, "-10.00"); got.CategoryKey == "" {
		t.Fatalf("B's REWE not categorised: %+v", got)
	}
	// A correction of such a merchant suggests no rule.
	if _, rule, err := f.svc.Categorize(ctx, A, next.ID, CategoryChange{Category: "groceries"}); err != nil || rule != nil {
		t.Fatalf("legacy correction = %+v %v", rule, err)
	}
	// A rule of the person still applies: it is their decision, not a guess.
	if _, err := f.svc.CreateRule(ctx, A, Rule{Field: FieldMerchant, Op: OpEquals, Value: "rewe", CategoryKey: "groceries",
		Visibility: scope.Private}); err != nil {
		t.Fatal(err)
	}
	f.ingest(t, A, ga, raw("2026-11-12", "-12.00", "REWE Markt GmbH", "Kartenzahlung"))
	if _, err := f.categorizer(nil, nil).Run(ctx, A); err != nil {
		t.Fatal(err)
	}
	if cat, src, _ := f.state(t, A, f.find(t, A, ga.ID, "-12.00").ID); cat != "groceries" || src != "user_rule" {
		t.Fatalf("with a rule = %s %s", cat, src)
	}
	// Removing it lets the categoriser guess again; adding by hand dedupes.
	e, err := f.svc.AddNoAuto(ctx, A, FieldMerchant, "REWE", "REWE")
	if err != nil || e.ID != list[0].ID {
		t.Fatalf("add again = %+v %v", e, err)
	}
	if err := f.svc.DeleteNoAuto(ctx, B, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse delete: %v", err)
	}
	if err := f.svc.DeleteNoAuto(ctx, A, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddNoAuto(ctx, A, "purpose", "x", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad field: %v", err)
	}
}

func TestNoAutoIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO finance_merchant_noauto (owner_id, household_id, visibility, field, value)
			VALUES ($1, $2, $3, 'merchant', 'rewe') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_merchant_noauto WHERE id = $1)`, id).Scan(&ok)
		return ok, err
	}, dbtest.PrivateOnly())
}

func TestImportPreview(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.kindAccount(t, A, "Musterbank Giro", "Musterbank", "DE02120300000000202051", KindChecking, scope.Private)
	// The bank API booked the REWE payment with another text, and the rent two days later.
	f.ingestFrom(t, A, giro, TxEnableBanking, raw("2026-11-18", "-54.12", "REWE", "Kartenzahlung REWE"),
		raw("2026-11-05", "-1240.00", "Hausverwaltung", "Miete"))
	in := ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)}
	p, err := f.svc.PreviewImport(ctx, A, in)
	if err != nil {
		t.Fatal(err)
	}
	if p.Account.New || p.Account.ID == nil || *p.Account.ID != giro.ID || p.Format != "csv:dkb" || p.Total != 3 {
		t.Fatalf("preview = %+v", p)
	}
	if p.Counts != (PreviewCounts{New: 2, OtherSource: 1, Possible: 1}) {
		t.Fatalf("counts = %+v", p.Counts)
	}
	rewe, rent := p.Rows[0], p.Rows[2]
	if rewe.Status != PreviewOtherSource || rewe.Match == nil || rewe.Match.Source != TxEnableBanking || rewe.Match.Reason != ReasonDayAmount {
		t.Fatalf("rewe = %+v %+v", rewe, rewe.Match)
	}
	if rent.Status != PreviewNew || rent.Possible == nil || rent.Possible.Reason != ReasonNearAmount {
		t.Fatalf("rent = %+v", rent)
	}
	// Nothing was stored.
	if n := f.countRows(t, A, `SELECT count(*) FROM transactions`); n != 2 {
		t.Fatalf("preview stored: %d", n)
	}
	// Commit, leaving the rent out as the person decided: the counts are the preview's.
	in.SkipRows = []int{2}
	im, created, err := f.svc.Import(ctx, A, in)
	if err != nil || !created || im.Imported != 1 || im.Duplicates != 1 {
		t.Fatalf("import = %+v %v", im, err)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM transactions WHERE amount = -1240 AND source = 'csv'`); n != 0 {
		t.Fatal("skipped row stored")
	}
	// The same file again: the earlier import, and every row known now.
	p, err = f.svc.PreviewImport(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)})
	if err != nil || p.Again == nil || p.Again.ID != im.ID {
		t.Fatalf("again = %+v %v", p.Again, err)
	}
	// The next month's export overlaps: stored rows are duplicates by their booking hash.
	p, err = f.svc.PreviewImport(ctx, A, ImportInput{Filename: "umsatz2.csv", Data: []byte(dkbCSVOverlap)})
	if err != nil || p.Counts.New != 2 || p.Counts.Duplicate != 1 || p.Counts.OtherSource != 1 || p.Rows[2].Match.Reason != ReasonHash {
		t.Fatalf("overlap = %+v %v", p.Counts, err)
	}
	im2, _, err := f.svc.Import(ctx, A, ImportInput{Filename: "umsatz2.csv", Data: []byte(dkbCSVOverlap)})
	if err != nil || im2.Imported != p.Counts.New || im2.Duplicates != p.Counts.Duplicate+p.Counts.OtherSource {
		t.Fatalf("import 2 = %+v, preview %+v", im2, p.Counts)
	}
	// The spouse cannot preview into A's account.
	if _, err := f.svc.PreviewImport(ctx, f.hh.B, ImportInput{Filename: "x.csv", Data: []byte(dkbCSV), AccountID: &giro.ID}); err == nil {
		t.Fatal("spouse previewed into A's account")
	}
}

func TestImportPreviewAmexAgainstConnectedCard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	data, err := os.ReadFile("testdata/amex_de_aktivitaet.csv")
	if err != nil {
		t.Fatal(err)
	}
	// The same card connected through the bank API (another account, another key).
	card := f.kindAccount(t, A, "American Express Gold", "American Express", "", KindCard, scope.Private)
	f.ingestFrom(t, A, card, TxEnableBanking, raw("2026-12-20", "-58.40", "MUSTERMARKT", ""), raw("2026-12-19", "-17.90", "BUCHHANDLUNG", ""),
		raw("2026-12-03", "-860.00", "BEISPIEL AIRLINES", ""), raw("2026-11-16", "2150.75", "PAYMENT", ""))
	p, err := f.svc.PreviewImport(ctx, A, ImportInput{Filename: "activity.csv", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Account.New || p.Account.Kind != KindCard || len(p.Cards) != 2 || p.Counts.New != 7 {
		t.Fatalf("preview = %+v", p)
	}
	if len(p.Overlaps) != 1 || p.Overlaps[0].AccountID != card.ID || p.Overlaps[0].Matches != 4 {
		t.Fatalf("overlaps = %+v", p.Overlaps)
	}
	// Into the connected card instead: the four are the bank's bookings, three are new.
	p, err = f.svc.PreviewImport(ctx, A, ImportInput{Filename: "activity.csv", Data: data, AccountID: &card.ID})
	if err != nil || p.Counts.New != 3 || p.Counts.OtherSource != 4 || len(p.Overlaps) != 0 {
		t.Fatalf("into card = %+v %v", p.Counts, err)
	}
	im, _, err := f.svc.Import(ctx, A, ImportInput{Filename: "activity.csv", Data: data, AccountID: &card.ID})
	if err != nil || im.Imported != 3 || im.Duplicates != 4 {
		t.Fatalf("import = %+v %v", im, err)
	}
}

func TestAmexSupplementaryCardOneAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	data, err := os.ReadFile("testdata/amex_de_aktivitaet.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Import(ctx, A, ImportInput{Filename: "activity.csv", Data: data}); err != nil {
		t.Fatal(err)
	}
	// The next download starts with the supplementary card's row.
	next := "Datum,Beschreibung,Karteninhaber,Konto #,Betrag,Weitere Details,Erscheint auf Ihrer Abrechnung als,Adresse,Stadt,PLZ,Land,Betreff\n" +
		"05/01/2027,DM DROGERIE,ERIKA MUSTERMANN,-20002,\"12,35\",,DM,,,,,'AT270050001000010000001'\n" +
		"04/01/2027,REWE,MAX MUSTERMANN,-10001,\"8,10\",,REWE,,,,,'AT270040001000010000002'\n"
	p, err := f.svc.PreviewImport(ctx, A, ImportInput{Filename: "activity2.csv", Data: []byte(next)})
	if err != nil || p.Account.New {
		t.Fatalf("preview = %+v %v", p.Account, err)
	}
	if _, _, err := f.svc.Import(ctx, A, ImportInput{Filename: "activity2.csv", Data: []byte(next)}); err != nil {
		t.Fatal(err)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM accounts`); n != 1 {
		t.Fatalf("%d accounts", n)
	}
}

func TestImportPreviewPayPalPairs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.kindAccount(t, A, "Giro", "Musterbank", "DE02120300000000202051", KindChecking, scope.Private)
	f.ingestFrom(t, A, giro, TxEnableBanking, raw("2026-11-04", "-89.00", "PayPal Europe S.a.r.l. et Cie S.C.A",
		"1AA11111AA1111111 PP.4711.PP . Musikhaus Thomann GmbH, Ihr Einkauf bei Musikhaus Thomann GmbH"))
	data, err := os.ReadFile("testdata/paypal_aktivitaeten.csv")
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.PreviewImport(ctx, A, ImportInput{Filename: "Download.CSV", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Account.New || p.Account.Kind != KindWallet || p.Counts.New != 4 || p.Counts.Pairs != 1 {
		t.Fatalf("preview = %+v %+v", p.Account, p.Counts)
	}
	if fund := p.Rows[1]; fund.Pair == nil || fund.Pair.Reason != ReasonPairTransfer || fund.Pair.AccountName != "Giro" {
		t.Fatalf("funding = %+v", fund)
	}
	if len(p.Overlaps) != 0 {
		t.Fatalf("pairs counted as overlap: %+v", p.Overlaps)
	}
}

func TestImportPreviewHTTP(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	giro := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-02", "-10.00", "REWE Markt GmbH", "a"))
	tx := f.find(t, A, giro.ID, "-10.00")
	f.setTx(t, A, tx.ID, `merchant_key = 'rewe', merchant_name = 'REWE'`)
	srv := NewServer(f.svc, nil, f.clock.Now)
	srv.scopes, srv.previews = f.svc, f.svc
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(A)}, srv, discard)

	form := func(fields map[string]string) (string, []byte) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("file", "umsatz.csv")
		_, _ = fw.Write([]byte(dkbCSV))
		_ = mw.Close()
		return mw.FormDataContentType(), body.Bytes()
	}
	ct, body := form(nil)
	rec := do(t, mux, "POST", "/api/finance/imports/preview", ct, body)
	if rec.Code != 200 {
		t.Fatalf("preview %d %s", rec.Code, rec.Body)
	}
	var p struct {
		Account struct {
			New bool `json:"new"`
		} `json:"account"`
		Counts map[string]int `json:"counts"`
		Rows   []struct {
			Index  int    `json:"index"`
			Status string `json:"status"`
		} `json:"rows"`
		Overlaps []any `json:"overlaps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Account.New || p.Counts["new"] != 3 || len(p.Rows) != 3 ||
		p.Overlaps == nil {
		t.Fatalf("body %s", rec.Body)
	}
	ct, body = form(map[string]string{"skip_rows": "0, 2"})
	rec = do(t, mux, "POST", "/api/finance/imports", ct, body)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"imported":1`) {
		t.Fatalf("import %d %s", rec.Code, rec.Body)
	}
	ct, body = form(map[string]string{"skip_rows": "x"})
	if rec = do(t, mux, "POST", "/api/finance/imports/preview", ct, body); rec.Code != 400 {
		t.Fatalf("bad skip_rows %d", rec.Code)
	}

	rec = do(t, mux, "POST", "/api/finance/transactions/"+tx.ID.String()+"/category-scope/preview", "application/json",
		[]byte(`{"category":"groceries"}`))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"key":{"field":"merchant"`) {
		t.Fatalf("scope preview %d %s", rec.Code, rec.Body)
	}
	rec = do(t, mux, "POST", "/api/finance/transactions/"+tx.ID.String()+"/category-scope", "application/json",
		[]byte(`{"category":"groceries","scope":"merchant","never_auto":true}`))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"no_auto":true`) || !strings.Contains(rec.Body.String(), `"rule":{`) {
		t.Fatalf("scoped %d %s", rec.Code, rec.Body)
	}
	rec = do(t, mux, "GET", "/api/finance/merchant-noauto", "", nil)
	var list []struct {
		ID string `json:"id"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 1 {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	if rec = do(t, mux, "DELETE", "/api/finance/merchant-noauto/"+list[0].ID, "", nil); rec.Code != 204 {
		t.Fatalf("delete %d %s", rec.Code, rec.Body)
	}
	rec = do(t, mux, "POST", "/api/finance/merchant-noauto", "application/json", []byte(`{"field":"counterparty","value":"Anna B"}`))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"value":"Anna B"`) {
		t.Fatalf("add %d %s", rec.Code, rec.Body)
	}
	rec = do(t, mux, "POST", "/api/finance/transactions/"+tx.ID.String()+"/category-scope", "application/json",
		[]byte(`{"category":"groceries","scope":"everything"}`))
	if rec.Code != 400 {
		t.Fatalf("bad scope %d", rec.Code)
	}
}
