package catalog

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"
)

// Source is where a value comes from: a citation the UI can link, and whether it was checked
// against that source. Verified needs a URL and the day it was checked (ADR 0004 §10: and a
// reviewer other than the author, recorded in the pull request). It generalises the tax parameter
// source (internal/tax/params.go) and is the region port's Source.
type Source struct {
	Label    string `json:"label" yaml:"label"`
	URL      string `json:"url,omitempty" yaml:"url,omitempty"`
	Verified bool   `json:"verified" yaml:"verified"`
	Checked  string `json:"checked,omitempty" yaml:"checked,omitempty"` // YYYY-MM-DD
}

// Check reports what is wrong with s: an empty label, a URL that is not a web page (CheckURL), a
// checked value that is not a day, or a verified source without a URL or a checked day.
func (s Source) Check() error {
	if s.Label == "" {
		return errors.New("label is empty")
	}
	if s.URL != "" {
		if err := CheckURL(s.URL); err != nil {
			return err
		}
	}
	if s.Checked != "" {
		if _, err := ParseDay(s.Checked); err != nil {
			return fmt.Errorf("checked: %w", err)
		}
	}
	if s.Verified && (s.URL == "" || s.Checked == "") {
		return errors.New("verified needs a url and a checked day")
	}
	return nil
}

// CheckURL refuses a link a catalogue hands the web that is not an absolute https URL with a host:
// the web renders catalogue links as they are, so a javascript:, data: or relative URL from a
// pack's, a plugin's or (later) a household's override would run or resolve in the app.
func CheckURL(u string) error {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil {
		return fmt.Errorf("url %q is not an https link", u)
	}
	return nil
}

// Statuses of an entry: the law's state, independent of Source.Verified (our checking).
const (
	StatusProposal    = "proposal"
	StatusProvisional = "provisional"
	StatusFinal       = "final"
)

// Header is the envelope every catalogue file starts with (ADR 0004 §3).
type Header struct {
	// Catalog is the kind's id, which its consuming module declares ("holidays", "contract_rules").
	Catalog string `json:"catalog" yaml:"catalog"`
	// Schema is the version of the kind's schema the file is written in.
	Schema int `json:"schema" yaml:"schema"`
	// Version is the file's data version, a day (YYYY-MM-DD), bumped on any edit; the findings and
	// decisions that used a value record it.
	Version string `json:"version" yaml:"version"`
	// Source is the source of every entry without its own.
	Source *Source `json:"source,omitempty" yaml:"source,omitempty"`
}

// CatalogHeader returns h; a document type gets it by embedding Header.
func (h *Header) CatalogHeader() *Header { return h }

// Entry is what every entry of every catalogue has; an entry type embeds it inline:
//
//	type ContractRule struct {
//		catalog.Entry `yaml:",inline"`
//		AfterInitial  string `yaml:"after_initial"`
//	}
type Entry struct {
	// Key names the entry, stable across versions: [a-z0-9][a-z0-9_.-]{0,119}. A key appears once,
	// or several times with validity ranges that do not overlap (a dated table).
	Key string `json:"key" yaml:"key"`
	// ValidFrom and ValidTo bound the days the entry applies to (YYYY-MM-DD, inclusive; empty:
	// unbounded).
	ValidFrom string `json:"valid_from,omitempty" yaml:"valid_from,omitempty"`
	ValidTo   string `json:"valid_to,omitempty" yaml:"valid_to,omitempty"`
	// Status is the law's state: proposal, provisional or final (empty: final).
	Status string `json:"status,omitempty" yaml:"status,omitempty"`
	// Source is the entry's own source; empty: the file's.
	Source *Source `json:"source,omitempty" yaml:"source,omitempty"`
}

// CatalogEntry returns e; an entry type gets it by embedding Entry.
func (e *Entry) CatalogEntry() *Entry { return e }

// SourceOr returns the entry's own source, else the file's; nil when it has none.
func (e *Entry) SourceOr(h *Header) *Source {
	if e.Source != nil {
		return e.Source
	}
	if h != nil {
		return h.Source
	}
	return nil
}

// StatusOr returns the entry's status, final when it states none.
func (e *Entry) StatusOr() string {
	if e.Status == "" {
		return StatusFinal
	}
	return e.Status
}

// Applies reports whether the entry is valid on the day of d.
func (e *Entry) Applies(d time.Time) bool {
	day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	if from, err := ParseDay(e.ValidFrom); err == nil && day.Before(from) {
		return false
	}
	if to, err := ParseDay(e.ValidTo); err == nil && day.After(to) {
		return false
	}
	return true
}

var (
	reKey  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,119}$`)
	reKind = regexp.MustCompile(`^[a-z][a-z0-9_.]{1,60}$`)
)

// ValidKey reports whether key is an entry key.
func ValidKey(key string) bool { return reKey.MatchString(key) }

// ValidKind reports whether id is a catalogue kind id (the catalog_overrides.catalog CHECK).
func ValidKind(id string) bool { return reKind.MatchString(id) }

// ParseDay reads a day YYYY-MM-DD.
func ParseDay(s string) (time.Time, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || len(s) != len(time.DateOnly) {
		return time.Time{}, fmt.Errorf("%q is not a day YYYY-MM-DD", s)
	}
	return t, nil
}

// checkEntry checks the fields every entry has; requireSource asks for a source (its own or the
// file's).
func checkEntry(e *Entry, h *Header, requireSource bool) error {
	var errs []error
	if !reKey.MatchString(e.Key) {
		errs = append(errs, fmt.Errorf("key %q is not [a-z0-9_.-], at most 120 characters", e.Key))
	}
	var from, to time.Time
	var err error
	if e.ValidFrom != "" {
		if from, err = ParseDay(e.ValidFrom); err != nil {
			errs = append(errs, fmt.Errorf("valid_from: %w", err))
		}
	}
	if e.ValidTo != "" {
		if to, err = ParseDay(e.ValidTo); err != nil {
			errs = append(errs, fmt.Errorf("valid_to: %w", err))
		}
	}
	if !from.IsZero() && !to.IsZero() && to.Before(from) {
		errs = append(errs, errors.New("valid_to is before valid_from"))
	}
	switch e.Status {
	case "", StatusFinal, StatusProvisional, StatusProposal:
	default:
		errs = append(errs, fmt.Errorf("status %q is not proposal, provisional or final", e.Status))
	}
	if e.Source != nil {
		if err := e.Source.Check(); err != nil {
			errs = append(errs, fmt.Errorf("source: %w", err))
		}
	} else if requireSource && (h == nil || h.Source == nil) {
		errs = append(errs, errors.New("no source (neither the entry's nor the file's)"))
	}
	return errors.Join(errs...)
}

// span is an entry's validity as a closed range; the zero times stand for unbounded.
type span struct{ from, to time.Time }

func spanOf(e *Entry) span {
	var s span
	s.from, _ = ParseDay(e.ValidFrom)
	s.to, _ = ParseDay(e.ValidTo)
	return s
}

// overlaps reports whether two validity ranges share a day.
func (a span) overlaps(b span) bool {
	// a ends before b starts, or b ends before a starts: no overlap.
	if !a.to.IsZero() && !b.from.IsZero() && a.to.Before(b.from) {
		return false
	}
	if !b.to.IsZero() && !a.from.IsZero() && b.to.Before(a.from) {
		return false
	}
	return true
}
