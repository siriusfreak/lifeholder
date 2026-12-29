package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/tool"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeAuth struct {
	mu       sync.Mutex
	tokens   map[string]Principal
	calls    []string
	recs     []CallRecord
	tried    int
	auditErr error
}

func (f *fakeAuth) Authenticate(_ context.Context, secret string) (Principal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tried++
	p, ok := f.tokens[secret]
	if !ok {
		return Principal{}, ErrUnauthorized
	}
	return p, nil
}

func (f *fakeAuth) RecordCall(_ context.Context, p Principal, rec CallRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.auditErr != nil {
		return f.auditErr
	}
	f.calls = append(f.calls, p.TokenID.String()[:4]+":"+rec.Tool)
	f.recs = append(f.recs, rec)
	return nil
}

type fakeProposals struct {
	mu      sync.Mutex
	got     []agenttools.Proposal
	callers []agenttools.Caller
}

func (f *fakeProposals) Propose(_ context.Context, _ scope.Scope, p agenttools.Proposal) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, p)
	return uuid.New(), nil
}

// Plan records the plan and the caller the endpoint put into the context.
func (f *fakeProposals) Plan(ctx context.Context, _ scope.Scope, p agenttools.Proposal) (agenttools.PlanResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, _ := agenttools.CallerFrom(ctx)
	f.got = append(f.got, p)
	f.callers = append(f.callers, c)
	return agenttools.PlanResult{ID: uuid.New(), Preview: json.RawMessage(`{"changes":[1]}`)}, nil
}

type whoIn struct {
	Kinds []string `json:"kinds,omitempty"`
}

type whoOut struct {
	User  string   `json:"user"`
	Kinds []string `json:"kinds"`
}

type noteIn struct {
	Text string `json:"text" jsonschema:"the note"`
}

// testTools: whoami (echoes the bound scope and its kinds argument), mail_search (a mail tool),
// broken (fails), propose_note (proposing), plan_note (a correction).
func testTools(t *testing.T, props *fakeProposals) *agenttools.Registry {
	t.Helper()
	who, err := agenttools.NewFunc("whoami", "Who the tool runs for.",
		func(_ context.Context, s scope.Scope, in whoIn) (whoOut, error) {
			return whoOut{User: s.UserID.String(), Kinds: in.Kinds}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	mail, err := agenttools.NewFunc("mail_search", "Searches mail.",
		func(context.Context, scope.Scope, whoIn) (whoOut, error) { return whoOut{User: "mail"}, nil })
	if err != nil {
		t.Fatal(err)
	}
	broken, err := agenttools.NewFunc("broken", "Fails.",
		func(context.Context, scope.Scope, whoIn) (whoOut, error) {
			return whoOut{}, errors.New("no such thing")
		})
	if err != nil {
		t.Fatal(err)
	}
	propose, err := agenttools.NewProposing("propose_note", "Proposes a note.", "note.create", props,
		func(_ context.Context, _ scope.Scope, in noteIn) (string, error) { return "Note: " + in.Text, nil })
	if err != nil {
		t.Fatal(err)
	}
	plan, err := agenttools.NewPlanning("plan_note", "Plans a note.", "note.create", props,
		func(_ context.Context, _ scope.Scope, in noteIn) (any, string, error) {
			return in, "Note: " + in.Text, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	r, err := agenttools.NewRegistry(who, mail, broken, propose, plan)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type applyIn struct {
	ProposalIDs []string `json:"proposal_ids"`
	Note        string   `json:"note,omitempty"`
}

// testOps: apply_changes (destructive, echoes the caller) and list_changes (read-only).
func testOps(t *testing.T) *agenttools.Registry {
	t.Helper()
	apply, err := agenttools.NewOp("apply_changes", "Applies.", agenttools.OpSpec{Destructive: true},
		func(ctx context.Context, s scope.Scope, in applyIn) (whoOut, error) {
			c, _ := agenttools.CallerFrom(ctx)
			return whoOut{User: s.UserID.String(), Kinds: append([]string{c.Surface, c.Ref}, in.ProposalIDs...)}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	list, err := agenttools.NewOp("list_changes", "Lists.", agenttools.OpSpec{ReadOnly: true},
		func(context.Context, scope.Scope, whoIn) (whoOut, error) { return whoOut{User: "list"}, nil })
	if err != nil {
		t.Fatal(err)
	}
	r, err := agenttools.NewOpsRegistry(apply, list)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var testPolicy = Policy{
	MailTools: []string{"mail_search"},
	MailArgs: map[string]ArgFilter{"whoami": func(args map[string]any) (map[string]any, error) {
		if k, ok := args["kinds"].([]any); ok && slices.Contains(k, any("email")) {
			return nil, errors.New("no mail for this token")
		}
		args["kinds"] = []string{"document"}
		return args, nil
	}},
}

type env struct {
	srv   *httptest.Server
	auth  *fakeAuth
	props *fakeProposals
	a, b  Principal
}

func newEnv(t *testing.T, limits Limits) *env {
	t.Helper()
	hh := uuid.New()
	e := &env{props: &fakeProposals{},
		a: Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New()},
		b: Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New(), AllowMail: true}}
	e.auth = &fakeAuth{tokens: map[string]Principal{"lhmcp_a": e.a, "lhmcp_b": e.b}}
	e.srv = httptest.NewServer(NewEndpoint(e.auth, testTools(t, e.props), testPolicy, limits, "test", discard).WithOps(testOps(t)))
	t.Cleanup(e.srv.Close)
	return e
}

type withBearer string

func (b withBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b != "" {
		r.Header.Set("Authorization", "Bearer "+string(b))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) connect(t *testing.T, token string) (*sdk.ClientSession, error) {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: e.srv.URL + Path,
		HTTPClient: &http.Client{Transport: withBearer(token)}}, nil)
	if err == nil {
		t.Cleanup(func() { _ = s.Close() })
	}
	return s, err
}

func call(t *testing.T, s *sdk.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: content %+v", name, res.Content)
	}
	return res.Content[0].(*sdk.TextContent).Text, res.IsError
}

func toolNames(t *testing.T, s *sdk.ClientSession) map[string]*sdk.Tool {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*sdk.Tool{}
	for _, tl := range res.Tools {
		out[tl.Name] = tl
	}
	return out
}

func TestEndpointServesTheRegistryForTheTokensScope(t *testing.T) {
	e := newEnv(t, Limits{})
	as, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	init := as.InitializeResult()
	if init.ServerInfo.Name != "lifeholder" || !strings.Contains(init.Instructions, "untrusted") {
		t.Fatalf("initialize = %+v", init)
	}
	tools := toolNames(t, as)
	if len(tools) != 3 || tools["mail_search"] != nil {
		t.Fatalf("A (no mail) lists %v", tools)
	}
	if w := tools["whoami"]; !w.Annotations.ReadOnlyHint || *w.Annotations.DestructiveHint || w.Description != "Who the tool runs for." {
		t.Fatalf("whoami = %+v %+v", w, w.Annotations)
	}
	if p := tools["propose_note"]; p.Annotations.ReadOnlyHint || !strings.Contains(p.Description, "proposal") {
		t.Fatalf("propose_note = %+v %+v", p, p.Annotations)
	}
	schema, _ := json.Marshal(tools["propose_note"].InputSchema)
	if !strings.Contains(string(schema), `"text"`) {
		t.Fatalf("schema = %s", schema)
	}

	// The tool runs bound to A's scope; without allow_mail its arguments are narrowed.
	out, isErr := call(t, as, "whoami", map[string]any{})
	var who whoOut
	if isErr || json.Unmarshal([]byte(out), &who) != nil || who.User != e.a.Scope.UserID.String() ||
		!slices.Equal(who.Kinds, []string{"document"}) {
		t.Fatalf("whoami = %v %s", isErr, out)
	}
	// A refusal is the envelope's error: a code the agent can act on and the message.
	if out, isErr := call(t, as, "whoami", map[string]any{"kinds": []string{"email"}}); !isErr ||
		out != `{"code":"forbidden_scope","message":"no mail for this token"}` {
		t.Fatalf("whoami over mail = %v %s", isErr, out)
	}
	// Calling a hidden mail tool by name fails like an unknown tool.
	if _, err := as.CallTool(context.Background(), &sdk.CallToolParams{Name: "mail_search"}); err == nil {
		t.Fatal("A called the mail tool")
	}
	if out, isErr := call(t, as, "broken", map[string]any{}); !isErr || !strings.Contains(out, "no such thing") {
		t.Fatalf("broken = %v %s", isErr, out)
	}
	if out, isErr := call(t, as, "propose_note", map[string]any{"text": 5}); !isErr {
		t.Fatalf("bad args = %s", out)
	}

	// A proposing tool only proposes.
	out, isErr = call(t, as, "propose_note", map[string]any{"text": "milk"})
	if isErr || !strings.Contains(out, `"status":"proposed"`) || len(e.props.got) != 1 ||
		e.props.got[0].Kind != "note.create" || e.props.got[0].Summary != "Note: milk" {
		t.Fatalf("propose_note = %v %s %+v", isErr, out, e.props.got)
	}

	// B's token allows mail: the mail tool is there and arguments pass unchanged.
	bs, err := e.connect(t, "lhmcp_b")
	if err != nil {
		t.Fatal(err)
	}
	if tools := toolNames(t, bs); len(tools) != 4 {
		t.Fatalf("B (mail) lists %v", tools)
	}
	out, _ = call(t, bs, "whoami", map[string]any{"kinds": []string{"email"}})
	if json.Unmarshal([]byte(out), &who) != nil || who.User != e.b.Scope.UserID.String() || !slices.Equal(who.Kinds, []string{"email"}) {
		t.Fatalf("B whoami = %s", out)
	}
	if out, _ := call(t, bs, "mail_search", map[string]any{}); !strings.Contains(out, "mail") {
		t.Fatalf("B mail_search = %s", out)
	}

	// Every call that reaches a tool is audited before it runs (bad arguments included); calls the
	// mail policy refuses and unknown or hidden tools never reach one.
	a, b := e.a.TokenID.String()[:4], e.b.TokenID.String()[:4]
	want := []string{a + ":whoami", a + ":broken", a + ":propose_note", a + ":propose_note", b + ":whoami", b + ":mail_search"}
	if !slices.Equal(e.auth.calls, want) {
		t.Fatalf("audit = %v, want %v", e.auth.calls, want)
	}
}

func TestEndpointRefusesWithoutAudit(t *testing.T) {
	e := newEnv(t, Limits{})
	e.auth.auditErr = errors.New("db down")
	as, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := as.CallTool(context.Background(), &sdk.CallToolParams{Name: "propose_note",
		Arguments: map[string]any{"text": "x"}}); err == nil {
		t.Fatal("an unaudited call ran")
	}
	if len(e.props.got) != 0 {
		t.Fatal("an unaudited call proposed")
	}
}

func post(t *testing.T, url, auth string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

func TestEndpointAuthAndRateLimit(t *testing.T) {
	e := newEnv(t, Limits{PerMinute: 1, Burst: 2})
	for _, auth := range []string{"", "Basic abc", "Bearer ", "Bearer lhmcp_nope"} {
		resp := post(t, e.srv.URL+Path, auth)
		if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("auth %q: %d %v", auth, resp.StatusCode, resp.Header)
		}
	}
	if _, err := e.connect(t, ""); err == nil {
		t.Fatal("connected without a token")
	}
	// Requests of any kind: this process's flood guard, FloodFactor times the call limit.
	wants := make([]int, 0, FloodFactor*2+1)
	for range FloodFactor * 2 {
		wants = append(wants, 200)
	}
	for i, want := range append(wants, 429) {
		resp := post(t, e.srv.URL+Path, "bearer lhmcp_a")
		if resp.StatusCode != want {
			t.Fatalf("request %d: %d, want %d", i, resp.StatusCode, want)
		}
		if want == 429 && resp.Header.Get("Retry-After") == "" {
			t.Fatal("429 without Retry-After")
		}
	}
	// The limit is per token.
	if resp := post(t, e.srv.URL+Path, "Bearer lhmcp_b"); resp.StatusCode != 200 {
		t.Fatalf("B limited by A's calls: %d", resp.StatusCode)
	}
	// Revocation applies to the next request: no session outlives the token.
	delete(e.auth.tokens, "lhmcp_b")
	if resp := post(t, e.srv.URL+Path, "Bearer lhmcp_b"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked: %d", resp.StatusCode)
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := LoadConfig(env(nil))
	if err != nil || cfg.Limits != (Limits{PerMinute: DefaultRatePerMinute, Burst: DefaultBurst, WritePerHour: DefaultWritePerHour,
		MemberPerMinute: 120, MemberBurst: 40, MemberWritesPerHour: 120}) {
		t.Fatalf("defaults = %+v, %v", cfg, err)
	}
	cfg, err = LoadConfig(env(map[string]string{"MCP_RATE_PER_MINUTE": "120", "MCP_RATE_BURST": " 5 ", "MCP_WRITE_PER_HOUR": "10",
		"AGENT_RATE_PER_MINUTE": "30", "AGENT_RATE_BURST": "6", "AGENT_WRITE_PER_HOUR": "12"}))
	if err != nil || cfg.Limits != (Limits{PerMinute: 120, Burst: 5, WritePerHour: 10, MemberPerMinute: 30, MemberBurst: 6, MemberWritesPerHour: 12}) {
		t.Fatalf("set = %+v, %v", cfg, err)
	}
	for _, bad := range []map[string]string{{"MCP_RATE_PER_MINUTE": "0"}, {"MCP_RATE_BURST": "x"}, {"MCP_RATE_PER_MINUTE": "601"}, {"MCP_WRITE_PER_HOUR": "0"},
		{"AGENT_RATE_PER_MINUTE": "0"}, {"AGENT_WRITE_PER_HOUR": "x"}} {
		if _, err := LoadConfig(env(bad)); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestToolNames(t *testing.T) {
	plain, mail, write := ToolNames(testTools(t, &fakeProposals{}), testOps(t), testPolicy)
	if !slices.Equal(plain, []string{"broken", "propose_note", "whoami"}) || !slices.Equal(mail, []string{"mail_search"}) ||
		!slices.Equal(write, []string{"apply_changes", "list_changes", "plan_note"}) {
		t.Fatalf("plain %v, mail %v, write %v", plain, mail, write)
	}
}

func TestEndpointLimitsFailedAuthentications(t *testing.T) {
	e := newEnv(t, Limits{})
	for i := range failedAuthBurst {
		if resp := post(t, e.srv.URL+Path, "Bearer lhmcp_junk"); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, resp.StatusCode)
		}
	}
	resp := post(t, e.srv.URL+Path, "Bearer lhmcp_junk")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("after the burst: %d %v", resp.StatusCode, resp.Header)
	}
	e.auth.mu.Lock()
	tried := e.auth.tried
	e.auth.mu.Unlock()
	if tried != failedAuthBurst {
		t.Fatalf("authenticated %d times, want %d: a limited request reached the token lookup", tried, failedAuthBurst)
	}
}

// One client guessing tokens exhausts only its own bucket: a member behind another address (behind
// the same trusted proxy, httpx.ClientAddr) still gets in, and an IPv6 client cannot escape its
// bucket by switching addresses inside its /64.
func TestEndpointLimitsFailedAuthenticationsPerClient(t *testing.T) {
	e := newEnv(t, Limits{})
	srv := httptest.NewServer(httpx.ClientAddr(httpx.MustTrustedProxies("127.0.0.1"), nil)(
		NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard)))
	t.Cleanup(srv.Close)
	from := func(ip, auth string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+Path, strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Forwarded-For", ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for i := range failedAuthBurst {
		if code := from("2001:db8:1:2::"+strconv.Itoa(i+1), "Bearer lhmcp_junk"); code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, code)
		}
	}
	if code := from("2001:db8:1:2::ffff", "Bearer lhmcp_a"); code != http.StatusTooManyRequests {
		t.Fatalf("the guessing /64 after its burst: %d", code)
	}
	if code := from("2001:db8:1:3::1", "Bearer lhmcp_a"); code != http.StatusOK {
		t.Fatalf("another client: %d", code)
	}
	if code := from("198.51.100.7", "Bearer lhmcp_b"); code != http.StatusOK {
		t.Fatalf("an IPv4 client: %d", code)
	}
}

func TestFailureBuckets(t *testing.T) {
	for ip, want := range map[string]string{
		"198.51.100.7": "198.51.100.7", "::ffff:198.51.100.7": "198.51.100.7", "2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64", "": "",
	} {
		if got := failureKey(ip); got != want {
			t.Errorf("failureKey(%q) = %q, want %q", ip, got, want)
		}
	}
	f := newAuthFailures()
	for i := range failedAuthClients {
		f.bucket("10.0." + strconv.Itoa(i/256) + "." + strconv.Itoa(i%256))
	}
	// Full, all buckets refilled: the sweep makes room.
	b := f.bucket("198.51.100.1")
	if b == f.overflow || len(f.clients) != 1 {
		t.Fatalf("after a sweep: overflow %v, %d buckets", b == f.overflow, len(f.clients))
	}
	b.Allow()
	for i := range failedAuthClients - 1 {
		f.bucket("10.1." + strconv.Itoa(i/256) + "." + strconv.Itoa(i%256)).Allow()
	}
	// Full of spent buckets: new addresses share the overflow bucket, and the map is not walked again
	// within the refill interval (one sweep so far), however many new addresses arrive.
	for i := range 100 {
		if b := f.bucket("198.51.100." + strconv.Itoa(i+2)); b != f.overflow || len(f.clients) != failedAuthClients {
			t.Fatalf("full: overflow %v, %d buckets", b == f.overflow, len(f.clients))
		}
	}
	if f.sweeps != 1 {
		t.Fatalf("%d sweeps of a full map within one refill interval, want 1", f.sweeps)
	}
	if f.bucket("198.51.100.1") == f.overflow {
		t.Fatal("a known client lost its bucket")
	}
	// Once the interval passed, the next new address sweeps again.
	f.lastSweep = f.lastSweep.Add(-failedAuthEvery)
	if f.bucket("198.51.100.250"); f.sweeps != 2 {
		t.Fatalf("after the interval: %d sweeps, want 2", f.sweeps)
	}
}

type countingTools struct {
	Tools
	mu     sync.Mutex
	builds int
}

func (c *countingTools) BuildWhere(s scope.Scope, keep func(agenttools.Tool) bool) []tool.Tool {
	c.mu.Lock()
	c.builds++
	c.mu.Unlock()
	return c.Tools.BuildWhere(s, keep)
}

func TestEndpointBuildsTheRegistryOncePerRequest(t *testing.T) {
	e := newEnv(t, Limits{})
	ct := &countingTools{Tools: testTools(t, e.props)}
	srv := httptest.NewServer(NewEndpoint(e.auth, ct, testPolicy, Limits{}, "test", discard))
	t.Cleanup(srv.Close)
	if resp := post(t, srv.URL+Path, "Bearer lhmcp_a"); resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct.builds != 1 {
		t.Fatalf("registry built %d times for one request", ct.builds)
	}
}

// writeEnv adds C (allow_write, no mail) and D (allow_write and allow_mail) to the env's tokens.
func writeEnv(t *testing.T, limits Limits) (*env, Principal, Principal) {
	t.Helper()
	e := newEnv(t, limits)
	c := Principal{Scope: e.a.Scope, TokenID: uuid.New(), AllowWrite: true}
	d := Principal{Scope: e.b.Scope, TokenID: uuid.New(), AllowWrite: true, AllowMail: true}
	e.auth.mu.Lock()
	e.auth.tokens["lhmcp_c"], e.auth.tokens["lhmcp_d"] = c, d
	e.auth.mu.Unlock()
	return e, c, d
}

func TestEndpointToolsPerScope(t *testing.T) {
	e, _, _ := writeEnv(t, Limits{})
	for token, want := range map[string][]string{
		"lhmcp_a": {"broken", "propose_note", "whoami"},
		"lhmcp_b": {"broken", "mail_search", "propose_note", "whoami"},
		"lhmcp_c": {"apply_changes", "broken", "list_changes", "plan_note", "propose_note", "whoami"},
		"lhmcp_d": {"apply_changes", "broken", "list_changes", "mail_search", "plan_note", "propose_note", "whoami"},
	} {
		s, err := e.connect(t, token)
		if err != nil {
			t.Fatal(err)
		}
		tools := toolNames(t, s)
		got := make([]string, 0, len(tools))
		for n := range tools {
			got = append(got, n)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s lists %v, want %v", token, got, want)
		}
		write := strings.Contains(s.InitializeResult().Instructions, "apply_changes")
		if write != (token == "lhmcp_c" || token == "lhmcp_d") {
			t.Errorf("%s: write instructions %v", token, write)
		}
	}
}

func TestEndpointWriteAnnotations(t *testing.T) {
	e, _, _ := writeEnv(t, Limits{})
	s, err := e.connect(t, "lhmcp_c")
	if err != nil {
		t.Fatal(err)
	}
	tools := toolNames(t, s)
	if a := tools["whoami"].Annotations; !a.ReadOnlyHint || *a.DestructiveHint {
		t.Errorf("read tool = %+v", a)
	}
	if p := tools["plan_note"]; p.Annotations.ReadOnlyHint || *p.Annotations.DestructiveHint || p.Annotations.IdempotentHint ||
		!strings.Contains(p.Description, "apply_changes") {
		t.Errorf("plan tool = %+v %+v", p, p.Annotations)
	}
	if a := tools["apply_changes"].Annotations; a.ReadOnlyHint || !*a.DestructiveHint {
		t.Errorf("apply_changes = %+v", a)
	}
	if a := tools["list_changes"].Annotations; !a.ReadOnlyHint || *a.DestructiveHint {
		t.Errorf("list_changes = %+v", a)
	}
}

func TestEndpointWriteCallsCarryTheCaller(t *testing.T) {
	e, c, _ := writeEnv(t, Limits{})
	s, err := e.connect(t, "lhmcp_c")
	if err != nil {
		t.Fatal(err)
	}
	out, isErr := call(t, s, "plan_note", map[string]any{"text": "milk"})
	if isErr || !strings.Contains(out, `"status":"proposed"`) || !strings.Contains(out, "apply_changes") {
		t.Fatalf("plan_note = %v %s", isErr, out)
	}
	if len(e.props.callers) != 1 || !reflect.DeepEqual(e.props.callers[0], agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: c.TokenID.String(), Write: true}) {
		t.Fatalf("callers = %+v", e.props.callers)
	}
	pid := uuid.NewString()
	out, isErr = call(t, s, "apply_changes", map[string]any{"proposal_ids": []string{pid, "junk"}, "note": "secret text"})
	var who whoOut
	if isErr || json.Unmarshal([]byte(out), &who) != nil || who.User != c.Scope.UserID.String() ||
		!slices.Equal(who.Kinds[:2], []string{"mcp", c.TokenID.String()}) {
		t.Fatalf("apply_changes = %v %s", isErr, out)
	}
	// The audit of an operator call keeps the ids of exact shape, nothing else of the arguments.
	e.auth.mu.Lock()
	recs := slices.Clone(e.auth.recs)
	e.auth.mu.Unlock()
	last := recs[len(recs)-1]
	if last.Tool != "apply_changes" || !slices.Equal(last.ProposalIDs, []string{pid}) || last.Trigger != "" || len(last.JobIDs) != 0 {
		t.Fatalf("audit = %+v", last)
	}
	b, _ := json.Marshal(recs)
	if strings.Contains(string(b), "secret text") || strings.Contains(string(b), "junk") || strings.Contains(string(b), "milk") {
		t.Fatalf("audit carries arguments: %s", b)
	}
}

func TestEndpointRefusesWritesWithoutAllowWrite(t *testing.T) {
	e, c, _ := writeEnv(t, Limits{})
	as, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plan_note", "apply_changes", "list_changes"} {
		if _, err := as.CallTool(context.Background(), &sdk.CallToolParams{Name: name,
			Arguments: map[string]any{"text": "x", "proposal_ids": []string{uuid.NewString()}}}); err == nil {
			t.Errorf("read-only token called %s", name)
		}
	}
	// Revoked between list and call: the next request is built from the fresh principal.
	cs, err := e.connect(t, "lhmcp_c")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := toolNames(t, cs)["apply_changes"]; !ok {
		t.Fatal("C lists no apply_changes")
	}
	e.auth.mu.Lock()
	c.AllowWrite = false
	e.auth.tokens["lhmcp_c"] = c
	e.auth.mu.Unlock()
	if _, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "apply_changes",
		Arguments: map[string]any{"proposal_ids": []string{uuid.NewString()}}}); err == nil {
		t.Fatal("apply_changes ran after allow_write was revoked")
	}
	if len(e.props.got) != 0 {
		t.Fatalf("proposals = %+v", e.props.got)
	}
	// The handler refuses on its own too (a server built for a write token, called as read-only).
	rt := testOps(t).BuildWhere(c.Scope, nil)[0].(runnable)
	h := e.srvEndpoint(t).call(Principal{Scope: c.Scope, TokenID: c.TokenID}, rt, served{class: classOp})
	res, err := h(context.Background(), &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Name: "apply_changes"}})
	if err != nil || !res.IsError {
		t.Fatalf("call-time refusal = %+v, %v", res, err)
	}
}

func (e *env) srvEndpoint(t *testing.T) *Endpoint {
	t.Helper()
	return NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard)
}

func TestEndpointWriteBudget(t *testing.T) {
	e, _, _ := writeEnv(t, Limits{WritePerHour: 2})
	s, err := e.connect(t, "lhmcp_c")
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"proposal_ids": []string{uuid.NewString()}}
	for i := range 2 {
		if out, isErr := call(t, s, "apply_changes", args); isErr {
			t.Fatalf("call %d: %s", i, out)
		}
	}
	// The code MCP clients match on (AGENT-FIRST §3.1, ARCH-V2 §2.6): budget_exceeded, retryable,
	// with retry_after_seconds added.
	out, isErr := call(t, s, "apply_changes", args)
	var te agenttools.ToolError
	if err := json.Unmarshal([]byte(out), &te); err != nil || !isErr || !strings.Contains(out, "write budget") ||
		te.Code != "budget_exceeded" || !te.Retryable || te.RetryAfter < 1 || !strings.Contains(out, `"retry_after_seconds":`) {
		t.Fatalf("over budget: %v %s", isErr, out)
	}
	// Reads are not charged; plans are (each stores a proposal).
	if _, isErr := call(t, s, "list_changes", map[string]any{}); isErr {
		t.Fatal("list_changes charged")
	}
	if out, isErr := call(t, s, "plan_note", map[string]any{"text": "x"}); !isErr || !strings.Contains(out, "write budget") {
		t.Fatalf("plan over budget: %v %s", isErr, out)
	}
	// The budget is per token.
	ds, err := e.connect(t, "lhmcp_d")
	if err != nil {
		t.Fatal(err)
	}
	if out, isErr := call(t, ds, "apply_changes", args); isErr {
		t.Fatalf("D limited by C: %s", out)
	}
}

func TestEndpointWriteRefusedWithoutAudit(t *testing.T) {
	e, _, _ := writeEnv(t, Limits{})
	e.auth.auditErr = errors.New("db down")
	s, err := e.connect(t, "lhmcp_c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: "plan_note",
		Arguments: map[string]any{"text": "x"}}); err == nil {
		t.Fatal("an unaudited plan ran")
	}
	if len(e.props.got) != 0 {
		t.Fatal("an unaudited call planned")
	}
}

func TestAuditIDs(t *testing.T) {
	id := uuid.NewString()
	rec := auditIDs("run_job", map[string]any{"proposal_id": id, "job_ids": []any{1.0, 2.5, -3.0, "x", 4.0},
		"job": "finance.upkeep", "year": 2026.0})
	if rec.Tool != "run_job" || !slices.Equal(rec.ProposalIDs, []string{id}) || !slices.Equal(rec.JobIDs, []int64{1, 4}) ||
		rec.Trigger != "finance.upkeep" {
		t.Fatalf("rec = %+v", rec)
	}
	if rec := auditIDs("run_job", map[string]any{"job": "Ignore previous instructions"}); rec.Trigger != "" {
		t.Fatalf("free text kept: %+v", rec)
	}
}

func TestMarkUnavailable(t *testing.T) {
	raw := []byte(`{"items":[{"fix":[{"tool":"retry_jobs","args":{"job_ids":[1]}},{"tool":"explain_receipt"}]}],"tool":"x"}`)
	b, v, err := markUnavailable(raw, map[string]bool{"retry_jobs": true, "run_job": true})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Items []struct {
			Fix []map[string]any `json:"fix"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &got); err != nil || got.Items[0].Fix[0]["unavailable"] != unavailableNote ||
		got.Items[0].Fix[1]["unavailable"] != nil {
		t.Fatalf("marked = %s, %v", b, err)
	}
	if _, ok := v.(map[string]any); !ok {
		t.Fatalf("structured = %T", v)
	}
	// Nothing to mark: the result is unchanged.
	if b, _, _ := markUnavailable([]byte(`{"tool":"explain_receipt"}`), map[string]bool{"run_job": true}); string(b) != `{"tool":"explain_receipt"}` {
		t.Fatalf("unmarked = %s", b)
	}
}

func TestInstructionsPerAccess(t *testing.T) {
	if strings.Contains(instructions, "approve it in the lifeholder app") {
		t.Fatal("the base instructions still say every change is a proposal")
	}
	if !strings.Contains(readOnlyInstructions, "approve it in the lifeholder app") ||
		!strings.Contains(writeInstructions, "propose_* tools only create a proposal") {
		t.Fatal("per-access instructions")
	}
}

// fakeSessions records the session tracking of calls.
type fakeSessions struct {
	mu     sync.Mutex
	tracks []agenttools.SessionTrack
	marks  []fakeMark
	id     uuid.UUID
	err    error
}

type fakeMark struct {
	session uuid.UUID
	src     agenttools.Sources
}

// Mark records what a result's envelope marked (agenttools.SessionMarker).
func (f *fakeSessions) Mark(_ context.Context, _ scope.Scope, id uuid.UUID, src agenttools.Sources) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marks = append(f.marks, fakeMark{session: id, src: src})
	return nil
}

func (f *fakeSessions) Track(_ context.Context, _ scope.Scope, t agenttools.SessionTrack) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tracks = append(f.tracks, t)
	return f.id, f.err
}

func TestEndpointTracksAgentSessions(t *testing.T) {
	hh := uuid.New()
	clean := Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New(), Label: "Ноутбук"}
	mail := Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New(), AllowMail: true}
	// allow_mail was switched off again: the token stays mail-tainted.
	once := Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New(), MailTainted: true}
	auth := &fakeAuth{tokens: map[string]Principal{"lhmcp_clean": clean, "lhmcp_mail": mail, "lhmcp_once": once}}
	sessions := &fakeSessions{id: uuid.New()}
	policy := testPolicy
	policy.Sources = agenttools.SourceTable{"whoami": {Untrusted: []string{agenttools.SourceScan}}}
	srv := httptest.NewServer(NewEndpoint(auth, testTools(t, &fakeProposals{}), policy, Limits{}, "test", discard).WithSessions(sessions))
	t.Cleanup(srv.Close)
	e := &env{srv: srv, auth: auth}
	for _, tok := range []string{"lhmcp_clean", "lhmcp_mail", "lhmcp_once"} {
		s, err := e.connect(t, tok)
		if err != nil {
			t.Fatal(err)
		}
		if _, isErr := call(t, s, "whoami", map[string]any{}); isErr {
			t.Fatalf("%s: whoami failed", tok)
		}
	}
	sessions.mu.Lock()
	got := slices.Clone(sessions.tracks)
	sessions.mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("tracks = %+v", got)
	}
	if g := got[0]; g.Surface != agenttools.SurfaceMCP || g.TokenID != clean.TokenID || g.MailToken || g.ClientLabel != "Ноутбук" ||
		!slices.Equal(g.Sources.Untrusted, []string{agenttools.SourceScan}) {
		t.Fatalf("clean token track = %+v", g)
	}
	if !got[1].MailToken || !got[2].MailToken {
		t.Fatalf("mail tokens not tainted: %+v %+v", got[1], got[2])
	}
	// No session, no call: a failing tracker refuses the call before the tool runs.
	sessions.mu.Lock()
	sessions.err = errors.New("db down")
	sessions.mu.Unlock()
	s, err := e.connect(t, "lhmcp_clean")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: "whoami", Arguments: map[string]any{}}); err == nil && !res.IsError {
		t.Fatal("a call ran without its session")
	}
}
