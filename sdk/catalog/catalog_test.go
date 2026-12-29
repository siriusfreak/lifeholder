package catalog

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// rule is a consumer's entry type, as a module declares one.
type rule struct {
	Entry  `yaml:",inline"`
	Months int    `yaml:"months,omitempty"`
	Note   string `yaml:"note,omitempty"`
	Limits *struct {
		Low  int `yaml:"low"`
		High int `yaml:"high"`
	} `yaml:"limits,omitempty"`
}

type rules = File[rule, *rule]

var rulesKind = Kind[rules, *rules]{ID: "contract_rules", Schema: 1}

// legal is a kind with a header of its own and the strict rules of a legal table.
type legal struct {
	Header  `yaml:",inline"`
	Country string `yaml:"country"`
	Entries []rule `yaml:"entries"`
}

func (l *legal) CatalogEntries() []*Entry { return EntriesOf(l.Entries) }

var legalKind = Kind[legal, *legal]{ID: "legal.rent", Schema: 2, RequireSource: true, UniqueKeys: true,
	Check: func(l *legal) error {
		if l.Country == "" {
			return errors.New("country is empty")
		}
		return nil
	}}

const goodRules = `# a comment
catalog: contract_rules
schema: 1
version: 2026-12-24
entries:
  - key: consumer.default
    valid_from: 2011-12-01
    months: 1
    status: final
    source: {label: "art. 6:236 sub j BW", url: "https://wetten.overheid.nl/", verified: false, checked: 2026-12-24}
  - key: telecom
    valid_from: 2022-01-01
    months: 1
  - key: telecom
    valid_to: 2021-12-31
    months: 3
`

func TestParse(t *testing.T) {
	f, err := rulesKind.Parse("consumer.yaml", []byte(goodRules))
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != "2026-12-24" || len(f.Entries) != 3 || f.Entries[0].Key != "consumer.default" || f.Entries[0].Months != 1 ||
		f.Entries[0].Source.Checked != "2026-12-24" || f.Entries[0].ValidFrom != "2011-12-01" {
		t.Errorf("decoded %+v", f)
	}
	if s := f.Entries[1].StatusOr(); s != StatusFinal {
		t.Errorf("default status %q", s)
	}
	// A dated table: the same key in two periods.
	at := func(s string) time.Time { d, _ := ParseDay(s); return d }
	if !f.Entries[1].Applies(at("2022-01-01")) || f.Entries[1].Applies(at("2021-12-31")) || !f.Entries[2].Applies(at("2021-12-31")) {
		t.Error("Applies")
	}
	// JSON is YAML.
	if _, err := rulesKind.Parse("x.json", []byte(`{"catalog":"contract_rules","schema":1,"version":"2026-12-24","entries":[{"key":"a"}]}`)); err != nil {
		t.Errorf("JSON: %v", err)
	}
}

func TestParseRejects(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"unknown field":   {strings.Replace(goodRules, "months: 1\n    status", "monthz: 1\n    status", 1), "field monthz not found"},
		"duplicate field": {strings.Replace(goodRules, "schema: 1\n", "schema: 1\nschema: 1\n", 1), `"schema" already defined`},
		"second document": {goodRules + "---\ncatalog: contract_rules\n", "second document"},
		"empty":           {"", "empty"},
		"other kind":      {strings.Replace(goodRules, "catalog: contract_rules", "catalog: merchants", 1), "catalog is \"merchants\""},
		"schema":          {strings.Replace(goodRules, "schema: 1", "schema: 2", 1), "schema 2 is not supported (1)"},
		"version":         {strings.Replace(goodRules, "version: 2026-12-24", "version: 2026-12", 1), "version"},
		"key":             {strings.Replace(goodRules, "key: consumer.default", "key: Consumer Default", 1), `"Consumer Default" is not`},
		"no key":          {strings.Replace(goodRules, "key: consumer.default", "note: none", 1), `entry "#1": key ""`},
		"overlap":         {strings.Replace(goodRules, "valid_to: 2021-12-31", "valid_to: 2022-01-01", 1), `"telecom": duplicate key with an overlapping validity`},
		"unbounded twice": {strings.Replace(goodRules, "    valid_to: 2021-12-31\n", "", 1), `"telecom": duplicate key`},
		"validity order":  {strings.Replace(goodRules, "valid_to: 2021-12-31", "valid_to: 2021-12-31\n    valid_from: 2022-01-01", 1), "valid_to is before valid_from"},
		"bad from":        {strings.Replace(goodRules, "valid_from: 2011-12-01", "valid_from: 2011-13-01", 1), "valid_from"},
		"status":          {strings.Replace(goodRules, "status: final", "status: draft", 1), `status "draft"`},
		"verified":        {strings.Replace(goodRules, "verified: false, checked: 2026-12-24", "verified: true", 1), "verified needs a url and a checked day"},
		"checked":         {strings.Replace(goodRules, "checked: 2026-12-24}", "checked: soon}", 1), "checked"},
		"no label":        {strings.Replace(goodRules, `label: "art. 6:236 sub j BW", `, "", 1), "label is empty"},
	} {
		_, err := rulesKind.Parse("consumer.yaml", []byte(tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "consumer.yaml: ") {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

const goodLegal = `catalog: legal.rent
schema: 2
version: 2026-12-24
country: NL
source: {label: "BW"}
entries:
  - {key: a}
  - {key: b, source: {label: "art. 7:252 BW"}}
`

func TestKindRules(t *testing.T) {
	if _, err := legalKind.Parse("rent.yaml", []byte(goodLegal)); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ body, want string }{
		"no source":   {strings.Replace(goodLegal, `source: {label: "BW"}`+"\n", "", 1), `entry "a": no source`},
		"unique keys": {goodLegal + "  - {key: a, valid_from: 2030-01-01}\n", `"a": duplicate key`},
		"kind check":  {strings.Replace(goodLegal, "country: NL\n", "", 1), "country is empty"},
	} {
		if _, err := legalKind.Parse("rent.yaml", []byte(tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	r.Declare(rulesKind)
	r.Declare(legalKind)
	if got := strings.Join(r.IDs(), ","); got != "contract_rules,legal.rent" {
		t.Errorf("IDs = %s", got)
	}
	for want, k := range map[string]Declared{
		"declared twice":         rulesKind,
		`kind id "Bad" is not`:   Kind[rules, *rules]{ID: "Bad"},
		`kind id "x" is not [a-`: Kind[rules, *rules]{ID: "x"},
	} {
		func() {
			defer func() {
				if s, _ := recover().(string); !strings.Contains(s, want) {
					t.Errorf("Declare panic %q, want %q", s, want)
				}
			}()
			r.Declare(k)
		}()
	}
	fsys := fstest.MapFS{
		"contract_rules/consumer.yaml": {Data: []byte(goodRules)},
		"legal/rent.yaml":              {Data: []byte(goodLegal)},
		"README.md":                    {Data: []byte("not a catalogue")},
	}
	s, err := r.Load(fsys, "pack xx: data/")
	if err != nil {
		t.Fatal(err)
	}
	if s.Len() != 2 || strings.Join(s.Kinds(), ",") != "contract_rules,legal.rent" {
		t.Errorf("loaded %d: %v", s.Len(), s.Kinds())
	}
	docs := Docs(s, rulesKind)
	if len(docs) != 1 || len(docs[0].Entries) != 3 || s.Files("contract_rules")[0].Version() != "2026-12-24" {
		t.Errorf("Docs = %+v", docs)
	}
	if d := Docs(s, legalKind); len(d) != 1 || d[0].Country != "NL" {
		t.Errorf("Docs(legal) = %+v", d)
	}
	if d := Docs[rules](nil, rulesKind); d != nil {
		t.Error("a nil set has documents")
	}
	if m := s.Merge(nil); m.Len() != 2 {
		t.Error("Merge")
	}
	// Every problem of every file is reported, each with the prefix and the file.
	_, err = r.Load(fstest.MapFS{
		"a/unknown.yaml": {Data: []byte("catalog: merchants\nschema: 1\n")},
		"a/nokind.yaml":  {Data: []byte("schema: 1\n")},
		"a/broken.yaml":  {Data: []byte(strings.Replace(goodRules, "status: final", "status: draft", 1))},
		"a/old.yml":      {Data: []byte(goodRules)},
		"a/old.json":     {Data: []byte(goodRules)},
		"a/bad.yaml":     {Data: []byte("catalog: [\n")},
	}, "pack xx: data/")
	for _, want := range []string{
		`pack xx: data/a/unknown.yaml: no module of this build declares the catalogue kind "merchants" (declared: contract_rules, legal.rent)`,
		"pack xx: data/a/nokind.yaml: no catalog field",
		`pack xx: data/a/broken.yaml: entry "consumer.default": status "draft"`,
		"pack xx: data/a/old.yml: a catalogue file ends in .yaml",
		"pack xx: data/a/old.json: a catalogue file ends in .yaml",
		"pack xx: data/a/bad.yaml: ",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Load error %v\nwant %q", err, want)
		}
	}
}

func TestSourceCheck(t *testing.T) {
	for _, s := range []Source{{Label: "x"}, {Label: "x", URL: "https://e.org", Verified: true, Checked: "2026-12-24"}} {
		if err := s.Check(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for _, s := range []Source{{}, {Label: "x", Verified: true}, {Label: "x", URL: "u", Verified: true}, {Label: "x", Checked: "2026-02-30"},
		{Label: "x", URL: "javascript:alert(1)"}, {Label: "x", URL: "http://e.org"}, {Label: "x", URL: "/relative"},
		{Label: "x", URL: "https://user@e.org/"}} {
		if err := s.Check(); err == nil {
			t.Errorf("%+v accepted", s)
		}
	}
	e := Entry{Key: "k"}
	h := &Header{Source: &Source{Label: "file"}}
	if e.SourceOr(h).Label != "file" || e.SourceOr(nil) != nil {
		t.Error("SourceOr")
	}
	if !ValidKey("consumer.default") || ValidKey("") || ValidKey(strings.Repeat("a", 121)) || !ValidKind("tasks.yearly") || ValidKind("Tasks") {
		t.Error("ValidKey / ValidKind")
	}
}
