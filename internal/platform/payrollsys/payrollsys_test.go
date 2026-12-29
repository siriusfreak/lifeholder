package payrollsys

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestValidParserID(t *testing.T) {
	for id, ok := range map[string]bool{
		"datev": true, "llm": true, "manual": true, "nl:nmbrs": true, "nl:loket_nl": true, "de:x1": true,
		"a" + strings.Repeat("b", 39): true, "a" + strings.Repeat("b", 40): false,
		"": false, "Datev": false, "nl:": false, ":x": false, "nl:1x": false, "nl:a-b": false, "nl:a:b": false, "n:x": false,
		"nld:x": false, "1abc": false, " datev": false,
	} {
		if ValidParserID(id) != ok {
			t.Errorf("ValidParserID(%q) = %v", id, !ok)
		}
	}
}

func TestKeys(t *testing.T) {
	for k, ok := range map[string]bool{
		"de:lohnsteuer": true, "de:lstb.22a": true, "nl:zvw": true, "de:a.b.c": true, "de:tax_class": true,
		"lohnsteuer": false, "DE:x": false, "de:": false, "de:a..b": false, "de:a.": false, "de:A": false, "d:x": false,
		"de:" + strings.Repeat("x", 61): true, "de:" + strings.Repeat("x", 62): false,
	} {
		if ValidKey(k) != ok {
			t.Errorf("ValidKey(%q) = %v", k, !ok)
		}
	}
	if Namespace("de:lstb.4") != "de" || Namespace("datev") != "" || JurisdictionNamespace("NL") != "nl" {
		t.Error("namespaces")
	}
}

type fakeParser struct {
	id      string
	version int
}

func (p fakeParser) ID() string                         { return p.id }
func (p fakeParser) Version() int                       { return p.version }
func (fakeParser) Detect(string, string) Kind           { return KindNone }
func (fakeParser) ParsePayslip(string) (Payslip, error) { return Payslip{}, nil }
func (fakeParser) ParseCertificate(string) (Certificate, error) {
	return Certificate{}, nil
}

type fakePack struct {
	jurisdiction string
	parsers      []Parser
	specs        []FigureSpec
}

func (p fakePack) Jurisdiction() string { return p.jurisdiction }
func (p fakePack) Parsers() []Parser    { return p.parsers }
func (fakePack) LLMSchemas(string) (json.RawMessage, json.RawMessage) {
	return json.RawMessage(`{}`), json.RawMessage(`{}`)
}
func (fakePack) Plausible(Payslip) []string                      { return nil }
func (fakePack) Summarize(int, []Payslip, []Certificate) Figures { return Figures{} }
func (p fakePack) FigureSpecs() []FigureSpec                     { return p.specs }

func TestValidate(t *testing.T) {
	spec := FigureSpec{Key: "nl:zvw", Label: "Zvw contribution", Unit: "EUR", Group: GroupSocial, In: []string{InPayslip}}
	good := fakePack{jurisdiction: "NL", parsers: []Parser{fakeParser{"nl:nmbrs", 1}, fakeParser{"nl:loket", 3}},
		specs: []FigureSpec{spec, {Key: "nl:loonheffing", Label: "Wage tax", Unit: "EUR", Group: GroupTax,
			In: []string{InPayslip, InCertificate, InSummary}}}}
	if err := Validate(good); err != nil {
		t.Fatal(err)
	}
	legacy := fakePack{jurisdiction: "DE", parsers: []Parser{fakeParser{"datev", 7}}}
	if err := Validate(legacy); err != nil {
		t.Errorf("legacy id: %v", err)
	}
	with := func(f func(p *fakePack)) fakePack {
		p := good
		p.parsers = append([]Parser(nil), good.parsers...)
		p.specs = append([]FigureSpec(nil), good.specs...)
		f(&p)
		return p
	}
	for name, tc := range map[string]struct {
		pack fakePack
		want string
	}{
		"jurisdiction":  {with(func(p *fakePack) { p.jurisdiction = "nl" }), "ISO 3166-1"},
		"core id":       {with(func(p *fakePack) { p.parsers[0] = fakeParser{"llm", 1} }), "is the core's"},
		"bare id":       {with(func(p *fakePack) { p.parsers[0] = fakeParser{"nmbrs", 1} }), `needs the namespace "nl"`},
		"other ns":      {with(func(p *fakePack) { p.parsers[0] = fakeParser{"de:nmbrs", 1} }), "outside the namespace"},
		"shape":         {with(func(p *fakePack) { p.parsers[0] = fakeParser{"nl:Nmbrs", 1} }), "stored shape"},
		"twice":         {with(func(p *fakePack) { p.parsers[1] = fakeParser{"nl:nmbrs", 1} }), "twice"},
		"version":       {with(func(p *fakePack) { p.parsers[0] = fakeParser{"nl:nmbrs", 0} }), "version 0"},
		"key shape":     {with(func(p *fakePack) { p.specs[0].Key = "zvw" }), "key shape"},
		"key namespace": {with(func(p *fakePack) { p.specs[0].Key = "de:zvw" }), "outside the namespace"},
		"key twice":     {with(func(p *fakePack) { p.specs[1].Key = "nl:zvw" }), "twice"},
		"group":         {with(func(p *fakePack) { p.specs[0].Group = "misc" }), "group"},
		"label":         {with(func(p *fakePack) { p.specs[0].Label = "" }), "label and unit"},
		"nowhere":       {with(func(p *fakePack) { p.specs[0].In = nil }), "appears nowhere"},
		"place":         {with(func(p *fakePack) { p.specs[0].In = []string{"payslips"} }), "place"},
	} {
		err := Validate(tc.pack)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestFiguresValue(t *testing.T) {
	f := Figures{Values: map[string]decimal.Decimal{"de:lohnsteuer": decimal.RequireFromString("1700")}}
	if !f.Value("de:lohnsteuer").Equal(decimal.NewFromInt(1700)) || !f.Value("de:soli").IsZero() || !(Figures{}).Value("x").IsZero() {
		t.Error("Value")
	}
	if s, ok := Spec([]FigureSpec{{Key: "de:a"}}, "de:a"); !ok || s.Key != "de:a" {
		t.Error("Spec")
	}
	if _, ok := Spec(nil, "de:a"); ok {
		t.Error("Spec of nothing")
	}
}
