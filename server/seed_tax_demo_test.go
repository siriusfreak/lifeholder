//go:build dev

package server

import (
	"bytes"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	taxinsurancev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	taxpurchasesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/internal/payroll"
)

// TestSeedTaxDemo runs the dev seed on a fresh database and then the composed app over it: the
// automated part of the live check of spec §13.1 (go test -tags dev; needs the test database).
func TestSeedTaxDemo(t *testing.T) {
	e := newE2E(t, "TAX_CLASSIFY_ENABLED", "true")
	env := map[string]string{
		"DATABASE_URL": e.db.AppDSN, "MIGRATE_DATABASE_URL": e.db.OwnerDSN, "SYSTEM_DATABASE_URL": e.db.SystemDSN,
		"PUBLIC_ORIGIN": e2eOrigin, "OIDC_ISSUER": e.idp.srv.URL, "OIDC_JWKS_URL": e.idp.srv.URL + "/certs",
		"HOUSEHOLD_MEMBERS": "anna@example.test,boris@example.test", "SEAL_KEYS": "k1:" + strings.Repeat("A", 43) + "=",
		"SEAL_ACTIVE_KEY": "k1", "BLOB_BACKEND": "memory", "LOG_LEVEL": "warn", "LLM_FAKE": "true",
	}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	if err := seedTaxDemo(e.ctx, []string{"--backfill"}, getenv, &out); err != nil {
		t.Fatalf("seed: %v\n%s", err, out.String())
	}
	if err := seedTaxDemo(e.ctx, nil, getenv, &out); err == nil || !strings.Contains(err.Error(), "--reset") {
		t.Fatalf("a second seed without --reset = %v", err)
	}
	if err := seedTaxDemo(e.ctx, []string{"--reset", "--backfill"}, getenv, &out); err != nil {
		t.Fatalf("reseed: %v\n%s", err, out.String())
	}
	// The certificates are no old reading for the payroll reparse to take back (it cannot read the
	// demo text and would leave them for review: no KV/PV, no absorbed Höchstbetrag in the e2e).
	super, _ := url.Parse(e.db.AppDSN)
	base, _ := url.Parse(os.Getenv("LIFEHOLDER_TEST_DATABASE_URL"))
	super.User = base.User
	admin, err := pgx.Connect(e.ctx, super.String())
	if err != nil {
		t.Fatal(err)
	}
	var certs, stale int
	err = admin.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE parser_version < $1 OR review IS NOT NULL)
		FROM wage_certificates WHERE provider = $2`, payroll.ParserVersion, seedProvider).Scan(&certs, &stale)
	_ = admin.Close(e.ctx)
	if err != nil || certs != 2 || stale != 0 {
		t.Fatalf("seeded certificates = %d, %d stale or for review (%v)", certs, stale, err)
	}
	env["KUBERNETES_SERVICE_HOST"] = "10.0.0.1"
	if err := seedTaxDemo(e.ctx, nil, getenv, &out); err == nil || !strings.Contains(err.Error(), "Kubernetes") {
		t.Fatalf("inside Kubernetes = %v", err)
	}

	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	boris := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	var me struct {
		ID string `json:"id"`
	}
	anna.json("GET", "/api/identity/me", nil, "", 200, &me)
	boris.json("GET", "/api/identity/me", nil, "", 200, nil)

	purchases := func(c client, year string) taxPurchasesJSON {
		var p taxPurchasesJSON
		c.taxRPC(taxpurchasesv1connect.PurchaseServiceListTaxPurchasesProcedure, &taxpurchasesv1.ListTaxPurchasesRequest{},
			&taxpurchasesv1.ListTaxPurchasesResponse{}, "", map[string]any{"year": year, "decision": "all", "include_none": true},
			200, "overview", &p)
		return p
	}
	// What the view lists by default: no groceries, private things or subscription parts.
	listed := func(c client, year string) taxPurchasesJSON {
		var p taxPurchasesJSON
		c.taxRPC(taxpurchasesv1connect.PurchaseServiceListTaxPurchasesProcedure, &taxpurchasesv1.ListTaxPurchasesRequest{},
			&taxpurchasesv1.ListTaxPurchasesResponse{}, "", map[string]any{"year": year, "decision": "all"}, 200, "overview", &p)
		return p
	}
	var p25 taxPurchasesJSON
	waitFor(t, "Anna's 2025 register classified", func() bool {
		p25 = purchases(anna, "2025")
		l, ok := p25.line("Apple MacBook")
		k, ok2 := p25.line("Logitech MX Keys")
		return ok && ok2 && l.Category != "unclassified" && k.Category != "unclassified"
	})
	for _, g := range p25.Groups {
		for _, l := range g.Lines {
			t.Logf("2025 %-18s %-40.40s %-16s %-10s %8s %v", l.Merchant, l.Description, l.Category, l.Decision, l.Deductible, l.Flags)
		}
	}
	mustLine := func(p taxPurchasesJSON, prefix string) taxLineJSON {
		t.Helper()
		l, ok := p.line(prefix)
		if !ok {
			t.Fatalf("no line %q", prefix)
		}
		return l
	}
	absent := func(p taxPurchasesJSON, prefix, why string) {
		t.Helper()
		if l, ok := p.line(prefix); ok {
			t.Errorf("%s: line %+v", why, l)
		}
	}
	if l := mustLine(p25, "Apple MacBook"); l.Category != "wk.arbeitsmittel" || l.Deductible != "649.50" {
		t.Errorf("MacBook = %+v (want one_year at 50 %%: 649.50)", l)
	}
	if l := mustLine(p25, "Dell 27 Monitor"); l.Category != "wk.arbeitsmittel" {
		t.Errorf("monitor = %+v", l)
	}
	if l := mustLine(p25, "Bio Kaffee"); l.Category != "none" {
		t.Errorf("coffee = %+v", l)
	}
	if l := mustLine(p25, "MARKUS Bürostuhl"); l.Category != "wk.arbeitsmittel" || l.Deductible != "30.51" {
		t.Errorf("chair = %+v (want AfA 13 years, 30.51 in 2025)", l)
	}
	if l := mustLine(p25, "Udemy Kurs"); !strings.Contains(strings.Join(l.Flags, ","), "needs_fx") {
		t.Errorf("Udemy = %+v", l)
	}
	if l := mustLine(p25, "Arbeitskosten Malerarbeiten"); l.Category != "35a.handwerker" || deref(l.Labour) != "600.00" {
		t.Errorf("painter = %+v labour %s", l, deref(l.Labour))
	}
	absent(p25, "Logitech Brio", "the webcam was delivered in 2026")
	l25 := listed(anna, "2025")
	absent(l25, "Bio Kaffee", "coffee is none")
	absent(l25, "JBL Bluetooth", "the refunded order")
	absent(l25, "Lebensmittel", "REWE")
	absent(l25, "MagentaZuhause", "Telekom invoices belong to the subscription")
	absent(l25, "Privathaftpflicht", "insurer mail is no purchase")
	for _, g := range p25.Groups {
		for _, l := range g.Lines {
			if strings.Contains(strings.ToLower(l.Merchant), "klarna") {
				t.Errorf("the Klarna settlement is listed: %+v", l)
			}
		}
	}
	p26 := purchases(anna, "2026")
	if l := mustLine(p26, "Logitech Brio"); !strings.Contains(strings.Join(l.Flags, ","), "year_boundary") {
		t.Errorf("webcam 2026 = %+v", l)
	}

	// Boris: only his hosting lines, nothing of Anna's mail.
	var pb taxPurchasesJSON
	waitFor(t, "Boris's register", func() bool {
		pb = listed(boris, "2025")
		_, ok := pb.line("DigitalOcean Cloud")
		return ok
	})
	for _, g := range pb.Groups {
		for _, l := range g.Lines {
			if !strings.Contains(strings.ToLower(l.Merchant), "digitalocean") {
				t.Errorf("Boris sees a non-hosting line: %+v", l)
			}
		}
	}

	// Insurances as Anna: the liability insurer by its certificate, the legal and the car insurance
	// waiting for a split, the Kasse through payroll, no TK Maxx; GKV wages use up the pooled cap.
	var ins struct {
		Insurances []struct {
			Name    string   `json:"name"`
			Insurer string   `json:"insurer"`
			Type    string   `json:"ins_type"`
			Kz      string   `json:"kz"`
			Pool    string   `json:"pool"`
			Missing []string `json:"missing"`
			Effect  *string  `json:"effect_eur"`
			Year    struct {
				Paid   *string `json:"paid_eur"`
				Source *string `json:"amount_source"`
			} `json:"year"`
			Deductible string `json:"deductible_eur"`
		} `json:"insurances"`
		Vorsorge struct {
			Absorbed bool   `json:"absorbed"`
			Cap      string `json:"cap_eur"`
		} `json:"vorsorge"`
	}
	y2025 := map[string]any{"year": 2025}
	anna.taxRPC(taxv1connect.TaxServiceEvaluateTaxYearProcedure, &taxv1.EvaluateTaxYearRequest{}, &taxv1.EvaluateTaxYearResponse{},
		"", y2025, 200, "", nil)
	waitFor(t, "the insurance register", func() bool {
		anna.taxRPC(taxinsurancev1connect.InsuranceServiceListTaxInsurancesProcedure, &taxinsurancev1.ListTaxInsurancesRequest{},
			&taxinsurancev1.ListTaxInsurancesResponse{}, "", y2025, 200, "overview", &ins)
		return len(ins.Insurances) >= 4
	})
	byInsurer := map[string]int{}
	for i, v := range ins.Insurances {
		t.Logf("insurance %-30s %-18s %-12s kz=%s pool=%s missing=%v deductible=%s effect=%v source=%v",
			v.Insurer, v.Type, v.Name, v.Kz, v.Pool, v.Missing, v.Deductible, deref(v.Effect), deref(v.Year.Source))
		byInsurer[strings.ToLower(v.Insurer)] = i
		if strings.Contains(strings.ToLower(v.Insurer), "maxx") {
			t.Errorf("TK Maxx became an insurance")
		}
		if v.Effect != nil && *v.Effect != "0" && *v.Effect != "0.00" {
			t.Errorf("%s: effect %s, want 0 (the cap is absorbed)", v.Insurer, *v.Effect)
		}
	}
	if !ins.Vorsorge.Absorbed {
		t.Errorf("vorsorge = %+v, want absorbed", ins.Vorsorge)
	}
	find := func(sub string) (int, bool) {
		for k, i := range byInsurer {
			if strings.Contains(k, sub) {
				return i, true
			}
		}
		return 0, false
	}
	if i, ok := find("muster versicherung"); !ok || ins.Insurances[i].Kz != "502" || ins.Insurances[i].Deductible != "66.00" {
		t.Errorf("Haftpflicht: ok=%v", ok)
	}
	if i, ok := find("rechtsschutz"); !ok || !strings.Contains(strings.Join(ins.Insurances[i].Missing, ","), "rechtsschutz_split") {
		t.Errorf("Rechtsschutz: ok=%v", ok)
	}
	if i, ok := find("autoversicherung"); !ok || !strings.Contains(strings.Join(ins.Insurances[i].Missing, ","), "kfz_split") {
		t.Errorf("Kfz: ok=%v", ok)
	}
	if i, ok := find("bkk"); !ok || ins.Insurances[i].Pool != "payroll" {
		t.Errorf("BKK: ok=%v", ok)
	}
}
