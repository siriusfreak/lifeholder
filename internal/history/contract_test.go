package history

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	historyv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/history/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/history/v1/historyv1connect"
	plhistory "github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/history and lifeholder.history.v1.HistoryService (ARCH-V2 §7.2): an
// import and hand corrections of Anna's private bookings, pipeline runs and a correction by Boris on
// shared bookings, and Boris's own private change, through both APIs as each of them, with limits,
// the answers in the REST shape. A private record's history and its runs are its owner's alone in
// either API: the spouse neither reads nor reverts them.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractHistory(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.h.A, f.h.B

	// Anna's private bookings: imported, then corrected by her twice (private runs).
	privAcct := f.account(t, a, scope.Private)
	priv := f.bookings(t, ctxAs(plhistory.Import, uuid.New(), "finance.sync_account"), a, privAcct, scope.Private, 3)
	privRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, privRun, "PATCH /api/finance/transactions/{id}"), a, priv, "health.pharmacy")
	f.setCategory(t, ctxAs(plhistory.User, uuid.New(), "PATCH /api/finance/transactions/{id}"), a, priv[:1], "travel.hotel")

	// Shared bookings: two equal pipeline runs on two halves (one reverted through each API), and a
	// correction by Boris afterwards on one booking of the first half.
	sharedAcct := f.account(t, a, scope.Household)
	shared := f.bookings(t, ctx, a, sharedAcct, scope.Household, 6)
	runRPC, runREST := plhistory.JobRun(901), plhistory.JobRun(902)
	for _, id := range shared[:3] {
		f.setCategory(t, plhistory.With(ctx, plhistory.ForJob("pipelines.run_rule", 901, []byte(`{}`))), a, []uuid.UUID{id}, "shopping.general")
	}
	for _, id := range shared[3:] {
		f.setCategory(t, plhistory.With(ctx, plhistory.ForJob("pipelines.run_rule", 902, []byte(`{}`))), a, []uuid.UUID{id}, "shopping.general")
	}
	borisRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, borisRun, "PATCH /api/finance/transactions/{id}"), b, shared[:1], "food.restaurants")
	f.setCategory(t, ctxAs(plhistory.User, uuid.New(), "PATCH /api/finance/transactions/{id}"), b, shared[3:4], "food.restaurants")

	// Boris's own private booking and change.
	borisAcct := f.account(t, b, scope.Private)
	borisPriv := f.bookings(t, ctx, b, borisAcct, scope.Private, 1)
	borisPrivRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, borisPrivRun, "PATCH /api/finance/transactions/{id}"), b, borisPriv, "health.doctor")

	who := a
	srv := NewServer(f.svc)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, srv, logger) },
		func(s *rpc.Servers) { NewRPCServer(srv).Register(s.Public) })
	plain := rpctest.Shape{}
	runs := func(limit int32, actor historyv1.ActorKind) rpctest.Op {
		q, req := url.Values{}, &historyv1.ListHistoryRunsRequest{Days: proto.Int32(30)}
		q.Set("days", "30")
		if limit > 0 {
			q.Set("limit", strconv.Itoa(int(limit)))
			req.Limit = &limit
		}
		if actor != 0 {
			q.Set("actor", map[historyv1.ActorKind]string{historyv1.ActorKind_ACTOR_KIND_USER: "user",
				historyv1.ActorKind_ACTOR_KIND_PIPELINE: "pipeline"}[actor])
			req.Actor = &actor
		}
		return op("GET", "/api/history/runs?"+q.Encode(), "", historyv1connect.HistoryServiceListHistoryRunsProcedure, req,
			&historyv1.ListHistoryRunsResponse{})
	}
	run := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/history/runs/"+id.String(), "", historyv1connect.HistoryServiceGetHistoryRunProcedure,
			&historyv1.GetHistoryRunRequest{RunId: id.String()}, &historyv1.GetHistoryRunResponse{})
	}
	revert := func(id uuid.UUID) rpctest.Op {
		return op("POST", "/api/history/runs/"+id.String()+"/revert", "", historyv1connect.HistoryServiceRevertHistoryRunProcedure,
			&historyv1.RevertHistoryRunRequest{RunId: id.String()}, &historyv1.RevertHistoryRunResponse{})
	}
	record := func(id uuid.UUID, limit int32) rpctest.Op {
		target, req := "/api/history/transactions/"+id.String(), &historyv1.GetRecordHistoryRequest{
			Table: historyv1.Table_TABLE_TRANSACTIONS, Id: id.String()}
		if limit > 0 {
			target += "?limit=" + strconv.Itoa(int(limit))
			req.Limit = &limit
		}
		return op("GET", target, "", historyv1connect.HistoryServiceGetRecordHistoryProcedure, req, &historyv1.GetRecordHistoryResponse{})
	}
	count := func(v any) int {
		l, _ := v.(map[string]any)["items"].([]any)
		return len(l)
	}

	// Anna: her runs (limited to two, and by actor), a private run's detail, the history of a private
	// and a shared booking with and without limits.
	all := rpctest.Same(t, h, "ListHistoryRuns as Anna", runs(0, 0), plain)
	if n := count(all); n < 6 {
		t.Errorf("Anna's runs: %d", n)
	}
	if n := count(rpctest.Same(t, h, "ListHistoryRuns limit 2", runs(2, 0), plain)); n != 2 {
		t.Errorf("limit 2: %d runs", n)
	}
	if n := count(rpctest.Same(t, h, "ListHistoryRuns pipeline", runs(0, historyv1.ActorKind_ACTOR_KIND_PIPELINE), plain)); n != 2 {
		t.Errorf("pipeline runs: %d", n)
	}
	d := rpctest.Same(t, h, "GetHistoryRun private as Anna", run(privRun), plain).(map[string]any)
	if r := d["run"].(map[string]any); r["rows"] != float64(3) || r["actor_kind"] != "user" {
		t.Errorf("private run %v", r)
	}
	if n := count(rpctest.Same(t, h, "GetRecordHistory private", record(priv[0], 0), plain)); n != 3 {
		t.Errorf("private booking's history: %d changes", n)
	}
	for _, limit := range []int32{1, 2} {
		if n := count(rpctest.Same(t, h, "GetRecordHistory limit "+strconv.Itoa(int(limit)), record(priv[0], limit), plain)); n != int(limit) {
			t.Errorf("limit %d: %d changes", limit, n)
		}
	}
	rpctest.Same(t, h, "GetRecordHistory shared as Anna", record(shared[0], 0), plain)
	rpctest.Fails(t, h, "GetHistoryRun missing", "not_found", run(uuid.New()))

	// Boris: the shared history, his own private run; nothing of Anna's private bookings or runs.
	who = b
	rpctest.Same(t, h, "ListHistoryRuns as Boris", runs(0, 0), plain)
	rpctest.Same(t, h, "GetRecordHistory shared as Boris", record(shared[0], 0), plain)
	rpctest.Same(t, h, "GetHistoryRun own private as Boris", run(borisPrivRun), plain)
	secrets := []string{privRun.String(), priv[0].String(), priv[1].String(), priv[2].String(), "health.pharmacy", "travel.hotel"}
	rpctest.Hidden(t, h, "ListHistoryRuns as Boris", runs(0, 0), secrets...)
	rpctest.Hidden(t, h, "GetRecordHistory Anna's private as Boris", record(priv[0], 0), secrets...)
	if n := count(rpctest.Same(t, h, "GetRecordHistory Anna's private as Boris", record(priv[0], 0), plain)); n != 0 {
		t.Errorf("Boris reads %d changes of Anna's private booking", n)
	}
	rpctest.Fails(t, h, "GetHistoryRun Anna's private as Boris", "not_found", run(privRun))
	rpctest.Fails(t, h, "RevertHistoryRun Anna's private as Boris", "not_found", revert(privRun))
	if got := f.category(t, a, priv[1]); got != "health.pharmacy" {
		t.Errorf("Anna's private booking after Boris's revert try: %s", got)
	}
	who = a
	rpctest.Hidden(t, h, "ListHistoryRuns as Anna", runs(0, 0), borisPrivRun.String(), borisPriv[0].String(), "health.doctor")
	rpctest.Fails(t, h, "GetHistoryRun Boris's private as Anna", "not_found", run(borisPrivRun))
	rpctest.Fails(t, h, "RevertHistoryRun Boris's private as Anna", "not_found", revert(borisPrivRun))

	// Revert: the two equal pipeline runs, one through each API, answer alike (Boris changed one
	// booking of each half since: a conflict each); the preview the run showed is what happened.
	before := rpctest.Same(t, h, "GetHistoryRun pipeline", run(runRPC), plain).(map[string]any)["preview"].(map[string]any)
	viaRPC := &historyv1.RevertHistoryRunResponse{}
	if code, reason := rpctest.Call(t, h, historyv1connect.HistoryServiceRevertHistoryRunProcedure,
		&historyv1.RevertHistoryRunRequest{RunId: runRPC.String()}, viaRPC); code != http.StatusOK {
		t.Fatalf("RevertHistoryRun RPC: %d %q", code, reason)
	}
	rpcGot := rpctest.Normalize(rpctest.RESTShape(t, viaRPC), []string{"row_id"}).(map[string]any)["revert_result"]
	code, body := rpctest.Do(t, h, "POST", "/api/history/runs/"+runREST.String()+"/revert", "")
	if code != http.StatusOK {
		t.Fatalf("RevertHistoryRun REST: %d %s", code, body)
	}
	restGot := rpctest.Normalize(rpctest.REST(t, body), []string{"row_id"})
	rpctest.Equal(t, "RevertHistoryRun twins", restGot, rpcGot)
	rpctest.Equal(t, "RevertHistoryRun = preview", rpctest.Normalize(before, []string{"row_id"}), rpcGot)
	if r := rpcGot.(map[string]any); r["reverted"] != float64(2) || len(r["conflicts"].([]any)) != 1 {
		t.Errorf("revert %v", r)
	}
	for _, id := range []uuid.UUID{shared[1], shared[2], shared[4], shared[5]} {
		if got := f.category(t, a, id); got != "food.groceries" {
			t.Errorf("booking %s after the reverts: %s", id, got)
		}
	}
	if got := f.category(t, a, shared[0]); got != "food.restaurants" {
		t.Errorf("Boris's later correction overwritten: %s", got)
	}

	// Boris reverts his own change on the shared booking through the RPC; REST repeating it finds the
	// booking already back (nothing left to revert).
	who = b
	own := &historyv1.RevertHistoryRunResponse{}
	if code, reason := rpctest.Call(t, h, historyv1connect.HistoryServiceRevertHistoryRunProcedure,
		&historyv1.RevertHistoryRunRequest{RunId: borisRun.String()}, own); code != http.StatusOK || own.GetRevertResult().GetReverted() != 1 {
		t.Errorf("RevertHistoryRun Boris's own: %d %q %v", code, reason, own)
	}
	if got := f.category(t, a, shared[0]); got != "shopping.general" {
		t.Errorf("after Boris's revert: %s", got)
	}
	if code, body := rpctest.Do(t, h, "POST", "/api/history/runs/"+borisRun.String()+"/revert", ""); code != http.StatusOK ||
		rpctest.REST(t, body).(map[string]any)["reverted"] != float64(0) {
		t.Errorf("REST repeating Boris's revert: %d %s", code, body)
	}
}
