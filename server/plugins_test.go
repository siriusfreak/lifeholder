package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/plugins/example"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The plugins in the composed app (ADR 0001 §2-3, §7, §9, §11), with the example plugin.

// TestPluginComposed: a configured plugin is built after the core, its ledger is migrated, it is
// in Me.enabled_modules and the startup report, its callback route checks the state, and the
// generic upload hands a file over once, to its member only.
func TestPluginComposed(t *testing.T) {
	e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), withPlugins(example.Def())},
		"EXAMPLE_FEED_URL", "https://feed.example.org/notes.json")
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	boris := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}

	if names := e.app.graph.Names(); names[len(names)-1] != "example" {
		t.Fatalf("the plugin is not declared after the core: %v", names)
	}
	var tables int
	if err := e.db.AsSystem(e.ctx, "test: the plugin's ledger", func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT count(*) FROM pg_class WHERE relname IN ('example_notes', 'goose_plugin_example_version')`).Scan(&tables)
	}); err != nil || tables != 2 {
		t.Fatalf("the plugin's ledger: %d tables, %v", tables, err)
	}
	var me struct {
		Modules []string `json:"enabled_modules"`
	}
	anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
	if !slices.Contains(me.Modules, "example") {
		t.Fatalf("enabled_modules lacks the plugin: %v", me.Modules)
	}
	var rep unitReport
	anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
	ex := reportUnit(t, rep, "example")
	if ex.Kind != "plugin" || ex.Status != unitEnabled || ex.Version != "0.1.0" || !slices.Equal(ex.Egress, []string{"feed.example.org"}) ||
		ex.Package != "github.com/siriusfreak/lifeholder/plugins/example" {
		t.Fatalf("the report's plugin: %+v", ex)
	}
	if de := reportUnit(t, rep, "de"); de.Kind != "pack" {
		t.Fatalf("the report's pack: %+v", de)
	}
	if fin := reportUnit(t, rep, "finance"); fin.Kind != "module" || fin.Status != unitEnabled {
		t.Fatalf("the report's module: %+v", fin)
	}

	// The callback route: without the member's state it never reaches the unit.
	if resp, _ := anna.do(http.MethodGet, "/api/example/callback/connect?state=forged", nil, ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a forged state: %d", resp.StatusCode)
	}
	annaScope := compMember(t, e)
	state, err := e.app.states.Issue(annaScope, "example", "connect")
	if err != nil {
		t.Fatal(err)
	}
	noRedirect := *http.DefaultClient
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/example/callback/connect?state="+state, nil)
	req.Header.Set("Authorization", "Bearer "+anna.token)
	resp, err := noRedirect.Do(req)
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("the member's own state: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	notes, err := host.Require[*example.Module](e.app.graph).Service().List(e.ctx, annaScope)
	if err != nil || len(notes) != 1 || notes[0].Title != "connected" {
		t.Fatalf("the callback's note: %+v %v", notes, err)
	}
	if resp, _ := boris.do(http.MethodGet, "/api/example/callback/connect?state="+state, nil, ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("another member's state: %d", resp.StatusCode)
	}

	// The generic upload.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "notes.txt")
	_, _ = fw.Write([]byte("one\ntwo\n"))
	_ = mw.Close()
	var up plugin.UploadAnswer
	anna.json(http.MethodPost, plugin.UploadsPath, &body, mw.FormDataContentType(), http.StatusCreated, &up)
	borisScope := scope.Scope{UserID: memberID(t, e, "boris@example.test"), HouseholdID: annaScope.HouseholdID}
	if _, err := e.app.uploads.Take(e.ctx, borisScope, up.Token); err == nil {
		t.Fatal("another member took the upload")
	}
	if got, err := e.app.uploads.Take(e.ctx, annaScope, up.Token); err != nil || string(got.Data) != "one\ntwo\n" {
		t.Fatalf("take: %+v %v", got, err)
	}
	if _, err := e.app.uploads.Take(e.ctx, annaScope, up.Token); err == nil {
		t.Fatal("an upload was taken twice")
	}
}

// TestPluginNotConfigured: without its required key the plugin is left out, everywhere: no
// module, not in enabled_modules, «not configured» in the report, no ledger run.
func TestPluginNotConfigured(t *testing.T) {
	e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), withPlugins(example.Def())})
	if _, ok := host.Use[*example.Module](e.app.graph); ok {
		t.Fatal("the unconfigured plugin was built")
	}
	if slices.Contains(e.app.modules.Names(), "example") {
		t.Fatal("the unconfigured plugin is a module of the set")
	}
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var me struct {
		Modules []string `json:"enabled_modules"`
	}
	anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
	if slices.Contains(me.Modules, "example") {
		t.Fatalf("enabled_modules lists the unconfigured plugin: %v", me.Modules)
	}
	var rep unitReport
	anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
	if u := reportUnit(t, rep, "example"); u.Status != unitNotConfigured {
		t.Fatalf("report: %+v", u)
	}
	if resp, _ := anna.do(http.MethodGet, "/api/example/callback/connect?state=x", nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("the absent plugin's callback route: %d", resp.StatusCode)
	}
}

// TestPluginDisabledByConfiguration: LIFEHOLDER_DISABLE names a plugin like any optional unit.
func TestPluginDisabledByConfiguration(t *testing.T) {
	e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), withPlugins(example.Def())},
		"EXAMPLE_FEED_URL", "https://feed.example.org/notes.json", disableEnv, "example")
	if _, ok := host.Use[*example.Module](e.app.graph); ok {
		t.Fatal("the disabled plugin was built")
	}
	rep := e.app.units.Load()
	if u := reportUnit(t, *rep, "example"); u.Status != unitDisabled {
		t.Fatalf("report: %+v", u)
	}
}

// TestPluginManifestMismatchFailsStartup: a manifest that declares what the code does not
// implement, or leaves out what it does, stops the start naming the unit.
func TestPluginManifestMismatchFailsStartup(t *testing.T) {
	for name, edit := range map[string]func(*plugin.Def){
		"declares rpc": func(d *plugin.Def) { d.Manifest.Capabilities = append(d.Manifest.Capabilities, plugin.CapRPC) },
		"hides its jobs": func(d *plugin.Def) {
			d.Manifest.Capabilities = slices.DeleteFunc(slices.Clone(d.Manifest.Capabilities),
				func(c plugin.Capability) bool { return c == plugin.CapJobs })
		},
	} {
		t.Run(name, func(t *testing.T) {
			def := example.Def()
			edit(&def)
			err := startupError(t, withPlugins(def), "EXAMPLE_FEED_URL", "https://feed.example.org/notes.json")
			if err == nil || !strings.Contains(err.Error(), "unit example: its manifest") {
				t.Fatalf("startup: %v", err)
			}
		})
	}
}

// TestPluginSystemRole: Host.DB, the system role, goes only to a plugin whose manifest declares
// system_fanout (ADR 0001 §7).
func TestPluginSystemRole(t *testing.T) {
	asks := func(fanout string) error {
		def := example.Def()
		def.Manifest.SystemFanout = fanout
		build := def.Build
		def.Build = func(h plugin.Host) (module.Module, error) {
			_ = h.DB()
			return build(h)
		}
		return startupError(t, withPlugins(def), "EXAMPLE_FEED_URL", "https://feed.example.org/notes.json")
	}
	if err := asks(""); err == nil || !strings.Contains(err.Error(), "system fan-out") {
		t.Fatalf("without system_fanout: %v", err)
	}
	if err := asks("the periodic fetch enumerates the members"); err != nil {
		t.Fatalf("with system_fanout: %v", err)
	}
}

// startupError is newApp's error with the e2e environment plus opt and extra.
func startupError(t *testing.T, opt Option, extra ...string) error {
	t.Helper()
	d := dbtest.New(t)
	idp := newOIDCFake(t)
	key := make([]byte, 32)
	env := map[string]string{
		"DATABASE_URL": d.AppDSN, "MIGRATE_DATABASE_URL": d.OwnerDSN, "SYSTEM_DATABASE_URL": d.SystemDSN,
		"PUBLIC_ORIGIN": e2eOrigin, "OIDC_ISSUER": idp.srv.URL, "OIDC_JWKS_URL": idp.srv.URL + "/certs",
		"HOUSEHOLD_MEMBERS": "anna@example.test,boris@example.test", "SEAL_KEYS": "k1:" + base64.StdEncoding.EncodeToString(key),
		"SEAL_ACTIVE_KEY": "k1", "BLOB_BACKEND": "memory", "LOG_LEVEL": "warn",
	}
	for i := 0; i+1 < len(extra); i += 2 {
		env[extra[i]] = extra[i+1]
	}
	a, err := newApp(context.Background(), func(k string) string { return env[k] }, io.Discard,
		withBlobs(blob.NewMemory(nil)), withModelBuilder(fakeModelBuilder()), opt)
	if err == nil {
		a.close(context.Background())
	}
	return err
}

// memberID is the user id of a member by email.
func memberID(t *testing.T, e *e2eEnv, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.db.AsSystem(e.ctx, "test: a member", func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func reportUnit(t *testing.T, rep unitReport, id string) unitEntry {
	t.Helper()
	for _, u := range rep.Units {
		if u.ID == id {
			return u
		}
	}
	b, _ := json.Marshal(rep)
	t.Fatalf("the report has no unit %s: %s", id, b)
	return unitEntry{}
}
