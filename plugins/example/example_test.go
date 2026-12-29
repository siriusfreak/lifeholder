package example

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
)

const feedURL = "https://feed.example.org/a.json"

// feed answers the declared feed with two notes.
type feed struct{ calls int }

func (f *feed) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`["Buy milk", "Call the bank"]`)), Request: r}, nil
}

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

func TestLedger(t *testing.T) { plugintest.CheckLedger(t, Def(), Versions) }

// TestPlugin builds the plugin alone on a database with its ledger, fetches a member's feed and
// runs every check of plugintest: manifest against code, egress, RLS, owns and export coverage.
func TestPlugin(t *testing.T) {
	d := plugintest.Database(t, Def())
	hh := d.SeedHousehold(t)
	f := &feed{}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"EXAMPLE_FEED_URL": feedURL}, DB: d, Transport: f})
	svc := b.Module.(*Module).Service()
	ctx := context.Background()
	n, err := svc.Fetch(ctx, hh.A)
	if err != nil || n != 2 || f.calls != 1 {
		t.Fatalf("fetch: %d new, %v, %d calls", n, err, f.calls)
	}
	if n, err := svc.Fetch(ctx, hh.A); err != nil || n != 0 {
		t.Fatalf("a second fetch: %d new, %v", n, err)
	}
	notes, err := svc.List(ctx, hh.A)
	if err != nil || len(notes) != 2 {
		t.Fatalf("A's notes: %+v %v", notes, err)
	}
	if notes, err := svc.List(ctx, hh.B); err != nil || len(notes) != 0 {
		t.Fatalf("B sees A's private notes: %+v %v", notes, err)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckSchema(t, d, b, nil)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}

func TestNotConfigured(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	if b.Absent == nil || b.Module != nil {
		t.Fatalf("built without EXAMPLE_FEED_URL: %+v", b)
	}
}

// TestUndeclaredHostFailsPlugintest: a feed on a host the manifest does not declare is refused
// when dialled, and plugintest reports it.
func TestUndeclaredHostFailsPlugintest(t *testing.T) {
	f := &feed{}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"EXAMPLE_FEED_URL": "https://notes.example.net/a.json"},
		Transport: f})
	if _, err := b.Module.(*Module).Service().Fetch(context.Background(), plugintestScope()); err == nil {
		t.Fatal("the undeclared host was dialled")
	}
	if f.calls != 0 {
		t.Fatal("the request reached the network")
	}
	if err := plugintest.EgressProblem(b); err == nil || !strings.Contains(err.Error(), "notes.example.net") {
		t.Fatalf("plugintest: %v", err)
	}
}

// TestTableLeftOutOfExportFailsPlugintest: a manifest that leaves the owned table out of the export
// fails plugintest twice: the build contributes an export part the manifest does not declare, and
// the schema check finds a table with owner_id that reaches no export.
func TestTableLeftOutOfExportFailsPlugintest(t *testing.T) {
	def := Def()
	def.Manifest.Export = plugin.Export{}
	def.Manifest.Capabilities = slices.DeleteFunc(slices.Clone(def.Manifest.Capabilities),
		func(c plugin.Capability) bool { return c == plugin.CapExport })
	d := plugintest.Database(t, def)
	b, err := plugintest.BuildErr(def, plugintest.Options{Env: map[string]string{"EXAMPLE_FEED_URL": feedURL}, DB: d})
	if err == nil || !strings.Contains(err.Error(), "implements export") {
		t.Fatalf("the capability check: %v", err)
	}
	problems := plugintest.SchemaProblems(t, d, b)
	if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "example_notes has owner_id") }) {
		t.Fatalf("the schema check: %v", problems)
	}
}
