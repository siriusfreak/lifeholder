package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	taxinsurancev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	taxpurchasesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type taxLineJSON struct {
	ID          string   `json:"id"`
	Merchant    string   `json:"merchant"`
	Description string   `json:"description"`
	Category    string   `json:"category"`
	Subcategory *string  `json:"subcategory"`
	Classifier  *string  `json:"classifier"`
	Decision    string   `json:"decision"`
	Deductible  string   `json:"deductible_this_year_eur"`
	Labour      *string  `json:"labour_eur"`
	TaxYear     int      `json:"tax_year"`
	ItemID      *string  `json:"item_id"`
	ItemStatus  *string  `json:"item_status"`
	Flags       []string `json:"flags"`
	Evidence    []struct {
		SubjectKind string `json:"subject_kind"`
		Role        string `json:"role"`
		Hidden      bool   `json:"hidden"`
	} `json:"evidence"`
}

type taxPurchasesJSON struct {
	Groups []struct {
		Category string        `json:"category"`
		Lines    []taxLineJSON `json:"lines"`
	} `json:"groups"`
	Backfill struct {
		State string `json:"state"`
	} `json:"backfill"`
}

func (p taxPurchasesJSON) line(prefix string) (taxLineJSON, bool) {
	for _, g := range p.Groups {
		for _, l := range g.Lines {
			if strings.HasPrefix(l.Description, prefix) {
				return l, true
			}
		}
	}
	return taxLineJSON{}, false
}

func (p taxPurchasesJSON) count() int {
	n := 0
	for _, g := range p.Groups {
		n += len(g.Lines)
	}
	return n
}

// e2eStatement renders several bookings of one account as a camt.053 file (amount < 0 = debit).
func e2eStatement(iban, ref string, rows [][4]string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02"><BkToCstmrStmt><GrpHdr><MsgId>` + ref + `</MsgId></GrpHdr>
<Stmt><Id>` + ref + `</Id><Acct><Id><IBAN>` + iban + `</IBAN></Id><Ccy>EUR</Ccy></Acct>`)
	for i, r := range rows { // date, amount, name, purpose
		ind, party := "DBIT", "Cdtr"
		if !strings.HasPrefix(r[1], "-") {
			ind, party = "CRDT", "Dbtr"
		}
		fmt.Fprintf(&b, `<Ntry><Amt Ccy="EUR">%s</Amt><CdtDbtInd>%s</CdtDbtInd><Sts>BOOK</Sts><BookgDt><Dt>%s</Dt></BookgDt>
<AcctSvcrRef>%s-%d</AcctSvcrRef><NtryDtls><TxDtls><RltdPties><%s><Nm>%s</Nm></%s></RltdPties><RmtInf><Ustrd>%s</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>
`, strings.TrimPrefix(r[1], "-"), ind, r[0], ref, i, party, r[2], party, r[3])
	}
	b.WriteString(`</Stmt></BkToCstmrStmt></Document>`)
	return []byte(b.String())
}

// TestEndToEndTaxPurchases runs the purchase and insurance registers in the composed binary (spec
// §12.4): a mail order matched to a booking → backfill → refresh → classify (fake LLM) → evaluate →
// suggested item → accept at 50 % → Anlage N Arbeitsmittel; a later order's mail event queues the
// owner's refresh, which classifies it incrementally; the spouse sees none of it. Insurance path: a
// vorsorge subscription plus its bookings → one policy, R036 and R037.
func TestEndToEndTaxPurchases(t *testing.T) {
	e := newE2E(t, "TAX_CLASSIFY_ENABLED", "true")
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	var me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)
	as := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}
	ctx := e.ctx

	// A's private giro: the MacBook, the keyboard and twelve liability insurance premiums.
	rows := [][4]string{
		{"2025-03-12", "-1299.00", "AMAZON PAYMENTS EUROPE", "AMZN Mktp DE 302-1111111-1111111"},
		{"2025-05-04", "-119.00", "AMAZON PAYMENTS EUROPE", "AMZN Mktp DE 302-5555555-5555555"},
	}
	for m := 1; m <= 12; m++ {
		rows = append(rows, [4]string{fmt.Sprintf("2025-%02d-01", m), "-5.50", "Muster Versicherung AG",
			fmt.Sprintf("Privathaftpflichtversicherung Beitrag %02d/2025", m)})
	}
	alice.upload("/api/finance/imports", "giro.xml", e2eStatement("DE02120300000000202051", "A-2025", rows),
		map[string]string{"visibility": "private"}, 201, nil)
	txID := func(purpose string) string {
		var id uuid.UUID
		if err := e.db.InScope(ctx, as, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT id FROM transactions WHERE purpose = $1`, purpose).Scan(&id)
		}); err != nil {
			t.Fatalf("booking %q: %v", purpose, err)
		}
		return id.String()
	}

	// insertOrder stores an order as mail's extractor does and publishes its event.
	insertOrder := func(ref, on, desc, amount string) string {
		var id uuid.UUID
		items, _ := json.Marshal([]map[string]any{{"desc": desc, "qty": 1, "amount": amount}})
		if err := e.db.InScope(ctx, as, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, kind, merchant, total, currency,
					occurred_on, order_ref, items) VALUES ($1, $2, 'order', 'Amazon', $3, 'EUR', $4, $5, $6) RETURNING id`,
				as.UserID, as.HouseholdID, amount, on, ref, items).Scan(&id); err != nil {
				return err
			}
			return e.app.publisher.Publish(ctx, tx, events.Event{Kind: "mail.order_extracted", SubjectKind: "mail_extraction",
				SubjectID: id, OwnerID: as.UserID, HouseholdID: as.HouseholdID, Visibility: scope.Private, Origin: "ingest"})
		}); err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	macbook := insertOrder("302-1111111-1111111", "2025-03-10", "Apple MacBook Air 13 M4", "1299.00")
	alice.json("POST", "/api/finance/receipts/"+macbook+"/match",
		strings.NewReader(`{"transaction_ids":["`+txID("AMZN Mktp DE 302-1111111-1111111")+`"]}`), "application/json", 200, nil)

	// The insurance: a subscription A marked vorsorge, charged by the twelve premiums.
	if err := e.db.InScope(ctx, as, func(tx pgx.Tx) error {
		var sub uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, status, origin, detect_key, name, merchant,
				category, amount, cadence, tax_kind) VALUES ($1, $2, 'active', 'bank', 'm:muster-versicherung', 'Muster Haftpflicht',
				'Muster Versicherung AG', 'insurance', 5.50, 'monthly', 'vorsorge') RETURNING id`, as.UserID, as.HouseholdID).Scan(&sub); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO subscription_charges (owner_id, household_id, subscription_id, source, transaction_id,
				charged_on, amount)
			SELECT $1, $2, $3, 'bank', id, booking_date, abs(amount) FROM transactions WHERE purpose LIKE 'Privathaftpflicht%'`,
			as.UserID, as.HouseholdID, sub)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Backfill: an estimate, a refusal without confirm, then the run.
	var est struct {
		Sources struct {
			Mail         int `json:"mail"`
			Transactions int `json:"transactions"`
		} `json:"sources"`
		ClassifyEnabled bool `json:"classify_enabled"`
	}
	y2025 := map[string]any{"year": 2025}
	alice.taxRPC(taxpurchasesv1connect.PurchaseServiceGetTaxPurchaseBackfillProcedure, &taxpurchasesv1.GetTaxPurchaseBackfillRequest{},
		&taxpurchasesv1.GetTaxPurchaseBackfillResponse{}, "", y2025, 200, "estimate", &est)
	if est.Sources.Mail == 0 || est.Sources.Transactions == 0 || !est.ClassifyEnabled {
		t.Fatalf("estimate = %+v", est)
	}
	alice.taxRPC(taxpurchasesv1connect.PurchaseServiceStartTaxPurchaseBackfillProcedure, &taxpurchasesv1.StartTaxPurchaseBackfillRequest{},
		&taxpurchasesv1.StartTaxPurchaseBackfillResponse{}, `{"confirm":false}`, y2025, 400, "", nil)
	alice.taxRPC(taxpurchasesv1connect.PurchaseServiceStartTaxPurchaseBackfillProcedure, &taxpurchasesv1.StartTaxPurchaseBackfillRequest{},
		&taxpurchasesv1.StartTaxPurchaseBackfillResponse{}, `{"confirm":true}`, y2025, 200, "", nil)

	var list taxPurchasesJSON
	purchases := func(c client) taxPurchasesJSON {
		var out taxPurchasesJSON
		c.taxRPC(taxpurchasesv1connect.PurchaseServiceListTaxPurchasesProcedure, &taxpurchasesv1.ListTaxPurchasesRequest{},
			&taxpurchasesv1.ListTaxPurchasesResponse{}, "", map[string]any{"year": 2025, "decision": "all", "include_none": true},
			200, "overview", &out)
		return out
	}
	waitFor(t, "the MacBook line classified", func() bool {
		list = purchases(alice)
		l, ok := list.line("Apple MacBook")
		return ok && l.Category == "wk.arbeitsmittel"
	})
	mac, _ := list.line("Apple MacBook")
	if mac.Classifier == nil || !strings.HasPrefix(*mac.Classifier, "llm:") || mac.TaxYear != 2025 {
		t.Fatalf("MacBook line = %+v", mac)
	}
	roles := map[string]bool{}
	for _, ev := range mac.Evidence {
		roles[ev.Role] = true
	}
	if !roles["order"] || !roles["payment"] {
		t.Errorf("MacBook evidence roles = %+v", mac.Evidence)
	}
	if n := list.count(); n != 1 {
		t.Errorf("register has %d lines, want only the MacBook (the insurer's premiums are no purchase): %+v", n, list)
	}

	// taxJobsIdle waits until no tax job is due (the classification queues A's evaluation in the
	// transaction that stores the category): an evaluation started beside a running one is
	// superseded by the later start and leaves its writes to it (§9.88), so a read right after
	// POST evaluate would race that job.
	taxJobsIdle := func(what string) {
		waitFor(t, what, func() bool {
			n := -1
			if err := e.db.Unscoped(ctx, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind LIKE 'tax.%' AND (state IN
					('available', 'running', 'retryable', 'pending') OR state = 'scheduled' AND scheduled_at < now() + interval '5 seconds')`).Scan(&n)
			}); err != nil {
				t.Logf("tax jobs: %v", err)
			}
			return n == 0
		})
	}

	// Evaluate: the line is suggested as an item; A accepts it at 50 %.
	taxJobsIdle("the classification's evaluation")
	evaluate := func() {
		alice.taxRPC(taxv1connect.TaxServiceEvaluateTaxYearProcedure, &taxv1.EvaluateTaxYearRequest{},
			&taxv1.EvaluateTaxYearResponse{}, "", y2025, 200, "", nil)
	}
	evaluate()
	list = purchases(alice)
	mac, _ = list.line("Apple MacBook")
	if mac.ItemID == nil || mac.ItemStatus == nil || *mac.ItemStatus != "suggested" {
		t.Fatalf("after evaluate the MacBook line = %+v", mac)
	}
	var accepted taxLineJSON
	alice.taxRPC(taxpurchasesv1connect.PurchaseServiceUpdateTaxPurchaseLineProcedure, &taxpurchasesv1.UpdateTaxPurchaseLineRequest{},
		&taxpurchasesv1.UpdateTaxPurchaseLineResponse{}, `{"decision":"accepted","subcategory":"computer","work_share":"0.5"}`,
		map[string]any{"id": mac.ID}, 200, "line", &accepted)
	if accepted.Decision != "accepted" || accepted.Deductible != "649.50" || accepted.ItemStatus == nil || *accepted.ItemStatus != "confirmed" {
		t.Fatalf("accepted line = %+v", accepted)
	}
	var sheet struct {
		Lines []struct {
			Form   string  `json:"form"`
			Field  string  `json:"field"`
			Person *string `json:"person_user_id"`
			Value  string  `json:"value"`
		} `json:"lines"`
	}
	alice.taxRPC(taxv1connect.TaxServiceGetTaxSheetProcedure, &taxv1.GetTaxSheetRequest{}, &taxv1.GetTaxSheetResponse{}, "", y2025,
		200, "sheet", &sheet)
	found := false
	for _, l := range sheet.Lines {
		if l.Form == "N" && l.Field == "arbeitsmittel" && l.Person != nil && *l.Person == me.ID {
			found = true
			if l.Value != "649.50" {
				t.Errorf("Anlage N Arbeitsmittel = %q, want 649.50", l.Value)
			}
		}
	}
	if !found {
		t.Errorf("no Anlage N Arbeitsmittel line for A: %+v", sheet.Lines)
	}

	// A later order: its mail event queues A's debounced refresh; run it now. The new line is
	// classified incrementally (the backfill was confirmed).
	keyboard := insertOrder("302-5555555-5555555", "2025-05-02", "Logitech MX Keys Tastatur", "119.00")
	alice.json("POST", "/api/finance/receipts/"+keyboard+"/match",
		strings.NewReader(`{"transaction_ids":["`+txID("AMZN Mktp DE 302-5555555-5555555")+`"]}`), "application/json", 200, nil)
	var refreshJobs []int64
	waitFor(t, "the event handler queueing A's refresh", func() bool {
		refreshJobs = refreshJobs[:0]
		_ = e.db.Unscoped(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id FROM river_job WHERE kind = 'tax.purchases_refresh' AND state = 'scheduled'
				AND args->>'user_id' = $1`, me.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return err
				}
				refreshJobs = append(refreshJobs, id)
			}
			return rows.Err()
		})
		return len(refreshJobs) > 0
	})
	for _, id := range refreshJobs {
		if _, err := e.app.river.JobRetry(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the keyboard line classified", func() bool {
		list = purchases(alice)
		l, ok := list.line("Logitech MX Keys")
		return ok && l.Category == "wk.arbeitsmittel"
	})

	// B sees none of A's private purchases.
	if b := purchases(bob); b.count() != 0 {
		t.Errorf("B sees A's private purchase lines: %+v", b)
	}
	// B deciding A's private line is not found.
	bob.taxRPC(taxpurchasesv1connect.PurchaseServiceUpdateTaxPurchaseLineProcedure, &taxpurchasesv1.UpdateTaxPurchaseLineRequest{},
		&taxpurchasesv1.UpdateTaxPurchaseLineResponse{}, `{"decision":"rejected"}`, map[string]any{"id": mac.ID}, 404, "", nil)

	// The register over lifeholder.taxpurchases.v1 too, which the taxpurchases module serves with
	// the core's handler: Anna's lines, nothing for Boris.
	rpcLines := func(c client) []string {
		var out struct {
			Overview struct {
				Groups []struct {
					Lines []struct {
						Description string `json:"description"`
						Category    string `json:"category"`
					} `json:"lines"`
				} `json:"groups"`
			} `json:"overview"`
		}
		connectCall(t, c, "/lifeholder.taxpurchases.v1.PurchaseService/ListTaxPurchases",
			`{"year":2025,"decision":"LIST_TAX_PURCHASES_REQUEST_DECISION_ALL","include_none":true}`, &out)
		var ls []string
		for _, g := range out.Overview.Groups {
			for _, l := range g.Lines {
				ls = append(ls, l.Category+" "+l.Description)
			}
		}
		return ls
	}
	if ls := rpcLines(alice); len(ls) != 2 || !slices.Contains(ls, "wk.arbeitsmittel Apple MacBook Air 13 M4") {
		t.Errorf("Anna's lines over RPC = %v", ls)
	}
	if ls := rpcLines(bob); len(ls) != 0 {
		t.Errorf("Boris sees Anna's private lines over RPC: %v", ls)
	}

	// Insurances: one liability policy (subscription and bookings are the same payments), Kz 502.
	var ins struct {
		Insurances []struct {
			Name       string `json:"name"`
			Insurer    string `json:"insurer"`
			Type       string `json:"ins_type"`
			Kz         string `json:"kz"`
			Deductible string `json:"deductible_eur"`
			ItemID     string `json:"item_id"`
		} `json:"insurances"`
		Vorsorge struct {
			Absorbed bool   `json:"absorbed"`
			Other    string `json:"other_eur"`
		} `json:"vorsorge"`
	}
	insurances := func(c client, out any) {
		c.taxRPC(taxinsurancev1connect.InsuranceServiceListTaxInsurancesProcedure, &taxinsurancev1.ListTaxInsurancesRequest{},
			&taxinsurancev1.ListTaxInsurancesResponse{}, "", y2025, 200, "overview", out)
	}
	waitFor(t, "the insurance register", func() bool {
		insurances(alice, &ins)
		return len(ins.Insurances) > 0
	})
	if len(ins.Insurances) != 1 {
		t.Fatalf("insurances = %+v", ins.Insurances)
	}
	if p := ins.Insurances[0]; p.Type != "haftpflicht" || p.Kz != "502" || p.Deductible != "66.00" {
		t.Errorf("liability policy = %+v", p)
	}
	taxJobsIdle("the keyboard's and the register's evaluations")
	evaluate()
	var findings []struct {
		RuleID string `json:"rule_id"`
	}
	alice.taxRPC(taxv1connect.TaxServiceListTaxFindingsProcedure, &taxv1.ListTaxFindingsRequest{}, &taxv1.ListTaxFindingsResponse{},
		"", y2025, 200, "findings", &findings)
	rules := map[string]bool{}
	for _, f := range findings {
		rules[f.RuleID] = true
	}
	if !rules["de:R036"] || !rules["de:R037"] {
		t.Errorf("findings = %+v, want de:R036 and de:R037", findings)
	}
	insurances(alice, &ins)
	if ins.Insurances[0].ItemID == "" {
		t.Errorf("the policy has no item after evaluate: %+v", ins.Insurances[0])
	}
	var bobIns struct {
		Insurances []any `json:"insurances"`
	}
	insurances(bob, &bobIns)
	if len(bobIns.Insurances) != 0 {
		t.Errorf("B sees A's private policy: %+v", bobIns)
	}
}

// connectCall calls a Connect procedure with a JSON request as c and reads its answer.
func connectCall(t *testing.T, c client, path, body string, out any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Origin", e2eOrigin)
	req.Header.Set(httpx.CSRFHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: %v: %s", path, err, b)
	}
}
