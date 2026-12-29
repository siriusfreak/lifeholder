package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	tokens    []Token
	err       error
	name      string
	allowMail bool
	access    Access
	revoked   uuid.UUID
	patched   map[uuid.UUID]bool
	lastPatch Patch
}

func (f *fakeUseCases) Create(_ context.Context, _ scope.Scope, name string, access Access) (Token, string, error) {
	f.name, f.allowMail, f.access = name, access.Mail, access
	return Token{ID: uuid.New(), Name: name, Hint: "wxyz", AllowMail: access.Mail, AllowWrite: access.Write, CreatedAt: t0},
		"lhmcp_secretwxyz", f.err
}

func (f *fakeUseCases) Update(_ context.Context, _ scope.Scope, id uuid.UUID, p Patch) (Token, error) {
	if f.patched == nil {
		f.patched = map[uuid.UUID]bool{}
	}
	f.lastPatch = p
	tok := Token{ID: id, Kind: KindPersonal, Name: "t", Hint: "abcd", CreatedAt: t0}
	if p.AllowWrite != nil {
		f.patched[id] = *p.AllowWrite
		tok.AllowWrite = *p.AllowWrite
	}
	if p.AllowMail != nil {
		tok.AllowMail = *p.AllowMail
	}
	return tok, f.err
}

func (f *fakeUseCases) List(context.Context, scope.Scope) ([]Token, error) { return f.tokens, f.err }

func (f *fakeUseCases) Revoke(_ context.Context, _ scope.Scope, id uuid.UUID) error {
	f.revoked = id
	return f.err
}

const origin = "https://lh.example.test"

func newREST(t *testing.T, uc UseCases, s scope.Scope) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
	Mount(mux, httpx.Chain{withScope, httpx.CSRF(origin)}, NewServer(uc, testTools(t, &fakeProposals{}), testOps(t), testPolicy), discard)
	return mux
}

func do(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTokenAPI(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	used := t0
	uc := &fakeUseCases{tokens: []Token{{ID: uuid.New(), Name: "laptop", Hint: "abcd", CreatedAt: t0, LastUsedAt: &used}}}
	h := newREST(t, uc, me)

	rec := do(h, "GET", "/api/mcp/tokens", "")
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Items []struct {
			Name       string  `json:"name"`
			LastUsedAt *string `json:"last_used_at"`
			RevokedAt  *string `json:"revoked_at"`
		} `json:"items"`
		Path       string   `json:"path"`
		Tools      []string `json:"tools"`
		MailTools  []string `json:"mail_tools"`
		WriteTools []string `json:"write_tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Name != "laptop" || list.Items[0].LastUsedAt == nil || list.Items[0].RevokedAt != nil ||
		list.Path != "/mcp" || len(list.Tools) != 3 || len(list.MailTools) != 1 ||
		strings.Join(list.WriteTools, ",") != "apply_changes,list_changes,plan_note" || strings.Contains(rec.Body.String(), "hash") {
		t.Fatalf("list = %s", rec.Body)
	}

	rec = do(h, "POST", "/api/mcp/tokens", `{"name":"Claude Code","allow_mail":true}`)
	if rec.Code != 201 || uc.name != "Claude Code" || !uc.allowMail || !strings.Contains(rec.Body.String(), `"secret":"lhmcp_secretwxyz"`) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", "/api/mcp/tokens", `{"name":"x"}`)
	if rec.Code != 201 || uc.allowMail {
		t.Fatalf("allow_mail must default to false: %d %v", rec.Code, uc.allowMail)
	}
	if uc.access.Write {
		t.Fatal("allow_write must default to false")
	}
	rec = do(h, "POST", "/api/mcp/tokens", `{"name":"rw","allow_write":true}`)
	if rec.Code != 201 || !uc.access.Write || !strings.Contains(rec.Body.String(), `"allow_write":true`) {
		t.Fatalf("create rw: %d %s", rec.Code, rec.Body)
	}
	pid := uuid.New()
	rec = do(h, "PATCH", "/api/mcp/tokens/"+pid.String(), `{"allow_write":true}`)
	if rec.Code != 200 || !uc.patched[pid] || !strings.Contains(rec.Body.String(), `"allow_write":true`) {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PATCH", "/api/mcp/tokens/"+pid.String(), `{"allow_mail":true,"enabled":true}`)
	if rec.Code != 200 || uc.lastPatch.AllowWrite != nil || uc.lastPatch.AllowMail == nil || !*uc.lastPatch.AllowMail ||
		uc.lastPatch.Enabled == nil || !*uc.lastPatch.Enabled {
		t.Fatalf("patch mail/enabled: %d %s %+v", rec.Code, rec.Body, uc.lastPatch)
	}
	if rec := do(h, "POST", "/api/mcp/tokens", `not json`); rec.Code != 400 {
		t.Fatalf("bad body: %d", rec.Code)
	}

	id := uuid.New()
	if rec := do(h, "DELETE", "/api/mcp/tokens/"+id.String(), ""); rec.Code != 204 || uc.revoked != id {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}

	for err, want := range map[error]string{ErrNotFound: "404 not_found", ErrTooMany: "409 mcp_too_many_tokens",
		ErrInvalid: "400 bad_request"} {
		uc.err = err
		rec := do(h, "POST", "/api/mcp/tokens", `{"name":"x"}`)
		var p struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		if got := strconv.Itoa(rec.Code) + " " + p.Code; got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}

	if rec := do(newREST(t, uc, scope.Scope{}), "GET", "/api/mcp/tokens", ""); rec.Code != 401 {
		t.Fatalf("no scope: %d", rec.Code)
	}
}

// TestTokenAPIOAuthRows: an OAuth row is listed with its kind and client, and the list names the
// OAuth client while OAuth is on (§9.70).
func TestTokenAPIOAuthRows(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	uc := &fakeUseCases{tokens: []Token{{ID: uuid.New(), Kind: KindOAuth, ClientID: "lifeholder-mcp", Name: "lifeholder-mcp",
		CreatedAt: t0}, {ID: uuid.New(), Kind: KindPersonal, Name: "laptop", Hint: "abcd", CreatedAt: t0}}}
	client := ""
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), me)))
		})
	}
	srv := NewServer(uc, testTools(t, &fakeProposals{}), testOps(t), testPolicy).WithOAuthClient(func() string { return client })
	Mount(mux, httpx.Chain{withScope, httpx.CSRF(origin)}, srv, discard)
	var list struct {
		Items []struct {
			Kind     string  `json:"kind"`
			ClientID *string `json:"client_id"`
		} `json:"items"`
		OAuthClientID *string `json:"oauth_client_id"`
	}
	rec := do(mux, "GET", "/api/mcp/tokens", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.OAuthClientID != nil || list.Items[0].Kind != "oauth" || list.Items[0].ClientID == nil ||
		*list.Items[0].ClientID != "lifeholder-mcp" || list.Items[1].Kind != "personal" || list.Items[1].ClientID != nil {
		t.Fatalf("list = %s", rec.Body)
	}
	client = "lifeholder-mcp"
	rec = do(mux, "GET", "/api/mcp/tokens", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.OAuthClientID == nil || *list.OAuthClientID != "lifeholder-mcp" {
		t.Fatalf("oauth on: %s", rec.Body)
	}
}
