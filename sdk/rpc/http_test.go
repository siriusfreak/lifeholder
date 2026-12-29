package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/uuid"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const origin = "https://lifeholder.example.test"

// fakeAuth stands in for the gateway-token auth middleware: a "Bearer member" is a member.
func fakeAuth(sc scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer member" {
				httpx.WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "")
				return
			}
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), sc)))
		})
	}
}

// plainWriter hides http.Flusher like the access-log and idempotency recorders do; like them it
// offers Unwrap, which http.ResponseController follows.
func plainWriter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(unwrapOnly{w}, r)
	})
}

type unwrapOnly struct{ w http.ResponseWriter }

func (u unwrapOnly) Header() http.Header         { return u.w.Header() }
func (u unwrapOnly) Write(p []byte) (int, error) { return u.w.Write(p) }
func (u unwrapOnly) WriteHeader(code int)        { u.w.WriteHeader(code) }
func (u unwrapOnly) Unwrap() http.ResponseWriter { return u.w }

type app struct {
	srv    *httptest.Server
	seen   *seen
	agent  *seen
	scope  scope.Scope
	server *rpc.Servers
}

// newApp mounts the test services the way server does: the REST chain (auth, history,
// CSRF) around each procedure, the unknown-service 404 in front of the SPA.
func newApp(t *testing.T, h2c bool, writeTimeout ...time.Duration) *app {
	t.Helper()
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	servers, err := rpc.New(rpc.Config{Logger: slog.New(slog.DiscardHandler), HistoryKinds: map[string]history.Kind{pageProc: history.Import}})
	if err != nil {
		t.Fatal(err)
	}
	a := &app{seen: &seen{}, agent: &seen{}, scope: sc, server: servers}
	servers.Public.Register(
		unary(echoSpec, newMoney, echo(a.seen, failByCurrency)),
		unary(pageSpec, newMoney, func(ctx context.Context, m *commonv1.Money) (*commonv1.PageInfo, error) {
			a.seen.record(ctx)
			return &commonv1.PageInfo{}, nil
		}),
		connect.Method{Spec: countSpec, Handler: count},
	)
	servers.Agent.Register(unary(agentSpec, newMoney, echo(a.agent, nil)))
	chain := httpx.Chain{plainWriter, fakeAuth(sc), history.Middleware, httpx.CSRF(origin)}
	mux := http.NewServeMux()
	if err := servers.Mount(mux, chain); err != nil {
		t.Fatal(err)
	}
	mux.Handle("/", rpc.UnknownService(chain, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<!doctype html>spa")
	})))
	a.srv = httptest.NewUnstartedServer(mux)
	if len(writeTimeout) > 0 {
		a.srv.Config.WriteTimeout = writeTimeout[0]
	}
	if h2c {
		var p http.Protocols
		p.SetHTTP1(true)
		p.SetUnencryptedHTTP2(true)
		a.srv.Config.Protocols = &p
	}
	a.srv.Start()
	t.Cleanup(a.srv.Close)
	return a
}

func browserHeaders(r *http.Request) {
	r.Header.Set("Authorization", "Bearer member")
	r.Header.Set(httpx.CSRFHeader, "1")
	r.Header.Set("Origin", origin)
}

func post(t *testing.T, url, contentType, body string, edit func(*http.Request)) (*http.Response, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", contentType)
	if edit != nil {
		edit(r)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// What curl sends: a Connect unary call as plain JSON over HTTP/1.1.
func TestCurlJSON(t *testing.T) {
	a := newApp(t, false)
	browser := func(r *http.Request) { browserHeaders(r); r.Header.Set("Connect-Protocol-Version", "1") }

	res, body := post(t, a.srv.URL+echoProc, "application/json", `{"amount":"12.30","currency":"EUR"}`, browser)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("echo = %d %s", res.StatusCode, body)
	}
	if !jsonEq(body, `{"amount":"12.30","currency":"EUR"}`) {
		t.Fatalf("echo body = %s", body)
	}
	if a.seen.scope != a.scope || a.seen.actor.Kind != history.User || a.seen.label != echoProc {
		t.Fatalf("handler saw %+v", a.seen)
	}
	// snake_case names and default values written out.
	res, body = post(t, a.srv.URL+pageProc, "application/json", `{"amount":"0","currency":"EUR"}`, browser)
	if res.StatusCode != 200 || !jsonEq(body, `{"next_page_token":"","total_size":0,"truncated":false}`) {
		t.Fatalf("page = %d %s", res.StatusCode, body)
	}
	if a.seen.actor.Kind != history.Import {
		t.Fatalf("import actor = %+v", a.seen.actor)
	}
	// A rule violation: 400 with the Connect error JSON and its details.
	res, body = post(t, a.srv.URL+echoProc, "application/json", `{"amount":"1e3","currency":"EUR"}`, browser)
	var cerr struct {
		Code    string `json:"code"`
		Details []struct {
			Type string `json:"type"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &cerr); err != nil || res.StatusCode != 400 || cerr.Code != "invalid_argument" ||
		len(cerr.Details) != 1 || cerr.Details[0].Type != "buf.validate.Violations" {
		t.Fatalf("invalid = %d %s", res.StatusCode, body)
	}
	// A hidden internal error: 500, neutral message, nothing of the cause.
	res, body = post(t, a.srv.URL+echoProc, "application/json", `{"amount":"1","currency":"NFD"}`, browser)
	if res.StatusCode != 500 || strings.Contains(body, "lh_x") || !strings.Contains(body, `"internal error"`) {
		t.Fatalf("internal = %d %s", res.StatusCode, body)
	}

	// The chain still guards every procedure.
	if res, body := post(t, a.srv.URL+echoProc, "application/json", `{}`, func(r *http.Request) {
		browser(r)
		r.Header.Del("Authorization")
	}); res.StatusCode != 401 || !strings.Contains(body, "unauthenticated") {
		t.Fatalf("no token = %d %s", res.StatusCode, body)
	}
	if res, _ := post(t, a.srv.URL+echoProc, "application/json", `{}`, func(r *http.Request) {
		browser(r)
		r.Header.Del(httpx.CSRFHeader)
	}); res.StatusCode != 403 {
		t.Fatalf("no csrf header = %d", res.StatusCode)
	}
	if res, _ := post(t, a.srv.URL+echoProc, "text/plain", `{}`, browser); res.StatusCode != 415 {
		t.Fatalf("text/plain = %d", res.StatusCode)
	}
	// Connect-Protocol-Version is required for Connect unary calls.
	if res, _ := post(t, a.srv.URL+echoProc, "application/json", `{}`, browserHeaders); res.StatusCode != 400 {
		t.Fatalf("no protocol header = %d", res.StatusCode)
	}
	// A message over the limit.
	big := `{"amount":"` + strings.Repeat("1", rpc.MaxMessageBytes) + `"}`
	if res, _ := post(t, a.srv.URL+echoProc, "application/json", big, browser); res.StatusCode != 429 {
		t.Fatalf("oversized = %d", res.StatusCode)
	}

	// Unknown services are 404s, never the SPA's index.html (the agent server is not on HTTP);
	// an unknown method of a mounted service is connect's own 501 unimplemented.
	for _, p := range []string{"/lifeholder.nope.v1.NopeService/List", agentProc} {
		res, body := post(t, a.srv.URL+p, "application/json", `{}`, browser)
		if res.StatusCode != 404 || strings.Contains(body, "spa") {
			t.Fatalf("%s = %d %s", p, res.StatusCode, body)
		}
	}
	if res, body := post(t, a.srv.URL+"/lifeholder.rpctest.v1.EchoService/Nope", "application/json", `{}`, browser); res.StatusCode != 501 ||
		!strings.Contains(body, "unimplemented") {
		t.Fatalf("unknown method = %d %s", res.StatusCode, body)
	}
	if a.agent.label != "" {
		t.Fatal("agent handler ran over HTTP")
	}
	r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, a.srv.URL+"/tasks", nil)
	if res, err := http.DefaultClient.Do(r); err != nil || res.StatusCode != 200 {
		t.Fatalf("spa: %v %v", res, err)
	} else {
		_ = res.Body.Close()
	}

	// The same call with curl itself, when it is installed.
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Log("curl not installed; the request above is what it sends")
		return
	}
	out, err := exec.CommandContext(t.Context(), curl, "-sS", "--fail-with-body", "-X", "POST", a.srv.URL+echoProc,
		"-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1", "-H", "Authorization: Bearer member",
		"-H", httpx.CSRFHeader+": 1", "-H", "Origin: "+origin, "--data", `{"amount":"-0.5","currency":"CHF"}`).CombinedOutput()
	if err != nil || !jsonEq(string(out), `{"amount":"-0.5","currency":"CHF"}`) {
		t.Fatalf("curl: %v %s", err, out)
	}
}

// Every RPC answer is Cache-Control: no-store, as the REST API's JSON is: a read-only GET carries
// the household's data, and so do errors and the chain's refusals.
func TestNoStore(t *testing.T) {
	a := newApp(t, false)
	browser := func(r *http.Request) { browserHeaders(r); r.Header.Set("Connect-Protocol-Version", "1") }
	get := func(path string, edit func(*http.Request)) *http.Response {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, a.srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		edit(r)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res
	}
	q := "?connect=v1&encoding=json&message=" + url.QueryEscape(`{"amount":"1","currency":"EUR"}`)
	cases := map[string]*http.Response{
		"get":     get(pageProc+q, browserHeaders),
		"get 401": get(pageProc+q, func(*http.Request) {}),
	}
	cases["post"], _ = post(t, a.srv.URL+echoProc, "application/json", `{"amount":"1","currency":"EUR"}`, browser)
	cases["invalid"], _ = post(t, a.srv.URL+echoProc, "application/json", `{"amount":"1e3","currency":"EUR"}`, browser)
	cases["internal"], _ = post(t, a.srv.URL+echoProc, "application/json", `{"amount":"1","currency":"NFD"}`, browser)
	cases["no protocol"], _ = post(t, a.srv.URL+echoProc, "application/json", `{}`, browserHeaders)
	cases["csrf"], _ = post(t, a.srv.URL+echoProc, "application/json", `{}`, func(r *http.Request) {
		browser(r)
		r.Header.Del(httpx.CSRFHeader)
	})
	cases["unknown"], _ = post(t, a.srv.URL+"/lifeholder.nope.v1.NopeService/List", "application/json", `{}`, browser)
	want := map[string]int{"get": 200, "get 401": 401, "post": 200, "invalid": 400, "internal": 500, "no protocol": 400,
		"csrf": 403, "unknown": 404}
	for name, res := range cases {
		if res.StatusCode != want[name] || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s = %d, Cache-Control %q", name, res.StatusCode, res.Header.Get("Cache-Control"))
		}
	}
}

// jsonEq compares JSON by value: protojson varies its whitespace on purpose.
func jsonEq(got, want string) bool {
	var g, w any
	if json.Unmarshal([]byte(got), &g) != nil || json.Unmarshal([]byte(want), &w) != nil {
		return false
	}
	gb, _ := json.Marshal(g)
	wb, _ := json.Marshal(w)
	return string(gb) == string(wb)
}

func client(baseURL string, httpClient connecthttp.HTTPClient, opts ...connecthttp.Option) *connect.Client {
	return connect.NewClient(connecthttp.NewTransport(httpClient, baseURL, opts...),
		func(next connect.ClientFunc) connect.ClientFunc {
			return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
				if info, ok := connect.CallInfoForClientContext(ctx); ok {
					info.RequestHeader().Set("Authorization", "Bearer member")
					info.RequestHeader().Set(httpx.CSRFHeader, "1")
					info.RequestHeader().Set("Origin", origin)
				}
				return next(ctx, spec)
			}
		})
}

// A server stream through the chain whose writers hide http.Flusher, over Connect + JSON (the
// browser's streaming form, application/connect+json).
func TestServerStreamThroughChain(t *testing.T) {
	a := newApp(t, false)
	c := client(a.srv.URL, a.srv.Client(), connecthttp.WithProtoJSON())
	stream, err := c.CallServerStream(t.Context(), countSpec, &commonv1.Money{Amount: "3", Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var got []string
	for {
		m := &commonv1.Money{}
		if err := stream.Receive(m); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		got = append(got, m.GetAmount())
	}
	if !slices.Equal(got, []string{"0", "1", "2"}) {
		t.Fatalf("stream = %v", got)
	}
}

// A stream outlives the server's WriteTimeout: each write moves the deadline. A unary call that
// takes longer than WriteTimeout is still cut (the deadline only moves for streams).
func TestStreamOutlivesWriteTimeout(t *testing.T) {
	const timeout = 150 * time.Millisecond
	a := newApp(t, false, timeout)
	c := client(a.srv.URL, a.srv.Client(), connecthttp.WithProtoJSON())
	stream, err := c.CallServerStream(t.Context(), countSpec, &commonv1.Money{Amount: "6", Currency: "SLO"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	start, n := time.Now(), 0
	for {
		if err := stream.Receive(&commonv1.Money{}); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("after %d messages, %v: %v", n, time.Since(start), err)
			}
			break
		}
		n++
	}
	if n != 6 || time.Since(start) < 2*timeout {
		t.Fatalf("got %d messages in %v", n, time.Since(start))
	}
}

// h2c: a native gRPC client (HTTP/2 with prior knowledge, trailers) against a server with
// http.Protocols{HTTP1, UnencryptedHTTP2}, as server serves.
func TestH2CGRPC(t *testing.T) {
	a := newApp(t, true)
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	h2 := &http.Client{Transport: &http.Transport{Protocols: &p}}
	c := client(a.srv.URL, h2, connecthttp.WithGRPC())
	ctx, info := connect.NewClientContext(t.Context())
	res, err := call(ctx, c, echoSpec, &commonv1.Money{Amount: "7", Currency: "EUR"})
	if err != nil || res.GetAmount() != "7" {
		t.Fatalf("grpc echo: %v %v", res, err)
	}
	if hi, ok := info.TransportInfo.(*connecthttp.ClientInfo); !ok || hi.ResponseProto() != "HTTP/2.0" {
		t.Fatalf("transport info = %#v", info.TransportInfo)
	}
	// Status in trailers: a gRPC error code arrives intact.
	if _, err := call(t.Context(), c, echoSpec, &commonv1.Money{Amount: "x"}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("grpc invalid: %v", err)
	}
	stream, err := c.CallServerStream(t.Context(), countSpec, &commonv1.Money{Amount: "2", Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		if err := stream.Receive(&commonv1.Money{}); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			break
		}
		n++
	}
	_ = stream.Close()
	if n != 2 {
		t.Fatalf("grpc stream got %d", n)
	}

	// And the same h2c endpoint with curl --http2-prior-knowledge, when curl is installed.
	curl, lerr := exec.LookPath("curl")
	if lerr != nil {
		return
	}
	out, err := exec.CommandContext(t.Context(), curl, "-sS", "--http2-prior-knowledge", "-o", "/dev/null", "-w", "%{http_version} %{http_code}",
		"-X", "POST", a.srv.URL+echoProc, "-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1",
		"-H", "Authorization: Bearer member", "-H", httpx.CSRFHeader+": 1", "-H", "Origin: "+origin,
		"--data", `{"amount":"1","currency":"EUR"}`).CombinedOutput()
	if err != nil || string(out) != "2 200" {
		t.Fatalf("curl h2c: %v %s", err, out)
	}
}

func TestMountRefuses(t *testing.T) {
	tests := []struct {
		name string
		spec connect.Spec
		want string
	}{
		{"agent service", agentSpec, "agent service"},
		{"outside the rpc prefix", connect.Spec{Procedure: "/acme.v1.PingService/Ping"}, "outside /lifeholder."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			servers, err := rpc.New(rpc.Config{})
			if err != nil {
				t.Fatal(err)
			}
			servers.Public.Register(unary(tc.spec, newMoney, echo(&seen{}, nil)))
			mux := http.NewServeMux()
			if err := servers.Mount(mux, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			// Nothing was mounted.
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, tc.spec.Procedure, nil))
			if rr.Code != 404 {
				t.Fatalf("mounted anyway: %d", rr.Code)
			}
		})
	}
}

// A service with a body limit of its own (the token and export RPCs: 4 KiB, as their REST routes)
// refuses a larger message; the other services keep MaxMessageBytes.
func TestServiceBodyLimit(t *testing.T) {
	servers, err := rpc.New(rpc.Config{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	seen := &seen{}
	servers.Public.Register(unary(echoSpec, newMoney, echo(seen, nil)), connect.Method{Spec: countSpec, Handler: count})
	servers.LimitBody("lifeholder.rpctest.v1.EchoService", 64)
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	mux := http.NewServeMux()
	if err := servers.Mount(mux, httpx.Chain{fakeAuth(sc), httpx.CSRF(origin)}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	browser := func(r *http.Request) { browserHeaders(r); r.Header.Set("Connect-Protocol-Version", "1") }
	if res, body := post(t, srv.URL+echoProc, "application/json", `{"amount":"1","currency":"EUR"}`, browser); res.StatusCode != 200 {
		t.Fatalf("small = %d %s", res.StatusCode, body)
	}
	big := `{"amount":"1","currency":"EUR","x":"` + strings.Repeat("a", 100) + `"}`
	if res, body := post(t, srv.URL+echoProc, "application/json", big, browser); res.StatusCode != 429 {
		t.Fatalf("over the service's limit = %d %s", res.StatusCode, body)
	}
}
