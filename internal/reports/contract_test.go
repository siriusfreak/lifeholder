package reports

import (
	"net/http"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	reportsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/reports/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/reports/v1/reportsv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/reports and lifeholder.reports.v1.ReportService (ARCH-V2 §7.2): a
// month and a year of bookings (the owner's private ones, shared ones) through both APIs, as the
// owner and as the spouse, in every scope; amounts compared in the REST shape (Money as its
// amount).
func TestContractReports(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	A, B := hh.A, hh.B
	books := &fakeBookings{books: []finport.Outflow{
		bk(A.UserID, false, "2026-09-01", "2900.00", "income.salary"),
		bk(A.UserID, false, "2026-09-05", "-60.00", "dining"),
		bk(A.UserID, false, "2026-10-01", "3000.00", "income.salary"),
		bk(A.UserID, false, "2026-10-03", "-1200.00", "housing.rent"),
		bk(A.UserID, true, "2026-10-04", "-85.40", "groceries.supermarket"),
		bk(B.UserID, true, "2026-10-08", "-42.10", "groceries.supermarket"),
		bk(B.UserID, false, "2026-10-09", "-19.99", "dining"),
		bk(A.UserID, false, "2026-10-12", "-640.00", "travel.flights"),
	}}
	svc := NewService(d, Sources{Bookings: books}, &fakeTasks{}, clock.NewFake(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)), time.UTC, discard)
	who := A
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(svc).Register(s.Public) })
	review := func(name, query string, req *reportsv1.GetReviewRequest) any {
		t.Helper()
		return rpctest.Same(t, h, name, rpctest.Op{Method: "GET", Target: "/api/reports/review" + query,
			Procedure: reportsv1connect.ReportServiceGetReviewProcedure, Req: req, Resp: &reportsv1.GetReviewResponse{}}, rpctest.Shape{})
	}
	for s, viewer := range map[string]scope.Scope{"owner": A, "spouse": B} {
		who = viewer
		got := review("GetReview month "+s, "?period=2026-10", &reportsv1.GetReviewRequest{Period: "2026-10"})
		if sp, _ := got.(map[string]any)["spending"].([]any); len(sp) == 0 {
			t.Errorf("GetReview month %s: no spending", s)
		}
		review("GetReview mine "+s, "?period=2026-10&scope=mine", &reportsv1.GetReviewRequest{Period: "2026-10",
			Scope: commonv1.ListScope_LIST_SCOPE_MINE})
		review("GetReview household "+s, "?period=2026-10&scope=household", &reportsv1.GetReviewRequest{Period: "2026-10",
			Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD})
		review("GetReview year "+s, "?period=2026", &reportsv1.GetReviewRequest{Period: "2026"})
	}
	who = A
	rpctest.Fails(t, h, "GetReview bad month", "bad_request", rpctest.Op{Method: "GET", Target: "/api/reports/review?period=2026-13",
		Procedure: reportsv1connect.ReportServiceGetReviewProcedure, Req: &reportsv1.GetReviewRequest{Period: "2026-13"},
		Resp: &reportsv1.GetReviewResponse{}})

	prefs := func(name string) {
		t.Helper()
		rpctest.Same(t, h, name, rpctest.Op{Method: "GET", Target: "/api/reports/prefs", Procedure: reportsv1connect.ReportServiceGetReportPrefsProcedure,
			Req: &reportsv1.GetReportPrefsRequest{}, Resp: &reportsv1.GetReportPrefsResponse{}}, rpctest.Shape{})
	}
	prefs("GetReportPrefs")
	for _, on := range []bool{true, false} {
		body := `{"monthly_task":false}`
		if on {
			body = `{"monthly_task":true}`
		}
		rpctest.Same(t, h, "SetReportPrefs", rpctest.Op{Method: "PUT", Target: "/api/reports/prefs", Body: body,
			Procedure: reportsv1connect.ReportServiceSetReportPrefsProcedure, Req: &reportsv1.SetReportPrefsRequest{MonthlyTask: on},
			Resp: &reportsv1.SetReportPrefsResponse{}}, rpctest.Shape{})
		prefs("GetReportPrefs after set")
		who = B
		prefs("GetReportPrefs as spouse")
		who = A
	}
	for name, req := range map[string]proto.Message{
		"period": &reportsv1.GetReviewRequest{Period: "26-10"},
		"scope":  &reportsv1.GetReviewRequest{Period: "2026", Scope: commonv1.ListScope(9)},
	} {
		if rc, reason := rpctest.Call(t, h, reportsv1connect.ReportServiceGetReviewProcedure, req, &reportsv1.GetReviewResponse{}); rc != http.StatusBadRequest ||
			reason != "invalid_argument" {
			t.Errorf("%s: %d %q", name, rc, reason)
		}
	}
}
