package comments

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	commentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/comments/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/comments/v1/commentsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/comments and lifeholder.comments.v1.CommentService (ARCH-V2 §7.2):
// Anna's private booking with her own note, a shared booking with Boris's question and answer, and
// a shared document with a review, through both APIs as Anna and as Boris, the answers in the REST
// shape and refusals by their code. Anna's private thread stays hers in either API: Boris neither
// reads it nor comments on it, and neither of them edits or withdraws the other's words.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractComments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	secretTx := f.booking(t, a, scope.Private, "Juwelier Geheim")
	sharedTx := f.booking(t, a, scope.Household, "Muster GmbH")
	var doc uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		doc, err = insertDocument(ctx, tx, a, scope.Household, "Nebenkostenabrechnung 2025")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	secret, err := f.svc.Post(ctx, a, KindTransaction, secretTx, PostInput{Body: "Geschenk für Boris, nicht verraten"})
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	if _, err := f.svc.Request(ctx, b, KindTransaction, sharedTx, RequestInput{Kind: RequestQuestion, AssigneeID: a.UserID,
		Body: "Was ist das für eine Abbuchung?"}); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if _, err := f.svc.Post(ctx, a, KindTransaction, sharedTx, PostInput{Body: "Die Heizungswartung"}); err != nil {
		t.Fatal(err)
	}
	f.tick()
	review, err := f.svc.Request(ctx, a, KindDocument, doc, RequestInput{Kind: RequestReview, AssigneeID: b.UserID})
	if err != nil {
		t.Fatal(err)
	}
	f.tick()

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(f.svc)).Register(s.Public) })
	plain := rpctest.Shape{}
	inbox := op("GET", "/api/comments", "", commentsv1connect.CommentServiceGetCommentsInboxProcedure,
		&commentsv1.GetCommentsInboxRequest{}, &commentsv1.GetCommentsInboxResponse{})
	summary := op("GET", "/api/comments/summary", "", commentsv1connect.CommentServiceGetCommentsSummaryProcedure,
		&commentsv1.GetCommentsSummaryRequest{}, &commentsv1.GetCommentsSummaryResponse{})
	kinds := map[string]commentsv1.SubjectKind{KindTransaction: commentsv1.SubjectKind_SUBJECT_KIND_TRANSACTION,
		KindDocument: commentsv1.SubjectKind_SUBJECT_KIND_DOCUMENT}
	view := func(kind string, id uuid.UUID) rpctest.Op {
		return op("GET", "/api/comments/subjects/"+kind+"/"+id.String(), "", commentsv1connect.CommentServiceGetSubjectCommentsProcedure,
			&commentsv1.GetSubjectCommentsRequest{SubjectKind: kinds[kind], SubjectId: id.String()}, &commentsv1.GetSubjectCommentsResponse{})
	}
	post := func(kind string, id uuid.UUID, body string) rpctest.Op {
		return op("POST", "/api/comments/subjects/"+kind+"/"+id.String()+"/comments", `{"body":"`+body+`"}`,
			commentsv1connect.CommentServicePostCommentProcedure,
			&commentsv1.PostCommentRequest{SubjectKind: kinds[kind], SubjectId: id.String(), Body: body}, &commentsv1.PostCommentResponse{})
	}
	read := func(kind string, id uuid.UUID) rpctest.Op {
		return op("POST", "/api/comments/subjects/"+kind+"/"+id.String()+"/read", "", commentsv1connect.CommentServiceReadSubjectCommentsProcedure,
			&commentsv1.ReadSubjectCommentsRequest{SubjectKind: kinds[kind], SubjectId: id.String()}, &commentsv1.ReadSubjectCommentsResponse{})
	}
	edit := func(id uuid.UUID, body string) rpctest.Op {
		return op("PATCH", "/api/comments/items/"+id.String(), `{"body":"`+body+`"}`, commentsv1connect.CommentServiceEditCommentProcedure,
			&commentsv1.EditCommentRequest{Id: id.String(), Body: body}, &commentsv1.EditCommentResponse{})
	}
	del := func(id uuid.UUID) rpctest.Op {
		return op("DELETE", "/api/comments/items/"+id.String(), "", commentsv1connect.CommentServiceDeleteCommentProcedure,
			&commentsv1.DeleteCommentRequest{Id: id.String()}, &commentsv1.DeleteCommentResponse{})
	}
	closeReq := func(id uuid.UUID, status string) rpctest.Op {
		st := commentsv1.CloseCommentRequestRequestStatus_CLOSE_COMMENT_REQUEST_REQUEST_STATUS_DONE
		if status == StatusWithdrawn {
			st = commentsv1.CloseCommentRequestRequestStatus_CLOSE_COMMENT_REQUEST_REQUEST_STATUS_WITHDRAWN
		}
		return op("POST", "/api/comments/requests/"+id.String()+"/close", `{"status":"`+status+`"}`,
			commentsv1connect.CommentServiceCloseCommentRequestProcedure,
			&commentsv1.CloseCommentRequestRequest{Id: id.String(), Status: st}, &commentsv1.CloseCommentRequestResponse{})
	}
	resolve := func(id uuid.UUID, resolved bool) rpctest.Op {
		body := `{"resolved":false}`
		if resolved {
			body = `{"resolved":true}`
		}
		return op("PUT", "/api/comments/threads/"+id.String()+"/resolved", body, commentsv1connect.CommentServiceResolveCommentThreadProcedure,
			&commentsv1.ResolveCommentThreadRequest{Id: id.String(), Resolved: resolved}, &commentsv1.ResolveCommentThreadResponse{})
	}

	// The reads as each of them.
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		got := rpctest.Same(t, h, n("GetCommentsInbox"), inbox, plain).(map[string]any)
		if items, _ := got["items"].([]any); len(items) == 0 {
			t.Errorf("%s: empty inbox", as.name)
		}
		rpctest.Same(t, h, n("GetCommentsSummary"), summary, plain)
		v := rpctest.Same(t, h, n("GetSubjectComments shared"), view(KindTransaction, sharedTx), plain).(map[string]any)
		if th := v["threads"].([]any); len(th) != 1 || len(th[0].(map[string]any)["comments"].([]any)) != 2 {
			t.Errorf("%s: shared thread %v", as.name, th)
		}
		rpctest.Same(t, h, n("GetSubjectComments document"), view(KindDocument, doc), plain)
	}
	who = a
	got := rpctest.Same(t, h, "GetSubjectComments private as Anna", view(KindTransaction, secretTx), plain).(map[string]any)
	if got["audience"] != "private" {
		t.Errorf("Anna's private booking: %v", got)
	}

	// Boris: nothing of Anna's private booking or note in any answer; he can neither read nor
	// comment on it, nor change or remove her words.
	who = b
	secrets := []string{secretTx.String(), secret.ID.String(), secret.ThreadID.String(), "Juwelier", "Geschenk"}
	rpctest.Hidden(t, h, "GetCommentsInbox as Boris", inbox, secrets...)
	rpctest.Hidden(t, h, "GetCommentsSummary as Boris", summary, secrets...)
	rpctest.Fails(t, h, "GetSubjectComments private as Boris", "not_found", view(KindTransaction, secretTx))
	rpctest.Fails(t, h, "PostComment private as Boris", "not_found", post(KindTransaction, secretTx, "?"))
	rpctest.Fails(t, h, "ReadSubjectComments private as Boris", "not_found", read(KindTransaction, secretTx))
	rpctest.Fails(t, h, "EditComment Anna's private as Boris", "not_found", edit(secret.ID, "x"))
	rpctest.Fails(t, h, "DeleteComment Anna's private as Boris", "not_found", del(secret.ID))
	rpctest.Fails(t, h, "ResolveCommentThread private as Boris", "not_found", resolve(secret.ThreadID, true))
	sharedView, err := f.svc.View(ctx, a, KindTransaction, sharedTx)
	if err != nil {
		t.Fatal(err)
	}
	annaAnswer := sharedView.Threads[0].Comments[1]
	if annaAnswer.AuthorID != a.UserID {
		t.Fatalf("Anna's answer %+v", annaAnswer)
	}
	rpctest.Fails(t, h, "EditComment Anna's as Boris", "forbidden", edit(annaAnswer.ID, "x"))
	rpctest.Fails(t, h, "DeleteComment Anna's as Boris", "forbidden", del(annaAnswer.ID))
	rpctest.Fails(t, h, "CloseCommentRequest withdraw Anna's as Boris", "forbidden", closeReq(review.ID, StatusWithdrawn))
	rpctest.Fails(t, h, "GetSubjectComments missing", "not_found", view(KindDocument, uuid.New()))
	if c, err := f.svc.View(ctx, a, KindTransaction, secretTx); err != nil || len(c.Threads[0].Comments) != 1 ||
		c.Threads[0].Comments[0].Body != secret.Body {
		t.Errorf("Anna's private note after Boris's tries: %+v %v", c, err)
	}

	// Mutations, RPC first. Boris comments on the document: both twins hold the body.
	twin := rpctest.Shape{Wrap: "comment", RPCFirst: true, Ignore: []string{"id", "created_at"}}
	c := rpctest.Same(t, h, "PostComment as Boris", post(KindDocument, doc, "Sieht richtig aus"), twin).(map[string]any)
	if c["body"] != "Sieht richtig aus" || c["mine"] != true {
		t.Errorf("Boris's comment %v", c)
	}
	dv, err := f.svc.View(ctx, b, KindDocument, doc)
	if err != nil || len(dv.Threads[0].Comments) != 2 {
		t.Fatalf("document thread after both posts: %+v %v", dv, err)
	}
	for _, cm := range dv.Threads[0].Comments {
		if cm.Body != "Sieht richtig aus" || cm.AuthorID != b.UserID {
			t.Errorf("twin %+v", cm)
		}
	}
	rpcComment, restComment := dv.Threads[0].Comments[0], dv.Threads[0].Comments[1]

	// Boris edits his comment: the RPC's change is the state REST then repeats.
	e := rpctest.Same(t, h, "EditComment as Boris", edit(rpcComment.ID, "Stimmt, bezahlt"), rpctest.Shape{Wrap: "comment", RPCFirst: true}).(map[string]any)
	if e["body"] != "Stimmt, bezahlt" || e["edited_at"] == nil {
		t.Errorf("edited %v", e)
	}

	// Boris deletes: the RPC's comment and REST's twin, each through its own API.
	if code, reason := rpctest.Call(t, h, commentsv1connect.CommentServiceDeleteCommentProcedure,
		&commentsv1.DeleteCommentRequest{Id: restComment.ID.String()}, &commentsv1.DeleteCommentResponse{}); code != http.StatusOK {
		t.Errorf("DeleteComment RPC: %d %q", code, reason)
	}
	if code, body := rpctest.Do(t, h, "DELETE", "/api/comments/items/"+rpcComment.ID.String(), ""); code != http.StatusNoContent {
		t.Errorf("DeleteComment REST: %d %s", code, body)
	}
	if dv, err := f.svc.View(ctx, b, KindDocument, doc); err != nil || len(dv.Threads[0].Comments) != 0 {
		t.Errorf("document thread after the deletes: %+v %v", dv, err)
	}
	rpctest.Fails(t, h, "DeleteComment again", "not_found", del(restComment.ID))

	// Boris asks Anna a question on the document (a repeated equal question is the same request).
	ask := op("POST", "/api/comments/subjects/document/"+doc.String()+"/requests",
		`{"kind":"question","assignee_id":"`+a.UserID.String()+`","body":"Zahlen wir das?"}`,
		commentsv1connect.CommentServiceOpenCommentRequestProcedure,
		&commentsv1.OpenCommentRequestRequest{SubjectKind: commentsv1.SubjectKind_SUBJECT_KIND_DOCUMENT, SubjectId: doc.String(),
			Kind: commentsv1.RequestKind_REQUEST_KIND_QUESTION, AssigneeId: a.UserID.String(), Body: proto.String("Zahlen wir das?")},
		&commentsv1.OpenCommentRequestResponse{})
	q := rpctest.Same(t, h, "OpenCommentRequest as Boris", ask, rpctest.Shape{Wrap: "comment_request", RPCFirst: true}).(map[string]any)
	if q["kind"] != "question" || q["assignee_id"] != a.UserID.String() || q["status"] != "open" || q["mine"] != true {
		t.Errorf("question %v", q)
	}
	qid := uuid.MustParse(q["id"].(string))
	rpctest.Fails(t, h, "OpenCommentRequest private as Boris", "not_found", op("POST",
		"/api/comments/subjects/transaction/"+secretTx.String()+"/requests", `{"kind":"review","assignee_id":"`+b.UserID.String()+`"}`,
		commentsv1connect.CommentServiceOpenCommentRequestProcedure,
		&commentsv1.OpenCommentRequestRequest{SubjectKind: commentsv1.SubjectKind_SUBJECT_KIND_TRANSACTION, SubjectId: secretTx.String(),
			Kind: commentsv1.RequestKind_REQUEST_KIND_REVIEW, AssigneeId: b.UserID.String()}, &commentsv1.OpenCommentRequestResponse{}))

	// Anna reads the document's thread, marks the question done; Boris closes the review.
	who = a
	rpctest.Same(t, h, "ReadSubjectComments as Anna", read(KindDocument, doc), rpctest.Shape{RPCFirst: true})
	if s, err := f.svc.Summary(ctx, a); err != nil || s.Unread != 0 {
		t.Errorf("Anna's unread after reading %+v %v", s, err)
	}
	done := rpctest.Same(t, h, "CloseCommentRequest done as Anna", closeReq(qid, StatusDone),
		rpctest.Shape{Wrap: "comment_request", RPCFirst: true}).(map[string]any)
	if done["status"] != "done" || done["closed_by"] != a.UserID.String() {
		t.Errorf("closed %v", done)
	}
	rpctest.Fails(t, h, "CloseCommentRequest missing", "not_found", closeReq(uuid.New(), StatusDone))

	// Anna resolves the document's thread and reopens it; both answers alike each time.
	th := dv.Threads[0].ID
	r := rpctest.Same(t, h, "ResolveCommentThread as Anna", resolve(th, true), rpctest.Shape{Wrap: "thread_head", RPCFirst: true}).(map[string]any)
	if r["resolved_at"] == nil || r["resolved_by"] != a.UserID.String() {
		t.Errorf("resolved %v", r)
	}
	if v, err := f.svc.View(ctx, a, KindDocument, doc); err != nil || len(v.Threads[0].Requests) != 2 {
		t.Errorf("the requests after resolving: %+v %v", v, err)
	} else {
		for _, q := range v.Threads[0].Requests {
			if q.Status != StatusDone {
				t.Errorf("request %s stays %s after resolving", q.ID, q.Status)
			}
		}
	}
	r = rpctest.Same(t, h, "ResolveCommentThread reopen as Anna", resolve(th, false), rpctest.Shape{Wrap: "thread_head", RPCFirst: true}).(map[string]any)
	if r["resolved_at"] != nil {
		t.Errorf("reopened %v", r)
	}

	// A request without a body that REST refuses, the RPC refuses alike.
	who = b
	rpctest.Fails(t, h, "OpenCommentRequest question without text", "bad_request", op("POST",
		"/api/comments/subjects/document/"+doc.String()+"/requests", `{"kind":"question","assignee_id":"`+a.UserID.String()+`"}`,
		commentsv1connect.CommentServiceOpenCommentRequestProcedure,
		&commentsv1.OpenCommentRequestRequest{SubjectKind: commentsv1.SubjectKind_SUBJECT_KIND_DOCUMENT, SubjectId: doc.String(),
			Kind: commentsv1.RequestKind_REQUEST_KIND_QUESTION, AssigneeId: a.UserID.String()}, &commentsv1.OpenCommentRequestResponse{}))
	rpctest.Hidden(t, h, "GetCommentsInbox as Boris at the end", inbox, secrets...)
}
