package refs

import (
	"errors"
	"slices"
	"strings"
	"testing"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

func TestCoreKinds(t *testing.T) {
	core := CoreKinds()
	if n := commonv1.RecordKind(0).Descriptor().Values().Len() - 2; len(core) != n {
		t.Fatalf("CoreKinds has %d kinds, RecordKind %d values besides UNSPECIFIED and EXTENSION: %v", len(core), n, core)
	}
	for _, k := range core {
		if !IsCoreKind(k) || !ValidKindName(k) {
			t.Errorf("core kind %q: IsCoreKind %v, ValidKindName %v", k, IsCoreKind(k), ValidKindName(k))
		}
	}
	if slices.Contains(core, "extension") || IsCoreKind("extension") || IsCoreKind("nltoeslagen_letter") {
		t.Errorf("extension or a unit's kind counted as core: %v", core)
	}
	for _, name := range []string{"", "Task", "tax-item", "1task", "a:b", "unspecified", "extension", strings.Repeat("a", 64)} {
		if ValidKindName(name) {
			t.Errorf("ValidKindName(%q)", name)
		}
	}
	if !ValidKindName(strings.Repeat("a", 63)) {
		t.Error("63 characters are a kind name")
	}
}

func TestKindSet(t *testing.T) {
	s, err := NewKindSet(
		Declared{Unit: "nltoeslagen", Kinds: []KindSpec{{Name: "nltoeslagen_letter", PrivateOnly: true}, {Name: "nltoeslagen_claim"}}},
		Declared{Unit: "mail", Kinds: []KindSpec{{Name: "email", Unit: "mail", PrivateOnly: true}}},
		Declared{Unit: "tasks"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if spec, ok := s.Lookup("nltoeslagen_letter"); !ok || spec.Unit != "nltoeslagen" || !spec.PrivateOnly {
		t.Errorf("Lookup(nltoeslagen_letter) = %+v, %v (the unit is filled from the declaring one)", spec, ok)
	}
	if spec, ok := s.Lookup("task"); !ok || spec.Unit != "" || spec.PrivateOnly {
		t.Errorf("Lookup(task) = %+v, %v: a core kind nobody declared", spec, ok)
	}
	if !s.PrivateOnly("email") || !s.PrivateOnly("nltoeslagen_letter") || s.PrivateOnly("nltoeslagen_claim") ||
		s.PrivateOnly("task") || s.PrivateOnly("nope") {
		t.Error("PrivateOnly")
	}
	for _, k := range []string{"task", "email", "nltoeslagen_claim"} {
		if err := s.Check(k); err != nil {
			t.Errorf("Check(%s) = %v", k, err)
		}
	}
	if err := s.Check("nltoeslagen_unknown"); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("Check of an undeclared kind = %v", err)
	}
	if names := s.Names(); len(names) != len(CoreKinds())+2 || !slices.IsSorted(names) {
		t.Errorf("Names = %v", names)
	}

	resolved := map[string]string{"task": "tasks", "email": "mail", "nltoeslagen_letter": "nltoeslagen", "nltoeslagen_claim": "nltoeslagen"}
	if err := s.CheckResolved(resolved); err != nil {
		t.Errorf("CheckResolved = %v", err)
	}
}

// Every way a declaration or a composition can be wrong stops startup, with the units named.
func TestKindSetRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		decl []Declared
		want []string
	}{
		{"bad unit id", []Declared{{Unit: "NL", Kinds: []KindSpec{{Name: "x"}}}}, []string{`unit "NL"`}},
		{"bad kind", []Declared{{Unit: "nl", Kinds: []KindSpec{{Name: "Letter"}}}}, []string{"nl", `"Letter"`}},
		{"reserved kind", []Declared{{Unit: "nl", Kinds: []KindSpec{{Name: "extension"}}}}, []string{`"extension"`}},
		{"another unit's spec", []Declared{{Unit: "nl", Kinds: []KindSpec{{Name: "nl_letter", Unit: "de"}}}}, []string{"nl", "de"}},
		{"two units", []Declared{
			{Unit: "nl", Kinds: []KindSpec{{Name: "letter"}}},
			{Unit: "be", Kinds: []KindSpec{{Name: "letter"}}},
		}, []string{`"letter"`, "nl", "be"}},
		{"a core kind twice", []Declared{
			{Unit: "mail", Kinds: []KindSpec{{Name: "email", PrivateOnly: true}}},
			{Unit: "imap", Kinds: []KindSpec{{Name: "email", PrivateOnly: true}}},
		}, []string{`"email"`, "mail", "imap"}},
	} {
		_, err := NewKindSet(c.decl...)
		if !errors.Is(err, ErrInvalidKinds) {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not name %s", c.name, err, w)
			}
		}
	}

	s, err := NewKindSet(Declared{Unit: "nl", Kinds: []KindSpec{{Name: "nl_letter"}, {Name: "email", PrivateOnly: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		resolved map[string]string
		want     []string
	}{
		// A unit resolves a kind without a RecordKind value that it never declared.
		{"undeclared", map[string]string{"nl_letter": "nl", "email": "nl", "nl_claim": "nl"}, []string{`"nl_claim"`, "nl"}},
		// A unit resolves another unit's declared kind.
		{"foreign", map[string]string{"nl_letter": "be", "email": "nl"}, []string{`"nl_letter"`, "nl", "be"}},
		// A unit declares a kind nothing resolves, so no link to it could be shown.
		{"unresolved", map[string]string{"email": "nl"}, []string{`"nl_letter"`, "resolves no such record"}},
		// A unit declared a core kind that another one resolves.
		{"core kind of another unit", map[string]string{"nl_letter": "nl", "email": "mail"}, []string{`"email"`, "mail"}},
	} {
		err := s.CheckResolved(c.resolved)
		if !errors.Is(err, ErrInvalidKinds) {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not name %s", c.name, err, w)
			}
		}
	}
	// A core kind no unit declared needs no declaration, and no resolver either (its module may be
	// left out of the composition).
	if err := s.CheckResolved(map[string]string{"nl_letter": "nl", "email": "nl", "task": "tasks"}); err != nil {
		t.Errorf("core kinds: %v", err)
	}
}

func TestRegistryRefusesMalformedKinds(t *testing.T) {
	for _, kind := range []string{"Task", "a:b", "extension"} {
		if _, err := NewRegistry(&mapResolver{kind: kind}); err == nil {
			t.Errorf("NewRegistry with a %q resolver", kind)
		}
	}
	if _, err := NewRegistry(&mapResolver{kind: "nltoeslagen_letter"}); err != nil {
		t.Errorf("a unit's kind: %v", err)
	}
}
