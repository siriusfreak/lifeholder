// Package residencelaw is the residence regime of the permits register (ADR 0004 §5,
// permits.ResidenceLaw): when a person may apply for settlement or naturalisation, how long a stay
// abroad may last, how the country's identity documents and residence titles read, which calendar
// entries are stays abroad (abroad: outside the household's country), how early a document's
// renewal is due, the to-dos' texts and the sources the page cites. The German law (AufenthG,
// StAG, the eAT and eGK, Berlin's Landesamt für Einwanderung) is packs/de/regimes/permits, its
// source list and Berlin's office notes data of the German pack (legal/permits, regions/DE-BE).
//
// The register's own part is here: the documents, holders and trips with their kinds (the stored
// values; 'fiktion', 'eat_pin_letter' and 'health_card' are German documents kept as legacy keys,
// ADR 0002 §3), the counting of days abroad, the matching of names (with the registered scripts,
// names.go) and the proposals' identity. Without a law the register keeps documents, holders and
// trips, counts days abroad without a limit and reminds of a passport's, ID card's or driving
// licence's renewal; it reads no document, proposes no trip and assesses no settlement or
// naturalisation.
package residencelaw

import (
	"time"

	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Law is a country's residence law.
type Law interface {
	// Country is the ISO 3166-1 alpha-3 code of the country (DEU): a stay abroad is outside it.
	Country() string
	// Assess is one person's readiness on today.
	Assess(h Holder, docs []Document, trips []Trip, rvMonths []time.Time, familyOfBlueCard bool, today time.Time) Readiness
	// Parse reads the identity documents and residence titles in a source document.
	Parse(d SourceDocument) []Candidate
	// ProposeTrips reads stays abroad from calendar events.
	ProposeTrips(events []CalendarEvent) []TripProposal
	// RenewalDue is the day the renewal to-do of d, valid until end, is due in a household of
	// region; false: none for its kind.
	RenewalDue(d Document, end time.Time, region string) (time.Time, bool)
	// AbsenceMonths is the stay abroad that interrupts a residence (the to-do's limit); 0: none.
	AbsenceMonths() int
	// SettlementLeadDays is how early the «apply for settlement» to-do appears.
	SettlementLeadDays() int
	// RenewalText, SettlementText and AbsenceText are the to-dos' title and notes in locale.
	RenewalText(d Document, end time.Time, holder string, today time.Time, locale string) (title, notes string)
	SettlementText(holder string, s *Settlement, locale string) (title, notes string)
	AbsenceText(holder string, by time.Time, limitMonths int, basis, locale string) (title, notes string)
	// Sources are the legal sources and office pages the page cites, for a household of region.
	Sources(region string) []Source
	// Initial is a person's readiness before anything about them is known (a holder just added).
	Initial() Readiness
	// KindTitle is a kind's title on a document entered without one, in the country's language.
	KindTitle(k Kind) string
}

// Source is a citation the page links.
type Source struct {
	Key, Label, URL string
}

// SourceEntry is one entry of a "permits.sources" catalogue: a statute's section or an office's
// page, with the office's practice it documents (LeadDays: how early it renews a residence title).
type SourceEntry struct {
	catalog.Entry `yaml:",inline"`
	Label         string `yaml:"label"`
	URL           string `yaml:"url"`
	LeadDays      int    `yaml:"lead_days,omitempty"`
	Note          string `yaml:"note,omitempty"`
}

// SourcesFile is a "permits.sources" catalogue file: a country's statutes (legal/permits) or a
// region's office notes (regions/<code>/permits.yaml, Region set).
type SourcesFile struct {
	catalog.Header `yaml:",inline"`
	Region         string        `yaml:"region,omitempty"`
	Entries        []SourceEntry `yaml:"entries"`
}

// CatalogEntries implements catalog.Doc.
func (f *SourcesFile) CatalogEntries() []*catalog.Entry {
	return catalog.EntriesOf[SourceEntry](f.Entries)
}

// SourcesKind is the catalogue kind "permits.sources" (schema 1): every entry has a label and a
// URL, keys are unique in a file.
var SourcesKind = catalog.Kind[SourcesFile, *SourcesFile]{ID: "permits.sources", Schema: 1, RequireSource: true,
	UniqueKeys: true, Check: (*SourcesFile).check}

func init() { catalog.Declare(SourcesKind) }

func (f *SourcesFile) check() error {
	for _, e := range f.Entries {
		if e.Label == "" || e.URL == "" || e.LeadDays < 0 {
			return fmt.Errorf("entry %q: needs a label and a url", e.Key)
		}
		if err := catalog.CheckURL(e.URL); err != nil {
			return fmt.Errorf("entry %q: %w", e.Key, err)
		}
	}
	return nil
}

// CountAbroad counts h's stays abroad on today, with the law's limit (0: none) and its basis.
func CountAbroad(h Holder, docs []Document, trips []Trip, limitMonths int, basis string, today time.Time) Abroad {
	a := Abroad{LimitMonths: limitMonths, LimitBasis: basis}
	start := h.ResidentSince
	if start == nil {
		start = Earliest(docs, func(d Document) bool { return d.Kind.Residence() })
	}
	yearAgo := today.AddDate(-1, 0, 0)
	for _, t := range trips {
		if t.Status == StatusProposed {
			a.Proposed++
		}
		if !t.Counts() {
			continue
		}
		a.TripsCounted++
		end := t.End(today)
		if end.After(today) {
			end = today
		}
		a.DaysLast12Months += Overlap(t.LeftOn, end, yearAgo, today)
		if start != nil {
			a.DaysSinceStart += Overlap(t.LeftOn, end, *start, today)
		} else {
			a.DaysSinceStart += Overlap(t.LeftOn, end, t.LeftOn, today)
		}
		a.LongestDays = max(a.LongestDays, t.Days(today))
		if !t.LeftOn.After(today) && (t.ReturnedOn == nil || !t.ReturnedOn.Before(today)) && limitMonths > 0 {
			id := t.ID
			a.CurrentTripID = &id
			by := AddMonths(t.LeftOn, limitMonths)
			a.ReturnBy = &by
		}
	}
	return a
}

// Overlap counts the days of [a1, a2] inside [b1, b2], both inclusive.
func Overlap(a1, a2, b1, b2 time.Time) int {
	from, to := a1, a2
	if b1.After(from) {
		from = b1
	}
	if b2.Before(to) {
		to = b2
	}
	if to.Before(from) {
		return 0
	}
	return DaysBetween(from, to) + 1
}

// Earliest is the first issue day of the confirmed documents that match (nil when none is known).
func Earliest(docs []Document, match func(Document) bool) *time.Time {
	var out *time.Time
	for _, d := range docs {
		if d.Status != StatusConfirmed || !match(d) || d.IssuedOn == nil {
			continue
		}
		if out == nil || d.IssuedOn.Before(*out) {
			t := *d.IssuedOn
			out = &t
		}
	}
	return out
}
