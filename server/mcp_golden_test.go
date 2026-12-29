package server

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var updateMCPGolden = flag.Bool("update-mcp-golden", false, "rewrite internal/mcp/testdata/tools.golden.json from the composed server")

// mcpGolden is the MCP surface the owner's clients rely on (ARCH-V2 §3.2 p.7, ag-rename): every
// tool's name, description, input schema and annotations as tools/list serves them, which token
// gets it, and the server instructions. The tools move to protobuf (protoc-gen-lh-tools) one module
// at a time; this file is what the generated registry has to keep serving.
const mcpGolden = "../internal/mcp/testdata/tools.golden.json"

// mcpGoldenCount is the number of tools today: a tool is added deliberately (with -update-mcp-golden),
// never by accident.
const mcpGoldenCount = 68

// mcpGoldenFile is the file's shape; internal/mcp reads it too (golden_test.go) to check the tools
// generated from proto against it without the composed app.
type mcpGoldenFile struct {
	Server       mcpGoldenServer `json:"server"`
	Instructions struct {
		ReadOnly string `json:"read_only"`
		Write    string `json:"write"`
	} `json:"instructions"`
	Tools []mcpGoldenTool `json:"tools"`
}

type mcpGoldenServer struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// mcpGoldenTool is one tool: Access is the token it needs ("read": every token, "mail":
// allow_mail, "write": allow_write, "mail+write": both); Tool is the tools/list entry as served.
type mcpGoldenTool struct {
	Name   string          `json:"name"`
	Access string          `json:"access"`
	Tool   json.RawMessage `json:"tool"`
}

// TestMCPToolsGolden lists the tools of the composed binary for the four kinds of personal token
// (OAuth sign-ins build the same server for the same access, see Endpoint.buildServer) and compares
// them, and the instructions, with the golden file.
func TestMCPToolsGolden(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)

	type listing struct {
		tools        map[string]json.RawMessage
		instructions string
		server       mcpGoldenServer
	}
	list := func(name string, mail, write bool) listing {
		body, _ := json.Marshal(map[string]any{"name": name, "allow_mail": mail, "allow_write": write})
		var tok struct {
			Secret string `json:"secret"`
		}
		alice.json("POST", "/api/mcp/tokens", bytes.NewReader(body), "application/json", 201, &tok)
		s, err := mcpSession(t, ctx, e.srv.URL, tok.Secret)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		res, err := s.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := listing{tools: map[string]json.RawMessage{}}
		for _, tl := range res.Tools {
			out.tools[tl.Name] = canonicalJSON(t, tl)
		}
		init := s.InitializeResult()
		out.instructions = init.Instructions
		out.server = mcpGoldenServer{Name: init.ServerInfo.Name, Title: init.ServerInfo.Title}
		return out
	}
	ro, roMail := list("golden read", false, false), list("golden read mail", true, false)
	rw, rwMail := list("golden write", false, true), list("golden write mail", true, true)

	var got mcpGoldenFile
	got.Server = ro.server
	got.Instructions.ReadOnly, got.Instructions.Write = ro.instructions, rw.instructions
	if roMail.instructions != ro.instructions || rwMail.instructions != rw.instructions {
		t.Fatalf("instructions depend on allow_mail:\n%q\n%q", roMail.instructions, rwMail.instructions)
	}
	for name, tl := range rwMail.tools {
		_, inRO := ro.tools[name]
		_, inROMail := roMail.tools[name]
		_, inRW := rw.tools[name]
		access := "mail+write"
		switch {
		case inRO:
			access = "read"
		case inROMail:
			access = "mail"
		case inRW:
			access = "write"
		}
		// A tool is served the same to every token that gets it.
		for _, l := range []listing{ro, roMail, rw} {
			if other, ok := l.tools[name]; ok && !bytes.Equal(other, tl) {
				t.Errorf("%s is served differently to different tokens:\n%s\n%s", name, other, tl)
			}
		}
		got.Tools = append(got.Tools, mcpGoldenTool{Name: name, Access: access, Tool: tl})
	}
	for _, l := range []listing{ro, roMail, rw} {
		for name := range l.tools {
			if _, ok := rwMail.tools[name]; !ok {
				t.Errorf("%s is served to a narrower token but not to allow_mail + allow_write", name)
			}
		}
	}
	slices.SortFunc(got.Tools, func(a, b mcpGoldenTool) int { return strings.Compare(a.Name, b.Name) })

	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *updateMCPGolden {
		if err := os.WriteFile(mcpGolden, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(mcpGolden)
	if err != nil {
		t.Fatalf("%v (create it with go test -run TestMCPToolsGolden -update-mcp-golden)", err)
	}
	if !bytes.Equal(want, b) {
		t.Errorf("MCP tools/list or instructions differ from %s: the owner's clients see these names, schemas and "+
			"texts; change them deliberately (go test -run TestMCPToolsGolden -update-mcp-golden) and say so in the commit.\n%s",
			mcpGolden, firstDiff(string(want), string(b)))
	}
	if len(got.Tools) != mcpGoldenCount {
		t.Errorf("%d tools, want %d", len(got.Tools), mcpGoldenCount)
	}
}

// canonicalJSON re-encodes v with object keys sorted (encoding/json sorts map keys), so the golden
// does not depend on the order a schema was built in.
func canonicalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var x any
	if err := json.Unmarshal(b, &x); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// firstDiff shows the first differing line of two texts with its neighbours.
func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < max(len(al), len(bl)); i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			return "line " + strconv.Itoa(i+1) + ":\n- " + x + "\n+ " + y
		}
	}
	return ""
}
