// Package permits is the German residence law of the permits register (ADR 0004 §5,
// residencelaw.Law): the readiness for the Niederlassungserlaubnis (§§9, 18c AufenthG) and for
// Einbürgerung (§10 StAG), the limit of a stay abroad (§51 AufenthG, §12b StAG), the reading of the
// eAT, the Fiktionsbescheinigung, the PIN letter, the Gesundheitskarte, the EU driving licence and
// passports, stays abroad (outside Germany) in calendar entries, the renewal lead times and the
// to-dos' texts. The code moved here unchanged from internal/permits (readiness.go, parse.go,
// trips.go, texts.go, plan.go's lead times; K9). The statutes the page cites are data
// (packs/de/data/legal/permits), Berlin's immigration office too (regions/DE-BE/permits.yaml).
// A passport's own script and wording come from the registered scripts (residencelaw.Scripts; the
// Russian one is the ru add-on's seam, residencelaw/addon_ru.go).
package permits

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	"github.com/siriusfreak/lifeholder/packs/de/data"
)

// Law is the German residence law.
type Law struct{}

var _ residencelaw.Law = Law{}

// Country implements residencelaw.Law.
func (Law) Country() string { return "DEU" }

// Lead times (checked 2026-11-21):
//   - passport / ID card 6 months: §56 Abs. 1 Nr. 1 AufenthV (apply so early that the new one is issued
//     before the old one ends; consulates take months) and the 6 months' validity many countries ask on entry;
//   - residence title: the immigration office's practice (regions/<code>/permits.yaml, lead_days; Berlin:
//     8 weeks, «Aufenthaltstitel können in der Regel frühestens 8 Wochen vor Ablauf verlängert werden»),
//     8 weeks without a note; §81 Abs. 4 AufenthG;
//   - driving licence 3 months (§24a Abs. 1 FeV: cards issued from 19.01.2013 are valid 15 years);
//   - Gesundheitskarte 4 weeks (the insurer sends the new card; check that it came).
const (
	residenceLeadDay = 56
	healthCardLead   = 28
)

// RenewalDue implements residencelaw.Law.
func (Law) RenewalDue(d Document, e time.Time, region string) (time.Time, bool) {
	switch d.Kind {
	case KindPassport, KindIDCard:
		return residencelaw.AddMonths(e, -6), true
	case KindResidencePermit, KindBlueCard, KindFiktion, KindSettlementPermit, KindEUPermanent:
		return e.AddDate(0, 0, -residenceLead(region)), true
	case KindDrivingLicence:
		return residencelaw.AddMonths(e, -3), true
	case KindHealthCard:
		return e.AddDate(0, 0, -healthCardLead), true
	}
	return time.Time{}, false
}

// residenceLead is how early the office of region renews a residence title.
func residenceLead(region string) int {
	for _, f := range sources.regions[region] {
		for _, e := range f.Entries {
			if e.LeadDays > 0 {
				return e.LeadDays
			}
		}
	}
	return residenceLeadDay
}

// AbsenceMonths implements residencelaw.Law: a stay abroad over six months interrupts the residence
// (§12b Abs. 1 StAG) and ends a title (§51 Abs. 1 Nr. 7 AufenthG).
func (Law) AbsenceMonths() int { return monthsAbsence }

// Initial implements residencelaw.Law: the limit of a stay abroad, nothing else yet.
func (Law) Initial() Readiness {
	return Readiness{Abroad: Abroad{LimitMonths: monthsAbsence, LimitBasis: "§ 51 Abs. 1 Nr. 7 AufenthG"}}
}

// SettlementLeadDays implements residencelaw.Law.
func (Law) SettlementLeadDays() int { return neLeadDays }

// Sources implements residencelaw.Law: the statutes, then the region's office.
func (Law) Sources(region string) []residencelaw.Source {
	var out []residencelaw.Source
	for _, f := range append(sources.legal, sources.regions[region]...) {
		for _, e := range f.Entries {
			out = append(out, residencelaw.Source{Key: e.Key, Label: e.Label, URL: e.URL})
		}
	}
	return out
}

// sources are the pack's permits.sources catalogues, read once.
var sources = mustLoadSources(data.FS)

type sourceFiles struct {
	legal   []*residencelaw.SourcesFile
	regions map[string][]*residencelaw.SourcesFile
}

func mustLoadSources(fsys fs.FS) sourceFiles {
	s, err := loadSources(fsys)
	if err != nil {
		panic(err)
	}
	return s
}

func loadSources(fsys fs.FS) (sourceFiles, error) {
	out := sourceFiles{regions: map[string][]*residencelaw.SourcesFile{}}
	for _, pattern := range []string{"legal/permits/*.yaml", "regions/*/permits.yaml"} {
		names, err := fs.Glob(fsys, pattern)
		if err != nil {
			return out, err
		}
		for _, name := range names {
			b, err := fs.ReadFile(fsys, name)
			if err != nil {
				return out, err
			}
			f, err := residencelaw.SourcesKind.Parse("data/"+name, b)
			if err != nil {
				return out, err
			}
			if f.Region == "" {
				out.legal = append(out.legal, f)
				continue
			}
			if !strings.HasPrefix(name, "regions/"+f.Region+"/") {
				return out, fmt.Errorf("data/%s: region %s in another region's folder", name, f.Region)
			}
			out.regions[f.Region] = append(out.regions[f.Region], f)
		}
	}
	return out, nil
}

// A passport's own words in the registered scripts (residencelaw.Scripts): the alternatives of the
// patterns that read it. Package variables, so the patterns (parse.go) are built after them.
var (
	passportWords    = fromScripts(func(sc residencelaw.Script) []string { return sc.PassportWords })
	expiryLabels     = fromScripts(func(sc residencelaw.Script) []string { return sc.ExpiryLabels })
	givenNamesLabels = fromScripts(func(sc residencelaw.Script) []string { return sc.GivenNamesLabels })
	scriptClasses    = fromScripts(func(sc residencelaw.Script) []string { return []string{sc.Class} })
)

func fromScripts(f func(residencelaw.Script) []string) []string {
	var out []string
	for _, sc := range residencelaw.Scripts() {
		out = append(out, f(sc)...)
	}
	return out
}

func quoted(ws []string) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = regexp.QuoteMeta(w)
	}
	return out
}

// scriptWords are words as alternatives followed by «|» ("" for none).
func scriptWords(ws []string) string {
	if len(ws) == 0 {
		return ""
	}
	return strings.Join(quoted(ws), "|") + "|"
}

// scriptAlt are words as further alternatives, each after «|».
func scriptAlt(ws []string) string {
	if len(ws) == 0 {
		return ""
	}
	return "|" + strings.Join(quoted(ws), "|")
}

// scriptLabel is an optional label in a passport's own language before the Latin one («Имя / »).
func scriptLabel(ws []string) string {
	switch len(ws) {
	case 0:
		return ""
	case 1:
		return `(?:` + regexp.QuoteMeta(ws[0]) + `\s*/\s*)?`
	}
	return `(?:(?:` + strings.Join(quoted(ws), "|") + `)\s*/\s*)?`
}

// scriptName is an optional name in a passport's own script before its Latin line («ПЕТРОВ / »).
func scriptName() string {
	if len(scriptClasses) == 0 {
		return ""
	}
	return `(?:[` + strings.Join(scriptClasses, "") + `\-]+\s*/\s*)?`
}

// The register's types (residencelaw).
type (
	Kind           = residencelaw.Kind
	Holder         = residencelaw.Holder
	Document       = residencelaw.Document
	Trip           = residencelaw.Trip
	Check          = residencelaw.Check
	Settlement     = residencelaw.Settlement
	Naturalisation = residencelaw.Naturalisation
	Abroad         = residencelaw.Abroad
	Readiness      = residencelaw.Readiness
	SourceDocument = residencelaw.SourceDocument
	Candidate      = residencelaw.Candidate
	Found          = residencelaw.Found
	CalendarEvent  = residencelaw.CalendarEvent
	TripProposal   = residencelaw.TripProposal
	Source         = residencelaw.Source
	SourceEntry    = residencelaw.SourceEntry
	SourcesFile    = residencelaw.SourcesFile
)

// The register's values (residencelaw).
const (
	KindPassport         = residencelaw.KindPassport
	KindIDCard           = residencelaw.KindIDCard
	KindResidencePermit  = residencelaw.KindResidencePermit
	KindBlueCard         = residencelaw.KindBlueCard
	KindSettlementPermit = residencelaw.KindSettlementPermit
	KindEUPermanent      = residencelaw.KindEUPermanent
	KindFiktion          = residencelaw.KindFiktion
	KindDrivingLicence   = residencelaw.KindDrivingLicence
	KindPINLetter        = residencelaw.KindPINLetter
	KindHealthCard       = residencelaw.KindHealthCard
	KindOther            = residencelaw.KindOther
	StatusProposed       = residencelaw.StatusProposed
	StatusConfirmed      = residencelaw.StatusConfirmed
	StatusDismissed      = residencelaw.StatusDismissed
	SourceManual         = residencelaw.SourceManual
	SourceDoc            = residencelaw.SourceDoc
	SourceCalendar       = residencelaw.SourceCalendar
)
