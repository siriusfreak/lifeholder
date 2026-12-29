package vocab

import (
	"errors"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func carrierSet() Set {
	return Set{Name: "shipments.carrier", Shape: ShapeName, Columns: []Column{{Table: "shipments", Column: "carrier"}}}
}

func tagSet() Set {
	return Set{Name: "transactions.tax_tag", Shape: ShapeTaxTag, Namespaced: true,
		Columns: []Column{{Table: "transactions", Column: "tax_tag"}, {Table: "finance_rules", Column: "tax_tag"}}}
}

func mustNew(t *testing.T, kinds *refs.KindSet, d ...Declared) *Registry {
	t.Helper()
	r, err := New(kinds, d...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegistryChecksKeys(t *testing.T) {
	r := mustNew(t, nil,
		Declared{Unit: "shipments", Sets: []Set{carrierSet()}, Entries: Values("shipments.carrier", "dhl", "other")},
		Declared{Unit: "finance", Sets: []Set{tagSet()}, Entries: Values("transactions.tax_tag", "werbungskosten", "haushaltsnah_35a")},
		Declared{Unit: "postnl", Entries: Values("shipments.carrier", "postnl")},
		Declared{Unit: "nl", Entries: Values("transactions.tax_tag", "nl:zorgkosten")},
	)
	for _, ok := range []struct{ set, key string }{
		{"shipments.carrier", "dhl"}, {"shipments.carrier", "postnl"},
		{"transactions.tax_tag", "haushaltsnah_35a"}, {"transactions.tax_tag", "nl:zorgkosten"},
	} {
		if err := r.Check(ok.set, ok.key); err != nil {
			t.Errorf("Check(%s, %s) = %v", ok.set, ok.key, err)
		}
	}
	err := r.Check("shipments.carrier", "bpost")
	var ue *UnknownError
	if !errors.Is(err, ErrUnknown) || !errors.As(err, &ue) || ue.Set != "shipments.carrier" || ue.Key != "bpost" {
		t.Errorf("unknown carrier: %v", err)
	}
	if err := r.Check("shipments.status", "x"); !errors.Is(err, ErrUnknownSet) {
		t.Errorf("unknown set: %v", err)
	}
	if e, ok := r.Lookup("shipments.carrier", "postnl"); !ok || e.Unit != "postnl" {
		t.Errorf("Lookup postnl = %+v %v", e, ok)
	}
	keys := r.Keys("shipments.carrier")
	if len(keys) != 3 || keys[0].Key != "dhl" || keys[1].Key != "other" || keys[2].Key != "postnl" {
		t.Errorf("Keys = %+v", keys)
	}
	if s, ok := r.Set("transactions.tax_tag"); !ok || s.Unit != "finance" || len(s.Columns) != 2 {
		t.Errorf("Set = %+v %v", s, ok)
	}
	if names := r.Sets(); len(names) != 2 || names[0].Name != "shipments.carrier" {
		t.Errorf("Sets = %+v", names)
	}
}

func TestNewRefuses(t *testing.T) {
	cases := map[string][]Declared{
		"not a unit id": {{Unit: "Ship", Sets: []Set{carrierSet()}}},
		"is not <table>.<column>": {{Unit: "shipments", Sets: []Set{{Name: "carrier", Shape: ShapeName,
			Columns: []Column{{Table: "shipments", Column: "carrier"}}}}}},
		"must list its column": {{Unit: "shipments", Sets: []Set{{Name: "shipments.carrier", Shape: ShapeName,
			Columns: []Column{{Table: "orders", Column: "carrier"}}}}}},
		"declared for unit":  {{Unit: "shipments", Sets: []Set{{Name: "shipments.carrier", Unit: "finance", Shape: ShapeName, Columns: []Column{{Table: "shipments", Column: "carrier"}}}}}},
		"not an anchored":    {{Unit: "shipments", Sets: []Set{{Name: "shipments.carrier", Shape: "[a-z]+", Columns: []Column{{Table: "shipments", Column: "carrier"}}}}}},
		"has no namespace":   {{Unit: "shipments", Sets: []Set{{Name: "shipments.carrier", Shape: ShapeName, Namespaced: true, Columns: []Column{{Table: "shipments", Column: "carrier"}}}}}},
		"not an identifier":  {{Unit: "shipments", Sets: []Set{{Name: "shipments.carrier", Shape: ShapeName, Columns: []Column{{Table: "shipments", Column: "carrier"}, {Table: "x;drop", Column: "y"}}}}}},
		"by shipments and x": {{Unit: "shipments", Sets: []Set{carrierSet()}}, {Unit: "x", Sets: []Set{carrierSet()}}},
		"belongs to value sets": {{Unit: "shipments", Sets: []Set{carrierSet(), {Name: "orders.carrier", Shape: ShapeName,
			Columns: []Column{{Table: "orders", Column: "carrier"}, {Table: "shipments", Column: "carrier"}}}}}},
		"no such value set": {{Unit: "postnl", Entries: Values("shipments.carrier", "postnl")}},
		"does not match":    {{Unit: "shipments", Sets: []Set{carrierSet()}, Entries: Values("shipments.carrier", "DHL")}},
		"registered by shipments and postnl": {{Unit: "shipments", Sets: []Set{carrierSet()}, Entries: Values("shipments.carrier", "dhl")},
			{Unit: "postnl", Entries: Values("shipments.carrier", "dhl")}},
		"value \"nl:zorgkosten\" of transactions.tax_tag is in the namespace of nl": {{Unit: "finance", Sets: []Set{tagSet()}},
			{Unit: "de", Entries: Values("transactions.tax_tag", "nl:zorgkosten")}},
		"needs its namespace": {{Unit: "finance", Sets: []Set{tagSet()}}, {Unit: "nl", Entries: Values("transactions.tax_tag", "zorgkosten")}},
		"takes no namespaced values": {{Unit: "shipments", Sets: []Set{{Name: "shipments.carrier", Shape: `^([a-z]{2}:)?[a-z]+$`,
			Columns: []Column{{Table: "shipments", Column: "carrier"}}}}}, {Unit: "nl", Entries: Values("shipments.carrier", "nl:postnl")}},
		"entry declared for unit": {{Unit: "shipments", Sets: []Set{carrierSet()}, Entries: []Entry{{Set: "shipments.carrier", Key: "dhl", Unit: "x"}}}},
		"is a record kind already": {{Unit: "cases", Sets: []Set{{Name: "case_items.subject_kind", Shape: ShapeKind, RecordKinds: true,
			Columns: []Column{{Table: "case_items", Column: "subject_kind"}}}}, Entries: Values("case_items.subject_kind", "document")}},
	}
	for want, d := range cases {
		_, err := New(nil, d...)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", want, err)
			continue
		}
		w := strings.TrimPrefix(want, "entry ")
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func TestRecordKindSets(t *testing.T) {
	kinds, err := refs.NewKindSet(refs.Declared{Unit: "nltoeslagen", Kinds: []refs.KindSpec{
		{Name: "toeslag_letter", PrivateOnly: true}}})
	if err != nil {
		t.Fatal(err)
	}
	r := mustNew(t, kinds, Declared{Unit: "cases", Sets: []Set{{Name: "case_items.subject_kind", Shape: ShapeKind,
		RecordKinds: true, Columns: []Column{{Table: "case_items", Column: "subject_kind"}}}}, Entries: Values("case_items.subject_kind", "note")})
	for _, k := range []string{"note", "document", "toeslag_letter"} {
		if err := r.Check("case_items.subject_kind", k); err != nil {
			t.Errorf("Check %s: %v", k, err)
		}
	}
	if err := r.Check("case_items.subject_kind", "nope"); !errors.Is(err, ErrUnknown) {
		t.Errorf("nope: %v", err)
	}
	if e, ok := r.Lookup("case_items.subject_kind", "toeslag_letter"); !ok || e.Unit != "nltoeslagen" {
		t.Errorf("Lookup = %+v", e)
	}
	if err := r.CheckKind("toeslag_letter"); err != nil {
		t.Error(err)
	}
	if err := r.CheckKind("note"); !errors.Is(err, ErrUnknown) {
		t.Errorf("note is no record kind: %v", err)
	}
	if err := r.CheckVisibility("toeslag_letter", scope.Household); !errors.Is(err, ErrPrivateOnly) {
		t.Errorf("household toeslag_letter: %v", err)
	}
	for _, ok := range []struct {
		kind string
		v    scope.Visibility
	}{{"toeslag_letter", scope.Private}, {"document", scope.Household}} {
		if err := r.CheckVisibility(ok.kind, ok.v); err != nil {
			t.Errorf("%s %s: %v", ok.kind, ok.v, err)
		}
	}
	if !r.PrivateOnly("toeslag_letter") || r.PrivateOnly("document") {
		t.Error("PrivateOnly")
	}
	keys := r.Keys("case_items.subject_kind")
	if len(keys) != len(refs.CoreKinds())+2 {
		t.Errorf("Keys: %d, want the core kinds + toeslag_letter + note", len(keys))
	}
}

func TestHolderFallsBackToItsOwn(t *testing.T) {
	h := NewHolder("shipments", []Set{carrierSet()}, Values("shipments.carrier", "dhl"))
	if err := h.Check("shipments.carrier", "dhl"); err != nil {
		t.Fatal(err)
	}
	if err := h.Check("shipments.carrier", "postnl"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("postnl before the registry: %v", err)
	}
	reg := mustNew(t, nil, Declared{Unit: "shipments", Sets: []Set{carrierSet()}, Entries: Values("shipments.carrier", "dhl")},
		Declared{Unit: "postnl", Entries: Values("shipments.carrier", "postnl")})
	var c Consumer = h
	c.UseVocabulary(reg)
	c.UseVocabulary(nil) // ignored
	if err := h.Check("shipments.carrier", "postnl"); err != nil {
		t.Fatalf("postnl with the registry: %v", err)
	}
	if h.Registry() != reg || !h.Known("shipments.carrier", "dhl") {
		t.Fatal("Registry")
	}
	if err := h.CheckKind("document"); err != nil {
		t.Fatal(err)
	}
	if err := h.CheckVisibility("document", scope.Household); err != nil {
		t.Fatal(err)
	}
	var nilHolder *Holder
	if nilHolder.Registry() != nil {
		t.Fatal("nil holder")
	}
}

func TestHolderPanicsOnABadDeclaration(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	NewHolder("shipments", []Set{carrierSet()}, Values("shipments.carrier", "DHL"))
}

func TestCheckMailKinds(t *testing.T) {
	if err := CheckMailKinds([]string{"email", "mail_extraction", "mailbox_note"}); err != nil {
		t.Fatal(err)
	}
	err := CheckMailKinds([]string{"email", "newsletter", "inbox_item"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `["inbox_item" "newsletter"]`) {
		t.Fatalf("err = %v", err)
	}
}

func TestOrphansOf(t *testing.T) {
	r := mustNew(t, nil,
		Declared{Unit: "finance", Sets: []Set{tagSet()}, Entries: Values("transactions.tax_tag", "vorsorge")})
	s, _ := r.Set("transactions.tax_tag")
	got := r.orphansOf(s, map[Column]map[string]int64{
		{Table: "transactions", Column: "tax_tag"}:  {"vorsorge": 4, "nl:zorgkosten": 2},
		{Table: "finance_rules", Column: "tax_tag"}: {"spende": 1},
	})
	want := []Orphan{
		{Set: "transactions.tax_tag", Column: Column{Table: "finance_rules", Column: "tax_tag"}, Key: "spende", Rows: 1},
		{Set: "transactions.tax_tag", Column: Column{Table: "transactions", Column: "tax_tag"}, Key: "nl:zorgkosten", Rows: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestShapes(t *testing.T) {
	cases := []struct {
		shape string
		ok    []string
		bad   []string
	}{
		{ShapeName, []string{"enablebanking", "camt053", "amazon_logistics", strings.Repeat("a", 40)},
			[]string{"", "1x", "Dhl", "de:dhl", strings.Repeat("a", 41), "a-b"}},
		{ShapeNamespaced, []string{"rent", "nl:zorg", "de:insurance_claim"}, []string{"nld:x", "nl:", "NL:x", "nl:1x"}},
		{ShapeTaxTag, []string{"haushaltsnah_35a", "35a", "nl:zorgkosten"}, []string{"", "Spende", "nl:", "x-y"}},
		{ShapeKind, []string{"document", "dunning_letter", "a1"}, []string{"Document", "1doc", ""}},
	}
	for _, c := range cases {
		s, err := New(nil, Declared{Unit: "x", Sets: []Set{{Name: "t.c", Shape: c.shape, Namespaced: strings.Contains(c.shape, ":"),
			Columns: []Column{{Table: "t", Column: "c"}}}}})
		if err != nil {
			t.Fatal(err)
		}
		re := s.sets["t.c"].shape
		for _, k := range c.ok {
			if !re.MatchString(k) {
				t.Errorf("%s refuses %q", c.shape, k)
			}
		}
		for _, k := range c.bad {
			if re.MatchString(k) {
				t.Errorf("%s accepts %q", c.shape, k)
			}
		}
	}
}
