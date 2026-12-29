package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const goodManifest = `
id: sample
kind: plugin
version: 0.1.0
sdk: ">=0.1 <0.2"
title: {en: Sample}
licence: MIT
requires: [{unit: finance}]
consumes: [finance.Accounts]
activation: when_configured
config:
  - {key: SAMPLE_TOKEN, type: string, required: true, secret: true, aliases: [OLD_SAMPLE_TOKEN]}
  - {key: SAMPLE_URL, type: url, default: "https://api.sample.test"}
capabilities: [event_kinds, migrations, export]
egress: [api.sample.test, "*.cdn.sample.test"]
migrations: migrations/
owns: [sample_items, sample_cache]
export: {tables: [sample_items], derived: [sample_cache]}
`

func TestParseGoodManifest(t *testing.T) {
	m, err := Parse([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "sample" || m.Activation != ActivationWhenConfigured || !m.Has(CapExport) ||
		m.RequiredUnits()[0] != "finance" {
		t.Fatalf("%+v", m)
	}
}

func TestParseRefusesBadManifests(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, want string }{
		"unknown field":         {"licence: MIT", "licence: MIT\ncolour: red", "colour"},
		"bad id":                {"id: sample", "id: Sample", "id"},
		"module kind":           {"kind: plugin", "kind: module", "component"},
		"unknown capability":    {"capabilities: [event_kinds,", "capabilities: [teleport,", "teleport"},
		"migrations without":    {"capabilities: [event_kinds, migrations,", "capabilities: [event_kinds,", "migrations"},
		"table without prefix":  {"owns: [sample_items,", "owns: [items,", "sample_"},
		"export of a stranger":  {"derived: [sample_cache]", "derived: [users]", "does not own"},
		"bad egress":            {"egress: [api.sample.test,", "egress: [\"https://api.sample.test\",", "egress"},
		"secret with a default": {"secret: true,", "secret: true, default: x,", "secret"},
		"pack field":            {"licence: MIT", "licence: MIT\ncountry: DE", "pack fields"},
		"vague fan-out":         {"licence: MIT", "licence: MIT\nsystem_fanout: yes", "system_fanout"},
	} {
		t.Run(name, func(t *testing.T) {
			src := strings.Replace(goodManifest, tc.from, tc.to, 1)
			if src == goodManifest {
				t.Fatalf("the case does not change the manifest")
			}
			_, err := Parse([]byte(src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

func TestPackManifest(t *testing.T) {
	src := `
id: zz
kind: pack
version: 0.1.0
title: {en: Zedland}
licence: MIT
country: ZZ
regions: [{code: ZZ, name: Zedland}]
defaults: {region: ZZ, timezone: Europe/Berlin, currency: EUR, locale: en, address_format: zz, fts_language: en}
languages: [en]
legal_terms: en
disclaimer: tax.banner.short
`
	m, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	pm, err := m.PackManifest()
	if err != nil || pm.Country != "ZZ" || pm.Defaults.TimeZone != "Europe/Berlin" {
		t.Fatalf("%+v %v", pm, err)
	}
	if _, err := Parse([]byte(strings.Replace(src, "country: ZZ", "country: ZY", 1))); err == nil {
		t.Fatal("a pack whose country is not its id was accepted")
	}
}

// fakeModule implements what the capability test switches on.
type fakeModule struct {
	module.Base
	kinds    []events.KindSpec
	job      bool
	public   bool
	callback bool
}

func (fakeModule) Name() string                       { return "sample" }
func (fakeModule) Routes(*http.ServeMux, httpx.Chain) {}
func (f fakeModule) EventKinds() []events.KindSpec    { return f.kinds }
func (f fakeModule) Jobs(r jobs.Registry) error {
	if f.job {
		r.AddPeriodic(river.NewPeriodicJob(river.PeriodicInterval(time.Hour), nil, nil))
	}
	return nil
}

type publicModule struct{ fakeModule }

func (publicModule) PublicRoutes(*http.ServeMux) {}

func TestCapabilitiesAgainstTheCode(t *testing.T) {
	m, err := Parse([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	impl := func(mod module.Module) Implemented {
		im, err := Inspect(mod)
		if err != nil {
			t.Fatal(err)
		}
		im.Set(CapMigrations, true)
		im.Set(CapExport, true)
		return im
	}
	ok := fakeModule{kinds: []events.KindSpec{{Kind: "sample.thing_done"}}}
	if err := CheckCapabilities(m, impl(ok)); err != nil {
		t.Fatalf("a module that matches its manifest: %v", err)
	}
	if err := CheckCapabilities(m, impl(fakeModule{})); err == nil || !strings.Contains(err.Error(), "declares event_kinds") {
		t.Fatalf("a declared capability the module lacks: %v", err)
	}
	withJob := ok
	withJob.job = true
	if err := CheckCapabilities(m, impl(withJob)); err == nil || !strings.Contains(err.Error(), "implements jobs") {
		t.Fatalf("an undeclared capability: %v", err)
	}
	if err := CheckCapabilities(m, impl(publicModule{ok})); err == nil || !strings.Contains(err.Error(), "public routes") {
		t.Fatalf("a plugin with public routes: %v", err)
	}
}

func TestConfigReader(t *testing.T) {
	m, err := Parse([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"OLD_SAMPLE_TOKEN": "t0", "OTHER": "x"}
	c := NewConfig(m, func(k string) string { return env[k] })
	if c.Get("SAMPLE_TOKEN") != "t0" || c.Get("SAMPLE_URL") != "https://api.sample.test" || len(c.Missing()) != 0 {
		t.Fatalf("alias or default: %q %q %v", c.Get("SAMPLE_TOKEN"), c.Get("SAMPLE_URL"), c.Missing())
	}
	env["SAMPLE_TOKEN"] = "t1"
	if c.Get("SAMPLE_TOKEN") != "t1" {
		t.Fatal("the key does not win over its alias")
	}
	delete(env, "SAMPLE_TOKEN")
	delete(env, "OLD_SAMPLE_TOKEN")
	if got := c.Missing(); len(got) != 1 || got[0] != "SAMPLE_TOKEN" {
		t.Fatalf("missing: %v", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("an undeclared key was read")
		}
	}()
	c.Get("OTHER")
}

func TestEgressClient(t *testing.T) {
	m, err := Parse([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	reached := 0
	base := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		reached++
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	c := EgressClient(m, base)
	for _, u := range []string{"https://api.sample.test/x", "https://img.cdn.sample.test/y"} {
		if _, err := c.Get(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"https://evil.test/", "https://cdn.sample.test/", "http://10.0.0.1/", "https://api.sample.test.evil.test/"} {
		_, err := c.Get(u)
		var e *ErrEgress
		if !errors.As(err, &e) {
			t.Errorf("%s: %v, want ErrEgress", u, err)
		}
	}
	if reached != 2 {
		t.Fatalf("the transport was reached %d times", reached)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testSealer(t *testing.T) *crypto.Sealer {
	t.Helper()
	s, err := crypto.NewSealer(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCallbackStates(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	s := States{Sealer: testSealer(t), Now: func() time.Time { return now }}
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	other := scope.Scope{UserID: uuid.New(), HouseholdID: me.HouseholdID}
	st, err := s.Issue(me, "sample", "consent")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Check(st, me, "sample", "consent") {
		t.Fatal("a fresh state was refused")
	}
	for name, ok := range map[string]bool{
		"another member": s.Check(st, other, "sample", "consent"),
		"another route":  s.Check(st, me, "sample", "other"),
		"another unit":   s.Check(st, me, "elsewhere", "consent"),
		"empty":          s.Check("", me, "sample", "consent"),
	} {
		if ok {
			t.Errorf("%s: accepted", name)
		}
	}
	h := s.CallbackHandler("sample", CallbackRoute{Path: "consent", Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})})
	call := func(sc scope.Scope, state string) int {
		r := httptest.NewRequest(http.MethodGet, "/api/sample/callback/consent?state="+state, nil)
		r = r.WithContext(scope.With(r.Context(), sc))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if call(me, st) != http.StatusNoContent || call(other, st) != http.StatusBadRequest {
		t.Fatal("the handler does not check the state")
	}
	now = now.Add(StateTTL + time.Minute)
	if s.Check(st, me, "sample", "consent") {
		t.Fatal("an expired state was accepted")
	}
	claimed := map[string]string{}
	if err := CheckCallbackRoutes("sample", []CallbackRoute{{Path: "consent", Handler: h, Legacy: "/api/bank/callback"}}, claimed); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []CallbackRoute{{Path: "/abs", Handler: h}, {Path: "x", Handler: h, Legacy: "/api/other"},
		{Path: "y", Handler: h, Legacy: "/api/bank/callback"}, {Path: "z"}} {
		if err := CheckCallbackRoutes("other", []CallbackRoute{bad}, claimed); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestUploads(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	mem := blob.NewMemory(nil)
	u := &UploadStore{Blobs: mem, Sealer: testSealer(t), Now: func() time.Time { return now }}
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	other := scope.Scope{UserID: uuid.New(), HouseholdID: me.HouseholdID}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "../statement.csv")
	_, _ = fw.Write([]byte("a;b\n1;2\n"))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, UploadsPath, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r = r.WithContext(scope.With(r.Context(), me))
	w := httptest.NewRecorder()
	u.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var ans UploadAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &ans); err != nil || ans.Token == "" || ans.Name != "statement.csv" {
		t.Fatalf("%+v %v", ans, err)
	}
	ctx := context.Background()
	if _, err := u.Take(ctx, other, ans.Token); !errors.Is(err, ErrUploadGone) {
		t.Fatalf("another member took it: %v", err)
	}
	got, err := u.Take(ctx, me, ans.Token)
	if err != nil || string(got.Data) != "a;b\n1;2\n" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := u.Take(ctx, me, ans.Token); !errors.Is(err, ErrUploadGone) {
		t.Fatalf("a token worked twice: %v", err)
	}
	late, err := u.Put(ctx, me, "x", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(UploadTTL + time.Minute)
	if _, err := u.Take(ctx, me, late.Token); !errors.Is(err, ErrUploadGone) {
		t.Fatalf("an expired token worked: %v", err)
	}
	// The next upload sweeps the expired one away.
	if _, err := u.Put(ctx, me, "y", "text/plain", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if len(u.pending) != 1 {
		t.Fatalf("pending after the sweep: %d", len(u.pending))
	}
}

func TestRegisterRefusesDuplicates(t *testing.T) {
	m, err := Parse([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	m.ID = "duptest"
	m.Owns, m.Export, m.Migrations, m.Capabilities = nil, Export{}, "", []Capability{CapEventKinds}
	d := Def{Manifest: m, Build: func(Host) (module.Module, error) { return nil, nil }}
	Register(d)
	if got := Registered(); len(got) != 1 || got[0].Package() != "github.com/siriusfreak/lifeholder/sdk/plugin" {
		t.Fatalf("%+v", got)
	}
	defer func() {
		p := recover()
		if p == nil || !strings.Contains(p.(string), "twice") {
			t.Fatalf("%v", p)
		}
		regMu.Lock()
		registered = nil
		regMu.Unlock()
	}()
	Register(d)
}

func TestFuncPackage(t *testing.T) {
	for in, want := range map[string]string{
		"example.com/x/y.init.0":                                 "example.com/x/y",
		"github.com/siriusfreak/lifeholder/plugins/example.init": "github.com/siriusfreak/lifeholder/plugins/example",
		"main.init":                     "main",
		"example.com/a.b/c.(*T).Method": "example.com/a.b/c",
	} {
		if got := funcPackage(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
