package permits

import (
	"regexp"
	"sort"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

// Months of the law (checked 2026-11-21 on gesetze-im-internet.de).
const (
	monthsBlueCard     = 27 // §18c Abs. 2 S. 1 AufenthG
	monthsBlueCardB1   = 21 // §18c Abs. 2 S. 3 AufenthG
	monthsSkilled      = 36 // §18c Abs. 1 S. 1 Nr. 1 and 3 AufenthG (3 years, 36 months)
	monthsGeneral      = 60 // §9 Abs. 2 S. 1 Nr. 1 and 3 AufenthG (5 years, 60 months)
	monthsNaturalise   = 60 // §10 Abs. 1 S. 1 StAG (5 years since 27.06.2024)
	monthsAbsence      = 6  // §51 Abs. 1 Nr. 7 AufenthG, §12b Abs. 1 StAG
	monthsAbsenceLong  = 12 // §51 Abs. 9 Nr. 3 and Abs. 10 AufenthG
	neLeadDays         = 56 // the to-do appears 8 weeks before the months are reached
	absenceWarningDays = 60
)

var (
	reSkilledBasis = regexp.MustCompile(`§\s*18[abd]\b`)
	reFamilyBasis  = regexp.MustCompile(`§\s*(30|32|33|36)\b`)
	// A section of the AufenthG with an optional paragraph: "§ 25 Abs. 2", "§ 18f", "§25 Absatz 4a".
	reSection = regexp.MustCompile(`§\s*(\d+[a-z]?)(?:\s*(?:Abs\.?|Absatz)\s*(\d+)[a-z]?)?`)
)

// noNaturalise lists the titles that do not lead to naturalisation (§10 Abs. 1 S. 1 Nr. 2 StAG, as in
// force since 27.06.2024): §§ 16a, 16b, 16d, 16e, 16f, 17, 18f, 19, 19b, 19e, 20, 20a, 22, 23a, 24,
// 25 Abs. 3 bis 5 and 104c AufenthG.
var noNaturalise = map[string]bool{"16a": true, "16b": true, "16d": true, "16e": true, "16f": true, "17": true,
	"18f": true, "19": true, "19b": true, "19e": true, "20": true, "20a": true, "22": true, "23a": true, "24": true,
	"104c": true}

// excludedFromNaturalisation says whether a legal basis names a title listed in §10 Abs. 1 S. 1 Nr. 2
// StAG. A § 25 title counts as excluded unless its paragraph is known to be 1 or 2 (Abs. 3 to 5,
// including 4a and 4b, are excluded).
func excludedFromNaturalisation(basis string) bool {
	for _, m := range reSection.FindAllStringSubmatch(basis, -1) {
		sec := m[1]
		if noNaturalise[sec] {
			return true
		}
		if sec == "25" && m[2] != "1" && m[2] != "2" {
			return true
		}
	}
	return false
}

// current returns the residence title in force on today: a settled title first, then the one valid
// longest; when none is valid, the one that ended last.
func current(docs []Document, today time.Time) *Document {
	var valid, ended []Document
	for _, d := range docs {
		if !d.Kind.Residence() || d.Status != StatusConfirmed {
			continue
		}
		if u := d.ValidUntil(); u == nil || !u.Before(today) {
			valid = append(valid, d)
		} else {
			ended = append(ended, d)
		}
	}
	rank := func(d Document) (int, time.Time) {
		if d.Kind.Settled() {
			return 2, issued(d)
		}
		if u := d.ValidUntil(); u != nil {
			return 1, *u
		}
		return 0, issued(d)
	}
	pick := func(ds []Document) *Document {
		if len(ds) == 0 {
			return nil
		}
		sort.SliceStable(ds, func(i, j int) bool {
			ri, ti := rank(ds[i])
			rj, tj := rank(ds[j])
			if ri != rj {
				return ri > rj
			}
			return ti.After(tj)
		})
		d := ds[0]
		return &d
	}
	if d := pick(valid); d != nil {
		return d
	}
	return pick(ended)
}

func issued(d Document) time.Time {
	if d.IssuedOn != nil {
		return *d.IssuedOn
	}
	return residencelaw.Civil(d.CreatedAt)
}

// earliest is the first issue day of the holder's titles of the given kinds (nil when none is known).
func earliest(docs []Document, match func(Document) bool) *time.Time {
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

// Assess implements residencelaw.Law: one person's readiness. docs and trips are the holder's; rvMonths are the first days of
// the months with a pension contribution on the person's own payslips (empty for anyone but the member);
// familyOfBlueCard says whether another of the member's people holds a Blue Card in force (§51 Abs. 10).
func (Law) Assess(h Holder, docs []Document, trips []Trip, rvMonths []time.Time, familyOfBlueCard bool, today time.Time) Readiness {
	var r Readiness
	r.Current = current(docs, today)
	for _, d := range docs {
		if d.Status == StatusConfirmed && d.Kind.Settled() {
			r.Settled = true
		}
	}
	r.Abroad = abroad(h, docs, trips, r.Current, familyOfBlueCard, today)
	if !r.Settled && r.Current != nil {
		r.NE = settlement(h, docs, rvMonths, r.Current, today)
	}
	r.Naturalisation = naturalisation(h, docs, trips, r.Current, r.Settled, today)
	return r
}

func intp(n int) *int { return &n }

func settlement(h Holder, docs []Document, rvMonths []time.Time, cur *Document, today time.Time) *Settlement {
	kind, basis := cur.Kind, cur.LegalBasis
	if kind == KindFiktion {
		// The application runs: the title before it decides the track.
		var prev *Document
		for _, d := range docs {
			if d.Status == StatusConfirmed && d.Kind.Residence() && d.Kind != KindFiktion &&
				(prev == nil || issued(d).After(issued(*prev))) {
				dd := d
				prev = &dd
			}
		}
		if prev == nil {
			return nil
		}
		kind, basis = prev.Kind, prev.LegalBasis
	}
	s := &Settlement{}
	lang := "b1"
	switch {
	case kind == KindBlueCard:
		s.Track, s.Basis = "blue_card", "§ 18c Abs. 2 AufenthG"
		s.Since = h.BlueCardSince
		if s.Since == nil {
			s.Since = earliest(docs, func(d Document) bool { return d.Kind == KindBlueCard })
		}
		s.RequiredMonths, lang = monthsBlueCard, "a1"
		if residencelaw.LevelAtLeast(h.GermanLevel, "b1") {
			s.RequiredMonths, lang = monthsBlueCardB1, "b1"
		}
	case reSkilledBasis.MatchString(basis):
		s.Track, s.Basis, s.RequiredMonths = "skilled", "§ 18c Abs. 1 AufenthG", monthsSkilled
		s.Since = earliest(docs, func(d Document) bool { return reSkilledBasis.MatchString(d.LegalBasis) })
	default:
		s.Track, s.Basis, s.RequiredMonths = "general", "§ 9 Abs. 2 AufenthG", monthsGeneral
		s.Since = h.ResidentSince
		if s.Since == nil {
			s.Since = earliest(docs, func(d Document) bool { return d.Kind.Residence() })
		}
	}
	if s.Since != nil {
		s.TitleMonths = residencelaw.MonthsBetween(*s.Since, today)
	}
	s.RVFromPayslips = payslipMonths(rvMonths, s.Since, h.RVManualThrough)
	s.RVMonths = h.RVMonthsManual + s.RVFromPayslips
	if s.Since != nil {
		ready := residencelaw.AddMonths(*s.Since, s.RequiredMonths)
		// Contributions lag behind: the months still missing go on from today.
		if missing := s.RequiredMonths - s.RVMonths; missing > 0 {
			if alt := residencelaw.AddMonths(today, missing); alt.After(ready) {
				ready = alt
			}
		}
		s.ReadyOn = &ready
	}
	s.Checks = []Check{
		{Key: "months", OK: s.Since != nil && s.TitleMonths >= s.RequiredMonths, Have: intp(s.TitleMonths), Need: intp(s.RequiredMonths)},
		{Key: "contributions", OK: s.RVMonths >= s.RequiredMonths, Have: intp(s.RVMonths), Need: intp(s.RequiredMonths)},
		{Key: "language", OK: residencelaw.LevelAtLeast(h.GermanLevel, lang), Level: lang},
		{Key: "test", OK: h.TestPassedOn != nil},
		{Key: "livelihood", OK: h.LivelihoodOK},
	}
	s.Ready = allOK(s.Checks)
	return s
}

// payslipMonths counts the payslip months with a pension contribution from since on, leaving out
// those up to the month the typed DRV months already cover.
func payslipMonths(months []time.Time, since, through *time.Time) int {
	seen := map[string]bool{}
	for _, m := range months {
		first := time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, time.UTC)
		if since != nil && first.Before(time.Date(since.Year(), since.Month(), 1, 0, 0, 0, 0, time.UTC)) {
			continue
		}
		if through != nil && !first.After(time.Date(through.Year(), through.Month(), 1, 0, 0, 0, 0, time.UTC)) {
			continue
		}
		seen[first.Format("2006-01")] = true
	}
	return len(seen)
}

func allOK(cs []Check) bool {
	for _, c := range cs {
		if !c.OK {
			return false
		}
	}
	return true
}

// interrupts says whether a stay abroad breaks the residence (longer than six months, §12b Abs. 1 StAG).
func interrupts(t Trip, today time.Time) bool {
	return t.Counts() && t.End(today).After(residencelaw.AddMonths(t.LeftOn, monthsAbsence))
}

func naturalisation(h Holder, docs []Document, trips []Trip, cur *Document, settled bool, today time.Time) *Naturalisation {
	n := &Naturalisation{RequiredMonths: monthsNaturalise}
	n.ResidenceStart = h.ResidentSince
	if n.ResidenceStart == nil {
		n.ResidenceStart = earliest(docs, func(d Document) bool { return d.Kind.Residence() })
	}
	if n.ResidenceStart != nil {
		for _, t := range trips {
			if !interrupts(t, today) || t.ReturnedOn == nil || t.ReturnedOn.Before(*n.ResidenceStart) {
				continue
			}
			start := *t.ReturnedOn
			n.ResidenceStart = &start
			id := t.ID
			n.InterruptedBy = &id
		}
		// A stay abroad still going on past six months: the count waits for the return.
		for _, t := range trips {
			if interrupts(t, today) && t.ReturnedOn == nil {
				id := t.ID
				n.InterruptedBy = &id
				n.ResidenceStart = nil
			}
		}
	}
	if n.ResidenceStart != nil {
		n.ResidenceMonths = residencelaw.MonthsBetween(*n.ResidenceStart, today)
		ready := residencelaw.AddMonths(*n.ResidenceStart, monthsNaturalise)
		n.ReadyOn = &ready
	}
	titleOK := settled
	if cur != nil && !titleOK {
		switch cur.Kind {
		case KindBlueCard:
			titleOK = true
		case KindResidencePermit:
			titleOK = cur.LegalBasis != "" && !excludedFromNaturalisation(cur.LegalBasis)
		}
	}
	n.Checks = []Check{
		{Key: "residence", OK: n.ResidenceStart != nil && n.ResidenceMonths >= monthsNaturalise, Have: intp(n.ResidenceMonths),
			Need: intp(monthsNaturalise)},
		{Key: "title", OK: titleOK},
		{Key: "language", OK: residencelaw.LevelAtLeast(h.GermanLevel, "b1"), Level: "b1"},
		{Key: "test", OK: h.TestPassedOn != nil},
		{Key: "livelihood", OK: h.LivelihoodOK},
	}
	n.Ready = allOK(n.Checks)
	return n
}

// absenceLimit is the re-entry period of the person's title (§51 AufenthG).
func absenceLimit(cur *Document, familyOfBlueCard bool) (int, string) {
	if cur == nil {
		return monthsAbsence, "§ 51 Abs. 1 Nr. 7 AufenthG"
	}
	switch {
	case cur.Kind == KindEUPermanent:
		return monthsAbsenceLong, "§ 51 Abs. 9 S. 1 Nr. 3 AufenthG"
	case cur.Kind == KindBlueCard:
		return monthsAbsenceLong, "§ 51 Abs. 10 S. 1 AufenthG"
	case cur.Kind == KindResidencePermit && familyOfBlueCard && reFamilyBasis.MatchString(cur.LegalBasis):
		return monthsAbsenceLong, "§ 51 Abs. 10 S. 1 AufenthG"
	}
	return monthsAbsence, "§ 51 Abs. 1 Nr. 7 AufenthG"
}

func abroad(h Holder, docs []Document, trips []Trip, cur *Document, familyOfBlueCard bool, today time.Time) Abroad {
	limit, basis := absenceLimit(cur, familyOfBlueCard)
	return residencelaw.CountAbroad(h, docs, trips, limit, basis, today)
}
