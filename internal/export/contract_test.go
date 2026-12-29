package export

import (
	"context"
	"net/http"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	exportv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/export/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/export/v1/exportv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/export and lifeholder.export.v1.ExportService (ARCH-V2 §7.2): Anna's
// tax-advisor archive and Boris's full one, through both APIs as each of them, the answers in the
// REST shape and refusals by their code. Export runs are private to their person: neither API
// shows the spouse's runs or lets the spouse delete them. The archive itself stays a plain HTTP
// download (§2.5).

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractExport(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { f.mod.Routes(mux, chain) },
		func(s *rpc.Servers) { f.mod.RPC(s) })
	overview := op("GET", "/api/export", "", exportv1connect.ExportServiceGetExportOverviewProcedure,
		&exportv1.GetExportOverviewRequest{}, &exportv1.GetExportOverviewResponse{})
	create := func(body string, req *exportv1.CreateExportRunRequest) rpctest.Op {
		return op("POST", "/api/export/runs", body, exportv1connect.ExportServiceCreateExportRunProcedure, req,
			&exportv1.CreateExportRunResponse{})
	}
	del := func(id string) rpctest.Op {
		return op("DELETE", "/api/export/runs/"+id, "", exportv1connect.ExportServiceDeleteExportRunProcedure,
			&exportv1.DeleteExportRunRequest{Id: id}, &exportv1.DeleteExportRunResponse{})
	}
	plain := rpctest.Shape{}

	rpctest.Same(t, h, "GetExportOverview empty", overview, plain)
	// Mail needs the explicit tick in either API.
	rpctest.Fails(t, h, "CreateExportRun mail unconfirmed", "mail_confirm_required", create(`{"preset":"full","lang":"de","include_mail":true}`,
		&exportv1.CreateExportRunRequest{Preset: exportv1.Preset_PRESET_FULL, Lang: exportv1.Lang_LANG_DE, IncludeMail: proto.Bool(true)}))

	// The language as a tag (ADR 0009 §3): a disagreement with the deprecated enum and a language
	// without archive texts are refused by both APIs.
	rpctest.Fails(t, h, "CreateExportRun lang and lang_tag disagree", "invalid", create(`{"preset":"full","lang":"de","lang_tag":"en"}`,
		&exportv1.CreateExportRunRequest{Preset: exportv1.Preset_PRESET_FULL, Lang: exportv1.Lang_LANG_DE, LangTag: proto.String("en")}))
	rpctest.Fails(t, h, "CreateExportRun lang_tag without texts", "invalid", create(`{"preset":"full","lang_tag":"fr"}`,
		&exportv1.CreateExportRunRequest{Preset: exportv1.Preset_PRESET_FULL, LangTag: proto.String("fr")}))

	// Anna's run through the RPC: the stored run holds every field the request set.
	year := int32(2025)
	createA := create(`{"preset":"tax_advisor","tax_year":2025,"lang":"en","include_household":true,"include_files":false}`,
		&exportv1.CreateExportRunRequest{Preset: exportv1.Preset_PRESET_TAX_ADVISOR, TaxYear: &year, Lang: exportv1.Lang_LANG_EN,
			IncludeHousehold: proto.Bool(true), IncludeFiles: proto.Bool(false)})
	resp := &exportv1.CreateExportRunResponse{}
	if code, reason := rpctest.Call(t, h, createA.Procedure, createA.Req, resp); code != http.StatusOK {
		t.Fatalf("CreateExportRun: %d %s", code, reason)
	}
	o, err := f.svc.Overview(ctx, a)
	if err != nil || len(o.Runs) != 1 {
		t.Fatalf("overview after create: %+v %v", o, err)
	}
	run := o.Runs[0]
	if run.ID.String() != resp.GetRun().GetId() || run.Preset != PresetTaxAdvisor || run.TaxYear == nil || *run.TaxYear != 2025 ||
		run.Lang != "en" || !run.IncludeHousehold || run.IncludeFiles || run.Status != StatusQueued {
		t.Errorf("stored run %+v, answer %v", run, resp.GetRun())
	}
	// One run at a time, in either API.
	rpctest.Fails(t, h, "CreateExportRun while running", "already_running", createA)
	if err := f.svc.Build(ctx, a, run.ID); err != nil {
		t.Fatal(err)
	}
	got := rpctest.Same(t, h, "GetExportOverview as Anna", overview, plain).(map[string]any)
	if runs := got["runs"].([]any); len(runs) != 1 || runs[0].(map[string]any)["status"] != "done" {
		t.Errorf("Anna's runs: %v", runs)
	}

	// Boris: his own run through REST; he sees neither Anna's run nor deletes it.
	who = b
	rpctest.Hidden(t, h, "GetExportOverview as Boris", overview, run.ID.String())
	rpctest.Fails(t, h, "DeleteExportRun Anna's as Boris", "not_found", del(run.ID.String()))
	if code, body := rpctest.Do(t, h, "POST", "/api/export/runs", `{"preset":"full","lang_tag":"ru"}`); code != http.StatusAccepted {
		t.Fatalf("Boris's create: %d %s", code, body)
	}
	got = rpctest.Same(t, h, "GetExportOverview as Boris", overview, plain).(map[string]any)
	runsB := got["runs"].([]any)
	if len(runsB) != 1 || runsB[0].(map[string]any)["lang"] != "ru" || runsB[0].(map[string]any)["lang_tag"] != "ru" {
		t.Fatalf("Boris's runs: %v", runsB)
	}
	idB := runsB[0].(map[string]any)["id"].(string)
	who = a
	rpctest.Hidden(t, h, "GetExportOverview as Anna", overview, idB)
	if o, err := f.svc.Overview(ctx, a); err != nil || len(o.Runs) != 1 {
		t.Errorf("Anna's runs after Boris's attempts: %+v %v", o.Runs, err)
	}

	// Anna deletes her run through the RPC; then both APIs find nothing to delete.
	if code, reason := rpctest.Call(t, h, exportv1connect.ExportServiceDeleteExportRunProcedure,
		&exportv1.DeleteExportRunRequest{Id: run.ID.String()}, &exportv1.DeleteExportRunResponse{}); code != http.StatusOK {
		t.Fatalf("DeleteExportRun: %d %s", code, reason)
	}
	if o, err := f.svc.Overview(ctx, a); err != nil || len(o.Runs) != 0 {
		t.Errorf("Anna's runs after delete: %+v %v", o.Runs, err)
	}
	rpctest.Fails(t, h, "DeleteExportRun again", "not_found", del(run.ID.String()))
	if code, _ := rpctest.Call(t, h, exportv1connect.ExportServiceCreateExportRunProcedure,
		&exportv1.CreateExportRunRequest{Lang: exportv1.Lang_LANG_DE}, &exportv1.CreateExportRunResponse{}); code != http.StatusBadRequest {
		t.Errorf("a run without a preset: %d", code)
	}
}
