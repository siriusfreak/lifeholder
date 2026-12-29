// Package socialinsurance is the German pack's catalogue of social insurance parameters
// (packs/de/data/social_insurance/*.yaml; ADR 0004 §3, ADR 0007 §3): the one home of values that
// payroll, the German tax system and health each kept a copy of. Today that is the average
// Zusatzbeitrag of the statutory health insurance (§242a SGB V): payroll splits a Firmenzahler's
// joint KV/PV line with it, the tax rules R131/R132 expect the employee's share with it, and health
// compares the insurer's rate with it.
//
// The files have the catalogue format of ADR 0004 §3: an envelope (catalog, schema, version) and
// entries with a key, a validity (valid_from, valid_to), the law's status (proposal, provisional,
// final) and a Source{Label, URL, Verified, Checked} (our checking). A rate is a dated table: one
// entry per calendar year under the same key, the ranges never overlapping. The files are embedded
// and decoded when the package loads, so a broken file stops the binary naming the file and the
// entry, and this package's tests validate them. The pack registry's catalogue loader (K4,
// sdk/catalog) takes the files over once it exists, the shape is its Entry's; the
// accessors below stay.
package socialinsurance

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"go.yaml.in/yaml/v3"
)

// Catalog is the schema id of the files; Schema their schema version.
const (
	Catalog = "social_insurance"
	Schema  = 1
)

// KeyZusatzAverage is the entry of the average Zusatzbeitrag (§242a SGB V).
const KeyZusatzAverage = "kv.zusatz_average"

// Statuses of a value: the law's state, independent of Source.Verified.
const (
	StatusProposal    = "proposal"
	StatusProvisional = "provisional"
	StatusFinal       = "final"
)

// Source is where a value comes from (ADR 0004 §3).
type Source struct {
	Label string
	URL   string
	// Verified: a reviewer other than the author checked the value against the source.
	Verified bool
	// Checked is the day the value was last read at the source.
	Checked time.Time
}

// Rate is one calendar year's value of a rate entry.
type Rate struct {
	Year int
	// Value is a fraction of the contribution base: 0.029 is 2.9 %.
	Value  decimal.Decimal
	Status string
	Source Source
}

//go:embed *.yaml
var files embed.FS

// catalogue is every file's entries, decoded once.
type catalogue struct {
	version string
	rates   map[string][]Rate // by entry key, by year ascending
}

var loaded = mustLoad()

func mustLoad() catalogue {
	c, err := load(files)
	if err != nil {
		panic("packs/de/data/social_insurance: " + err.Error())
	}
	return c
}

// ZusatzAverage is the average Zusatzbeitrag of year. exact is false when the catalogue has no
// value for year: r is then the nearest year's (the earliest for a year before the table, the
// latest for one after it), which a caller may use as an estimate or refuse.
func ZusatzAverage(year int) (r Rate, exact bool) { return loaded.rate(KeyZusatzAverage, year) }

// ZusatzAverages are the average Zusatzbeitrag of every year in the catalogue, oldest first.
func ZusatzAverages() []Rate { return slices.Clone(loaded.rates[KeyZusatzAverage]) }

// Version is the catalogue's data version (the newest of its files').
func Version() string { return loaded.version }

func (c catalogue) rate(key string, year int) (Rate, bool) {
	rs := c.rates[key]
	if len(rs) == 0 {
		return Rate{}, false
	}
	for _, r := range rs {
		if r.Year == year {
			return r, true
		}
	}
	if year < rs[0].Year {
		return rs[0], false
	}
	return rs[len(rs)-1], false
}

// The files' shape (the catalogue envelope and entry of ADR 0004 §3). Unknown keys are refused, so
// a typo does not silently drop a value.
type fileDoc struct {
	Catalog string     `yaml:"catalog"`
	Schema  int        `yaml:"schema"`
	Version string     `yaml:"version"`
	Entries []entryDoc `yaml:"entries"`
}

type entryDoc struct {
	Key       string     `yaml:"key"`
	ValidFrom string     `yaml:"valid_from"`
	ValidTo   string     `yaml:"valid_to"`
	Status    string     `yaml:"status"`
	Source    *sourceDoc `yaml:"source"`
	Rate      string     `yaml:"rate"`
	Note      string     `yaml:"note"`
}

type sourceDoc struct {
	Label    string `yaml:"label"`
	URL      string `yaml:"url"`
	Verified bool   `yaml:"verified"`
	Checked  string `yaml:"checked"`
}

var (
	entryKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,119}$`)
	// maxRate bounds a contribution rate: a rate of 100 % or more is a percentage written as a rate.
	maxRate = decimal.NewFromInt(1)
)

// load decodes and validates every *.yaml file of fsys. An entry key appears in one file only.
func load(fsys fs.FS) (catalogue, error) {
	names, err := fs.Glob(fsys, "*.yaml")
	if err != nil {
		return catalogue{}, err
	}
	if len(names) == 0 {
		return catalogue{}, errors.New("no catalogue file")
	}
	c := catalogue{rates: map[string][]Rate{}}
	for _, name := range names {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return catalogue{}, err
		}
		version, rates, err := decode(b)
		if err != nil {
			return catalogue{}, fmt.Errorf("%s: %w", path.Base(name), err)
		}
		for key, rs := range rates {
			if _, dup := c.rates[key]; dup {
				return catalogue{}, fmt.Errorf("%s: entry %s: already in another file", path.Base(name), key)
			}
			c.rates[key] = rs
		}
		c.version = max(c.version, version)
	}
	if _, ok := c.rates[KeyZusatzAverage]; !ok {
		return catalogue{}, fmt.Errorf("entry %s missing", KeyZusatzAverage)
	}
	return c, nil
}

func decode(b []byte) (string, map[string][]Rate, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var doc fileDoc
	if err := dec.Decode(&doc); err != nil {
		return "", nil, err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return "", nil, errors.New("more than one document")
	}
	switch {
	case doc.Catalog != Catalog:
		return "", nil, fmt.Errorf("catalog %q, want %q", doc.Catalog, Catalog)
	case doc.Schema != Schema:
		return "", nil, fmt.Errorf("schema %d, want %d", doc.Schema, Schema)
	}
	if _, err := day(doc.Version); err != nil {
		return "", nil, fmt.Errorf("version: %w", err)
	}
	out := map[string][]Rate{}
	for i, e := range doc.Entries {
		if !entryKey.MatchString(e.Key) {
			return "", nil, fmt.Errorf("entry %d: key %q", i+1, e.Key)
		}
		r, err := decodeRate(e)
		if err != nil {
			return "", nil, fmt.Errorf("entry %s %s: %w", e.Key, e.ValidFrom, err)
		}
		if rs := out[e.Key]; len(rs) > 0 && r.Year <= rs[len(rs)-1].Year {
			return "", nil, fmt.Errorf("entry %s %s: after %d: the years of a key ascend and do not repeat", e.Key,
				e.ValidFrom, rs[len(rs)-1].Year)
		}
		out[e.Key] = append(out[e.Key], r)
	}
	return doc.Version, out, nil
}

// decodeRate reads one year of a rate: valid from 1 January to 31 December of one year, a rate in
// [0, 1), a status (empty: final) and a source.
func decodeRate(e entryDoc) (Rate, error) {
	from, err := day(e.ValidFrom)
	if err != nil {
		return Rate{}, fmt.Errorf("valid_from: %w", err)
	}
	to, err := day(e.ValidTo)
	if err != nil {
		return Rate{}, fmt.Errorf("valid_to: %w", err)
	}
	if from.Month() != time.January || from.Day() != 1 || !to.Equal(from.AddDate(1, 0, -1)) {
		return Rate{}, errors.New("a rate is valid for one calendar year, 1 January to 31 December")
	}
	v, err := decimal.NewFromString(e.Rate)
	if err != nil || v.IsNegative() || !v.LessThan(maxRate) {
		return Rate{}, fmt.Errorf("rate %q is not a fraction in [0, 1)", e.Rate)
	}
	status := e.Status
	if status == "" {
		status = StatusFinal
	}
	if !slices.Contains([]string{StatusProposal, StatusProvisional, StatusFinal}, status) {
		return Rate{}, fmt.Errorf("status %q", e.Status)
	}
	if e.Source == nil {
		return Rate{}, errors.New("no source")
	}
	src, err := decodeSource(*e.Source)
	if err != nil {
		return Rate{}, err
	}
	return Rate{Year: from.Year(), Value: v, Status: status, Source: src}, nil
}

// decodeSource checks a source: a label always; a verified value needs a URL and the day it was
// checked (ADR 0004 §9).
func decodeSource(s sourceDoc) (Source, error) {
	out := Source{Label: s.Label, URL: s.URL, Verified: s.Verified}
	if s.Label == "" {
		return Source{}, errors.New("source without a label")
	}
	if s.Checked != "" {
		t, err := day(s.Checked)
		if err != nil {
			return Source{}, fmt.Errorf("source checked: %w", err)
		}
		out.Checked = t
	}
	if s.Verified && (s.URL == "" || out.Checked.IsZero()) {
		return Source{}, errors.New("a verified source needs a url and a checked day")
	}
	return out, nil
}

// day reads a day YYYY-MM-DD.
func day(s string) (time.Time, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || len(s) != len(time.DateOnly) {
		return time.Time{}, fmt.Errorf("%q is not a day YYYY-MM-DD", s)
	}
	return t, nil
}
