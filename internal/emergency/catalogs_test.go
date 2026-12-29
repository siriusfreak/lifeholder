package emergency

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The module's tests run with the German pack's first steps, read from the pack's data folder (a
// core package never imports a pack; ADR 0004 §6), bound as the composition root binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/emergency"), "packs/de/data/emergency/")
	if err != nil {
		panic(err)
	}
	return s
}

// TestGermanFirstSteps: the German pack's steps in every binder language, the note under them
// naming the statutes' site.
func TestGermanFirstSteps(t *testing.T) {
	for _, lang := range BinderLangs {
		st := legalSteps(lang)
		if len(st) != 8 || st[7].Cite != "§ 32a Abs. 6 Satz 1 Nr. 1 EStG" {
			t.Errorf("%s: %+v", lang, st)
		}
		if d := dict(lang)["steps.disclaimer"]; !strings.Contains(d, "gesetze-im-internet.de") {
			t.Errorf("%s: disclaimer %q", lang, d)
		}
	}
	if got := legalSteps("de")[1].Title; got != "Todesfall melden" {
		t.Errorf("de title %q", got)
	}
}

// TestNeutralBinder: without a pack the binder has no first steps and its note says only that it
// is no legal advice.
func TestNeutralBinder(t *testing.T) {
	prev := activeSteps.Load()
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { activeSteps.Store(prev) })
	if st := legalSteps("en"); len(st) != 0 {
		t.Errorf("steps %v", st)
	}
	var buf bytes.Buffer
	if err := WriteBinderHTML(&buf, Binder{Lang: "en", GeneratedAt: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if html := buf.String(); strings.Contains(html, "gesetze-im-internet") || !strings.Contains(html, "Not legal advice.") {
		t.Errorf("neutral binder: %s", html)
	}
}
