package syshealth

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	syshealthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/syshealth/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/syshealth/v1/syshealthv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/syshealth and lifeholder.syshealth.v1.SourceHealthService (ARCH-V2
// §7.2): Anna's failing Gmail sync, Boris's working bank sync and a failing system job, through
// both APIs as each of them, the answers in the REST shape and refusals by their code. A member's
// sources and failed jobs are their own; the system's are everyone's.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractSourceHealth(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	a, b := f.hh.A, f.hh.B
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	fin := ago(5)
	gmailJob := f.job(t, &a, "mail.sync_account", "live_google", "discarded", &fin, ago(30), ago(20), ago(5))
	f.job(t, &b, "finance.sync_user", "bank", "completed", &fin)
	ecbJob := f.job(t, nil, "fx.sync", "default", "retryable", nil, ago(10))

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(f.svc)).Register(s.Public) })
	overview := op("GET", "/api/syshealth", "", syshealthv1connect.SourceHealthServiceGetSourceHealthProcedure,
		&syshealthv1.GetSourceHealthRequest{}, &syshealthv1.GetSourceHealthResponse{})
	freshness := op("GET", "/api/syshealth/freshness", "", syshealthv1connect.SourceHealthServiceGetSourceFreshnessProcedure,
		&syshealthv1.GetSourceFreshnessRequest{}, &syshealthv1.GetSourceFreshnessResponse{})
	check := op("POST", "/api/syshealth/check", "", syshealthv1connect.SourceHealthServiceCheckSourceHealthProcedure,
		&syshealthv1.CheckSourceHealthRequest{}, &syshealthv1.CheckSourceHealthResponse{})
	retry := func(id int64) rpctest.Op {
		return op("POST", "/api/syshealth/jobs/"+strconv.FormatInt(id, 10)+"/retry", "",
			syshealthv1connect.SourceHealthServiceRetrySourceJobProcedure, &syshealthv1.RetrySourceJobRequest{Id: id},
			&syshealthv1.RetrySourceJobResponse{})
	}
	failedJobs := func(v any) map[float64]bool {
		out := map[float64]bool{}
		for _, j := range v.(map[string]any)["failed_jobs"].([]any) {
			out[j.(map[string]any)["id"].(float64)] = true
		}
		return out
	}
	sources := func(v any) map[string]bool {
		out := map[string]bool{}
		for _, s := range v.(map[string]any)["sources"].([]any) {
			out[s.(map[string]any)["key"].(string)] = true
		}
		return out
	}

	got := rpctest.Same(t, h, "GetSourceHealth as Anna", overview, rpctest.Shape{})
	if jobs := failedJobs(got); !jobs[float64(gmailJob)] || !jobs[float64(ecbJob)] || !sources(got)[SourceGmail] {
		t.Errorf("Anna's overview: %v", got)
	}
	rpctest.Same(t, h, "GetSourceFreshness as Anna", freshness, rpctest.Shape{Wrap: "items"})

	// Boris: his bank and the system job; never Anna's Gmail failure, nor its retry.
	who = b
	got = rpctest.Same(t, h, "GetSourceHealth as Boris", overview, rpctest.Shape{})
	if jobs, src := failedJobs(got), sources(got); jobs[float64(gmailJob)] || !jobs[float64(ecbJob)] || src[SourceGmail] || !src[SourceBank] {
		t.Errorf("Boris's overview: %v", got)
	}
	rpctest.Hidden(t, h, "GetSourceHealth as Boris", overview, "mail.sync_account", "live_google")
	rpctest.Same(t, h, "GetSourceFreshness as Boris", freshness, rpctest.Shape{Wrap: "items"})
	rpctest.Fails(t, h, "RetrySourceJob Anna's as Boris", "not_found", retry(gmailJob))
	rpctest.Fails(t, h, "RetrySourceJob unknown", "not_found", retry(gmailJob+1000))

	// A check through each API queues one scan each.
	before := len(f.jobs.args)
	rpctest.Same(t, h, "CheckSourceHealth", check, rpctest.Shape{})
	if n := len(f.jobs.args) - before; n != 2 {
		t.Errorf("CheckSourceHealth queued %d scans, want 2", n)
	}

	// Anna retries her job through the RPC: it is queued again, and REST finds nothing left to retry.
	who = a
	if code, reason := rpctest.Call(t, h, syshealthv1connect.SourceHealthServiceRetrySourceJobProcedure,
		&syshealthv1.RetrySourceJobRequest{Id: gmailJob}, &syshealthv1.RetrySourceJobResponse{}); code != http.StatusOK {
		t.Fatalf("RetrySourceJob: %d %s", code, reason)
	}
	rpctest.Fails(t, h, "RetrySourceJob again", "not_found", retry(gmailJob))
	got = rpctest.Same(t, h, "GetSourceHealth after the retry", overview, rpctest.Shape{})
	if failedJobs(got)[float64(gmailJob)] {
		t.Errorf("the retried job is still failed: %v", got)
	}
}
