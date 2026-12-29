package documents

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	documentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1/documentsv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between POST /api/documents/bulk and DocumentService.BulkUpdateDocuments (§9.57):
// Anna's private invoice and letter and her shared lease (kept in a folder), Boris's private
// doctor's letter and shared car insurance. Each edit goes through REST, the documents go back to
// their seeded state, the same edit goes through the RPC; the answers and the documents' states
// after each must be the same. Neither member changes the other's documents: a shared one counts
// as forbidden, a private one as missing (like an unknown id). Refusals by their code, a field
// violation on the RPC where protovalidate checks the rule first.
func TestContractDocumentsBulk(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	type seed struct {
		owner scope.Scope
		vis   scope.Visibility
		loc   string
	}
	seeds := map[uuid.UUID]seed{}
	up := func(s scope.Scope, v scope.Visibility, loc string) uuid.UUID {
		t.Helper()
		d := f.upload(t, s, uniquePDF(), v)
		seeds[d.ID] = seed{s, v, loc}
		return d.ID
	}
	inv, letter, lease := up(a, scope.Private, ""), up(a, scope.Private, ""), up(a, scope.Household, "Ordner Wohnung")
	doctor, car := up(b, scope.Private, ""), up(b, scope.Household, "Handschuhfach")
	unknown := uuid.New()
	reset := func() {
		t.Helper()
		for id, sd := range seeds {
			v, l := sd.vis, sd.loc
			if _, err := f.svc.Update(ctx, sd.owner, id, Patch{Visibility: &v, OriginalLocation: &l}); err != nil {
				t.Fatal(err)
			}
		}
	}
	reset()
	// state is every document as its owner sees it.
	state := func() map[uuid.UUID]string {
		t.Helper()
		out := map[uuid.UUID]string{}
		for id, sd := range seeds {
			d, err := f.svc.Get(ctx, sd.owner, id)
			if err != nil {
				t.Fatal(err)
			}
			out[id] = fmt.Sprintf("%s|%s", d.Visibility, deref(d.OriginalLocation))
		}
		return out
	}
	seeded := state()

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) {
		mux.Handle("POST /api/documents/bulk", chain.Then(BulkHandler(f.svc, discard)))
	}, func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })

	bulkOp := func(body string, req *documentsv1.BulkUpdateDocumentsRequest) rpctest.Op {
		return rpctest.Op{Method: "POST", Target: "/api/documents/bulk", Body: body,
			Procedure: documentsv1connect.DocumentServiceBulkUpdateDocumentsProcedure, Req: req, Resp: &documentsv1.BulkUpdateDocumentsResponse{}}
	}
	ids := func(l ...uuid.UUID) ([]string, string) {
		s := make([]string, len(l))
		for i, id := range l {
			s[i] = id.String()
		}
		return s, `"` + strings.Join(s, `","`) + `"`
	}
	vis := func(v commonv1.Visibility) *commonv1.Visibility { return &v }
	// same sends the edit through REST, resets the documents and sends it through the RPC: both
	// answer alike and leave the documents alike. It returns REST's answer and the state after.
	same := func(name string, sc scope.Scope, o rpctest.Op) (map[string]any, map[uuid.UUID]string) {
		t.Helper()
		who = sc
		reset()
		code, body := rpctest.Do(t, h, o.Method, o.Target, o.Body)
		if code != http.StatusOK {
			t.Fatalf("%s: REST %d %s", name, code, body)
		}
		afterREST := state()
		reset()
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); rc != http.StatusOK {
			t.Fatalf("%s: RPC %d %q", name, rc, reason)
		}
		afterRPC := state()
		rest := rpctest.REST(t, body)
		rpctest.Equal(t, name, rest, rpctest.RESTShape(t, o.Resp))
		for id, s := range afterREST {
			if afterRPC[id] != s {
				t.Errorf("%s: %s after REST %s, after RPC %s", name, id, s, afterRPC[id])
			}
		}
		return rest.(map[string]any), afterRPC
	}
	want := func(name string, got map[string]any, matched, changed, unchanged, forbidden, missing float64) {
		t.Helper()
		w := map[string]any{"matched": matched, "changed": changed, "unchanged": unchanged, "forbidden": forbidden, "missing": missing}
		rpctest.Equal(t, name+" counts", w, got)
	}

	// Anna shares and files her papers, Boris's and an unknown id among them, one id twice.
	l, js := ids(inv, letter, lease, doctor, car, inv, unknown)
	got, st := same("Anna shares and files", a, bulkOp(`{"ids":[`+js+`],"visibility":"household","original_location":"  Ordner Steuer 2026 "}`,
		&documentsv1.BulkUpdateDocumentsRequest{Ids: l, Visibility: vis(commonv1.Visibility_VISIBILITY_HOUSEHOLD), OriginalLocation: ptrStr("  Ordner Steuer 2026 ")}))
	want("Anna shares and files", got, 6, 3, 0, 1, 2)
	for _, id := range []uuid.UUID{inv, letter, lease} {
		if st[id] != "household|Ordner Steuer 2026" {
			t.Errorf("Anna's %s: %s", id, st[id])
		}
	}
	for _, id := range []uuid.UUID{doctor, car} {
		if st[id] != seeded[id] {
			t.Errorf("Boris's %s changed: %s", id, st[id])
		}
	}

	// Anna unshares the lease and clears its folder; the private invoice only loses nothing.
	l, js = ids(lease, inv)
	got, st = same("Anna unshares", a, bulkOp(`{"ids":[`+js+`],"visibility":"private","original_location":""}`,
		&documentsv1.BulkUpdateDocumentsRequest{Ids: l, Visibility: vis(commonv1.Visibility_VISIBILITY_PRIVATE), OriginalLocation: ptrStr("")}))
	want("Anna unshares", got, 2, 1, 1, 0, 0)
	if st[lease] != "private|" {
		t.Errorf("lease: %s", st[lease])
	}

	// Boris cannot bulk-edit Anna's documents: her private ones are missing to him, her shared
	// lease forbidden; his own changes.
	l, js = ids(inv, letter)
	got, st = same("Boris on Anna's private", b, bulkOp(`{"ids":[`+js+`],"visibility":"household"}`,
		&documentsv1.BulkUpdateDocumentsRequest{Ids: l, Visibility: vis(commonv1.Visibility_VISIBILITY_HOUSEHOLD)}))
	want("Boris on Anna's private", got, 2, 0, 0, 0, 2)
	l, js = ids(inv, lease, doctor)
	got, st = same("Boris files", b, bulkOp(`{"ids":[`+js+`],"original_location":"Ordner Gesundheit"}`,
		&documentsv1.BulkUpdateDocumentsRequest{Ids: l, OriginalLocation: ptrStr("Ordner Gesundheit")}))
	want("Boris files", got, 3, 1, 0, 1, 1)
	for id, s := range st {
		if seeds[id].owner == a && s != seeded[id] {
			t.Errorf("Anna's %s changed by Boris: %s", id, s)
		}
	}
	if st[doctor] != "private|Ordner Gesundheit" {
		t.Errorf("doctor: %s", st[doctor])
	}

	// Refusals change nothing.
	reset()
	who = a
	one, oneJS := ids(inv)
	many := make([]uuid.UUID, maxBulk+1)
	for i := range many {
		many[i] = uuid.New()
	}
	manyL, manyJS := ids(many...)
	// The use case's rule: bad_request through both.
	rpctest.Fails(t, h, "BulkUpdateDocuments nothing to change", "bad_request", bulkOp(`{"ids":[`+oneJS+`]}`,
		&documentsv1.BulkUpdateDocumentsRequest{Ids: one}))
	// Rules protovalidate checks before the use case: REST's bad_request is the RPC's field
	// violation (invalid_argument), as in every module.
	for _, c := range []struct {
		name, body string
		req        *documentsv1.BulkUpdateDocumentsRequest
	}{
		{"no ids", `{"ids":[],"visibility":"household"}`, &documentsv1.BulkUpdateDocumentsRequest{Visibility: vis(commonv1.Visibility_VISIBILITY_HOUSEHOLD)}},
		{"not a uuid", `{"ids":["x"],"visibility":"household"}`, &documentsv1.BulkUpdateDocumentsRequest{Ids: []string{"x"},
			Visibility: vis(commonv1.Visibility_VISIBILITY_HOUSEHOLD)}},
		{"unknown visibility", `{"ids":[` + oneJS + `],"visibility":"public"}`, &documentsv1.BulkUpdateDocumentsRequest{Ids: one,
			Visibility: vis(commonv1.Visibility(99))}},
		{"location too long", `{"ids":[` + oneJS + `],"original_location":"` + strings.Repeat("x", MaxOriginalLocation+1) + `"}`,
			&documentsv1.BulkUpdateDocumentsRequest{Ids: one, OriginalLocation: ptrStr(strings.Repeat("x", MaxOriginalLocation+1))}},
		{"too many", `{"ids":[` + manyJS + `],"visibility":"household"}`, &documentsv1.BulkUpdateDocumentsRequest{Ids: manyL,
			Visibility: vis(commonv1.Visibility_VISIBILITY_HOUSEHOLD)}},
	} {
		o := bulkOp(c.body, c.req)
		if code, body := rpctest.Do(t, h, o.Method, o.Target, o.Body); code != http.StatusBadRequest || rpctest.Problem(t, body) != "bad_request" {
			t.Errorf("%s: REST %d %s, want bad_request", c.name, code, body)
		}
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", c.name, rc, reason)
		}
	}
	if st := state(); fmt.Sprint(st) != fmt.Sprint(seeded) {
		t.Errorf("a refusal changed documents: %v", st)
	}
}
