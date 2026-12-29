package pipelines

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	pipelinesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/pipelines/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/pipelines/v1/pipelinesv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/pipelines and lifeholder.pipelines.v1.PipelineService (ARCH-V2 §7.2):
// Anna's private rule «Abholung Anna» with three matched runs, Boris's household rule with one, and
// the built-in rules, through both APIs as Anna and as Boris, the answers in the REST shape and the
// refusals by their code. A private rule and its runs are its owner's alone: Boris's answers hold
// none of them, and he can neither read, change, dry-run nor delete it.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractPipelines(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	privDraft := pickupDraft(scope.Private, false)
	privDraft.Name = "Abholung Anna"
	priv := f.createRule(t, a, privDraft)
	sharedDraft := pickupDraft(scope.Household, false)
	sharedDraft.Name = "Abholung Haushalt"
	shared := f.createRule(t, b, sharedDraft)
	// Three of Anna's private parcels and one shared parcel of Boris's are ready: Anna's rule matches
	// three times, the household rule once (its owner's shared event).
	for range 3 {
		e := f.publish(t, a, "shipment.status_changed", "shipment", uuid.New(), scope.Private, "", 0)
		f.facts.byID[e.SubjectID] = map[string]any{"status": "ready_for_pickup", "carrier": "DHL"}
		f.dispatch(t, e)
	}
	e := f.publish(t, b, "shipment.status_changed", "shipment", uuid.New(), scope.Household, "", 0)
	f.facts.byID[e.SubjectID] = map[string]any{"status": "ready_for_pickup", "carrier": "Hermes"}
	f.dispatch(t, e)
	annaRuns, err := f.svc.Runs(ctx, a, &priv.ID, 0)
	if err != nil || len(annaRuns) != 3 {
		t.Fatalf("Anna's runs = %d %v", len(annaRuns), err)
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(f.svc)).Register(s.Public) })
	plain := rpctest.Shape{}
	rule := rpctest.Shape{Wrap: "rule"}
	dry := rpctest.Shape{Wrap: "dry_run_result"}
	list := func(ls string) rpctest.Op {
		target, req := "/api/pipelines/rules", &pipelinesv1.ListRulesRequest{}
		if ls != "" {
			target += "?scope=" + ls
			v := pipelinesv1.ListScope(pipelinesv1.ListScope_value["LIST_SCOPE_"+map[string]string{"mine": "MINE", "household": "HOUSEHOLD", "all": "ALL"}[ls]])
			req.Scope = &v
		}
		return op("GET", target, "", pipelinesv1connect.PipelineServiceListRulesProcedure, req, &pipelinesv1.ListRulesResponse{})
	}
	get := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/pipelines/rules/"+id.String(), "", pipelinesv1connect.PipelineServiceGetRuleProcedure,
			&pipelinesv1.GetRuleRequest{Id: id.String()}, &pipelinesv1.GetRuleResponse{})
	}
	runs := func(ruleID *uuid.UUID, limit int32) rpctest.Op {
		q, req := url.Values{}, &pipelinesv1.ListRunsRequest{}
		if ruleID != nil {
			s := ruleID.String()
			q.Set("rule_id", s)
			req.RuleId = &s
		}
		if limit > 0 {
			q.Set("limit", strconv.Itoa(int(limit)))
			req.Limit = &limit
		}
		return op("GET", "/api/pipelines/runs?"+q.Encode(), "", pipelinesv1connect.PipelineServiceListRunsProcedure, req,
			&pipelinesv1.ListRunsResponse{})
	}
	dryRun := func(id uuid.UUID, limit int32) rpctest.Op {
		body, req := "", &pipelinesv1.DryRunRuleRequest{Id: id.String()}
		if limit > 0 {
			body = `{"limit":` + strconv.Itoa(int(limit)) + `}`
			req.Limit = &limit
		}
		return op("POST", "/api/pipelines/rules/"+id.String()+"/dry-run", body, pipelinesv1connect.PipelineServiceDryRunRuleProcedure,
			req, &pipelinesv1.DryRunRuleResponse{})
	}
	catalog := op("GET", "/api/pipelines/catalog", "", pipelinesv1connect.PipelineServiceGetCatalogProcedure,
		&pipelinesv1.GetCatalogRequest{}, &pipelinesv1.GetCatalogResponse{})

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		for _, ls := range []string{"", "mine", "household", "all"} {
			rpctest.Same(t, h, n("ListRules "+ls), list(ls), plain)
		}
		rpctest.Same(t, h, n("GetRule shared"), get(shared.ID), rule)
		rpctest.Same(t, h, n("GetCatalog"), catalog, plain)
		rpctest.Same(t, h, n("ListRuns"), runs(nil, 0), plain)
		rpctest.Same(t, h, n("ListRuns shared"), runs(&shared.ID, 0), plain)
		rpctest.Same(t, h, n("DryRunRule shared"), dryRun(shared.ID, 0), dry)
		rpctest.Same(t, h, n("DryRunRule shared limit"), dryRun(shared.ID, 1), dry)
	}

	// Anna: her private rule and its runs, two by two (limit) and page by rule.
	who = a
	rpctest.Same(t, h, "GetRule private", get(priv.ID), rule)
	for _, limit := range []int32{1, 2, 3, 200} {
		got := rpctest.Same(t, h, "ListRuns private limit "+strconv.Itoa(int(limit)), runs(&priv.ID, limit), plain).(map[string]any)
		if l := got["items"].([]any); len(l) != min(3, int(limit)) {
			t.Errorf("limit %d: %d runs", limit, len(l))
		}
	}
	if got := rpctest.Same(t, h, "DryRunRule private", dryRun(priv.ID, 2), dry).(map[string]any); got["evaluated"] != float64(2) {
		t.Errorf("dry run: %v", got)
	}
	rpctest.Fails(t, h, "GetRule unknown", "not_found", get(uuid.New()))

	// Boris: nothing of Anna's private rule anywhere, and no way to act on it.
	who = b
	secrets := []string{priv.ID.String(), "Abholung Anna"}
	for _, r := range annaRuns {
		secrets = append(secrets, r.ID.String())
	}
	for _, ls := range []string{"", "mine", "household", "all"} {
		rpctest.Hidden(t, h, "ListRules as Boris "+ls, list(ls), secrets...)
	}
	rpctest.Hidden(t, h, "ListRuns as Boris", runs(nil, 200), secrets...)
	rpctest.Fails(t, h, "GetRule Anna's private as Boris", "not_found", get(priv.ID))
	rpctest.Fails(t, h, "DryRunRule Anna's private as Boris", "not_found", dryRun(priv.ID, 0))
	rpctest.Fails(t, h, "UpdateRule Anna's private as Boris", "not_found", op("PATCH", "/api/pipelines/rules/"+priv.ID.String(),
		`{"enabled":false}`, pipelinesv1connect.PipelineServiceUpdateRuleProcedure,
		&pipelinesv1.UpdateRuleRequest{Id: priv.ID.String(), Enabled: proto.Bool(false)}, &pipelinesv1.UpdateRuleResponse{}))
	rpctest.Fails(t, h, "DeleteRule Anna's private as Boris", "not_found", op("DELETE", "/api/pipelines/rules/"+priv.ID.String(), "",
		pipelinesv1connect.PipelineServiceDeleteRuleProcedure, &pipelinesv1.DeleteRuleRequest{Id: priv.ID.String()},
		&pipelinesv1.DeleteRuleResponse{}))
	// Anna may see Boris's household rule but not change it.
	who = a
	rpctest.Fails(t, h, "UpdateRule Boris's shared as Anna", "not_owner", op("PATCH", "/api/pipelines/rules/"+shared.ID.String(),
		`{"enabled":false}`, pipelinesv1connect.PipelineServiceUpdateRuleProcedure,
		&pipelinesv1.UpdateRuleRequest{Id: shared.ID.String(), Enabled: proto.Bool(false)}, &pipelinesv1.UpdateRuleResponse{}))

	// Create, RPC first: both twins hold the request's fields (steps with their params included).
	params, _ := structpb.NewStruct(map[string]any{"title": "Lieferung prüfen", "label": "Muster GmbH"})
	vis := commonv1.Visibility_VISIBILITY_PRIVATE
	create := op("POST", "/api/pipelines/rules", `{"name":"Dokument-Aufgabe","trigger_kind":"document.created",`+
		`"condition":"true","steps":[{"action":"task.create","params":{"title":"Lieferung prüfen","label":"Muster GmbH"},"auto":true}],`+
		`"visibility":"private","enabled":true}`, pipelinesv1connect.PipelineServiceCreateRuleProcedure,
		&pipelinesv1.CreateRuleRequest{Name: "Dokument-Aufgabe", TriggerKind: "document.created", Condition: proto.String("true"),
			Steps:      []*pipelinesv1.Step{{Action: "task.create", Params: params, Auto: proto.Bool(true)}},
			Visibility: &vis, Enabled: proto.Bool(true)},
		&pipelinesv1.CreateRuleResponse{})
	rpctest.Same(t, h, "CreateRule", create, rpctest.Shape{Wrap: "rule", RPCFirst: true, Ignore: []string{"id", "created_at", "updated_at"}})
	mine, err := f.svc.List(ctx, a, ListMine)
	if err != nil {
		t.Fatal(err)
	}
	var twins []Rule
	for _, r := range mine {
		if r.Name == "Dokument-Aufgabe" {
			twins = append(twins, r)
		}
	}
	if len(twins) != 2 {
		t.Fatalf("created twins: %d", len(twins))
	}
	for _, r := range twins {
		if r.TriggerKind != "document.created" || r.Condition != "true" || !r.Enabled || r.Visibility != scope.Private ||
			len(r.Steps) != 1 || r.Steps[0].Action != "task.create" || !r.Steps[0].Auto ||
			r.Steps[0].Params["title"] != "Lieferung prüfen" || r.Steps[0].Params["label"] != "Muster GmbH" {
			t.Errorf("twin %+v", r)
		}
	}
	rpctest.Fails(t, h, "CreateRule invalid", "invalid_rule", op("POST", "/api/pipelines/rules",
		`{"name":"x","trigger_kind":"shipment.status_changed","condition":"shipment.nope","steps":[{"action":"task.create","params":{"title":"t"}}]}`,
		pipelinesv1connect.PipelineServiceCreateRuleProcedure,
		&pipelinesv1.CreateRuleRequest{Name: "x", TriggerKind: "shipment.status_changed", Condition: proto.String("shipment.nope"),
			Steps: []*pipelinesv1.Step{{Action: "task.create", Params: mustStruct(t, map[string]any{"title": "t"})}}},
		&pipelinesv1.CreateRuleResponse{}))

	// Update, RPC first: rename and switch off; REST repeating it finds nothing left to change.
	id := twins[0].ID
	update := op("PATCH", "/api/pipelines/rules/"+id.String(), `{"name":"Dokument-Aufgabe 2","condition":"false","enabled":false}`,
		pipelinesv1connect.PipelineServiceUpdateRuleProcedure,
		&pipelinesv1.UpdateRuleRequest{Id: id.String(), Name: proto.String("Dokument-Aufgabe 2"), Condition: proto.String("false"),
			Enabled: proto.Bool(false)},
		&pipelinesv1.UpdateRuleResponse{})
	rpctest.Same(t, h, "UpdateRule", update, rpctest.Shape{Wrap: "rule", RPCFirst: true, Ignore: []string{"updated_at"}})
	if r, err := f.svc.Get(ctx, a, id); err != nil || r.Name != "Dokument-Aufgabe 2" || r.Condition != "false" || r.Enabled {
		t.Errorf("after update: %+v %v", r, err)
	}

	// Dry run of a draft.
	draft := op("POST", "/api/pipelines/dry-run", `{"rule":{"name":"d","trigger_kind":"shipment.status_changed",`+
		`"condition":"shipment.carrier == \"DHL\"","steps":[{"action":"task.create","params":{"title":"t"}}]},"limit":2}`,
		pipelinesv1connect.PipelineServiceDryRunDraftProcedure,
		&pipelinesv1.DryRunDraftRequest{Rule: &pipelinesv1.RuleInput{Name: "d", TriggerKind: "shipment.status_changed",
			Condition: proto.String(`shipment.carrier == "DHL"`),
			Steps:     []*pipelinesv1.Step{{Action: "task.create", Params: mustStruct(t, map[string]any{"title": "t"})}}},
			Limit: proto.Int32(2)},
		&pipelinesv1.DryRunDraftResponse{})
	rpctest.Same(t, h, "DryRunDraft", draft, dry)

	// Delete, RPC first: the RPC's rule is gone, REST then deletes nothing (not_found for both).
	del := op("DELETE", "/api/pipelines/rules/"+id.String(), "", pipelinesv1connect.PipelineServiceDeleteRuleProcedure,
		&pipelinesv1.DeleteRuleRequest{Id: id.String()}, &pipelinesv1.DeleteRuleResponse{})
	if code, reason := rpctest.Call(t, h, del.Procedure, del.Req, del.Resp); code != http.StatusOK {
		t.Fatalf("DeleteRule RPC: %d %s", code, reason)
	}
	if _, err := f.svc.Get(ctx, a, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("the RPC's deleted rule: %v", err)
	}
	rpctest.Fails(t, h, "DeleteRule again", "not_found", del)
}

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
