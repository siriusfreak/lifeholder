package agent

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/agent and lifeholder.agent.v1.ChatService (ARCH-V2 §7.2): Anna's two
// conversations (one with a tool call and a cited record, one renamed) and Boris's one, through both
// APIs as each of them, the answers in the REST shape and the refusals by their code. Chat sessions
// are private to their person: Boris's answers hold none of Anna's ids, titles or messages, and he
// can neither read, rename nor delete them. The streaming turn stays plain HTTP and is not here.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractChat(t *testing.T) {
	f := newFixture(t,
		call("search_records", map[string]any{"query": "Muster GmbH Rechnung"}),
		say("Die Rechnung von Muster GmbH über 860 EUR ist bezahlt."),
		say("Annas zweite Antwort zur Wohnung."),
		say("Boris' Antwort zum Urlaub."),
	)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	s1 := f.session(t, a)
	f.turn(t, ctx, a, s1.ID, "Ist die Rechnung von Muster GmbH bezahlt?")
	s2 := f.session(t, a)
	f.turn(t, ctx, a, s2.ID, "Annas geheime Frage zur Wohnung")
	if _, err := f.svc.RenameSession(ctx, a, s2.ID, "Annas Wohnung"); err != nil {
		t.Fatal(err)
	}
	sb := f.session(t, b)
	f.turn(t, ctx, b, sb.ID, "Boris fragt nach dem Urlaub")

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, f.svc, discard, Heartbeat) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(f.svc)).Register(s.Public) })
	plain := rpctest.Shape{}
	info := op("GET", "/api/agent/info", "", agentv1connect.ChatServiceGetAgentInfoProcedure, &agentv1.GetAgentInfoRequest{},
		&agentv1.GetAgentInfoResponse{})
	list := op("GET", "/api/agent/sessions", "", agentv1connect.ChatServiceListSessionsProcedure, &agentv1.ListSessionsRequest{},
		&agentv1.ListSessionsResponse{})
	messages := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/agent/sessions/"+id.String()+"/messages", "", agentv1connect.ChatServiceListMessagesProcedure,
			&agentv1.ListMessagesRequest{Id: id.String()}, &agentv1.ListMessagesResponse{})
	}
	rename := func(id uuid.UUID, title string) rpctest.Op {
		return op("PATCH", "/api/agent/sessions/"+id.String(), `{"title":"`+title+`"}`, agentv1connect.ChatServiceRenameSessionProcedure,
			&agentv1.RenameSessionRequest{Id: id.String(), Title: title}, &agentv1.RenameSessionResponse{})
	}
	del := func(id uuid.UUID) rpctest.Op {
		return op("DELETE", "/api/agent/sessions/"+id.String(), "", agentv1connect.ChatServiceDeleteSessionProcedure,
			&agentv1.DeleteSessionRequest{Id: id.String()}, &agentv1.DeleteSessionResponse{})
	}

	for _, as := range []struct {
		name string
		sc   scope.Scope
		own  []uuid.UUID
	}{{"Anna", a, []uuid.UUID{s1.ID, s2.ID}}, {"Boris", b, []uuid.UUID{sb.ID}}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		rpctest.Same(t, h, n("GetAgentInfo"), info, plain)
		got := rpctest.Same(t, h, n("ListSessions"), list, plain).(map[string]any)
		if items := got["items"].([]any); len(items) != len(as.own) {
			t.Errorf("%s: %d sessions, want %d", as.name, len(items), len(as.own))
		}
		for _, id := range as.own {
			got := rpctest.Same(t, h, n("ListMessages "+id.String()), messages(id), plain).(map[string]any)
			if msgs, _ := got["items"].([]any); len(msgs) < 2 {
				t.Errorf("%s: session %s has %d messages", as.name, id, len(msgs))
			}
		}
	}

	// Boris: nothing of Anna's conversations, and no way to act on them.
	who = b
	secrets := []string{s1.ID.String(), s2.ID.String(), "Annas Wohnung", "Muster GmbH", "geheime Frage", "860 EUR"}
	rpctest.Hidden(t, h, "ListSessions as Boris", list, secrets...)
	rpctest.Hidden(t, h, "ListMessages own as Boris", messages(sb.ID), secrets...)
	for _, id := range []uuid.UUID{s1.ID, s2.ID} {
		rpctest.Fails(t, h, "ListMessages Anna's as Boris", "not_found", messages(id))
		rpctest.Fails(t, h, "RenameSession Anna's as Boris", "not_found", rename(id, "Boris war hier"))
		rpctest.Fails(t, h, "DeleteSession Anna's as Boris", "not_found", del(id))
	}
	if ss, err := f.svc.ListSessions(ctx, a); err != nil || len(ss) != 2 {
		t.Fatalf("Anna's sessions after Boris's tries: %d %v", len(ss), err)
	}

	// Anna: create (RPC first, both twins hold the title), rename, delete.
	who = a
	create := op("POST", "/api/agent/sessions", `{"title":"Steuer 2026"}`, agentv1connect.ChatServiceCreateSessionProcedure,
		&agentv1.CreateSessionRequest{Title: proto.String("Steuer 2026")}, &agentv1.CreateSessionResponse{})
	rpctest.Same(t, h, "CreateSession", create, rpctest.Shape{Wrap: "session", RPCFirst: true, Ignore: []string{"id", "created_at"}})
	rpctest.Same(t, h, "CreateSession untitled", op("POST", "/api/agent/sessions", `{}`, agentv1connect.ChatServiceCreateSessionProcedure,
		&agentv1.CreateSessionRequest{}, &agentv1.CreateSessionResponse{}), rpctest.Shape{Wrap: "session", RPCFirst: true,
		Ignore: []string{"id", "created_at"}})
	ss, err := f.svc.ListSessions(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	var twins []uuid.UUID
	for _, s := range ss {
		if s.Title == "Steuer 2026" {
			twins = append(twins, s.ID)
		}
	}
	if len(twins) != 2 || len(ss) != 6 {
		t.Fatalf("created: %d titled, %d sessions", len(twins), len(ss))
	}
	rpctest.Same(t, h, "RenameSession", rename(twins[0], "Steuer 2026 Belege"), rpctest.Shape{Wrap: "session", RPCFirst: true})
	if got, _, err := f.svc.Messages(ctx, a, twins[0]); err != nil || got.Title != "Steuer 2026 Belege" {
		t.Errorf("after rename: %+v %v", got, err)
	}
	if code, _ := rpctest.Call(t, h, agentv1connect.ChatServiceRenameSessionProcedure,
		&agentv1.RenameSessionRequest{Id: twins[0].String()}, &agentv1.RenameSessionResponse{}); code != http.StatusBadRequest {
		t.Errorf("an empty title: %d", code)
	}
	d := del(twins[0])
	if code, reason := rpctest.Call(t, h, d.Procedure, d.Req, d.Resp); code != http.StatusOK {
		t.Fatalf("DeleteSession RPC: %d %s", code, reason)
	}
	if _, _, err := f.svc.Messages(ctx, a, twins[0]); !errors.Is(err, ErrNotFound) {
		t.Errorf("the RPC's deleted session: %v", err)
	}
	rpctest.Fails(t, h, "DeleteSession again", "not_found", d)
	rpctest.Fails(t, h, "ListMessages unknown", "not_found", messages(uuid.New()))
}
