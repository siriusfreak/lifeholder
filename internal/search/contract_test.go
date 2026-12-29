package search

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	searchv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/search/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/search/v1/searchv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/search and lifeholder.search.v1.SearchService (ARCH-V2 §7.2): notes
// and mails of Anna and Boris, private and shared, all about «Muster GmbH», searched through both
// APIs as each of them with every scope, kind filter and limit, the answers in the REST shape.
// Anna's private records never reach Boris's answers (hits or coverage), in either API. The RPC
// is a POST (IDEMPOTENT): the query text stays out of access logs.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractSearch(t *testing.T) {
	f := newFixture(t, false)
	a, b := f.hh.A, f.hh.B
	annaPriv := []uuid.UUID{
		f.note(t, a, scope.Private, "de", "Kaufvertrag Muster GmbH, Annas private Notiz zur Wohnung"),
		f.note(t, a, scope.Private, "de", "Muster GmbH Gehaltsabrechnung Anna vertraulich"),
	}
	f.note(t, a, scope.Household, "de", "Muster GmbH Rechnung für den Haushalt, gemeinsam bezahlt")
	f.note(t, b, scope.Private, "de", "Muster GmbH Bewerbung Boris")
	f.note(t, b, scope.Household, "de", "Muster GmbH Lieferung an den Haushalt")
	mailID := uuid.New()
	f.mails.set(mailID, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"Muster GmbH schreibt Anna eine private Mail"}})
	if _, err := f.index.Index(t.Context(), a, "email", mailID); err != nil {
		t.Fatal(err)
	}
	annaPriv = append(annaPriv, mailID)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(f.svc)).Register(s.Public) })
	scopes := map[string]searchv1.SearchScope{"mine": searchv1.SearchScope_SEARCH_SCOPE_MINE,
		"household": searchv1.SearchScope_SEARCH_SCOPE_HOUSEHOLD, "all": searchv1.SearchScope_SEARCH_SCOPE_ALL}
	search := func(text, ls string, kinds []string, limit int32) rpctest.Op {
		q, req := url.Values{}, &searchv1.SearchRequest{Q: text, Kind: kinds}
		q.Set("q", text)
		if ls != "" {
			q.Set("scope", ls)
			v := scopes[ls]
			req.Scope = &v
		}
		for _, k := range kinds {
			q.Add("kind", k)
		}
		if limit > 0 {
			q.Set("limit", strconv.Itoa(int(limit)))
			req.Limit = &limit
		}
		return op("GET", "/api/search?"+q.Encode(), "", searchv1connect.SearchServiceSearchProcedure, req, &searchv1.SearchResponse{})
	}
	coverage := func(ls string) rpctest.Op {
		target, req := "/api/search/coverage", &searchv1.SearchCoverageRequest{}
		if ls != "" {
			target += "?scope=" + ls
			v := scopes[ls]
			req.Scope = &v
		}
		return op("GET", target, "", searchv1connect.SearchServiceSearchCoverageProcedure, req, &searchv1.SearchCoverageResponse{})
	}
	plain := rpctest.Shape{}

	for _, as := range []struct {
		name string
		sc   scope.Scope
		all  int // hits of «Muster» with every scope
	}{{"Anna", a, 5}, {"Boris", b, 3}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		for _, ls := range []string{"", "mine", "household", "all"} {
			rpctest.Same(t, h, n("Search "+ls), search("Muster", ls, nil, 0), plain)
			rpctest.Same(t, h, n("SearchCoverage "+ls), coverage(ls), plain)
		}
		got := rpctest.Same(t, h, n("Search all"), search("Muster", "all", nil, 50), plain).(map[string]any)
		if items, _ := got["items"].([]any); len(items) != as.all {
			t.Errorf("%s: %d hits, want %d", as.name, len(items), as.all)
		}
		for _, limit := range []int32{1, 2} {
			got := rpctest.Same(t, h, n("Search limit "+strconv.Itoa(int(limit))), search("Muster", "all", nil, limit), plain).(map[string]any)
			if items, _ := got["items"].([]any); len(items) != int(limit) {
				t.Errorf("%s: %d hits with limit %d", as.name, len(items), limit)
			}
		}
		rpctest.Same(t, h, n("Search kind note"), search("Muster", "all", []string{"note"}, 0), plain)
		rpctest.Same(t, h, n("Search kinds"), search("Muster", "all", []string{"note", "email"}, 0), plain)
		rpctest.Same(t, h, n("Search nothing"), search("Zebrastreifen", "", nil, 0), plain)
	}

	// Boris: none of Anna's private records, by any scope or kind.
	who = b
	secrets := []string{"Kaufvertrag", "Gehaltsabrechnung", "private Mail"}
	for _, id := range annaPriv {
		secrets = append(secrets, id.String(), id.String()[:8])
	}
	for _, ls := range []string{"", "mine", "household", "all"} {
		rpctest.Hidden(t, h, "Search as Boris "+ls, search("Muster", ls, nil, 50), secrets...)
		rpctest.Hidden(t, h, "Search mail as Boris "+ls, search("Muster", ls, []string{"email"}, 50), secrets...)
	}

	// The RPC is a POST that never takes the query string; a blank query is refused by both.
	if code, _ := rpctest.Call(t, h, searchv1connect.SearchServiceSearchProcedure, &searchv1.SearchRequest{},
		&searchv1.SearchResponse{}); code != http.StatusBadRequest {
		t.Errorf("an empty query: %d", code)
	}
	rpctest.Fails(t, h, "Search blank", "bad_request", search("   ", "", nil, 0))
}
