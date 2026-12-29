package llmlog

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	llmlogv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/llmlog/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/llmlog/v1/llmlogv1connect"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/llmlog and lifeholder.llmlog.v1.LlmLogService (ARCH-V2 §7.2): Anna's
// five calls (two tasks, masked and kept classes) and Boris's one, through both APIs as each of
// them, page by page, the answers in the REST shape. The log and the redaction switches are each
// person's own: neither API shows or clears the spouse's.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractLlmLog(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	now := time.Now().UTC().Truncate(time.Second)
	m, _ := newModule(t, d, now)
	svc := m.Service()
	ctx := context.Background()
	logCall := func(sc scope.Scope, task string, ago time.Duration, red llm.Redaction) {
		svc.LogCall(ctx, llm.Call{Scope: sc, Task: task, Provider: "anthropic", Model: "claude-haiku-5-5",
			StartedAt: now.Add(-ago), Duration: 1200 * time.Millisecond, Outcome: llm.OutcomeOK,
			Usage: llm.Usage{InputTokens: 120, OutputTokens: 30, CacheReadTokens: 7}, Redaction: red})
	}
	for i, task := range []string{"mail_classification.v1", "finance_categorize", "mail_classification.v1", "finance_categorize", "mail_classification.v1"} {
		logCall(hh.A, task, time.Duration(i+1)*time.Hour, llm.Redaction{Masked: map[llm.Class]int{llm.ClassIBAN: i + 1},
			Kept: map[llm.Class]llm.Kept{llm.ClassPhone: {N: 1, Reason: llm.KeptByTask}}, Attachments: i % 2})
	}
	logCall(hh.B, "boris_only_task", 30*time.Minute, llm.Redaction{})
	mine, err := svc.List(ctx, hh.A, "", 50, "")
	if err != nil || len(mine.Items) != 5 {
		t.Fatalf("Anna's log = %d %v", len(mine.Items), err)
	}

	who := hh.A
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(svc)).Register(s.Public) })
	list := func(cursor string, limit int32, task string) rpctest.Op {
		q, req := url.Values{}, &llmlogv1.ListLlmCallsRequest{}
		if cursor != "" {
			q.Set("cursor", cursor)
			req.Cursor = &cursor
		}
		if limit > 0 {
			q.Set("limit", itoa(limit))
			req.Limit = &limit
		}
		if task != "" {
			q.Set("task", task)
			req.Task = &task
		}
		return op("GET", "/api/llmlog/calls?"+q.Encode(), "", llmlogv1connect.LlmLogServiceListLlmCallsProcedure, req,
			&llmlogv1.ListLlmCallsResponse{})
	}
	plain := rpctest.Shape{}

	// Anna pages through her log two by two: page 2 and 3 come from the cursor of the one before.
	seen := map[any]bool{}
	cursor := ""
	for page := 1; ; page++ {
		got := rpctest.Same(t, h, "ListLlmCalls page "+itoa(int32(page)), list(cursor, 2, ""), plain).(map[string]any)
		for _, it := range got["items"].([]any) {
			seen[it.(map[string]any)["id"]] = true
		}
		next, _ := got["next_cursor"].(string)
		if next == "" {
			if page != 3 {
				t.Errorf("%d pages, want 3", page)
			}
			break
		}
		cursor = next
	}
	if len(seen) != 5 {
		t.Errorf("Anna's pages hold %d calls, want 5", len(seen))
	}
	if got := rpctest.Same(t, h, "ListLlmCalls by task", list("", 0, "finance_categorize"), plain).(map[string]any); len(got["items"].([]any)) != 2 {
		t.Errorf("finance_categorize calls: %v", got["items"])
	}
	rpctest.Fails(t, h, "ListLlmCalls bad cursor", "bad_request", list("!!", 0, ""))

	// Boris sees his call alone, in either API.
	who = hh.B
	got := rpctest.Same(t, h, "ListLlmCalls as Boris", list("", 0, ""), plain).(map[string]any)
	if items := got["items"].([]any); len(items) != 1 || items[0].(map[string]any)["task"] != "boris_only_task" {
		t.Errorf("Boris's log: %v", items)
	}
	secrets := []string{"mail_classification.v1", "finance_categorize"}
	for _, it := range mine.Items {
		secrets = append(secrets, it.ID.String())
	}
	rpctest.Hidden(t, h, "ListLlmCalls as Boris", list("", 0, ""), secrets...)

	// Settings: each person's own. Boris switches phone masking off, RPC first; Anna's stay.
	getSettings := op("GET", "/api/llmlog/settings", "", llmlogv1connect.LlmLogServiceGetRedactionSettingsProcedure,
		&llmlogv1.GetRedactionSettingsRequest{}, &llmlogv1.GetRedactionSettingsResponse{})
	rpctest.Same(t, h, "GetRedactionSettings as Boris", getSettings, rpctest.Shape{Wrap: "settings"})
	put := op("PUT", "/api/llmlog/settings", `{"disabled":["phone"]}`, llmlogv1connect.LlmLogServicePutRedactionSettingsProcedure,
		&llmlogv1.PutRedactionSettingsRequest{Disabled: []llmlogv1.RedactionClass{llmlogv1.RedactionClass_REDACTION_CLASS_PHONE}},
		&llmlogv1.PutRedactionSettingsResponse{})
	rpctest.Same(t, h, "PutRedactionSettings as Boris", put, rpctest.Shape{Wrap: "settings", RPCFirst: true})
	if st, err := svc.Settings(ctx, hh.B); err != nil || len(st.Disabled) != 1 || st.Disabled[0] != llm.ClassPhone {
		t.Errorf("Boris's settings %+v %v", st, err)
	}
	if st, err := svc.Settings(ctx, hh.A); err != nil || len(st.Disabled) != 0 {
		t.Errorf("Anna's settings changed: %+v %v", st, err)
	}
	if code, _ := rpctest.Call(t, h, llmlogv1connect.LlmLogServicePutRedactionSettingsProcedure,
		&llmlogv1.PutRedactionSettingsRequest{Disabled: []llmlogv1.RedactionClass{0}}, &llmlogv1.PutRedactionSettingsResponse{}); code != http.StatusBadRequest {
		t.Errorf("an unspecified class: %d", code)
	}

	// Boris clears his log through the RPC: his call is gone, Anna's five stay.
	clear := op("DELETE", "/api/llmlog/calls", "", llmlogv1connect.LlmLogServiceClearLlmCallsProcedure,
		&llmlogv1.ClearLlmCallsRequest{}, &llmlogv1.ClearLlmCallsResponse{})
	rpctest.Same(t, h, "ClearLlmCalls as Boris", clear, rpctest.Shape{RPCFirst: true})
	if p, err := svc.List(ctx, hh.B, "", 50, ""); err != nil || len(p.Items) != 0 {
		t.Errorf("Boris's log after clear: %d %v", len(p.Items), err)
	}
	if p, err := svc.List(ctx, hh.A, "", 50, ""); err != nil || len(p.Items) != 5 {
		t.Errorf("Anna's log after Boris cleared his: %d %v", len(p.Items), err)
	}
}

func itoa(n int32) string { return strconv.Itoa(int(n)) }
