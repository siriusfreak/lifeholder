package payroll

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A plausible LLM reading of a prose transcription that took the Gesamtbeitrag for the employee's
// KV/PV: the reparse keeps the reading and corrects only KV/PV from the text's Firmenzahler rows
// (ParserVersion 7). Synthetic values.
func TestReparseCorrectsLLMFirmenzahler(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", prosePayslip)
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO payslips (owner_id, household_id, document_id, employer, period, gross, tax_gross,
				figures, withheld_tax, social_contrib, net, payout, parser, provider, model, parser_version)
			VALUES ($1, $2, $3, 'Muster Werke GmbH', '2026-05-01', 9550, 9500,
				'{"de:lohnsteuer": 1700.00, "de:kv": 980.00, "de:pv": 250.00, "de:rv": 785.85, "de:av": 109.85}', 1700.00, 2125.70,
				6896.70, 6159.81, 'llm', 'anthropic', 'm1', 6)`, f.hh.A.UserID, f.hh.A.HouseholdID, doc)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.svc.Reparse(ctx, f.hh.A)
	if err != nil || run.Updated != 1 {
		t.Fatalf("run %+v %v", run, err)
	}
	slips, err := f.svc.Payslips(ctx, f.hh.A, 2026, ListAll)
	if err != nil || len(slips) != 1 {
		t.Fatalf("payslips %+v %v", slips, err)
	}
	p := slips[0]
	if p.Parser != ParserLLM || p.Model != "m1" || !eq(p.KV, "495.00") || !eq(p.PV, "145.37") || !eq(p.RV, "785.85") ||
		!p.Gross.Equal(d("9550")) || p.Review != "" {
		t.Errorf("payslip %+v kv %v pv %v", p, p.KV, p.PV)
	}
	if run, err := f.svc.Reparse(ctx, f.hh.A); err != nil || run.Documents != 0 {
		t.Errorf("second run %+v %v", run, err)
	}
}
