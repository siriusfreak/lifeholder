package rpctest

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Op is one operation through both APIs: the REST request and the RPC.
type Op struct {
	Method, Target, Body string
	Procedure            string
	Req, Resp            proto.Message
}

// Shape says how a REST answer lines up with the RPC response.
type Shape struct {
	// Wrap puts the REST answer (an array or object) under this key, the RPC response's field.
	Wrap string
	// Rest rewrites the REST answer before the comparison.
	Rest func(any) any
	// Ignore drops these keys on both sides, at any depth (the ids of twins, a fresh timestamp).
	Ignore []string
	// MoneyObject: the REST API writes Money as {amount, currency} (RESTShapeMoney); without it
	// Money is its amount string (RESTShape).
	MoneyObject bool
	// RPCFirst sends the RPC before REST. For a mutation that is the one that changes the record:
	// a field the RPC dropped is then set only by the REST request after it, and the two answers
	// differ. REST first would hide it (the RPC answers with the state REST already wrote).
	RPCFirst bool
}

// Same sends op through both APIs, requires both to succeed and compares the answers in the REST
// API's shape: nulls and empty lists are dropped on both sides (REST writes a nil list or an unset
// nullable field as null, protojson an empty list and nothing). It returns the REST answer.
func Same(t testing.TB, h http.Handler, name string, op Op, sh Shape) any {
	t.Helper()
	return compare(t, h, name, op, sh, true)
}

// Either is Same where failing is fine too, as long as both fail with the same code.
func Either(t testing.TB, h http.Handler, name string, op Op, sh Shape) any {
	t.Helper()
	return compare(t, h, name, op, sh, false)
}

// Fails requires both APIs to refuse op with the catalogue code code.
func Fails(t testing.TB, h http.Handler, name, code string, op Op) {
	t.Helper()
	rc, body := Do(t, h, op.Method, op.Target, op.Body)
	if rc/100 == 2 || Problem(t, body) != code {
		t.Errorf("%s: REST %d %s, want %s", name, rc, body, code)
	}
	if c, reason := Call(t, h, op.Procedure, op.Req, op.Resp); c == http.StatusOK || reason != code {
		t.Errorf("%s: RPC %d %q, want %s", name, c, reason, code)
	}
}

func compare(t testing.TB, h http.Handler, name string, op Op, sh Shape, mustSucceed bool) any {
	t.Helper()
	var code, rc int
	var body []byte
	var reason string
	if sh.RPCFirst {
		rc, reason = Call(t, h, op.Procedure, op.Req, op.Resp)
		code, body = Do(t, h, op.Method, op.Target, op.Body)
	} else {
		code, body = Do(t, h, op.Method, op.Target, op.Body)
		rc, reason = Call(t, h, op.Procedure, op.Req, op.Resp)
	}
	switch {
	case code/100 != 2 && mustSucceed:
		t.Errorf("%s: REST %d %s", name, code, body)
		return nil
	case code/100 != 2:
		if rc == http.StatusOK || Problem(t, body) != reason {
			t.Errorf("%s: REST %d %s, RPC %d %q", name, code, body, rc, reason)
		}
		return nil
	case rc != http.StatusOK:
		t.Errorf("%s: REST %d, RPC %d %q", name, code, rc, reason)
		return nil
	case len(body) == 0:
		return nil
	}
	want := REST(t, body)
	if sh.Rest != nil {
		want = sh.Rest(want)
	}
	if sh.Wrap != "" {
		want = map[string]any{sh.Wrap: want}
	}
	got := RESTShape(t, op.Resp)
	if sh.MoneyObject {
		got = RESTShapeMoney(t, op.Resp)
	}
	Equal(t, name, Normalize(want, sh.Ignore), Normalize(got, sh.Ignore))
	return REST(t, body)
}

// Normalize drops nulls, empty lists and the ignored keys of v, at any depth.
func Normalize(v any, ignore []string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			if slices.Contains(ignore, k) {
				delete(x, k)
				continue
			}
			y = Normalize(y, ignore)
			if l, ok := y.([]any); y == nil || (ok && len(l) == 0) {
				delete(x, k)
				continue
			}
			x[k] = y
		}
	case []any:
		for i, y := range x {
			x[i] = Normalize(y, ignore)
		}
	}
	return v
}

// Mount builds a module's two APIs behind the chain server uses (the caller's scope, the
// CSRF check): routes mounts the REST handlers, register the Connect services. *who is read on
// every request, so a test switches the caller by assigning it.
func Mount(t testing.TB, who *scope.Scope, routes func(*http.ServeMux, httpx.Chain), register func(*rpc.Servers)) http.Handler {
	t.Helper()
	asCaller := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), *who)))
		})
	}
	mux := http.NewServeMux()
	chain := httpx.Chain{asCaller, httpx.CSRF(Origin)}
	routes(mux, chain)
	srvs, err := rpc.New(rpc.Config{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	register(srvs)
	if err := srvs.Mount(mux, chain); err != nil {
		t.Fatal(err)
	}
	return mux
}

// Hidden sends op through both APIs, requires both to succeed, and fails for every secret (an id,
// a label of the other spouse's private row) that appears in either answer: the privacy check of a
// module's contract test. An op without Method is an RPC with no REST twin (a service that came
// with Connect), sent only as the RPC.
func Hidden(t testing.TB, h http.Handler, name string, op Op, secrets ...string) {
	t.Helper()
	code, body := http.StatusOK, []byte(nil)
	if op.Method != "" {
		code, body = Do(t, h, op.Method, op.Target, op.Body)
	}
	rc, reason := Call(t, h, op.Procedure, op.Req, op.Resp)
	if code/100 != 2 || rc != http.StatusOK {
		t.Errorf("%s: REST %d %s, RPC %d %q", name, code, body, rc, reason)
		return
	}
	rpcBody, err := rpc.Codec().MarshalOptions.Marshal(op.Resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if strings.Contains(string(body), s) {
			t.Errorf("%s: REST answer holds %q", name, s)
		}
		if strings.Contains(string(rpcBody), s) {
			t.Errorf("%s: RPC answer holds %q", name, s)
		}
	}
}
