package invest

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
)

const eqpInstrument = "Example Widgets Inc. Common Shares"

// completedTransactions is an invented «Completed transactions» export of the owner's year as the
// stand-in reads it (testdata/eqp/orders.json: what plugins/equateplus reads from the workbook its
// tests build): the August vest delivered (tax from the payroll), the May and February vests sold to
// cover, the April transfer to the broker (an earlier attempt cancelled).
func completedTransactions(t *testing.T) []byte { return readFixture(t, "eqp/orders.json") }

// planRow is a stored event of the plan account with its raw record.
type planRow struct {
	Kind              EventKind
	TradeDate         time.Time
	Quantity          decimal.Decimal
	AmountEUR, FeeEUR decimal.Decimal
	SourceID          string
	Raw               map[string]string
	Linked            bool
}

// planRows lists the plan account's events, oldest first.
func (f *fixture) planRows(t *testing.T, account uuid.UUID) []planRow {
	t.Helper()
	var out []planRow
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, trade_date, quantity::text, amount_eur::text, fee_eur::text, source_id, raw,
			linked_event_id IS NOT NULL FROM broker_events WHERE account_id = $1 ORDER BY trade_date, seq`, account)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r planRow
			var kind, qty, amt, fee string
			var raw []byte
			if err := rows.Scan(&kind, &r.TradeDate, &qty, &amt, &fee, &r.SourceID, &raw, &r.Linked); err != nil {
				return err
			}
			r.Kind, r.Quantity, r.AmountEUR, r.FeeEUR = EventKind(kind), d(qty), d(amt), d(fee)
			if err := json.Unmarshal(raw, &r.Raw); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func eqpPayslips(owner uuid.UUID) fakeEquity {
	return fakeEquity{vests: []payrollport.EquityVest{
		{PersonID: owner, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-03-01"), Kind: payrollport.EquityRSU,
			Amount: d("13905"), SoldToCover: dp2("6000")},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-06-01"), Kind: payrollport.EquityRSU,
			Amount: d("18000"), SoldToCover: dp2("8000")},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-09-01"), Kind: payrollport.EquityRSU,
			Amount: d("15000")},
	}}
}

// The May vest came first from its allocations download, dated like another vest (31 May); the
// export then books the rest, moves May's to its order day, and the confirmation adds nothing but
// its settlement day.
func TestImportEquatePlusXLSX(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(eqpPayslips(a.UserID))
	_, trIn := f.ibkrTransferIn(t, a, "U1234567", "2026-04-28", "125", "10000")
	// The ISIN comes from the IBKR transfer's security (no plan account yet): give it for May.
	md := eqpDay("2026-05-31")
	may, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "Allocations_2.csv", Data: allocVest("120.0000", "US$ 9,550.00", "180"),
		Date: &md, ISIN: eqpISIN})
	if err != nil || may.Added != 2 || may.Details.Vest.Basis != BasisPayslip || may.Details.Vest.BasisEUR != "18000.00" {
		t.Fatalf("may allocations %+v %v", may, err)
	}

	xlsx := completedTransactions(t)
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "CompletedTransactions_00000000.xlsx", Data: xlsx})
	if err != nil {
		t.Fatal(err)
	}
	// February: vest + sale; August: vest; the transfer; May's two events were there (moved).
	if im.Added != 4 || im.Duplicates != 2 || im.Skipped != 1 || im.Details.Linked != 1 {
		t.Fatalf("import %+v", im)
	}
	det := im.Details
	if len(det.Vests) != 3 || len(det.Transfers) != 1 || !slicesContains(det.Notes, "vest_date_moved") ||
		slicesContains(det.Notes, "basis_plan_price") {
		t.Fatalf("details %+v", det)
	}
	byRef := map[string]VestDetails{}
	for _, v := range det.Vests {
		byRef[v.Reference] = v
	}
	if v := byRef["TEST0001"]; v.Date != "2026-02-25" || v.Month != "2026-03" || v.Basis != BasisPayslip || v.BasisEUR != "13905.00" ||
		v.SoldShares != "100" || v.SaleEUR != "6000.00" || v.DateSource != DatePlan {
		t.Errorf("february %+v", v)
	}
	if v := byRef["TEST0004"]; v.MovedFrom != "2026-05-31" || v.Date != "2026-06-02" || v.SoldShares != "80" {
		t.Errorf("may %+v", v)
	}
	if v := byRef["TEST0005"]; v.TaxPaid != TaxPaidPayroll || v.SoldShares != "0" || v.BasisEUR != "15000.00" {
		t.Errorf("august %+v", v)
	}
	if tr := det.Transfers[0]; tr.Date != "2026-04-14" || tr.Receiving != "IBKR U1234567" || tr.Duplicate || tr.Reference != "TEST0003" {
		t.Errorf("transfer %+v", tr)
	}

	plan := *im.AccountID
	for _, e := range f.planRows(t, plan) {
		switch {
		case e.Kind == KindTransferIn && e.Quantity.Equal(d("180")):
			// May's vest moved to the order day, still at the payslip's value.
			if !e.TradeDate.Equal(eqpDay("2026-06-02")) || !e.AmountEUR.Equal(d("18000")) || e.Raw["moved_from"] != "2026-05-31" {
				t.Errorf("may vest %+v", e)
			}
		case e.Kind == KindSell && e.Quantity.Equal(d("80")):
			// The plan's sale with its fees, at the ECB rate of the day.
			if !e.TradeDate.Equal(eqpDay("2026-06-02")) || !e.AmountEUR.Equal(d("8000")) || !e.FeeEUR.Equal(d("8.33")) {
				t.Errorf("may sale %+v", e)
			}
		case e.Kind == KindTransferIn && e.Quantity.Equal(d("225")):
			if !e.AmountEUR.Equal(d("13905")) || e.Raw["basis"] != BasisPayslip || e.SourceID != "vest:TEST0001" {
				t.Errorf("february vest %+v", e)
			}
		case e.Kind == KindTransferOut:
			if !e.Linked || e.SourceID != "transfer_out:TEST0003" {
				t.Errorf("transfer %+v", e)
			}
		}
	}
	// The IBKR side takes the February vest's lots at the payslip's value per share.
	ev, _ := f.svc.Transfer(ctx, a, trIn)
	if len(ev.Lots) != 1 || !ev.Lots[0].Inherited() || !ev.Lots[0].CostEUR.Equal(d("7725")) {
		t.Fatalf("inherited lots %+v", ev.Lots)
	}

	// The same export again adds nothing.
	again, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "CompletedTransactions_00000000.xlsx", Data: xlsx})
	if err != nil || again.Added != 0 || again.Duplicates != 6 {
		t.Fatalf("again %+v %v", again, err)
	}

	// The confirmation of the same transfer: nothing new, its settlement day kept on the booked one.
	f.svc.docs = &textDocs{fakeDocs: f.docs, texts: confirmationText("U1234567")}
	pdf, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "confirmation.pdf", Data: []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")})
	if err != nil || pdf.Added != 0 || pdf.Duplicates != 1 || !slicesContains(pdf.Details.Notes, "transfer_already_booked") {
		t.Fatalf("confirmation %+v %v", pdf, err)
	}
	for _, e := range f.planRows(t, plan) {
		if e.Kind == KindTransferOut && (e.Raw["settlement_date"] != "2026-04-28" || e.Raw["destination_account"] != "U1234567") {
			t.Errorf("merged raw %+v", e.Raw)
		}
	}

	// Another file of the September payslip vest with other shares is refused, naming the export;
	// the same vest again is a duplicate.
	ad := eqpDay("2026-08-31")
	_, err = f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "Allocations_3.csv", Data: allocVest("120.0000", "US$ 7,200.00", "145"), Date: &ad})
	var booked *VestBookedError
	if !errors.As(err, &booked) || booked.Filename != "CompletedTransactions_00000000.xlsx" || !booked.Shares.Equal(d("150")) {
		t.Fatalf("conflict: %v", err)
	}
	pr, ok := errProblem(err)
	if !ok || pr.status != 409 || *pr.body.Code != "vest_already_booked" || pr.body.Errors == nil ||
		(*pr.body.Errors)[0].Message != "CompletedTransactions_00000000.xlsx" {
		t.Errorf("problem %+v", pr)
	}
	pv, err := f.svc.PreviewEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("120.0000", "US$ 7,200.00", "145"), Date: &ad})
	if err != nil || pv.Vest.Conflict == nil || pv.Vest.Bookable() {
		t.Errorf("conflict preview %+v %v", pv.Vest, err)
	}
	same, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("120.0000", "US$ 7,200.00", "150")})
	if err != nil || same.Added != 0 || same.Duplicates != 1 || same.Details.Vest.Date != "2026-09-02" {
		t.Fatalf("august allocations after the export %+v %v", same, err)
	}

	// «По годам»: the vests at the payslips' value; the sales realise the plan's price less it:
	// February (6 600 − 10) / 1.10 − 100 × 61.80, May (9 600 − 10) / 1.20 − 80 × 100.
	yr, err := f.svc.Years(ctx, a, ListAll)
	if err != nil || len(yr.Rows) == 0 {
		t.Fatalf("years %+v %v", yr, err)
	}
	r := yr.Rows[0]
	eqDec(t, "vested", r.Vests.Value, "46905")
	eqDec(t, "realized", r.Realized, "-197.42")
	if r.Vests.Count != 3 || r.Transfers.OutCount != 0 {
		t.Errorf("row %+v", r)
	}
	// Positions: 225 − 100 − 125 + 180 − 80 + 150 at the plan.
	ps, err := f.svc.Positions(ctx, a, ListAll, &plan)
	if err != nil || len(ps) != 1 || !ps[0].Quantity.Equal(d("250")) || !ps[0].CostEUR.Equal(d("25000")) {
		t.Fatalf("plan position %+v %v", ps, err)
	}
	// The spouse sees nothing of it.
	if ps, err := f.svc.Positions(ctx, b, ListAll, nil); err != nil || len(ps) != 0 {
		t.Errorf("spouse %+v %v", ps, err)
	}
	raw, _ := json.Marshal(im.Details)
	if strings.Contains(string(raw), "A. Person") || strings.Contains(string(raw), "00000000\"") {
		t.Errorf("details carry the export's metadata: %s", raw)
	}
}

// The export first: an allocations download of the same vest afterwards is the same vest; without
// payslips the export books at the plan's value and says so.
func TestImportEquatePlusXLSXFirst(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(eqpPayslips(a.UserID))
	f.ibkrTransferIn(t, a, "U1234567", "2026-04-28", "125", "10000")
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "c.xlsx", Data: completedTransactions(t)}); err != nil {
		t.Fatal(err)
	}
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "Allocations.csv", Data: allocVest("66.0000", "US$ 6,550.00", "135", "90")})
	if err != nil || im.Added != 0 || im.Duplicates != 2 || im.Details.Vest.DateSource != DatePlan || im.Details.Vest.Date != "2026-02-25" {
		t.Fatalf("allocations after the export %+v %v", im, err)
	}
	tr, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: []byte(allocTransfer)})
	if err != nil || tr.Added != 0 || tr.Duplicates != 1 {
		t.Fatalf("transfer allocations after the export %+v %v", tr, err)
	}

	// Without payslips (another person): the plan's value at the ECB rate, the security from the
	// IBKR record of the same name, the currency from that security.
	g := newFixture(t)
	g.svc.UseFX(fakeFX{vestRates()})
	g.svc.WithEquity(fakeEquity{})
	g.ibkrTransferIn(t, g.hh.A, "U7654321", "2026-04-28", "125", "10000")
	im, err = g.svc.ImportEquatePlusCSV(ctx, g.hh.A, ImportFile{Filename: "c.xlsx", Data: completedTransactions(t)})
	if err != nil || im.Added != 6 || !slicesContains(im.Details.Notes, "basis_plan_price") {
		t.Fatalf("without payslips %+v %v", im, err)
	}
	for _, v := range im.Details.Vests {
		if v.Reference == "TEST0001" && (v.Basis != BasisPlan || v.BasisEUR != "13500.00") {
			t.Errorf("plan basis %+v", v)
		}
	}
}

// An allocations download estimates the shares sold from the tax alone; the plan's record sold one
// more for the fees. The export moves and corrects that sale instead of booking a second one.
func TestImportEquatePlusXLSXSoldForFees(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(eqpPayslips(a.UserID))
	f.ibkrTransferIn(t, a, "U1234567", "2026-04-28", "125", "10000")
	md := eqpDay("2026-05-31")
	may, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "Allocations_2.csv", Data: allocVest("120.0000", "US$ 9,400.00", "180"),
		Date: &md, ISIN: eqpISIN})
	if err != nil || may.Added != 2 || may.Details.Vest.SoldShares != "79" {
		t.Fatalf("may allocations %+v %v", may, err)
	}
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "c.xlsx", Data: completedTransactions(t)})
	if err != nil || im.Added != 4 || im.Duplicates != 2 {
		t.Fatalf("import %+v %v", im, err)
	}
	var sales []planRow
	for _, e := range f.planRows(t, *im.AccountID) {
		if e.Kind == KindSell && e.TradeDate.Month() == time.June {
			sales = append(sales, e)
		}
	}
	if len(sales) != 1 || !sales[0].Quantity.Equal(d("80")) || !sales[0].TradeDate.Equal(eqpDay("2026-06-02")) ||
		!sales[0].AmountEUR.Equal(d("8000")) || sales[0].Raw["moved_from"] != "2026-05-31" {
		t.Fatalf("may sales %+v", sales)
	}
	// The same allocations download again: the vest and its sale, nothing new.
	again, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("120.0000", "US$ 9,400.00", "180")})
	if err != nil || again.Added != 0 || again.Duplicates != 2 {
		t.Fatalf("again %+v %v", again, err)
	}
	ps, err := f.svc.Positions(ctx, a, ListAll, im.AccountID)
	if err != nil || len(ps) != 1 || !ps[0].Quantity.Equal(d("250")) {
		t.Fatalf("plan position %+v %v", ps, err)
	}
}
