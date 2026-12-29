// Package rpctest holds the REST ↔ RPC contract helpers (ARCH-V2 R0.6, §7.2): while a module
// serves both /api/<m> and lifeholder.<m>.v1, its tests send the same fixtures through both and
// compare the answers in the REST API's shape, so the web app can switch without a visible change.
//
// The two JSON forms differ only where protobuf says it differently, and RESTShape undoes exactly
// that: enum values are their short names ("open", not "TASK_STATUS_OPEN"), Money is its amount
// string, a 64-bit integer a number (protojson writes it as a string), and instants are compared
// as instants (REST writes them in the server's zone, protojson in UTC). Field names are the same:
// the RPC codec writes proto names, which are the REST names.
//
// Stability: experimental
package rpctest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Origin is the page origin the helpers send; pass it to httpx.CSRF in the test chain.
const Origin = "https://lifeholder.example.test"

// Do sends one request to h as the web app does (Origin, the CSRF header, JSON) and returns the
// status and body.
func Do(t testing.TB, h http.Handler, method, target, body string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", Origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// Call sends req to a procedure of h with the Connect protocol in JSON and fills resp on success.
// It returns the HTTP status and, for an error, the ErrorDetail's reason ("" on success).
func Call(t testing.TB, h http.Handler, procedure string, req, resp proto.Message) (int, string) {
	t.Helper()
	body, err := rpc.Codec().MarshalOptions.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, procedure, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Connect-Protocol-Version", "1")
	r.Header.Set("Origin", Origin)
	r.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	out, _ := io.ReadAll(rec.Body)
	if rec.Code != http.StatusOK {
		return rec.Code, errorReason(t, out)
	}
	if err := (protojson.UnmarshalOptions{}).Unmarshal(out, resp); err != nil {
		t.Fatalf("%s: response: %v\n%s", procedure, err, out)
	}
	return rec.Code, ""
}

// errorReason reads the catalogue reason of a Connect JSON error (its ErrorDetail).
func errorReason(t testing.TB, body []byte) string {
	t.Helper()
	var e struct {
		Code    string `json:"code"`
		Details []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"details"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return "" // not a Connect error (the chain's problem+json)
	}
	for _, d := range e.Details {
		if d.Type != string((&commonv1.ErrorDetail{}).ProtoReflect().Descriptor().FullName()) {
			continue
		}
		raw, err := decodeBase64(d.Value)
		if err != nil {
			t.Fatal(err)
		}
		var ed commonv1.ErrorDetail
		if err := proto.Unmarshal(raw, &ed); err != nil {
			t.Fatal(err)
		}
		return ed.GetReason()
	}
	return e.Code
}

// Problem reads the code of a REST problem+json answer.
func Problem(t testing.TB, body []byte) string {
	t.Helper()
	var p struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("problem: %v\n%s", err, body)
	}
	return p.Code
}

// RESTShape is msg as the API's JSON (rpc.Codec: proto names, defaults written out) rewritten in
// the REST API's terms (see the package comment).
func RESTShape(t testing.TB, msg proto.Message) any {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return reshape(v, msg.ProtoReflect().Descriptor(), false)
}

// RESTShapeMoney is RESTShape for a REST API whose Money is an object {amount, currency} (finance,
// the newer modules): Money stays as protojson writes it, which is that object.
func RESTShapeMoney(t testing.TB, msg proto.Message) any {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return reshape(v, msg.ProtoReflect().Descriptor(), true)
}

// REST is a REST JSON body with its instants in one form.
func REST(t testing.TB, body []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("rest body: %v\n%s", err, body)
	}
	return instants(v)
}

// Equal fails t when the REST and RPC answers differ, with both in the message.
func Equal(t testing.TB, what string, rest, rpcShape any) {
	t.Helper()
	rest, rpcShape = instants(rest), instants(rpcShape)
	if !reflect.DeepEqual(rest, rpcShape) {
		r, _ := json.MarshalIndent(rest, "", " ")
		p, _ := json.MarshalIndent(rpcShape, "", " ")
		t.Errorf("%s: REST and RPC differ\nREST: %s\n RPC: %s", what, r, p)
	}
}

var moneyName = (&commonv1.Money{}).ProtoReflect().Descriptor().FullName()

func reshape(v any, md protoreflect.MessageDescriptor, keepMoney bool) any {
	switch md.FullName() {
	case moneyName:
		if m, ok := v.(map[string]any); ok && !keepMoney {
			return m["amount"]
		}
		return v
	}
	if md.ParentFile().Package() == "google.protobuf" {
		return v
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return v
	}
	for key, val := range obj {
		fd := md.Fields().ByName(protoreflect.Name(key))
		if fd == nil {
			continue
		}
		one := func(x any) any {
			switch fd.Kind() {
			case protoreflect.EnumKind:
				if s, ok := x.(string); ok {
					if ev := fd.Enum().Values().ByName(protoreflect.Name(s)); ev != nil {
						return protoconv.ShortName(ev)
					}
				}
				return x
			case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
				// protojson writes a 64-bit integer as a string; REST as a number.
				if s, ok := x.(string); ok {
					if n, err := strconv.ParseInt(s, 10, 64); err == nil {
						return float64(n)
					}
				}
				return x
			case protoreflect.MessageKind, protoreflect.GroupKind:
				return reshape(x, fd.Message(), keepMoney)
			}
			return x
		}
		if fd.IsList() {
			if l, ok := val.([]any); ok {
				for i := range l {
					l[i] = one(l[i])
				}
			}
			continue
		}
		obj[key] = one(val)
	}
	return v
}

// instants rewrites every RFC 3339 instant in v to UTC with nanoseconds, so the server's zone and
// protojson's fraction digits do not matter. Days (YYYY-MM-DD) have no T and stay.
func instants(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			x[k] = instants(y)
		}
	case []any:
		for i, y := range x {
			x[i] = instants(y)
		}
	case string:
		if strings.Contains(x, "T") {
			if ts, err := time.Parse(time.RFC3339Nano, x); err == nil {
				return ts.UTC().Format(time.RFC3339Nano)
			}
		}
	}
	return v
}

// decodeBase64 reads a Connect error detail's value: standard base64, padding optional.
func decodeBase64(s string) ([]byte, error) {
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}
