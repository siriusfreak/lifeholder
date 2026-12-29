package server

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type historyRun struct {
	RunID     string   `json:"run_id"`
	ActorKind string   `json:"actor_kind"`
	Label     string   `json:"label"`
	Rows      int      `json:"rows"`
	Inserts   int      `json:"inserts"`
	Updates   int      `json:"updates"`
	Tables    []string `json:"tables"`
}

type historyChange struct {
	Op        string  `json:"op"`
	ActorKind string  `json:"actor_kind"`
	RunID     *string `json:"run_id"`
	RunLabel  string  `json:"run_label"`
	Fields    []struct {
		Column string `json:"column"`
		Old    any    `json:"old"`
		New    any    `json:"new"`
	} `json:"fields"`
}

// TestEndToEndHistory runs the change history (§9.55) through the composed binary: a statement
// upload is one import run; a category set by hand is the person's run with its route as label and
// can be reverted; the spouse sees none of the private account's history.
func TestEndToEndHistory(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)

	var imp struct {
		Imported int `json:"imported"`
	}
	alice.upload("/api/finance/imports", "privat.xml", e2eStatement("DE02120300000000202051", "H-1", [][4]string{
		{"2026-11-02", "-23.45", "Apotheke am Markt", "Rezept 4711"},
		{"2026-11-03", "-54.10", "REWE Markt", "Einkauf"},
		{"2026-11-04", "-9.99", "Netflix", "Abo"},
	}), map[string]string{"visibility": "private"}, 201, &imp)
	if imp.Imported != 3 {
		t.Fatalf("imported %d", imp.Imported)
	}
	var runs struct {
		Items []historyRun `json:"items"`
	}
	alice.json("GET", "/api/history/runs?actor=import", nil, "", 200, &runs)
	if len(runs.Items) != 1 || runs.Items[0].Inserts != 3 || runs.Items[0].Label != "POST /api/finance/imports" {
		t.Fatalf("import runs = %+v", runs.Items)
	}

	var txs struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	alice.json("GET", "/api/finance/transactions", nil, "", 200, &txs)
	if len(txs.Items) != 3 {
		t.Fatalf("transactions = %+v", txs)
	}
	id := txs.Items[0].ID
	var before struct {
		CategoryKey *string `json:"category_key"`
	}
	alice.json("GET", "/api/finance/transactions/"+id, nil, "", 200, &before)
	alice.json("PATCH", "/api/finance/transactions/"+id, strings.NewReader(`{"category":"groceries.bakery"}`),
		"application/json", 200, nil)

	var hist struct {
		Items []historyChange `json:"items"`
	}
	alice.json("GET", "/api/history/transactions/"+id, nil, "", 200, &hist)
	if len(hist.Items) < 2 || hist.Items[len(hist.Items)-1].Op != "insert" || hist.Items[len(hist.Items)-1].ActorKind != "import" {
		t.Fatalf("history = %+v", hist.Items)
	}
	last := hist.Items[0]
	if last.ActorKind != "user" || last.RunLabel != "PATCH /api/finance/transactions/{id}" || last.RunID == nil {
		t.Fatalf("hand change = %+v", last)
	}
	found := false
	for _, f := range last.Fields {
		if f.Column == "category_key" && f.New == "groceries.bakery" {
			found = true
		}
	}
	if !found {
		t.Fatalf("fields = %+v", last.Fields)
	}

	var bobHist struct {
		Items []historyChange `json:"items"`
	}
	bob.json("GET", "/api/history/transactions/"+id, nil, "", 200, &bobHist)
	bob.json("GET", "/api/history/runs", nil, "", 200, &runs)
	if len(bobHist.Items) != 0 || len(runs.Items) != 0 {
		t.Fatalf("the spouse sees the private history: %+v %+v", bobHist.Items, runs.Items)
	}
	bob.json("POST", "/api/history/runs/"+*last.RunID+"/revert", nil, "", 404, nil)

	var res struct {
		Reverted  int   `json:"reverted"`
		Conflicts []any `json:"conflicts"`
	}
	alice.json("POST", "/api/history/runs/"+*last.RunID+"/revert", nil, "", 200, &res)
	if res.Reverted != 1 || len(res.Conflicts) != 0 {
		t.Fatalf("revert = %+v", res)
	}
	var after struct {
		CategoryKey *string `json:"category_key"`
	}
	alice.json("GET", "/api/finance/transactions/"+id, nil, "", 200, &after)
	if fmt.Sprint(after.CategoryKey) != fmt.Sprint(before.CategoryKey) &&
		(after.CategoryKey == nil || before.CategoryKey == nil || *after.CategoryKey != *before.CategoryKey) {
		t.Fatalf("category after revert = %v, before = %v", after.CategoryKey, before.CategoryKey)
	}
}

// TestHistoryImportOverhead measures what the history triggers cost the real statement import
// (HTTP upload → parse → ingest → merchant names, per booking an insert and updates) — acceptance
// §9.55: under 10 %. Timing-sensitive, so it runs only with LIFEHOLDER_HISTORY_BENCH=1.
func TestHistoryImportOverhead(t *testing.T) {
	if os.Getenv("LIFEHOLDER_HISTORY_BENCH") == "" {
		t.Skip("set LIFEHOLDER_HISTORY_BENCH=1 to measure the trigger overhead")
	}
	e := newE2E(t)
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)

	super, _ := url.Parse(e.db.AppDSN)
	base, _ := url.Parse(os.Getenv("LIFEHOLDER_TEST_DATABASE_URL"))
	super.User = base.User
	admin, err := pgx.Connect(e.ctx, super.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(e.ctx) }()
	toggle := func(on bool) {
		verb := "DISABLE"
		if on {
			verb = "ENABLE"
		}
		for _, tr := range []string{"transactions_history_ins", "transactions_history_upd", "transactions_history_del"} {
			if _, err := admin.Exec(e.ctx, `ALTER TABLE transactions `+verb+` TRIGGER `+tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	const n = 500
	seq := 0
	upload := func() time.Duration {
		seq++
		rows := make([][4]string, n)
		for i := range rows {
			rows[i] = [4]string{fmt.Sprintf("2026-%02d-%02d", 1+i%11, 1+i%28), fmt.Sprintf("-%d.%02d", 1+i%90, i%100),
				fmt.Sprintf("Händler %d", i%40), fmt.Sprintf("Kartenzahlung %d", i)}
		}
		iban := fmt.Sprintf("DE%02d1203000000%08d", seq%100, seq)
		start := time.Now()
		alice.upload("/api/finance/imports", fmt.Sprintf("s%d.xml", seq), e2eStatement(iban, fmt.Sprintf("B-%d", seq), rows),
			map[string]string{"visibility": "private"}, 201, nil)
		return time.Since(start)
	}
	upload() // warm up
	// Pairs off/on, the median of their ratios: the machine running the tests is rarely idle.
	var ratios []float64
	var on, off time.Duration
	for range 7 {
		toggle(false)
		o := upload()
		toggle(true)
		w := upload()
		off, on = off+o, on+w
		ratios = append(ratios, float64(w)/float64(o))
	}
	slices.Sort(ratios)
	overhead := (ratios[len(ratios)/2] - 1) * 100
	t.Logf("statement import of %d bookings ×7: triggers off %v, on %v, median overhead %.1f %%", n, off, on, overhead)
	if overhead > 10 {
		t.Errorf("trigger overhead %.1f %% > 10 %%", overhead)
	}
}
