package tax

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The rules catalogue (research report §4, ids R0xx). Each rule is a pure function of a Snapshot
// and its calculation; it returns drafts that the service stores as findings (and, for some, as
// suggested tax items with evidence links). Amount effects are estimated by re-running the
// deterministic calculation with and without the change, never guessed.

// RulesVersion is recorded on every finding.
const RulesVersion = "2026.12.6"

// Draft is a finding before it is stored.
type Draft struct {
	RuleID   string
	Key      string // unique per rule within a year, e.g. a person or record id
	Variant  string // selects the text (rule.variant), "" = the rule's default text
	Severity Severity
	Form     Form
	Person   *uuid.UUID
	Effect   *decimal.Decimal
	Deadline *time.Time
	Params   map[string]string
	Cites    []Citation
	// Private keeps the finding to the viewer (it is derived from data the spouse may not see).
	Private bool
	Suggest []ItemDraft
}

// ItemDraft is a tax item a rule suggests.
type ItemDraft struct {
	Person      *uuid.UUID
	Category    Category
	Description string
	Amount      decimal.Decimal
	PaidOn      *time.Time
	OriginKey   string
	Evidence    []EvidenceRef
	Private     bool
	// Register items (purchase lines, assets): the register link, Kennzahl, payment key, labour,
	// a correction that may be negative, and the status (default suggested; an asset's later
	// years are confirmed: the person decided when accepting the line).
	PurchaseLineID *uuid.UUID
	AssetID        *uuid.UUID
	InsuranceID    *uuid.UUID
	Kz             string
	DedupeKey      string
	Labour         *decimal.Decimal
	Adjustment     bool
	Status         ItemStatus
	// Sync keeps a stored item of the key in step with the draft (amount, category, …) while it is
	// still suggested (or, for Status confirmed, always); undrafted ones of the rule are pruned.
	Sync bool
}

// EvidenceRef is an evidence record with its role (receipt, order, invoice, payment, refund,
// certificate, contract, evidence).
type EvidenceRef struct {
	Kind string
	ID   uuid.UUID
	Role string
}

// evidenceRefs gives source keys their role by kind.
func evidenceRefs(keys []EvidenceKey) []EvidenceRef {
	out := make([]EvidenceRef, len(keys))
	for i, k := range keys {
		role := "evidence"
		switch k.Kind {
		case "transaction":
			role = rolePayment
		case "subscription":
			role = "contract"
		case "document":
			role = roleInvoice
		case memberExtraction, "receipt":
			role = roleReceipt
		}
		out[i] = EvidenceRef{Kind: k.Kind, ID: k.ID, Role: role}
	}
	return out
}

// Rule is one catalogue entry.
type Rule struct {
	ID    string
	Check func(c *RuleContext) []Draft
}

// RuleContext is what rules read.
type RuleContext struct {
	Snapshot
	Input  Input
	Result Result
	shared bool
	// lines is the tax view of the visible purchase register (covered purchases left out).
	lines []RegLine
	// dups are the caller's items that duplicate a household item of the same payment (I7): left
	// out of the calculation, raised by R019.
	dups map[uuid.UUID]uuid.UUID
	// dupGroups are the register's copies of one payment by purchase id (§9.83): the purchase
	// kept and its copies.
	dupGroups map[uuid.UUID]*dupGroup
	// insCalc caches the insurance register's calculation (insuranceCalcs).
	insCalc map[uuid.UUID]insuranceCalc
	// drafted are the item suggestions the other rules of this evaluation made (Evaluate sets it
	// for the late rules): they are not items yet, but will be once the run is stored.
	drafted []Draft
}

// NewRuleContext computes the snapshot once for all rules.
func NewRuleContext(s Snapshot) *RuleContext {
	in := s.Input()
	return &RuleContext{Snapshot: s, Input: in, Result: Compute(s.Params, in), shared: s.Shared(),
		lines: registerLines(s.Facts.Purchases, s.Viewer, s.Params), dups: s.duplicateItems(),
		dupGroups: duplicateGroups(s.Facts.Purchases)}
}

func (c *RuleContext) total(in Input) decimal.Decimal {
	return Compute(c.Params, in).Chosen(c.Choice()).Total
}

// Saving is how much less tax the household pays with mod applied (whole euros).
func (c *RuleContext) Saving(mod func(*Input)) decimal.Decimal {
	in := c.Input.Clone()
	mod(&in)
	return c.total(c.Input).Sub(c.total(in)).Round(0)
}

// Worth is how much more tax the household would pay without what mod removes (whole euros).
func (c *RuleContext) Worth(mod func(*Input)) decimal.Decimal {
	return c.Saving(mod).Neg()
}

func (c *RuleContext) personIndex(id uuid.UUID) int {
	for i, p := range c.Input.Persons {
		if p.UserID == id {
			return i
		}
	}
	return -1
}

// Rules is the catalogue in evaluation order.
func Rules() []Rule {
	return append([]Rule{
		{"R001", ruleFiling},
		{"R002", ruleWageCertificate},
		{"R005", ruleItemsWithoutEvidence},
		{"R010", ruleCommute},
		{"R011", ruleHomeoffice},
		{"R012", ruleLumpSum},
		{"R013", ruleWorkExpenses},
		{"R014", ruleSubscriptions},
		{"R015", ruleAssets},
		{"R016", rulePauschbetrag},
		{"R017", ruleEmployerCommute},
		{"R018", ruleLateRefunds},
		{"R019", ruleRegisterHints},
		{"R020", ruleAllowance},
		{"R021", ruleLossCertificate},
		{"R023", ruleForeignBroker},
		{"R024", ruleGuenstiger},
		{"R025", ruleCapitalWarnings},
		{"R030", ruleRuerup},
		{"R032", ruleDonations},
		{"R033", ruleRiester},
		{"R035", ruleBAV},
		{"R036", ruleInsurances},
		{"R037", ruleVorsorgeCap},
		{"R038", ruleInsuranceQuestions},
		{"R039", ruleInsuranceWarnings},
		{"R040", rule35aPayment},
		{"R041", rule35aLabour},
		{"R042", ruleNebenkosten},
		{"R043", rule35aCap},
		{"R070", ruleJointVsSeparate},
		{"R071", ruleTaxClasses},
	}, slices.Concat(workRules(), nebenkostenRules(), unterhaltRules(), medicalRules(), bescheidRules(),
		tripRules(), smallRules(), arbeitszimmerRules(), vorsorgeRules(), payrollRules(), rsuRules(), miscRules())...)
}

// lateRules see the item suggestions of every other rule of the same evaluation (c.drafted): R016
// sums what accepting the pending suggestions adds, and a suggestion drafted in this run (R062's
// Kontoführungspauschale, R014's subscriptions) is pending as soon as the run is stored. Without
// it the first evaluation would miss them and the next one, seeing them as items, would differ.
var lateRules = map[string]bool{"R016": true}

// Evaluate runs every rule. The drafts keep the order of Rules(); the late rules run last.
func Evaluate(c *RuleContext) []Draft {
	rules := Rules()
	byRule := make([][]Draft, len(rules))
	var early []Draft
	for i, r := range rules {
		if lateRules[r.ID] {
			continue
		}
		for _, d := range r.Check(c) {
			d.RuleID = r.ID
			byRule[i] = append(byRule[i], d)
			early = append(early, d)
		}
	}
	c.drafted = early
	defer func() { c.drafted = nil }()
	for i, r := range rules {
		if !lateRules[r.ID] {
			continue
		}
		for _, d := range r.Check(c) {
			d.RuleID = r.ID
			byRule[i] = append(byRule[i], d)
		}
	}
	return slices.Concat(byRule...)
}

// --- citation helpers ---

func lawCite(s Source) Citation { return Citation{Kind: "law", Label: s.Label, URL: s.URL} }

func paramCite(name string, p Param) Citation {
	v := p.Source.Verified
	return Citation{Kind: "param", Label: name + " = " + p.Value.String() + " " + p.Unit + " (" + p.Source.Label + ")",
		URL: p.Source.URL, Verified: &v}
}

func evidenceCite(kind string, id uuid.UUID, label string) Citation {
	return Citation{Kind: "evidence", Label: label, Ref: refs.Key{Kind: kind, ID: id}.String()}
}

func money(d decimal.Decimal) string { return d.StringFixed(2) }

func ptr[T any](v T) *T { return &v }

func uid(id uuid.UUID) *uuid.UUID { return &id }

func positive(d decimal.Decimal) *decimal.Decimal {
	if d.IsPositive() {
		return &d
	}
	return nil
}

func private(vs ...scope.Visibility) bool {
	for _, v := range vs {
		if v != scope.Household {
			return true
		}
	}
	return false
}

func date(t time.Time) string { return t.Format("2006-01-02") }

// --- R001: filing obligation and deadline ---

func ruleFiling(c *RuleContext) []Draft {
	if c.Year.Status != StatusOpen {
		return nil
	}
	var obliged []string
	for _, p := range c.Persons {
		if p.TaxClass == "III" || p.TaxClass == "V" || p.TaxClass == "IV_F" {
			obliged = append(obliged, p.TaxClass)
		}
	}
	for _, w := range c.Facts.Wages {
		if w.Faktor && !slices.Contains(obliged, "IV_F") {
			obliged = append(obliged, "IV_F")
		}
	}
	dl := map[DeadlineKind]Deadline{}
	for _, d := range DeadlinesWith(c.Year.Year, c.deadlineRules()) {
		dl[d.Kind] = d
	}
	due := dl[DeadlineFiling]
	if c.Year.WithAdvisor {
		due = dl[DeadlineAdvisor]
	}
	cites := []Citation{lawCite(srcEStG46), lawCite(due.Source)}
	if len(obliged) == 0 {
		vol := dl[DeadlineVoluntary]
		if c.Today.After(vol.Due) {
			return nil
		}
		best := c.Result.Chosen(c.Choice())
		return []Draft{{Key: "filing", Variant: "voluntary", Severity: SevInfo, Form: FormMain,
			Effect: positive(best.Refund.Round(0)), Deadline: ptr(vol.Due), Private: !c.shared,
			Params: map[string]string{"deadline": date(vol.Due)}, Cites: []Citation{lawCite(vol.Source)}}}
	}
	slices.Sort(obliged)
	variant := "obliged"
	if c.Today.After(due.Due) {
		variant = "overdue"
	}
	return []Draft{{Key: "filing", Variant: variant, Severity: SevAction, Form: FormMain, Deadline: ptr(due.Due),
		Params: map[string]string{"deadline": date(due.Due), "classes": strings.Join(obliged, "/")}, Cites: cites}}
}

// --- R002: every employed person has a Lohnsteuerbescheinigung ---

// ruleWageCertificate checks the wage basis per person and employer: no wage data at all; months
// still computed from payslips (no certificate yet, or only for part of the year); payslips that
// disagree with the certificate; payslips left out for implausible values.
func ruleWageCertificate(c *RuleContext) []Draft {
	var out []Draft
	for _, p := range c.Persons {
		if !p.Employed {
			continue
		}
		var any bool
		hasDoc, docPrivate := false, false
		for _, d := range c.Facts.Documents {
			if d.UserID == p.UserID && d.DocType == "lstb" {
				hasDoc, docPrivate = true, docPrivate || d.Visibility != scope.Household
			}
		}
		for _, w := range c.Facts.Wages {
			if w.UserID != p.UserID {
				continue
			}
			any = true
			key := p.UserID.String() + "|" + strings.ToLower(w.Employer)
			params := func(kv ...string) map[string]string {
				m := map[string]string{"person": p.DisplayName, "employer": employerName(w.Employer)}
				for i := 0; i+1 < len(kv); i += 2 {
					m[kv[i]] = kv[i+1]
				}
				return m
			}
			n := strconv.Itoa(len(w.PayslipMonths))
			switch {
			case !w.Certificate:
				out = append(out, Draft{Key: key, Variant: "payslips", Severity: SevHint, Form: FormN, Person: uid(p.UserID),
					Params: params("n", n, "months", monthList(w.PayslipMonths)), Private: private(w.Visibility)})
			case len(w.PayslipMonths) > 0:
				out = append(out, Draft{Key: key, Variant: "partial", Severity: SevHint, Form: FormN, Person: uid(p.UserID),
					Params:  params("n", n, "months", monthList(w.PayslipMonths), "cert_months", spanList(w.CertificateSpans, c.Year.Year)),
					Private: private(w.Visibility)})
			}
			if w.Certificate && !w.Mismatch.IsZero() {
				// Each variant has its own key: findings are stored per key, and one employer can have a
				// coverage hint, a mismatch and payslips under review at once.
				out = append(out, Draft{Key: key + ":mismatch", Variant: "mismatch", Severity: SevHint, Form: FormN, Person: uid(p.UserID),
					Params: params("diff_eur", w.Mismatch.Abs().StringFixed(2)), Private: private(w.Visibility)})
			}
			if w.Certificate && w.Mismatch.IsZero() && !w.Restated.IsZero() {
				out = append(out, Draft{Key: key + ":restated", Variant: "nb_corrections", Severity: SevInfo, Form: FormN,
					Person: uid(p.UserID), Params: params("diff_eur", w.Restated.Abs().StringFixed(2)), Private: private(w.Visibility)})
			}
			if w.Uncovered.IsPositive() && w.UncoveredMonth >= 1 && w.UncoveredMonth <= 12 {
				before := max(w.UncoveredBefore, 1)
				out = append(out, Draft{Key: key + ":gap", Variant: "gap", Severity: SevWarn, Form: FormN, Person: uid(p.UserID),
					Params: params("gap_eur", w.Uncovered.StringFixed(2), "month", monthOfYear(w.UncoveredMonth, c.Year.Year),
						"before", monthOfYear(before, c.Year.Year)), Private: private(w.Visibility)})
			}
			if w.NeedsReview > 0 {
				out = append(out, Draft{Key: key + ":review", Variant: "review", Severity: SevWarn, Form: FormN, Person: uid(p.UserID),
					Params: params("n", strconv.Itoa(w.NeedsReview)), Private: private(w.Visibility)})
			}
		}
		if !any {
			variant := "missing"
			if hasDoc {
				variant = "document_only"
			}
			out = append(out, Draft{Key: p.UserID.String(), Variant: variant, Severity: SevWarn, Form: FormN,
				Person: uid(p.UserID), Params: map[string]string{"person": p.DisplayName}, Private: docPrivate})
		}
	}
	return out
}

func employerName(e string) string {
	if strings.TrimSpace(e) == "" {
		return "—"
	}
	return e
}

// monthList renders months as "02–06, 09" (runs of consecutive months collapse).
// monthOfYear is "MM/YYYY".
func monthOfYear(m, year int) string { return fmt.Sprintf("%02d/%d", m, year) }

func monthList(ms []int) string {
	ms = slices.Clone(ms)
	slices.Sort(ms)
	ms = slices.Compact(ms)
	var parts []string
	for i := 0; i < len(ms); {
		j := i
		for j+1 < len(ms) && ms[j+1] == ms[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, fmt.Sprintf("%02d–%02d", ms[i], ms[j]))
		} else {
			parts = append(parts, fmt.Sprintf("%02d", ms[i]))
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// spanList renders certificate periods as "01.02.–31.12." (whole months).
func spanList(ss []MonthSpan, year int) string {
	parts := make([]string, 0, len(ss))
	for _, s := range ss {
		first, last := s.FromDay, s.ToDay
		if first == 0 {
			first = 1
		}
		if last == 0 {
			last = time.Date(year, time.Month(s.To)+1, 0, 0, 0, 0, 0, time.UTC).Day()
		}
		parts = append(parts, fmt.Sprintf("%02d.%02d.–%02d.%02d.", first, s.From, last, s.To))
	}
	return strings.Join(parts, ", ")
}

// --- R005: confirmed items need evidence ---

func ruleItemsWithoutEvidence(c *RuleContext) []Draft {
	var out []Draft
	for _, it := range c.Items {
		if it.Status != ItemConfirmed || len(it.Evidence) > 0 || noProofNeeded(it) {
			continue
		}
		out = append(out, Draft{Key: it.ID.String(), Severity: SevWarn, Form: it.Category.Form(), Person: it.PersonUserID,
			Params:  map[string]string{"item": it.Description, "amount_eur": money(it.Amount)},
			Cites:   []Citation{evidenceCite(SubjectItem, it.ID, it.Description)},
			Private: it.Visibility != scope.Household})
	}
	return out
}

// --- R010: Entfernungspauschale ---

// ruleCommute reports the commute deduction: the Entfernungspauschale, or the year's actual
// public-transport pass costs where higher (§9 Abs. 2 S. 2 EStG); a second pass in a month (likely
// the spouse's), a move in the year (the distance changed with the address), the 4 500 € cap
// (capped: it cut the public-transport days; car_only: the days without a pass exceed it, which holds
// only by car) and a household-account pass the tie-break gave to one spouse (shared_pass) are hints
// of their own. A person who chose the Pauschale only (CommutePauschale) never gets the pass costs:
// pauschale names the passes found as not claimed, capped_pauschale drops the pass-cost way out of
// the cap, and shared_pass / two_tickets stay silent.
func ruleCommute(c *RuleContext) []Draft {
	var out []Draft
	for i, pi := range c.Input.Persons {
		if pi.OfficeDays == 0 {
			continue
		}
		p := c.Persons[i]
		priv := private(workdayVis(c, pi.UserID)...)
		tc := c.transit(pi.UserID)
		// The person chose the Pauschale only (CommutePauschale): pass costs never replace it, and
		// the hints about whose pass it is (shared_pass, two_tickets) have nothing to decide.
		pauschale := pi.CommuteMode == CommutePauschale
		cites := []Citation{paramCite("Entfernungspauschale km 1–20", c.Params.EntfernungFirst20),
			paramCite("Entfernungspauschale ab km 21", c.Params.EntfernungFrom21), lawCite(srcEStG9)}
		r := c.Result.Persons[i]
		worth := c.Worth(func(in *Input) { in.Persons[i].OfficeDays = 0 })
		switch {
		case !pi.CommuteKm.IsPositive():
			out = append(out, Draft{Key: pi.UserID.String(), Variant: "no_km", Severity: SevWarn, Form: FormN,
				Person: uid(pi.UserID), Private: priv,
				Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.OfficeDays)}})
		case r.Transit:
			out = append(out, Draft{Key: pi.UserID.String(), Variant: "transit", Severity: SevInfo, Form: FormN,
				Person: uid(pi.UserID), Effect: positive(worth), Private: true, Cites: cites,
				Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.OfficeDays),
					"km": pi.CommuteKm.Floor().String(), "pauschale_eur": money(r.Pauschale), "transit_eur": money(tc.Total),
					"months": strconv.Itoa(tc.Months), "amount_eur": money(r.Entfernung)}})
		case pauschale && tc.Total.IsPositive():
			// The person chose the Pauschale only: the passes found are named, never claimed.
			out = append(out, Draft{Key: pi.UserID.String(), Variant: "pauschale", Severity: SevInfo, Form: FormN,
				Person: uid(pi.UserID), Effect: positive(worth), Private: true, Cites: cites,
				Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.OfficeDays),
					"km": pi.CommuteKm.Floor().String(), "transit_eur": money(tc.Total), "amount_eur": money(r.Entfernung)}})
		default:
			out = append(out, Draft{Key: pi.UserID.String(), Severity: SevInfo, Form: FormN, Person: uid(pi.UserID),
				Effect: positive(worth), Private: priv, Cites: cites,
				Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.OfficeDays),
					"km": pi.CommuteKm.Floor().String(), "amount_eur": money(r.Entfernung)}})
		}
		capCites := []Citation{paramCite("Entfernungspauschale Höchstbetrag", c.Params.EntfernungCap), lawCite(srcEStG9)}
		if pi.CommuteKm.IsPositive() && r.Cut.IsPositive() {
			variant := "capped"
			if pauschale { // no pass costs to claim above the cap: the person chose the Pauschale
				variant = "capped_pauschale"
			}
			out = append(out, Draft{Key: pi.UserID.String() + ":cap", Variant: variant, Severity: SevInfo, Form: FormN,
				Person: uid(pi.UserID), Private: true, Cites: capCites,
				Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.TransitOfficeDays),
					"cap_eur": money(c.Params.EntfernungCap.Value), "cut_eur": money(r.Cut),
					"pauschale_eur": money(r.Pauschale), "transit_eur": money(tc.Total), "amount_eur": money(r.Entfernung)}})
		}
		if pi.CommuteKm.IsPositive() && r.CarOnly.IsPositive() && !r.Transit {
			out = append(out, Draft{Key: pi.UserID.String() + ":cap", Variant: "car_only", Severity: SevHint, Form: FormN,
				Person: uid(pi.UserID), Private: priv, Cites: capCites,
				Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.OfficeDays - pi.TransitOfficeDays),
					"cap_eur": money(c.Params.EntfernungCap.Value), "over_eur": money(r.CarOnly),
					"pauschale_eur": money(r.Pauschale)}})
		}
		if !pauschale && (len(tc.Mine) > 0 || len(tc.Theirs) > 0) {
			other := ""
			for _, q := range c.Persons {
				if q.UserID != pi.UserID && q.Employed {
					other = q.DisplayName
					break
				}
			}
			out = append(out, Draft{Key: pi.UserID.String() + ":shared", Variant: "shared_pass", Severity: SevHint,
				Form: FormN, Person: uid(pi.UserID), Private: true, Cites: []Citation{lawCite(srcEStG9)},
				Params: map[string]string{"person": p.DisplayName, "other": other, "mine": orDash(monthList(tc.Mine)),
					"theirs": orDash(monthList(tc.Theirs))}})
		}
		if !pauschale && len(tc.Doubled) > 0 {
			out = append(out, Draft{Key: pi.UserID.String() + ":tickets", Variant: "two_tickets", Severity: SevHint, Form: FormN,
				Person: uid(pi.UserID), Private: true, Cites: []Citation{lawCite(srcEStG9)},
				Params: map[string]string{"person": p.DisplayName, "months": monthList(tc.Doubled),
					"counted_eur": money(tc.Total), "extra_eur": money(tc.Extra)}})
		}
		if f := c.Facts.Commute; f != nil && f.UserID == pi.UserID && len(f.Moves) > 0 {
			out = append(out, Draft{Key: pi.UserID.String() + ":moved", Variant: "moved", Severity: SevHint, Form: FormN,
				Person: uid(pi.UserID), Private: true, Cites: []Citation{lawCite(srcEStG9)},
				Params: map[string]string{"person": p.DisplayName, "dates": moveList(f.Moves),
					"km": pi.CommuteKm.Floor().String()}})
		}
	}
	return out
}

func workdayVis(c *RuleContext, user uuid.UUID) []scope.Visibility {
	var out []scope.Visibility
	for _, w := range c.Facts.Workdays {
		if w.UserID == user {
			out = append(out, w.Visibility)
		}
	}
	return out
}

// --- R011: Homeoffice-Pauschale and the 230-day plausibility check ---

// tooManyShown reports whether R011.too_many is drafted for the i-th person: home office days the
// Tagespauschale counts, more office and home-office days than a full-time year holds, and no R134
// payslip comparison naming the missing leave instead.
func (c *RuleContext) tooManyShown(i int) bool {
	pi := c.Input.Persons[i]
	return pi.HomeofficeDays > 0 && pi.ArbeitszimmerDays < pi.HomeofficeDays &&
		pi.OfficeDays+pi.HomeofficeDays > calHomeMax && !c.payslipGapShown(pi.UserID)
}

func ruleHomeoffice(c *RuleContext) []Draft {
	var out []Draft
	maxDays := int(c.Params.HomeofficeMaxDays.Value.IntPart())
	for i, pi := range c.Input.Persons {
		if pi.HomeofficeDays == 0 {
			continue
		}
		p := c.Persons[i]
		priv := private(workdayVis(c, pi.UserID)...)
		if pi.ArbeitszimmerDays >= pi.HomeofficeDays { // all of them in Arbeitszimmer months (R122, §9.74)
			continue
		}
		worth := c.Worth(func(in *Input) { in.Persons[i].HomeofficeDays = 0 })
		// The title and Kz 335 carry the days the Tagespauschale counts: the days of Arbeitszimmer
		// months earn none (§4 Abs. 5 Nr. 6c S. 3), so those variants say how many the room took.
		variant := ""
		if pi.HomeofficeDays-pi.ArbeitszimmerDays > maxDays {
			variant = "capped"
		}
		if pi.ArbeitszimmerDays > 0 {
			variant = strings.TrimPrefix(variant+"_arbeitszimmer", "_")
		}
		cites := []Citation{paramCite("Homeoffice-Pauschale", c.Params.HomeofficePerDay),
			paramCite("Homeoffice max. Tage", c.Params.HomeofficeMaxDays)}
		out = append(out, Draft{Key: pi.UserID.String(), Variant: variant, Severity: SevInfo, Form: FormN,
			Person: uid(pi.UserID), Effect: positive(worth), Private: priv, Cites: cites,
			Params: map[string]string{"person": p.DisplayName, "days": strconv.Itoa(pi.HomeofficeDays),
				"counted": strconv.Itoa(c.Result.Persons[i].HomeofficeDays), "amount_eur": money(c.Result.Persons[i].Homeoffice),
				"office_days": strconv.Itoa(pi.OfficeDays), "az_days": strconv.Itoa(pi.ArbeitszimmerDays),
				"free_days": strconv.Itoa(pi.HomeofficeDays - pi.ArbeitszimmerDays)}})
		// R134 names the missing leave from the payslips' counter when it has one: then it is the one
		// message about the day count.
		if c.tooManyShown(i) {
			out = append(out, Draft{Key: pi.UserID.String() + ":days", Variant: "too_many", Severity: SevWarn,
				Form: FormN, Person: uid(pi.UserID), Private: priv, Cites: cites,
				Params: map[string]string{"person": p.DisplayName,
					"days": strconv.Itoa(pi.OfficeDays + pi.HomeofficeDays)}})
		}
	}
	return out
}

// --- R012: actual Werbungskosten vs the lump sum (and union fees on top in 2026) ---

// withoutItemisedWK removes everything person i itemises in Anlage N (the lump sum then counts):
// commute, Tagespauschale, the Arbeitszimmer (§9.74), the items, and the union fees while they are
// inside the lump sum. R012 and R016 measure itemising against it, so both remove the same euros
// WKActual holds.
func (c *RuleContext) withoutItemisedWK(i int) func(*Input) {
	return func(in *Input) {
		in.Persons[i].OfficeDays, in.Persons[i].HomeofficeDays = 0, 0
		in.Persons[i].Arbeitszimmer, in.Persons[i].ArbeitszimmerDays = decimal.Zero, 0
		in.Persons[i].WorkExpenses = decimal.Zero
		if !c.Params.UnionFeesOnTop {
			in.Persons[i].UnionFees = decimal.Zero
		}
	}
}

func ruleLumpSum(c *RuleContext) []Draft {
	var out []Draft
	for i, pi := range c.Input.Persons {
		if !pi.Gross.IsPositive() {
			continue
		}
		r := c.Result.Persons[i]
		params := map[string]string{"person": c.Persons[i].DisplayName, "actual_eur": money(r.WKActual),
			"lump_eur": money(c.Params.ArbeitnehmerPauschbetrag.Value)}
		cites := []Citation{paramCite("Arbeitnehmer-Pauschbetrag", c.Params.ArbeitnehmerPauschbetrag)}
		if c.Params.UnionFeesOnTop {
			cites = append(cites, lawCite(c.Params.UnionFeesSource))
		}
		d := Draft{Key: pi.UserID.String(), Severity: SevInfo, Form: FormN, Person: uid(pi.UserID), Params: params,
			Cites: cites, Private: !c.shared}
		if r.LumpSum {
			d.Variant = "lump_sum"
		} else {
			d.Variant = "itemised"
			params["above_eur"] = money(r.WKActual.Sub(c.Params.ArbeitnehmerPauschbetrag.Value))
			d.Effect = positive(c.Worth(c.withoutItemisedWK(i)))
		}
		out = append(out, d)
	}
	return out
}

// --- R014: subscriptions marked as Werbungskosten (phone, internet, software) → suggested items ---
// Insurance subscriptions go through the insurance register (R036). Telecom at the flat 20 % is
// capped at 20 € a month; a higher share needs an itemised record (flagged, not capped).

func ruleSubscriptions(c *RuleContext) []Draft {
	var out []Draft
	policy := map[uuid.UUID]bool{} // subscriptions a policy of the insurance register is linked to
	for _, v := range c.Facts.Insurances {
		if v.SubscriptionID != nil && v.Status != InsuranceDismissed {
			policy[*v.SubscriptionID] = true
		}
	}
	for _, x := range c.Facts.Subscriptions {
		i := c.personIndex(x.UserID)
		// An insurance (Berufshaftpflicht, Rechtsschutz) counts through its policy (R036), which
		// knows the work part: marked here as well it would count twice — also when the
		// subscription's own category is not insurance but a policy is linked to it.
		if x.Kind != "werbungskosten" || x.Category == "insurance" || policy[x.ID] || i < 0 || !x.Deductible.IsPositive() {
			continue
		}
		key := "subscription:" + x.ID.String()
		if c.decided(key) {
			continue
		}
		variant := "werbungskosten"
		amount := x.Deductible
		if x.Category == "telecom" {
			if x.Share.LessThanOrEqual(telecomFlatShare) {
				// The person's other phone and internet bills in Purchases share the 20 € a month.
				amount = telecomFlatWithin(x, c.Year.Year, c.telecomCapUsed(x.UserID))
				if !amount.IsPositive() {
					continue
				}
			} else {
				variant = "needs_itemised_record"
			}
		}
		if x.Estimated && variant == "werbungskosten" {
			variant += "_estimated"
		}
		priv := x.Visibility != scope.Household
		effect := c.Saving(func(in *Input) {
			in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(amount)
		})
		ev := evidenceRefs(append([]EvidenceKey{{Kind: "subscription", ID: x.ID}}, x.Evidence...))
		share := x.Share.Mul(decimal.NewFromInt(100)).Round(0).String()
		out = append(out, Draft{Key: key, Variant: variant, Severity: SevHint, Form: FormN, Person: uid(x.UserID),
			Effect: positive(effect), Private: priv || !c.shared,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "name": truncate(x.Name, 80),
				"amount_eur": money(amount), "paid_eur": money(x.Paid), "share": share, "count": strconv.Itoa(x.Charges)},
			Cites: []Citation{evidenceCite("subscription", x.ID, truncate(x.Name, 80))},
			Suggest: c.suggestion(ItemDraft{Person: uid(x.UserID), Category: CatWKOther,
				Description: truncate(x.Name+" ("+share+" %)", 300), Amount: amount, PaidOn: x.LastPaid, OriginKey: key,
				Evidence: ev, Private: priv, Kz: kzWKOther})})
	}
	return out
}

// telecomFlat is the flat 20 % of each bill capped at 20 € per billing month (R 9.1 Abs. 5 LStR):
// a charge covering n months is capped at n × 20 €; weekly charges are summed per calendar month;
// an estimate (no charges) is the monthly amount per month it ran.
func telecomFlat(x SubscriptionTax) decimal.Decimal {
	return telecomFlatWithin(x, 0, nil)
}

// telecomFlatWithin is telecomFlat when other contracts of the person already used part of the
// months' caps: used maps "2006-01" to what the purchase register's phone and internet bills took
// (LineCalc.CapDraws). The 20 € a month cover all contracts together (R 9.1 Abs. 5 Satz 4 LStR:
// "höchstens 20 Euro monatlich"), so the subscription gets only the rest of each month. year is
// the tax year, for the months of an estimate without charge dates.
func telecomFlatWithin(x SubscriptionTax, year int, used map[string]decimal.Decimal) decimal.Decimal {
	sum := decimal.Zero
	for m, want := range telecomFlatMonths(x, year) {
		left := telecomMonthlyCap.Sub(used[m])
		if left.IsNegative() {
			left = decimal.Zero
		}
		sum = sum.Add(decimal.Min(want, left))
	}
	return sum.Round(2)
}

// telecomFlatMonths spreads a telecom subscription's 20 % over the months it covers ("2006-01" →
// the month's part before the cap): a charge covering n months evenly over them from its date;
// weekly charges summed per calendar month; without dates (an estimate, an older source) the
// months it ran up to its last charge (December of the year without one).
func telecomFlatMonths(x SubscriptionTax, year int) map[string]decimal.Decimal {
	out := map[string]decimal.Decimal{}
	spread := func(total decimal.Decimal, from time.Time, n int) {
		n = max(n, 1)
		part := total.Div(decimal.NewFromInt(int64(n)))
		for _, m := range telecomMonthKeys(time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC), n) {
			out[m] = out[m].Add(part)
		}
	}
	// The last month of an undated run: the last charge, else December of the year.
	last := time.Date(max(year, 1), time.December, 1, 0, 0, 0, 0, time.UTC)
	if x.LastPaid != nil {
		last = *x.LastPaid
	}
	undated := func(total decimal.Decimal, months int) {
		months = max(months, 1)
		spread(total, last.AddDate(0, -(months-1), 0), months)
	}
	switch {
	case x.Estimated && x.Monthly.IsPositive():
		months := int(x.Paid.Div(x.Monthly).Round(0).IntPart())
		undated(x.Monthly.Mul(x.Share).Mul(decimal.NewFromInt(int64(months))), months)
	case len(x.ChargeList) > 0 && x.PeriodMonths > 0:
		for _, ch := range x.ChargeList {
			spread(ch.Amount.Mul(x.Share), ch.On, x.PeriodMonths)
		}
	case len(x.ChargeList) > 0:
		for _, ch := range x.ChargeList {
			spread(ch.Amount.Mul(x.Share), ch.On, 1)
		}
	default: // no charge list (an older source): the year as a whole
		months := min(max(x.Charges, 1), 12)
		if x.Estimated {
			months = 12
		}
		undated(x.Paid.Mul(x.Share), months)
	}
	return out
}

// The telecom flat method: 20 % of the bill, at most 20 € a month (R 9.1 Abs. 5 LStR); the same
// values as the purchase class telekommunikation_20 (params_purchases.go).
var (
	telecomFlatShare  = wkClassBase.TelecomFlatShare.Value
	telecomMonthlyCap = wkClassBase.TelecomMonthlyCap.Value
)

// origin returns the status of the item already made from a source record. A rejected or
// confirmed item ends the suggestion; a pending one keeps its finding open without a new item.
func (c *RuleContext) origin(key string) (ItemStatus, bool) {
	for _, it := range c.Items {
		if it.OriginKey == key {
			return it.Status, true
		}
	}
	return "", false
}

// decided reports whether a person already confirmed or rejected the item of a source record.
func (c *RuleContext) decided(key string) bool {
	st, ok := c.origin(key)
	return ok && st != ItemSuggested
}

// suggestion returns the item draft unless the item exists already (then it stays pending).
func (c *RuleContext) suggestion(it ItemDraft) []ItemDraft {
	if _, ok := c.origin(it.OriginKey); ok {
		return nil
	}
	return []ItemDraft{it}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// --- R020: Sparer-Pauschbetrag and Freistellungsaufträge ---

func ruleAllowance(c *RuleContext) []Draft {
	var out []Draft
	var used decimal.Decimal
	var vis []scope.Visibility
	for _, b := range c.Facts.Capital {
		used = used.Add(b.AllowanceUsed)
		vis = append(vis, b.Visibility)
	}
	limit := c.Params.SparerPauschbetrag.Value.Mul(decimal.NewFromInt(int64(len(c.Persons))))
	cites := []Citation{paramCite("Sparer-Pauschbetrag", c.Params.SparerPauschbetrag), lawCite(srcEStG20)}
	if used.GreaterThan(limit) {
		out = append(out, Draft{Key: "over", Variant: "over", Severity: SevWarn, Form: FormKAP, Private: private(vis...),
			Params: map[string]string{"used_eur": money(used), "limit_eur": money(limit)}, Cites: cites})
	}
	for i, pi := range c.Input.Persons {
		left := c.Result.Persons[i].AllowanceLeft
		withheld := pi.CapitalKapESt.Add(pi.CapitalSoli).Add(pi.CapitalKiSt)
		if !left.IsPositive() || !withheld.IsPositive() {
			continue
		}
		var brokers []string
		var pv []scope.Visibility
		for _, b := range c.Facts.Capital {
			if b.UserID == pi.UserID && b.KapESt.IsPositive() {
				brokers = append(brokers, b.Broker)
				pv = append(pv, b.Visibility)
			}
		}
		// Withholding on income the allowance would have covered comes back through Anlage KAP.
		effect := decimal.Min(withheld, left.Mul(dec("0.26375"))).Round(0)
		out = append(out, Draft{Key: pi.UserID.String(), Variant: "unused", Severity: SevHint, Form: FormKAP,
			Person: uid(pi.UserID), Effect: positive(effect), Private: private(pv...), Cites: cites,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "left_eur": money(left),
				"brokers": strings.Join(brokers, ", ")}})
	}
	return out
}

// --- R021: Verlustbescheinigung by 15 December ---

func ruleLossCertificate(c *RuleContext) []Draft {
	if c.Today.Year() != c.Year.Year {
		return nil
	}
	deadline := time.Date(c.Year.Year, time.December, 15, 0, 0, 0, 0, time.UTC)
	var out []Draft
	for _, p := range c.Persons {
		var losers, gainers []BrokerYear
		for _, b := range c.Facts.Capital {
			if b.UserID != p.UserID {
				continue
			}
			if b.StockLosses.IsPositive() {
				losers = append(losers, b)
			}
			if b.StockGains.IsPositive() && b.KapESt.IsPositive() {
				gainers = append(gainers, b)
			}
		}
		for _, l := range losers {
			for _, g := range gainers {
				if l.Broker == g.Broker {
					continue
				}
				variant := ""
				if c.Today.After(deadline) {
					variant = "late"
				}
				offset := decimal.Min(l.StockLosses, g.StockGains)
				cites := []Citation{lawCite(srcEStG43a)}
				for _, ev := range append(append([]EvidenceKey(nil), l.Evidence...), g.Evidence...) {
					cites = append(cites, evidenceCite(ev.Kind, ev.ID, ev.Kind))
				}
				out = append(out, Draft{Key: p.UserID.String() + ":" + l.Broker + ":" + g.Broker, Variant: variant,
					Severity: SevAction, Form: FormKAP, Person: uid(p.UserID), Deadline: ptr(deadline),
					Effect:  positive(offset.Mul(dec("0.26375")).Round(0)),
					Private: private(l.Visibility, g.Visibility), Cites: cites,
					Params: map[string]string{"person": p.DisplayName, "loss_broker": l.Broker, "gain_broker": g.Broker,
						"loss_eur": money(l.StockLosses), "deadline": date(deadline)}})
			}
		}
	}
	return out
}

// --- R023: foreign broker → Anlage KAP without withholding + KAP-INV ---

func ruleForeignBroker(c *RuleContext) []Draft {
	var out []Draft
	for _, b := range c.Facts.Capital {
		if !b.Foreign {
			continue
		}
		p, ok := c.Person(b.UserID)
		if !ok {
			continue
		}
		form := FormKAP
		if !b.FundIncome.IsZero() {
			form = FormKAPINV
		}
		cites := []Citation{lawCite(srcEStG32d)}
		for _, ev := range b.Evidence {
			cites = append(cites, evidenceCite(ev.Kind, ev.ID, b.Broker))
		}
		out = append(out, Draft{Key: b.UserID.String() + ":" + b.Broker, Severity: SevWarn, Form: form,
			Person: uid(b.UserID), Private: b.Visibility != scope.Household, Cites: cites,
			Params: map[string]string{"person": p.DisplayName, "broker": b.Broker, "income_eur": money(b.Income),
				"fund_eur": money(b.FundIncome)}})
	}
	return out
}

// --- R024: Günstigerprüfung ---

func ruleGuenstiger(c *RuleContext) []Draft {
	var taxable decimal.Decimal
	for _, p := range c.Result.Persons {
		taxable = taxable.Add(p.CapitalTaxable)
	}
	if !taxable.IsPositive() || c.Input.CapitalInTariff {
		return nil
	}
	saving := c.Saving(func(in *Input) { in.CapitalInTariff = true })
	if !saving.IsPositive() {
		return nil
	}
	mr := c.Result.Chosen(c.Choice()).MarginalRate
	return []Draft{{Key: "guenstiger", Severity: SevHint, Form: FormKAP, Effect: &saving, Private: !c.shared,
		Params: map[string]string{"rate": mr.Mul(hundred).StringFixed(1)},
		Cites:  []Citation{lawCite(srcEStG32dAbs6), paramCite("Abgeltungsteuersatz", c.Params.AbgeltungRate)}}}
}

// --- R035: bAV conversion hint ---

func ruleBAV(c *RuleContext) []Draft {
	var out []Draft
	for i, p := range c.Persons {
		pi := c.Input.Persons[i]
		if !pi.Gross.IsPositive() {
			continue
		}
		var bav decimal.Decimal
		var vis []scope.Visibility
		for _, w := range c.Facts.Wages {
			if w.UserID == p.UserID {
				bav = bav.Add(w.BAV)
				vis = append(vis, w.Visibility)
			}
		}
		if bav.IsPositive() {
			continue
		}
		per1000 := c.Saving(func(in *Input) { in.Persons[i].Gross = in.Persons[i].Gross.Sub(decimal.NewFromInt(1000)) })
		out = append(out, Draft{Key: p.UserID.String(), Severity: SevInfo, Form: FormN, Person: uid(p.UserID),
			Effect: positive(per1000), Private: private(vis...),
			Params: map[string]string{"person": p.DisplayName, "cap_eur": money(c.Params.BAVTaxFree.Value)},
			Cites:  []Citation{paramCite("bAV steuerfrei", c.Params.BAVTaxFree)}})
	}
	return out
}

// --- §35a: R040 payment + invoice, R041 labour share, R042 Nebenkosten, R043 caps ---

func rule35aPayment(c *RuleContext) []Draft {
	out := c.register35a()
	for _, it := range c.Items {
		// A statement's item (R080) is proven by the statement itself (BFH VI R 24/20).
		if !it.Category.Is35a() || it.Status == ItemRejected || it.Origin == "rule:R080" {
			continue
		}
		var pay, invoice bool
		for _, ev := range it.Evidence {
			pay = pay || ev.Kind == "transaction"
			invoice = invoice || ev.Kind == "document" ||
				(ev.Kind == memberExtraction && (ev.Role == roleInvoice || ev.Role == roleReceipt))
		}
		if pay && invoice {
			continue
		}
		variant := "no_invoice"
		switch {
		case !pay && !invoice:
			variant = "no_evidence"
		case !pay:
			variant = "no_payment"
		}
		out = append(out, Draft{Key: it.ID.String(), Variant: variant, Severity: SevWarn, Form: FormHaushaltsnah,
			Private: it.Visibility != scope.Household, Params: map[string]string{"item": it.Description},
			Cites: []Citation{evidenceCite(SubjectItem, it.ID, it.Description), lawCite(srcEStG35aAbs5)}})
	}
	return out
}

func rule35aLabour(c *RuleContext) []Draft {
	var out []Draft
	for _, it := range c.Items {
		if !it.Category.Is35a() || it.Status == ItemRejected || it.LabourAmount != nil {
			continue
		}
		// What the item would be worth if all of it were labour: the upper bound of the credit.
		bound := decimal.Min(it.Amount.Mul(c.Params.Rate35a.Value), cap35a(c.Params, it.Category)).Round(0)
		out = append(out, Draft{Key: it.ID.String(), Severity: SevWarn, Form: FormHaushaltsnah,
			Effect: positive(bound), Private: it.Visibility != scope.Household,
			Params: map[string]string{"item": it.Description, "amount_eur": money(it.Amount)},
			Cites: []Citation{evidenceCite(SubjectItem, it.ID, it.Description), lawCite(srcEStG35a),
				paramCite("§35a Satz", c.Params.Rate35a)}})
	}
	return out
}

func cap35a(p Params, cat Category) decimal.Decimal {
	switch cat {
	case CatHandwerker:
		return p.Cap35aHandwerker.Value
	case CatMinijob:
		return p.Cap35aMinijob.Value
	}
	return p.Cap35aHaushaltsnah.Value
}

func ruleNebenkosten(c *RuleContext) []Draft {
	linked := map[uuid.UUID]bool{}
	for _, it := range c.Items {
		if !it.Category.Is35a() {
			continue
		}
		for _, ev := range it.Evidence {
			if ev.Kind == "document" {
				linked[ev.ToID] = true
			}
		}
	}
	var out []Draft
	for _, d := range c.Facts.Documents {
		if d.DocType != "nk_abrechnung" || linked[d.ID] || c.nkCovers(d.ID) { // a parsed statement: R080–R083 (§9.34)
			continue
		}
		params := map[string]string{"title": truncate(d.Title, 120)}
		var effect *decimal.Decimal
		if d.Amount != nil {
			params["amount_eur"] = money(*d.Amount)
			effect = positive(d.Amount.Mul(c.Params.Rate35a.Value).Round(0))
		}
		out = append(out, Draft{Key: d.ID.String(), Severity: SevHint, Form: FormHaushaltsnah, Effect: effect,
			Private: d.Visibility != scope.Household, Params: params,
			Cites: []Citation{evidenceCite("document", d.ID, truncate(d.Title, 80)), lawCite(srcEStG35a)}})
	}
	return out
}

func rule35aCap(c *RuleContext) []Draft {
	var out []Draft
	sums := map[Category]decimal.Decimal{}
	priv := map[Category]bool{}
	for _, it := range c.Items {
		if it.Category.Is35a() && it.Status == ItemConfirmed {
			sums[it.Category] = sums[it.Category].Add(it.Deductible())
			priv[it.Category] = priv[it.Category] || it.Visibility != scope.Household
		}
	}
	for _, cat := range []Category{CatHaushaltsnah, CatHandwerker, CatMinijob} {
		credit := sums[cat].Mul(c.Params.Rate35a.Value)
		limit := cap35a(c.Params, cat)
		if credit.LessThanOrEqual(limit) {
			continue
		}
		over := credit.Sub(limit).Div(c.Params.Rate35a.Value).Round(2)
		out = append(out, Draft{Key: string(cat), Severity: SevInfo, Form: FormHaushaltsnah, Private: priv[cat],
			Params: map[string]string{"category": string(cat), "over_eur": money(over), "cap_eur": money(limit)},
			Cites:  []Citation{lawCite(srcEStG35a)}})
	}
	return out
}

// --- R070: joint vs separate ---

func ruleJointVsSeparate(c *RuleContext) []Draft {
	if c.Result.Joint == nil {
		return nil
	}
	j, s := c.Result.Joint.Total, c.Result.Separate.Total
	d := Draft{Key: "assessment", Form: FormMain, Private: !c.shared, Cites: []Citation{lawCite(srcEStG26)},
		Params: map[string]string{"joint_eur": money(j), "separate_eur": money(s), "diff_eur": money(j.Sub(s).Abs())}}
	switch {
	case s.LessThan(j):
		d.Variant, d.Severity = "separate", SevHint
		if c.Year.Assessment != ChoiceSeparate {
			d.Effect = ptr(j.Sub(s).Round(0))
		}
	default:
		d.Variant, d.Severity = "joint", SevInfo
		if c.Year.Assessment == ChoiceSeparate {
			d.Severity, d.Effect = SevHint, ptr(s.Sub(j).Round(0))
		}
	}
	return []Draft{d}
}

// --- R071: tax class choice (cash flow only; the annual tax is the same) ---

func ruleTaxClasses(c *RuleContext) []Draft {
	a, b, ok := c.spousePersons() // the classes of the unit's two spouses (units.go)
	if !ok {
		return nil
	}
	ti, si, _ := c.Input.spouses()
	ga, gb := c.Input.Persons[ti].Gross, c.Input.Persons[si].Gross
	cites := []Citation{lawCite(srcStKlassen)}
	switch {
	case a.TaxClass == "" || b.TaxClass == "":
		return nil
	case (a.TaxClass == "III" && b.TaxClass == "V") || (a.TaxClass == "V" && b.TaxClass == "III"):
		best := c.Result.Chosen(c.Choice())
		variant := "iii_v"
		if best.Refund.IsNegative() {
			variant = "iii_v_backpay"
		}
		return []Draft{{Key: "classes", Variant: variant, Severity: SevInfo, Form: FormMain, Private: !c.shared,
			Cites: cites, Params: map[string]string{"backpay_eur": money(best.Refund.Neg())}}}
	case a.TaxClass == "IV" && b.TaxClass == "IV":
		total := ga.Add(gb)
		if !total.IsPositive() {
			return nil
		}
		share := decimal.Max(ga, gb).Div(total)
		if share.LessThan(dec("0.6")) {
			return nil
		}
		return []Draft{{Key: "classes", Variant: "iv_iv_uneven", Severity: SevHint, Form: FormMain, Private: !c.shared,
			Cites: cites, Params: map[string]string{"share": share.Mul(hundred).StringFixed(0)}}}
	}
	return nil
}
