package taxtest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	yearDir  = regexp.MustCompile(`^[0-9]{4}$`)
	caseFile = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*\.yaml$`)
)

// Load reads every case below the root of fsys (<year>/<name>.yaml), sorted by year and name.
// Anything else at those two levels is an error, so a misnamed file is never silently skipped.
// All problems are reported together.
func Load(fsys fs.FS) ([]*Case, error) {
	years, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []*Case
	var errs []error
	for _, y := range years {
		if !y.IsDir() || !yearDir.MatchString(y.Name()) {
			errs = append(errs, fmt.Errorf("%s: not a year directory", y.Name()))
			continue
		}
		year, _ := strconv.Atoi(y.Name())
		files, err := fs.ReadDir(fsys, y.Name())
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			p := path.Join(y.Name(), f.Name())
			if f.IsDir() || !caseFile.MatchString(f.Name()) {
				errs = append(errs, fmt.Errorf("%s: not a case file (<name>.yaml, lower case)", p))
				continue
			}
			c, err := loadCase(fsys, p, year)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *Case) int { return strings.Compare(a.Path, b.Path) })
	return out, errors.Join(errs...)
}

func loadCase(fsys fs.FS, p string, year int) (*Case, error) {
	b, err := fs.ReadFile(fsys, p)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	c.Year, c.Path, c.Name = year, p, strings.TrimSuffix(path.Base(p), ".yaml")
	return c, nil
}

// Parse decodes and checks one case file (Load sets its year, name and path).
func Parse(b []byte) (*Case, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Case
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("empty case file")
		}
		return nil, err
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, errors.New("one document per case file")
	}
	if err := c.check(); err != nil {
		return nil, err
	}
	return &c, nil
}

// check is the format's own rules; what the values mean is the system's business.
func (c *Case) check() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if strings.TrimSpace(c.Description) == "" {
		bad("description: say what the case pins")
	}
	switch s := c.Source; {
	case !s.Kind.Valid():
		bad("source.kind %q: official, published, calculator or own", s.Kind)
	case s.Kind != SourceOwn && (s.URL == "" || s.Date == nil):
		bad("source: an %s source needs its url and date", s.Kind)
	case s.Kind == SourceCalculator && strings.TrimSpace(s.Inputs) == "":
		bad("source.inputs: a calculator run records what was entered")
	}
	if c.Unit.Kind == "" {
		bad("unit.kind is required")
	}
	if len(c.Unit.Members) == 0 {
		bad("unit.members: at least one")
	}
	ids := map[string]bool{}
	for i, m := range c.Unit.Members {
		switch {
		case !memberID.MatchString(m.ID):
			bad("unit.members[%d].id %q: lower-case letters, digits, - and _", i, m.ID)
		case ids[m.ID]:
			bad("unit.members[%d].id %q twice", i, m.ID)
		}
		ids[m.ID] = true
		if m.Role == "" {
			bad("unit.members[%d] (%s): role is required", i, m.ID)
		}
		if m.From != nil && m.To != nil && m.To.Before(m.From.Time) {
			bad("unit.members[%d] (%s): to before from", i, m.ID)
		}
	}
	person := func(where, id string) {
		if id != "" && !ids[id] {
			bad("%s: %q is no member of the unit", where, id)
		}
	}
	person("viewer", c.Viewer)
	for i, it := range c.Items {
		where := fmt.Sprintf("items[%d]", i)
		if it.Category == "" {
			bad("%s: category is required", where)
		}
		person(where+".person", it.Person)
		if !slices.Contains([]string{"", "confirmed", "suggested", "rejected"}, it.Status) {
			bad("%s.status %q: confirmed, suggested or rejected", where, it.Status)
		}
	}
	e := c.Expect
	if len(e.Variants) == 0 {
		bad("expect.variants: at least one (the list is every variant the system computes)")
	}
	keys := map[string]bool{}
	for i, v := range e.Variants {
		switch {
		case v.Key == "":
			bad("expect.variants[%d]: key is required", i)
		case keys[v.Key]:
			bad("expect.variants[%d]: key %q twice", i, v.Key)
		}
		keys[v.Key] = true
	}
	if e.Chosen != "" && !keys[e.Chosen] {
		bad("expect.chosen %q is not among expect.variants", e.Chosen)
	}
	for i, f := range e.Findings {
		if f.Rule == "" {
			bad("expect.findings[%d]: rule is required", i)
		}
		person(fmt.Sprintf("expect.findings[%d].person", i), f.Person)
	}
	for _, r := range e.Absent {
		if slices.ContainsFunc(e.Findings, func(f ExpectFinding) bool { return f.Rule == r }) {
			bad("expect.absent: %s is also expected", r)
		}
	}
	if e.Tolerance != nil && e.Tolerance.IsNegative() {
		bad("expect.tolerance is negative")
	}
	return errors.Join(errs...)
}
