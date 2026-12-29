package payroll

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	payrollv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1/payrollv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/payroll and lifeholder.payroll.v1.PayrollService (ARCH-V2 §7.2): the
// household of the service tests (Anna's shared September and private October payslips with their
// salary credits, a bonus no payslip explains and two open DATEV notices; Boris's private January and
// shared February payslips) through both APIs, as the owner and as the spouse, the answers in the
// REST shape (Money as its amount) and refusals by their code. A payslip is private to its person:
// the spouse's lists hold only what was shared, and the test says so for both APIs.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractPayroll(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	sepTx := credit("2026-09-29", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt 09/2026")
	sepTx.Shared = true
	octTx := credit("2026-10-30", "3525.78", "Muster Software GmbH", employerIBAN, "Gehalt 10/2026")
	bonusTx := credit("2026-11-05", "800.00", "Muster Software GmbH", employerIBAN, "Bonus")
	f.svc.WithBookings(fakeBookings{byUser: map[uuid.UUID][]finport.Booking{
		a.UserID: append(coverage("2026-08-01", "2026-11-19"), sepTx, octTx, bonusTx),
		b.UserID: {sepTx},
	}})
	sepDoc := addDocument(t, f.db, a, scope.Household, "payslip", strings.Replace(datevPayslip, "Oktober 2026", "September 2026", 1))
	octDoc := addDocument(t, f.db, a, scope.Private, "payslip", datevPayslip)
	var sepSlip, octSlip uuid.UUID
	for i, doc := range []uuid.UUID{sepDoc, octDoc} {
		res, err := f.svc.ParseDocument(ctx, a, doc)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			sepSlip = res.RecordID
		} else {
			octSlip = res.RecordID
		}
	}
	var borisDocs []uuid.UUID
	for i, v := range []scope.Visibility{scope.Private, scope.Household} {
		doc := addDocument(t, f.db, b, v, "payslip", strings.Replace(transcribed, "03/2025", []string{"01/2026", "02/2026"}[i], 1))
		if _, err := f.svc.ParseDocument(ctx, b, doc); err != nil {
			t.Fatal(err)
		}
		borisDocs = append(borisDocs, doc)
	}
	for _, s := range []scope.Scope{a, b} {
		if _, err := f.svc.MatchSalaries(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		if err := f.svc.NotePayslipNotice(ctx, a, uuid.New(), time.Date(2026, 11, 17+i, 7, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	items := rpctest.Shape{Wrap: "items"}
	plain := rpctest.Shape{}
	payslips := func(year int, sc string, ls commonv1.ListScope) rpctest.Op {
		target := "/api/payroll/payslips?year=" + strconv.Itoa(year)
		if sc != "" {
			target += "&scope=" + sc
		}
		return op("GET", target, "", payrollv1connect.PayrollServiceListPayslipsProcedure,
			&payrollv1.ListPayslipsRequest{Year: int32(year), Scope: ls}, &payrollv1.ListPayslipsResponse{})
	}
	summary := func(year int) rpctest.Op {
		return op("GET", "/api/payroll/summary?year="+strconv.Itoa(year), "", payrollv1connect.PayrollServiceGetWageSummaryProcedure,
			&payrollv1.GetWageSummaryRequest{Year: int32(year)}, &payrollv1.GetWageSummaryResponse{})
	}
	salary := func() rpctest.Op {
		return op("GET", "/api/payroll/salary?year=2026", "", payrollv1connect.PayrollServiceListSalaryMatchesProcedure,
			&payrollv1.ListSalaryMatchesRequest{Year: 2026}, &payrollv1.ListSalaryMatchesResponse{})
	}
	txSalary := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/payroll/salary/transactions/"+id.String(), "", payrollv1connect.PayrollServiceGetTransactionSalaryProcedure,
			&payrollv1.GetTransactionSalaryRequest{Id: id.String()}, &payrollv1.GetTransactionSalaryResponse{})
	}
	notices := func() rpctest.Op {
		return op("GET", "/api/payroll/notices", "", payrollv1connect.PayrollServiceListPayslipNoticesProcedure,
			&payrollv1.ListPayslipNoticesRequest{}, &payrollv1.ListPayslipNoticesResponse{})
	}

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		for _, ls := range []struct {
			rest  string
			proto commonv1.ListScope
		}{{"", commonv1.ListScope_LIST_SCOPE_UNSPECIFIED}, {"mine", commonv1.ListScope_LIST_SCOPE_MINE},
			{"household", commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}, {"all", commonv1.ListScope_LIST_SCOPE_ALL}} {
			rpctest.Same(t, h, n("ListPayslips "+ls.rest), payslips(2026, ls.rest, ls.proto), items)
		}
		rpctest.Same(t, h, n("ListPayslips 2025"), payslips(2025, "", commonv1.ListScope_LIST_SCOPE_UNSPECIFIED), items)
		if sums := rpctest.Same(t, h, n("GetWageSummary"), summary(2026), items); len(sums.([]any)) != 2 {
			t.Errorf("%s: summaries %v", as.name, sums)
		}
		// «Общие» sums the shared payslips of both (one month each), «Мои» only the caller's own.
		for _, c := range []struct {
			ls           commonv1.ListScope
			n, months    int
			mineAndOther bool
		}{{commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, 2, 1, true}, {commonv1.ListScope_LIST_SCOPE_MINE, 1, 2, false}} {
			var got payrollv1.GetWageSummaryResponse
			if code, reason := rpctest.Call(t, h, payrollv1connect.PayrollServiceGetWageSummaryProcedure,
				&payrollv1.GetWageSummaryRequest{Year: 2026, Scope: c.ls}, &got); code != http.StatusOK {
				t.Fatalf("%s: GetWageSummary %s: %d %s", as.name, c.ls, code, reason)
			}
			if len(got.GetItems()) != c.n {
				t.Fatalf("%s: GetWageSummary %s: %d summaries, want %d", as.name, c.ls, len(got.GetItems()), c.n)
			}
			mine := 0
			for _, w := range got.GetItems() {
				if w.GetMonths() != int32(c.months) {
					t.Errorf("%s: GetWageSummary %s: %s has %d months, want %d", as.name, c.ls, w.GetEmployer(), w.GetMonths(), c.months)
				}
				if c.ls == commonv1.ListScope_LIST_SCOPE_HOUSEHOLD && w.GetVisibility() != commonv1.Visibility_VISIBILITY_HOUSEHOLD {
					t.Errorf("%s: household summary %s is %s", as.name, w.GetEmployer(), w.GetVisibility())
				}
				if w.GetIsMine() {
					mine++
				}
			}
			if mine != 1 || (len(got.GetItems()) > 1) != c.mineAndOther {
				t.Errorf("%s: GetWageSummary %s: %d of mine in %d", as.name, c.ls, mine, len(got.GetItems()))
			}
		}
		if ms := rpctest.Same(t, h, n("ListSalaryMatches"), salary(), items); len(ms.([]any)) == 0 {
			t.Errorf("%s: no salary matches", as.name)
		}
		if ps := rpctest.REST(t, mustGet(t, h, "/api/payroll/payslips?year=2026")).([]any); len(ps) != 3 {
			t.Errorf("%s sees %d payslips, want 3 (own two and the other's shared one)", as.name, len(ps))
		}
		for _, tx := range []uuid.UUID{sepTx.ID, octTx.ID, bonusTx.ID} {
			rpctest.Same(t, h, n("GetTransactionSalary"), txSalary(tx), items)
		}
		rpctest.Same(t, h, n("ListPayslipNotices"), notices(), items)
		rpctest.Same(t, h, n("CheckSalary"), op("POST", "/api/payroll/salary/check", "", payrollv1connect.PayrollServiceCheckSalaryProcedure,
			&payrollv1.CheckSalaryRequest{}, &payrollv1.CheckSalaryResponse{}), plain)
	}

	// Payslips are private to their person: what each API gives the spouse holds Anna's shared
	// September payslip and match only, never her private October ones or her notices.
	who = b
	for _, c := range []struct {
		op  rpctest.Op
		ids []string
	}{
		{payslips(2026, "", commonv1.ListScope_LIST_SCOPE_UNSPECIFIED), []string{octSlip.String(), octDoc.String()}},
		{salary(), []string{octSlip.String(), octTx.ID.String(), bonusTx.ID.String()}},
		{summary(2026), []string{octSlip.String()}},
		{notices(), nil},
	} {
		code, body := rpctest.Do(t, h, c.op.Method, c.op.Target, "")
		if rc, reason := rpctest.Call(t, h, c.op.Procedure, c.op.Req, c.op.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("%s: REST %d, RPC %d %q", c.op.Target, code, rc, reason)
		}
		rpcBody := rpctest.RESTShape(t, c.op.Resp)
		for _, id := range c.ids {
			if strings.Contains(string(body), id) || strings.Contains(asJSON(t, rpcBody), id) {
				t.Errorf("%s: the spouse sees Anna's private %s", c.op.Target, id)
			}
		}
		if c.ids == nil && (string(body) != "[]\n" || len(c.op.Resp.(*payrollv1.ListPayslipNoticesResponse).GetItems()) != 0) {
			t.Errorf("the spouse sees Anna's notices: %s", body)
		}
	}
	if !strings.Contains(string(mustGet(t, h, "/api/payroll/payslips?year=2026")), sepSlip.String()) {
		t.Error("the spouse does not see Anna's shared payslip")
	}

	// The spouse's refusals on Anna's payslips, notices and documents.
	fix := `{"gross":"6328.00","net":"3900.12"}`
	noticeIDs := func() []string {
		var out []string
		for _, it := range rpctest.REST(t, mustGet(t, h, "/api/payroll/notices")).([]any) {
			out = append(out, it.(map[string]any)["id"].(string))
		}
		return out
	}
	who = a
	annasNotices := noticeIDs()
	if len(annasNotices) != 2 {
		t.Fatalf("Anna's notices %v", annasNotices)
	}
	who = b
	for _, slip := range []uuid.UUID{sepSlip, octSlip} {
		rpctest.Fails(t, h, "FixPayslip of Anna's", "not_found", op("PUT", "/api/payroll/payslips/"+slip.String(), fix,
			payrollv1connect.PayrollServiceFixPayslipProcedure, &payrollv1.FixPayslipRequest{Id: slip.String(), Gross: "6328.00", Net: "3900.12"},
			&payrollv1.FixPayslipResponse{}))
		rpctest.Fails(t, h, "SetPayslipSalary of Anna's", "not_found", op("PUT", "/api/payroll/payslips/"+slip.String()+"/salary",
			`{"action":"dismiss"}`, payrollv1connect.PayrollServiceSetPayslipSalaryProcedure,
			&payrollv1.SetPayslipSalaryRequest{Id: slip.String(), Action: payrollv1.SalaryAction_SALARY_ACTION_DISMISS},
			&payrollv1.SetPayslipSalaryResponse{}))
	}
	rpctest.Fails(t, h, "DismissPayslipNotice of Anna's", "not_found", op("POST", "/api/payroll/notices/"+annasNotices[0]+"/dismiss", "",
		payrollv1connect.PayrollServiceDismissPayslipNoticeProcedure, &payrollv1.DismissPayslipNoticeRequest{Id: annasNotices[0]},
		&payrollv1.DismissPayslipNoticeResponse{}))
	rpctest.Fails(t, h, "ParsePayrollDocument of Anna's private document", "not_found", op("POST", "/api/payroll/documents/"+octDoc.String()+"/parse",
		"", payrollv1connect.PayrollServiceParsePayrollDocumentProcedure, &payrollv1.ParsePayrollDocumentRequest{Id: octDoc.String()},
		&payrollv1.ParsePayrollDocumentResponse{}))
	rpctest.Fails(t, h, "ParsePayrollDocument of Anna's shared document", "not_owner", op("POST", "/api/payroll/documents/"+sepDoc.String()+"/parse",
		"", payrollv1connect.PayrollServiceParsePayrollDocumentProcedure, &payrollv1.ParsePayrollDocumentRequest{Id: sepDoc.String()},
		&payrollv1.ParsePayrollDocumentResponse{}))
	rpctest.Same(t, h, "ParsePayrollDocument of Boris's own", op("POST", "/api/payroll/documents/"+borisDocs[0].String()+"/parse", "",
		payrollv1connect.PayrollServiceParsePayrollDocumentProcedure, &payrollv1.ParsePayrollDocumentRequest{Id: borisDocs[0].String()},
		&payrollv1.ParsePayrollDocumentResponse{}), plain)

	// Anna's writes: the same fix and salary decisions twice through each API, the lists after them alike.
	who = a
	rpctest.Same(t, h, "FixPayslip", op("PUT", "/api/payroll/payslips/"+octSlip.String(),
		`{"employer":"Muster Software GmbH","period":"2026-10","gross":"6328.00","tax_gross":"6128","lohnsteuer":"1051.25","soli":"0","kirchensteuer":"0","net":"3900.12","payout":"3645.78"}`,
		payrollv1connect.PayrollServiceFixPayslipProcedure, &payrollv1.FixPayslipRequest{Id: octSlip.String(), Employer: proto.String("Muster Software GmbH"),
			Period: proto.String("2026-10"), Gross: "6328.00", TaxGross: proto.String("6128"), Lohnsteuer: proto.String("1051.25"),
			Soli: proto.String("0"), Kirchensteuer: proto.String("0"), Net: "3900.12", Payout: proto.String("3645.78")},
		&payrollv1.FixPayslipResponse{}), plain)
	rpctest.Fails(t, h, "FixPayslip with a blank employer", "bad_request", op("PUT", "/api/payroll/payslips/"+octSlip.String(),
		`{"employer":" ","gross":"1","net":"1"}`, payrollv1connect.PayrollServiceFixPayslipProcedure,
		&payrollv1.FixPayslipRequest{Id: octSlip.String(), Employer: proto.String(" "), Gross: "1", Net: "1"}, &payrollv1.FixPayslipResponse{}))
	rpctest.Fails(t, h, "FixPayslip missing", "not_found", op("PUT", "/api/payroll/payslips/"+uuid.NewString(), fix,
		payrollv1connect.PayrollServiceFixPayslipProcedure, &payrollv1.FixPayslipRequest{Id: uuid.NewString(), Gross: "6328.00", Net: "3900.12"},
		&payrollv1.FixPayslipResponse{}))
	for _, d := range []struct {
		body string
		req  *payrollv1.SetPayslipSalaryRequest
	}{
		{`{"action":"dismiss"}`, &payrollv1.SetPayslipSalaryRequest{Id: octSlip.String(), Action: payrollv1.SalaryAction_SALARY_ACTION_DISMISS}},
		{`{"action":"auto"}`, &payrollv1.SetPayslipSalaryRequest{Id: octSlip.String(), Action: payrollv1.SalaryAction_SALARY_ACTION_AUTO}},
		{`{"action":"link","transaction_id":"` + bonusTx.ID.String() + `"}`, &payrollv1.SetPayslipSalaryRequest{Id: octSlip.String(),
			Action: payrollv1.SalaryAction_SALARY_ACTION_LINK, TransactionId: proto.String(bonusTx.ID.String())}},
	} {
		rpctest.Same(t, h, "SetPayslipSalary "+d.body, op("PUT", "/api/payroll/payslips/"+octSlip.String()+"/salary", d.body,
			payrollv1connect.PayrollServiceSetPayslipSalaryProcedure, d.req, &payrollv1.SetPayslipSalaryResponse{}), plain)
		rpctest.Same(t, h, "ListSalaryMatches after "+d.body, salary(), items)
	}
	rpctest.Fails(t, h, "SetPayslipSalary link to an unknown credit", "bad_request", op("PUT", "/api/payroll/payslips/"+octSlip.String()+"/salary",
		`{"action":"link","transaction_id":"`+uuid.Nil.String()+`"}`, payrollv1connect.PayrollServiceSetPayslipSalaryProcedure,
		&payrollv1.SetPayslipSalaryRequest{Id: octSlip.String(), Action: payrollv1.SalaryAction_SALARY_ACTION_LINK,
			TransactionId: proto.String(uuid.Nil.String())}, &payrollv1.SetPayslipSalaryResponse{}))
	rpctest.Same(t, h, "ListPayslips after the fix", payslips(2026, "", commonv1.ListScope_LIST_SCOPE_UNSPECIFIED), items)
	rpctest.Same(t, h, "GetWageSummary after the fix", summary(2026), items)
	rpctest.Same(t, h, "ParsePayrollDocument", op("POST", "/api/payroll/documents/"+octDoc.String()+"/parse", "",
		payrollv1connect.PayrollServiceParsePayrollDocumentProcedure, &payrollv1.ParsePayrollDocumentRequest{Id: octDoc.String()},
		&payrollv1.ParsePayrollDocumentResponse{}), plain)

	// Dismissing a notice cannot run twice: REST dismisses one, the RPC the other.
	if code, body := rpctest.Do(t, h, "POST", "/api/payroll/notices/"+annasNotices[0]+"/dismiss", ""); code != http.StatusNoContent {
		t.Fatalf("dismiss REST %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, h, payrollv1connect.PayrollServiceDismissPayslipNoticeProcedure,
		&payrollv1.DismissPayslipNoticeRequest{Id: annasNotices[1]}, &payrollv1.DismissPayslipNoticeResponse{}); rc != http.StatusOK {
		t.Fatalf("dismiss RPC %d %q", rc, reason)
	}
	if left := noticeIDs(); len(left) != 0 {
		t.Fatalf("notices left %v", left)
	}
	rpctest.Same(t, h, "ListPayslipNotices after", notices(), items)

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"year":    {payrollv1connect.PayrollServiceListPayslipsProcedure, &payrollv1.ListPayslipsRequest{Year: 1999}},
		"scope":   {payrollv1connect.PayrollServiceListPayslipsProcedure, &payrollv1.ListPayslipsRequest{Year: 2026, Scope: 9}},
		"period":  {payrollv1connect.PayrollServiceFixPayslipProcedure, &payrollv1.FixPayslipRequest{Id: octSlip.String(), Gross: "1", Net: "1", Period: proto.String("2026-13")}},
		"gross":   {payrollv1connect.PayrollServiceFixPayslipProcedure, &payrollv1.FixPayslipRequest{Id: octSlip.String(), Net: "1"}},
		"action":  {payrollv1connect.PayrollServiceSetPayslipSalaryProcedure, &payrollv1.SetPayslipSalaryRequest{Id: octSlip.String()}},
		"summary": {payrollv1connect.PayrollServiceGetWageSummaryProcedure, &payrollv1.GetWageSummaryRequest{}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &payrollv1.ListPayslipsResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}

func mustGet(t *testing.T, h http.Handler, target string) []byte {
	t.Helper()
	code, body := rpctest.Do(t, h, "GET", target, "")
	if code != http.StatusOK {
		t.Fatalf("GET %s %d %s", target, code, body)
	}
	return body
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
