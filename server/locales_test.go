package server

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

type localesModule struct {
	module.Base
	name string
	fsys fs.FS
}

func (m localesModule) Name() string                       { return m.name }
func (m localesModule) Routes(*http.ServeMux, httpx.Chain) {}
func (m localesModule) Locales() fs.FS                     { return m.fsys }

// TestUnitLocalesOverlayTheCatalogue: a unit's locales/<locale>.yaml reach its catalogue; an
// unknown key, or locales without a catalogue, stop the start naming the unit.
func TestUnitLocalesOverlayTheCatalogue(t *testing.T) {
	cat, err := i18n.Default().Register("localestest", i18n.Interface, i18n.Messages{"greeting": {i18n.EN: "Hello"}})
	if err != nil {
		t.Fatal(err)
	}
	var packs *pack.Set // no pack: a nil set lists none (enabling one would change the process's regions)
	load := func(mods ...module.Module) error {
		set, err := module.NewSet(mods...)
		if err != nil {
			t.Fatal(err)
		}
		return loadUnitLocales(set, nil, packs)
	}
	if err := load(localesModule{name: "localestest", fsys: fstest.MapFS{"de.yaml": {Data: []byte("greeting: Hallo\n")}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := cat.Text("greeting"); got[i18n.DE] != "Hallo" || got[i18n.EN] != "Hello" {
		t.Fatalf("the overlay: %v", got)
	}
	err = load(localesModule{name: "localestest", fsys: fstest.MapFS{"de.yaml": {Data: []byte("farewell: Tschüss\n")}}})
	if err == nil || !strings.Contains(err.Error(), `unknown key "farewell"`) {
		t.Fatalf("an unknown key: %v", err)
	}
	err = load(localesModule{name: "nocatalogue", fsys: fstest.MapFS{"de.yaml": {Data: []byte("x: y\n")}}})
	if err == nil || !strings.Contains(err.Error(), "unit nocatalogue has locales") {
		t.Fatalf("locales without a catalogue: %v", err)
	}
}
