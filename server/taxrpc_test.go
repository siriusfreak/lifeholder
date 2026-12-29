package server

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// taxRPC runs a tax operation as c through its RPC, the only API of the tax operations since their
// REST twin is retired (ADR 0006 §6): body (the operation's JSON body as api/tax.yaml writes it,
// "" for none) and fields (its path and query values) become req, the procedure answers resp, and
// the answer's field (the view the RPC carries) is decoded into out in the view's JSON shape
// (snake_case names, Money as its amount, enum values as their strings), as the tests read REST.
// want is the HTTP status of the Connect answer (200, or the status of the error's code: 400 for
// invalid_argument, 404 for not_found).
func (c client) taxRPC(procedure string, req, resp proto.Message, body string, fields map[string]any, want int,
	field string, out any) {
	c.t.Helper()
	v := map[string]any{}
	if body != "" {
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			c.t.Fatalf("%s: body: %v", procedure, err)
		}
	}
	maps.Copy(v, fields)
	if err := protoconv.FromREST(v, req, "EUR"); err != nil {
		c.t.Fatalf("%s: request: %v", procedure, err)
	}
	b, err := protojson.Marshal(req)
	if err != nil {
		c.t.Fatal(err)
	}
	hr, err := http.NewRequest(http.MethodPost, c.base+procedure, strings.NewReader(string(b)))
	if err != nil {
		c.t.Fatal(err)
	}
	hr.Header.Set("Authorization", "Bearer "+c.token)
	hr.Header.Set("Origin", e2eOrigin)
	hr.Header.Set(httpx.CSRFHeader, "1")
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Connect-Protocol-Version", "1")
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		c.t.Fatalf("%s: %d %s, want %d", procedure, res.StatusCode, raw, want)
	}
	if res.StatusCode != http.StatusOK || out == nil {
		return
	}
	if err := protojson.Unmarshal(raw, resp); err != nil {
		c.t.Fatalf("%s: %v: %s", procedure, err, raw)
	}
	shape := rpctest.RESTShape(c.t, resp)
	if field != "" {
		m, _ := shape.(map[string]any)
		shape = m[field]
	}
	view, err := json.Marshal(shape)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := json.Unmarshal(view, out); err != nil {
		c.t.Fatalf("%s: %v: %s", procedure, err, view)
	}
}
