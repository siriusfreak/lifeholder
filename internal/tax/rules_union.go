package tax

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// --- R064: union fees by union (roadmap T05) ---
//
// The calculation already deducts Gewerkschaftsbeiträge on top of the Arbeitnehmer-Pauschbetrag
// from 2026 (Params.UnionFeesOnTop, compute.go personBase). This rule shows the year's union fees
// per person grouped by union — from the purchase register's union lines (bank bookings and
// receipts classified wk.gewerkschaft) and from the person's union items — so the on-top
// deduction is visible even while the other Werbungskosten stay below the lump sum. Its euros are counted by R012/R013, so it has no effect
// of its own.

// unionNames maps the German unions to a pattern of their names as they appear as creditor or
// in the purpose of a direct debit.
var unionNames = []struct {
	name string
	re   *regexp.Regexp
}{
	{"ver.di", regexp.MustCompile(`(?i)\bver\.?\s?di\b|vereinte dienstleistungsgewerkschaft`)},
	{"IG Metall", regexp.MustCompile(`(?i)\big\s?metall\b`)},
	{"IG BCE", regexp.MustCompile(`(?i)\big\s?bce\b|bergbau,? chemie,? energie`)},
	{"IG BAU", regexp.MustCompile(`(?i)\big\s?bau\b|bauen-agrar-umwelt`)},
	{"GEW", regexp.MustCompile(`(?i)\bgew\b|gewerkschaft erziehung und wissenschaft`)},
	{"EVG", regexp.MustCompile(`(?i)eisenbahn- und verkehrsgewerkschaft|\bevg\b.*gewerkschaft|gewerkschaft.*\bevg\b`)},
	{"NGG", regexp.MustCompile(`(?i)\bngg\b|nahrung-genuss-gastst`)},
	{"GdP", regexp.MustCompile(`(?i)\bgdp\b|gewerkschaft der polizei`)},
	{"GDL", regexp.MustCompile(`(?i)\bgdl\b|deutscher lokomotivf`)},
	{"Marburger Bund", regexp.MustCompile(`(?i)marburger bund`)},
	{"dbb", regexp.MustCompile(`(?i)\bdbb\b|beamtenbund`)},
	{"komba", regexp.MustCompile(`(?i)\bkomba\b`)},
	{"DJV", regexp.MustCompile(`(?i)\bdjv\b|journalisten-verband`)},
}

// UnionName returns the union a creditor name or purpose names, or "" for none known.
func UnionName(text string) string {
	for _, u := range unionNames {
		if u.re.MatchString(text) {
			return u.name
		}
	}
	return ""
}

// unionLabel is the group a union payment is shown under: the known union, else the creditor.
func unionLabel(texts ...string) string {
	for _, t := range texts {
		if n := UnionName(t); n != "" {
			return n
		}
	}
	for _, t := range texts {
		if t = strings.TrimSpace(t); t != "" {
			name, _, _ := strings.Cut(t, ":")
			return truncate(strings.TrimSpace(name), 40)
		}
	}
	return "?"
}

// UnionFees is one person's union fees of the year, by union.
type UnionFees struct {
	UserID    uuid.UUID
	Total     decimal.Decimal // suggested and confirmed, not rejected
	Confirmed decimal.Decimal
	ByUnion   map[string]int // payments per union
	Private   bool
}

// UnionFeesByPerson groups the year's union payments: union items (not rejected) and the
// categorised bookings no item was made from yet.
func (c *RuleContext) UnionFeesByPerson() []UnionFees {
	per := map[uuid.UUID]*UnionFees{}
	var order []uuid.UUID
	get := func(u uuid.UUID) *UnionFees {
		f := per[u]
		if f == nil {
			f = &UnionFees{UserID: u, ByUnion: map[string]int{}}
			per[u] = f
			order = append(order, u)
		}
		return f
	}
	for _, it := range c.Items {
		if it.Category != CatGewerkschaft || it.Status == ItemRejected || it.PersonUserID == nil || c.personIndex(*it.PersonUserID) < 0 {
			continue
		}
		f := get(*it.PersonUserID)
		amount := it.Deductible()
		f.Total = f.Total.Add(amount)
		if it.Status == ItemConfirmed {
			f.Confirmed = f.Confirmed.Add(amount)
		}
		f.ByUnion[unionLabel(it.Description)]++
		f.Private = f.Private || it.Visibility != scope.Household
	}
	// Union payments of the purchase register (bank bookings and receipts classified
	// wk.gewerkschaft) that no item was made from yet: pending lines of this year.
	for _, rl := range c.lines {
		if rl.C.Category != CatGewerkschaft || !c.pendingLine(rl, false) || len(c.lineItems(rl.L.ID)) > 0 {
			continue // an item made from the line is counted above
		}
		d := regLineDraft(rl)
		if d.Person == nil || c.personIndex(*d.Person) < 0 {
			continue
		}
		f := get(*d.Person)
		f.Total = f.Total.Add(d.Amount)
		f.ByUnion[unionLabel(rl.P.Merchant, d.Description)]++
		f.Private = f.Private || d.Private
	}
	out := make([]UnionFees, 0, len(order))
	for _, u := range order {
		out = append(out, *per[u])
	}
	return out
}

func ruleUnionFees(c *RuleContext) []Draft {
	var out []Draft
	for _, f := range c.UnionFeesByPerson() {
		if !f.Total.IsPositive() {
			continue
		}
		i := c.personIndex(f.UserID)
		names := make([]string, 0, len(f.ByUnion))
		for n := range f.ByUnion {
			names = append(names, n)
		}
		slices.Sort(names)
		parts := make([]string, len(names))
		for k, n := range names {
			parts[k] = n + " ×" + strconv.Itoa(f.ByUnion[n])
		}
		variant := "in_wk"
		cites := []Citation{lawCite(srcEStG9)}
		if c.Params.UnionFeesOnTop {
			variant = "on_top"
			cites = append(cites, lawCite(c.Params.UnionFeesSource))
		}
		out = append(out, Draft{Key: f.UserID.String(), Variant: variant, Severity: SevInfo, Form: FormN,
			Person: uid(f.UserID), Private: f.Private || !c.shared,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "amount_eur": money(f.Total),
				"confirmed_eur": money(f.Confirmed), "unions": strings.Join(parts, ", ")},
			Cites: cites})
	}
	return out
}
