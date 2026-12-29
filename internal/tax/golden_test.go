package tax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys/taxtest"
)

// The German tax golden (ADR 0006 §2, roadmap G2): the refactor net of the tax seam. For 2025 and
// 2026 it pins, as canonical JSON under testdata/golden, what today's German tax system makes of a
// household year: the evaluation drafts, the filling sheet, both assessment variants, the estimate,
// the year's parameters and deadlines, and (through the Service and the test database) the stored
// findings, items and the deadlines announced. Its households are the case files of
// testdata/cases (ADR 0006 §10), R1's demo household (server/seed_demo.go,
// demo_seeder.go) in the tax module's own terms, and the package's own test fixtures (the
// registers and notices the other two do not reach). Any changed amount, finding or date fails it; a
// field added with its zero value does not. Rule ids compare without their "de:" namespace, so the
// golden holds across the rule-id expand and rewrite (T2, T7).
//
//	go test ./internal/tax -run 'TestGermanTax' -update-tax-golden   # rewrite, then review the diff

var updateGolden = flag.Bool("update-tax-golden", false, "rewrite internal/tax/testdata/golden from today's German tax system; review the diff")

// goldenYears are the years the golden pins.
var goldenYears = []int{2025, 2026}

const (
	goldenDir      = "testdata/golden"
	goldenCasesDir = "testdata/cases"
	// goldenNamespace is the German rule namespace (ADR 0006 §3).
	goldenNamespace = "de"
)

// ---- the case runner: today's German code behind taxtest ----

// goldenCaseSystem is the German tax system behind the case runner. Phase A wraps today's code (the rule
// context, the rules, Compute); T1's deSystem takes its place without changing a case.
type goldenCaseSystem struct{}

func (goldenCaseSystem) Namespace() string { return goldenNamespace }
func (goldenCaseSystem) Years() []int      { return SupportedYears() }

func (goldenCaseSystem) EvaluateCase(_ context.Context, c *taxtest.Case) (taxtest.Outcome, error) {
	gc, err := goldenCaseSnapshot(c)
	if err != nil {
		return taxtest.Outcome{}, err
	}
	rc := NewRuleContext(gc.snap)
	drafts := Evaluate(NewRuleContext(gc.snap))
	o := taxtest.Outcome{Chosen: goldenVariantKey(rc.Result.Chosen(gc.snap.Choice()).Kind)}
	for _, v := range goldenVariants(rc.Result) {
		o.Variants = append(o.Variants, taxtest.Variant{Key: goldenVariantKey(v.Kind), Total: v.Total, Withheld: v.Withheld,
			Refund: v.Refund, Lines: map[string]decimal.Decimal{"de:zve": v.ZvE, "de:est": v.ESt, "de:credit_35a": v.Credit35a,
				"de:soli": v.Soli, "de:kist": v.KiSt, "de:capital_tax": v.CapitalTax}})
	}
	for _, d := range drafts {
		f := taxtest.Finding{RuleID: d.RuleID, Key: gc.lab.text(d.Key), Variant: d.Variant, Severity: string(d.Severity),
			Effect: d.Effect, Private: d.Private}
		if d.Person != nil {
			f.Person = gc.lab.of(*d.Person)
		}
		o.Findings = append(o.Findings, f)
	}
	return o, nil
}

func goldenVariantKey(a Assessment) string { return goldenNamespace + ":" + string(a) }

// goldenVariants are a result's variants, joint first.
func goldenVariants(r Result) []Variant {
	if r.Joint == nil {
		return []Variant{r.Separate}
	}
	return []Variant{*r.Joint, r.Separate}
}

// TestGermanTaxCases runs the German case files through the case runner.
func TestGermanTaxCases(t *testing.T) {
	taxtest.Run(t, goldenCaseSystem{}, os.DirFS(goldenCasesDir), taxtest.Options{OwnOnly: map[int]string{
		2025: "one worked example from public BMF or Länder material is a [V] task of the first year roll (ADR 0006 §10)",
		2026: "one worked example from public BMF or Länder material is a [V] task of the first year roll (ADR 0006 §10)",
	}})
}

// TestGermanTaxCaseAdapterRejectsWhatItCannotRead: a part of a case the adapter does not read is an
// error, never silently left out of the evaluation.
func TestGermanTaxCaseAdapterRejectsWhatItCannotRead(t *testing.T) {
	const base = `
description: x
source: {kind: own}
unit:
  kind: de:single
  members: [{id: anna, role: de:taxpayer%s}]
items: [{category: wk.gewerkschaft, person: anna, amount: 100%s}]
facts: {%s}
notices: [%s]
expect: {variants: [{key: de:separate}]}
`
	for _, tc := range []struct{ name, member, item, facts, notices, want string }{
		{"part-year member", ", from: 2025-03-01", "", "", "", "part-year membership"},
		{"form ref", "", ", form_ref: N.wk", "", "", "form_ref"},
		{"unknown fact", "", "", "trips: []", "", "facts.trips"},
		{"a notice", "", "", "", "{kind: assessment}", "notices"},
		{"unknown attribute", ", attrs: {religion: ev}", "", "", "", "religion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := taxtest.Parse(fmt.Appendf(nil, base, tc.member, tc.item, tc.facts, tc.notices))
			if err != nil {
				t.Fatal(err)
			}
			c.Year = 2025
			if _, err := goldenCaseSnapshot(c); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("adapter error %v, want %q in it", err, tc.want)
			}
		})
	}
}

// goldenCaseSnap is a case decoded into today's snapshot, with the labels of its ids.
type goldenCaseSnap struct {
	snap Snapshot
	lab  *goldenLabels
}

// The German vocabulary of a case file (the adapter of ADR 0006 §10 for phase A).
type (
	goldenCaseAttrs struct {
		TaxClass    string          `yaml:"tax_class"`
		Church      string          `yaml:"church"` // none (default) | ev | rk | other
		State       string          `yaml:"state"`
		CommuteKm   *taxtest.Amount `yaml:"commute_km"`
		CommuteMode string          `yaml:"commute_mode"` // auto (default) | pauschale
		Employed    *bool           `yaml:"employed"`     // default true
	}
	goldenCaseSettings struct {
		Assessment  string `yaml:"assessment"` // auto (default) | joint | separate
		WithAdvisor bool   `yaml:"with_advisor"`
		Status      string `yaml:"status"` // open (default) | filed | assessed | final
	}
	goldenCaseWage struct {
		Person           string          `yaml:"person"`
		Employer         string          `yaml:"employer"`
		Gross            taxtest.Amount  `yaml:"gross"`
		Lohnsteuer       taxtest.Amount  `yaml:"lohnsteuer"`
		Soli             taxtest.Amount  `yaml:"soli"`
		KiSt             taxtest.Amount  `yaml:"kist"`
		RVEmployee       taxtest.Amount  `yaml:"rv_employee"`
		RVEmployer       taxtest.Amount  `yaml:"rv_employer"`
		KVEmployee       taxtest.Amount  `yaml:"kv_employee"`
		PVEmployee       taxtest.Amount  `yaml:"pv_employee"`
		AVEmployee       taxtest.Amount  `yaml:"av_employee"`
		BAV              taxtest.Amount  `yaml:"bav"`
		KVSubsidy        taxtest.Amount  `yaml:"kv_subsidy"`
		PVSubsidy        taxtest.Amount  `yaml:"pv_subsidy"`
		TaxFreeCommute   taxtest.Amount  `yaml:"tax_free_commute"`
		FlatTaxedCommute taxtest.Amount  `yaml:"flat_taxed_commute"`
		TaxClass         string          `yaml:"tax_class"`
		Faktor           bool            `yaml:"faktor"`
		Certificate      *bool           `yaml:"certificate"` // default true: a Lohnsteuerbescheinigung for the whole year
		PayslipMonths    []int           `yaml:"payslip_months"`
		Private          bool            `yaml:"private"`
		Mismatch         *taxtest.Amount `yaml:"mismatch"`
	}
	goldenCaseWorkdays struct {
		Person         string          `yaml:"person"`
		OfficeDays     int             `yaml:"office_days"`
		HomeofficeDays int             `yaml:"homeoffice_days"`
		CommuteKm      *taxtest.Amount `yaml:"commute_km"`
		Private        bool            `yaml:"private"`
	}
	goldenCaseCapital struct {
		Person        string         `yaml:"person"`
		Broker        string         `yaml:"broker"`
		Foreign       bool           `yaml:"foreign"`
		Income        taxtest.Amount `yaml:"income"`
		StockGains    taxtest.Amount `yaml:"stock_gains"`
		StockLosses   taxtest.Amount `yaml:"stock_losses"`
		KapESt        taxtest.Amount `yaml:"kapest"`
		Soli          taxtest.Amount `yaml:"soli"`
		KiSt          taxtest.Amount `yaml:"kist"`
		ForeignTax    taxtest.Amount `yaml:"foreign_tax"`
		AllowanceUsed taxtest.Amount `yaml:"allowance_used"`
		FundIncome    taxtest.Amount `yaml:"fund_income"`
		FundTaxable   taxtest.Amount `yaml:"fund_taxable"`
		Private       bool           `yaml:"private"`
	}
	goldenCaseSubscription struct {
		Person   string         `yaml:"person"`
		Name     string         `yaml:"name"`
		Kind     string         `yaml:"kind"`     // werbungskosten | vorsorge
		Category string         `yaml:"category"` // telecom, software, insurance, ...
		Share    taxtest.Amount `yaml:"share"`
		Monthly  taxtest.Amount `yaml:"monthly"`
		Months   int            `yaml:"months"` // charged months from January (default 12)
		Private  bool           `yaml:"private"`
	}
)

// goldenCaseSnapshot builds today's snapshot of a case: persons from the unit (the first member is
// the owner, as listPersons orders them), the year from the settings, items (confirmed unless the
// case says otherwise; qualifying is the §35a labour or else the deductible share), and the facts
// the service would gather, with stable ids named after the case's members and records. The
// evaluation runs at 10:00 UTC on the case's day, by default 1 March of the following year.
func goldenCaseSnapshot(c *taxtest.Case) (goldenCaseSnap, error) {
	p, ok := ParamsFor(c.Year)
	if !ok {
		return goldenCaseSnap{}, fmt.Errorf("%d: no German parameters", c.Year)
	}
	lab := newGoldenLabels()
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	switch k, n := c.Unit.Kind, len(c.Unit.Members); {
	case k == "de:single" && n == 1, k == "de:couple" && n == 2:
	default:
		bad("unit: de:single with one member or de:couple with two, not %s with %d", k, n)
	}
	var settings goldenCaseSettings
	if err := c.Settings.Decode(&settings); err != nil {
		bad("settings: %v", err)
	}
	y := Year{ID: lab.id(fmt.Sprintf("year-%d", c.Year)), Year: c.Year, Status: YearStatus(goldenOr(settings.Status, string(StatusOpen))),
		Assessment: AssessmentChoice(goldenOr(settings.Assessment, string(ChoiceAuto))), WithAdvisor: settings.WithAdvisor,
		Visibility: scope.Household}
	if !y.Status.Valid() || !y.Assessment.Valid() {
		bad("settings: status %q or assessment %q", y.Status, y.Assessment)
	}
	today := time.Date(c.Year+1, time.March, 1, 10, 0, 0, 0, time.UTC)
	if c.Today != nil {
		today = c.Today.Add(10 * time.Hour)
	}
	snap := Snapshot{Params: p, Year: y, Today: today}
	members := map[string]uuid.UUID{}
	for i, m := range c.Unit.Members {
		role := []string{"de:taxpayer", "de:spouse"}[min(i, 1)]
		if m.Role != role {
			bad("unit.members[%d]: role %s, want %s (the first member files, the second is the spouse)", i, m.Role, role)
		}
		if m.From != nil || m.To != nil {
			bad("unit.members[%d]: the German adapter reads no part-year membership yet (from, to)", i)
		}
		var a goldenCaseAttrs
		if err := m.Attrs.Decode(&a); err != nil {
			bad("unit.members[%d].attrs: %v", i, err)
		}
		id := lab.id(m.ID)
		members[m.ID] = id
		per := Person{ID: lab.id(m.ID + ".person"), UserID: id, Role: RoleSpouse, DisplayName: goldenOr(m.Name, m.ID),
			TaxClass: a.TaxClass, Church: Church(goldenOr(a.Church, string(ChurchNone))), State: a.State,
			CommuteMode: CommuteMode(goldenOr(a.CommuteMode, string(CommuteAuto))), Employed: a.Employed == nil || *a.Employed}
		if i == 0 {
			per.Role = RoleOwner
		}
		if a.CommuteKm != nil {
			per.CommuteKm = a.CommuteKm.Decimal
		}
		if err := (PersonPatch{TaxClass: &per.TaxClass, Church: &per.Church, State: &per.State, CommuteKm: &per.CommuteKm,
			CommuteMode: &per.CommuteMode}).validate(); err != nil {
			bad("unit.members[%d].attrs: %v", i, err)
		}
		snap.Persons = append(snap.Persons, per)
	}
	snap.Viewer = members[c.ViewerID()]
	person := func(id string) *uuid.UUID {
		if id == "" {
			return nil
		}
		u := members[id]
		return &u
	}
	// owner is a fact's person, who must be a member.
	owner := func(kind, id string) uuid.UUID {
		u, ok := members[id]
		if !ok {
			bad("facts.%s: person %q is no member of the unit", kind, id)
		}
		return u
	}
	vis := func(private bool) scope.Visibility {
		if private {
			return scope.Private
		}
		return scope.Household
	}
	for i, it := range c.Items {
		var none struct{}
		if err := it.Attrs.Decode(&none); err != nil {
			bad("items[%d].attrs: %v", i, err)
		}
		if it.FormRef != "" {
			bad("items[%d].form_ref: the German adapter takes the form from the category", i)
		}
		cat := Category(it.Category)
		row := Item{ID: lab.id(fmt.Sprintf("item-%d", i+1)), OwnerID: snap.Viewer, Visibility: vis(it.Private), YearID: y.ID,
			PersonUserID: person(it.Person), Category: cat, Description: goldenOr(it.Description, it.Category), Amount: it.Amount.Decimal,
			DeductibleShare: decimal.NewFromInt(1), Status: ItemStatus(goldenOr(it.Status, string(ItemConfirmed))), Origin: "manual"}
		if it.PaidOn != nil {
			row.PaidOn = &it.PaidOn.Time
		}
		switch q := it.Qualifying; {
		case q != nil && cat.Is35a():
			row.LabourAmount = &q.Decimal
		case q != nil && it.Amount.IsPositive():
			row.DeductibleShare = q.Div(it.Amount.Decimal)
		}
		switch {
		case cat == CatKrankheit || cat == CatPflege || cat == CatUnterhalt:
		case !row.Status.Valid():
			bad("items[%d]: status %q", i, row.Status)
		default:
			if err := validateItem(cat, row.PersonUserID, row.Amount, &row.DeductibleShare, row.LabourAmount, row.Description); err != nil {
				bad("items[%d]: %v", i, err)
			}
		}
		for j, k := range it.Evidence {
			row.Evidence = append(row.Evidence, EvidenceLink{ID: lab.id(fmt.Sprintf("item-%d.link-%d", i+1, j+1)), OwnerID: snap.Viewer,
				Kind: k, ToID: lab.id(fmt.Sprintf("item-%d.%s-%d", i+1, k, j+1)), Role: "evidence"})
		}
		snap.Items = append(snap.Items, row)
	}
	for kind, raw := range c.Facts {
		var err error
		switch kind {
		case "wages":
			var ws []goldenCaseWage
			if err = raw.Decode(&ws); err == nil {
				for i, w := range ws {
					snap.Facts.Wages = append(snap.Facts.Wages, w.summary(owner(kind, w.Person), vis(w.Private),
						lab.id(fmt.Sprintf("%s.payslips-%d", w.Person, i+1))))
				}
			}
		case "workdays":
			var ws []goldenCaseWorkdays
			if err = raw.Decode(&ws); err == nil {
				for _, w := range ws {
					s := WorkdaySummary{UserID: owner(kind, w.Person), OfficeDays: w.OfficeDays, HomeofficeDays: w.HomeofficeDays,
						Visibility: vis(w.Private)}
					if w.CommuteKm != nil {
						s.CommuteKm = w.CommuteKm.Decimal
					}
					snap.Facts.Workdays = append(snap.Facts.Workdays, s)
				}
			}
		case "capital_income":
			var bs []goldenCaseCapital
			if err = raw.Decode(&bs); err == nil {
				for i, b := range bs {
					snap.Facts.Capital = append(snap.Facts.Capital, BrokerYear{UserID: owner(kind, b.Person), Broker: b.Broker,
						Foreign: b.Foreign, Income: b.Income.Decimal, StockGains: b.StockGains.Decimal, StockLosses: b.StockLosses.Decimal,
						KapESt: b.KapESt.Decimal, Soli: b.Soli.Decimal, KiSt: b.KiSt.Decimal, ForeignTax: b.ForeignTax.Decimal,
						AllowanceUsed: b.AllowanceUsed.Decimal, FundIncome: b.FundIncome.Decimal, FundTaxable: b.FundTaxable.Decimal,
						Visibility: vis(b.Private), Evidence: []EvidenceKey{{Kind: "broker_account",
							ID: lab.id(fmt.Sprintf("%s.broker-%d", b.Person, i+1))}}})
				}
			}
		case "subscriptions":
			var ss []goldenCaseSubscription
			if err = raw.Decode(&ss); err == nil {
				for i, s := range ss {
					snap.Facts.Subscriptions = append(snap.Facts.Subscriptions, s.tax(owner(kind, s.Person), vis(s.Private),
						lab.id(fmt.Sprintf("%s.subscription-%d", s.Person, i+1)), c.Year))
				}
			}
		default:
			err = errors.New("the German adapter reads wages, workdays, capital_income and subscriptions")
		}
		if err != nil {
			bad("facts.%s: %v", kind, err)
		}
	}
	if len(c.Notices) > 0 {
		bad("notices: the German adapter reads none yet")
	}
	if err := errors.Join(errs...); err != nil {
		return goldenCaseSnap{}, err
	}
	snap.Facts.Capital = SplitWithheld(snap.Persons, snap.Facts.Capital) // as Service.Snapshot does
	return goldenCaseSnap{snap: snap, lab: lab}, nil
}

func (w goldenCaseWage) summary(user uuid.UUID, v scope.Visibility, doc uuid.UUID) WageSummary {
	s := WageSummary{UserID: user, Employer: w.Employer, Gross: w.Gross.Decimal, Lohnsteuer: w.Lohnsteuer.Decimal,
		Soli: w.Soli.Decimal, KiSt: w.KiSt.Decimal, RVEmployee: w.RVEmployee.Decimal, RVEmployer: w.RVEmployer.Decimal,
		KVEmployee: w.KVEmployee.Decimal, PVEmployee: w.PVEmployee.Decimal, AVEmployee: w.AVEmployee.Decimal, BAV: w.BAV.Decimal,
		KVSubsidy: w.KVSubsidy.Decimal, PVSubsidy: w.PVSubsidy.Decimal, TaxFreeCommute: w.TaxFreeCommute.Decimal,
		FlatTaxedCommute: w.FlatTaxedCommute.Decimal, TaxClass: w.TaxClass, Faktor: w.Faktor,
		Certificate: w.Certificate == nil || *w.Certificate, PayslipMonths: w.PayslipMonths, Visibility: v,
		Evidence: []EvidenceKey{{Kind: "payslip", ID: doc}}}
	if w.Mismatch != nil {
		s.Mismatch = w.Mismatch.Decimal
	}
	if s.Certificate && len(w.PayslipMonths) == 0 {
		s.CertificateSpans = []MonthSpan{{From: 1, To: 12, FromDay: 1, ToDay: 31, Gross: s.Gross, Lohnsteuer: s.Lohnsteuer}}
	}
	return s
}

func (s goldenCaseSubscription) tax(user uuid.UUID, v scope.Visibility, id uuid.UUID, year int) SubscriptionTax {
	months := goldenOrInt(s.Months, 12)
	x := SubscriptionTax{ID: id, UserID: user, Name: s.Name, Kind: s.Kind, Category: s.Category, Share: s.Share.Decimal,
		Charges: months, PeriodMonths: 1, Monthly: s.Monthly.Decimal, Visibility: v,
		Evidence: []EvidenceKey{{Kind: "subscription", ID: id}}}
	for m := range months {
		on := time.Date(year, time.Month(m+1), 5, 0, 0, 0, 0, time.UTC)
		x.ChargeList = append(x.ChargeList, SubscriptionCharge{On: on, Amount: s.Monthly.Decimal})
		x.Paid = x.Paid.Add(s.Monthly.Decimal)
		x.LastPaid = &on
	}
	x.Deductible = x.Paid.Mul(x.Share).Round(2)
	return x
}

func goldenOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func goldenOrInt(n, def int) int {
	if n == 0 {
		return def
	}
	return n
}

// ---- the pure golden: every case and the demo household, 2025 and 2026 ----

// TestGermanTaxGolden pins the year catalogue and every pure scenario.
func TestGermanTaxGolden(t *testing.T) {
	g := newGoldenFiles(t)
	for _, y := range goldenYears {
		g.check(fmt.Sprintf("%d/params.json", y), goldenYearCatalogue(y))
	}
	for _, sc := range goldenScenarios(t) {
		g.check(sc.file, sc.doc())
	}
	g.orphans("service")
}

// TestGermanTaxGoldenStable computes the pure golden twice from scratch (the scenarios, their
// labels and the fixtures' fresh ids built anew): a map order or a fresh id in it would make it
// flaky.
func TestGermanTaxGoldenStable(t *testing.T) {
	first, second := goldenScenarios(t), goldenScenarios(t)
	for i, sc := range first {
		a, _ := goldenJSON(sc.doc())
		b, _ := goldenJSON(second[i].doc())
		if !bytes.Equal(a, b) {
			t.Errorf("%s: two runs differ:\n%s", sc.file, goldenLineDiff(a, b))
		}
	}
}

// TestGermanTaxGoldenSeesChanges: the canonical form leaves zero values out; a changed amount,
// finding or date must still show.
func TestGermanTaxGoldenSeesChanges(t *testing.T) {
	scs := goldenScenarios(t)
	i := slices.IndexFunc(scs, func(s goldenScenario) bool { return s.name == "demo-household" && s.year == 2025 })
	base, _ := goldenJSON(scs[i].doc())
	for name, mod := range map[string]func(*Snapshot){
		"a euro more wage":        func(s *Snapshot) { s.Facts.Wages[0].Gross = s.Facts.Wages[0].Gross.Add(decimal.NewFromInt(1)) },
		"an item less":            func(s *Snapshot) { s.Items = s.Items[1:] },
		"the year filed":          func(s *Snapshot) { s.Year.Status = StatusFiled },
		"church tax":              func(s *Snapshot) { s.Persons[0].Church = ChurchEv },
		"a confirmed item zeroed": func(s *Snapshot) { s.Items[0].Amount = decimal.Zero },
	} {
		sc := scs[i]
		snap := sc.snap
		snap.Facts.Wages = slices.Clone(snap.Facts.Wages)
		snap.Items = slices.Clone(snap.Items)
		snap.Persons = slices.Clone(snap.Persons)
		mod(&snap)
		sc.snap = snap
		if got, _ := goldenJSON(sc.doc()); bytes.Equal(got, base) {
			t.Errorf("%s: the golden does not change", name)
		}
	}
}

type goldenScenario struct {
	name, file string
	year       int
	snap       Snapshot
	lab        *goldenLabels
}

// goldenScenarios are the case files, the demo household (one, two and three members) of each
// year, and the package's own test fixtures.
func goldenScenarios(t *testing.T) []goldenScenario {
	t.Helper()
	cases, err := taxtest.Load(os.DirFS(goldenCasesDir))
	if err != nil {
		t.Fatal(err)
	}
	var out []goldenScenario
	for _, c := range cases {
		gc, err := goldenCaseSnapshot(c)
		if err != nil {
			t.Fatalf("%s: %v", c.Path, err)
		}
		out = append(out, goldenScenario{name: "case-" + c.Name, file: fmt.Sprintf("%d/case-%s.json", c.Year, c.Name), year: c.Year,
			snap: gc.snap, lab: gc.lab})
	}
	for _, y := range goldenYears {
		for _, n := range []int{1, 2, 3} {
			lab := newGoldenLabels()
			h := goldenDemoHousehold(y, n, lab)
			name := "demo-household"
			if n != 2 {
				name = fmt.Sprintf("demo-household-%d", n)
			}
			out = append(out, goldenScenario{name: name, file: fmt.Sprintf("%d/%s.json", y, name), year: y, snap: h.snapshot(lab), lab: lab})
		}
	}
	for _, f := range goldenFixtures() {
		lab := newGoldenLabels()
		snap := f.snap()
		lab.stableIDs(&snap, f.name, map[uuid.UUID]string{ownerID: "owner", spouseID: "spouse"})
		out = append(out, goldenScenario{name: "fixture-" + f.name, file: fmt.Sprintf("%d/fixture-%s.json", snap.Year.Year, f.name),
			year: snap.Year.Year, snap: snap, lab: lab})
	}
	return out
}

// goldenFixtures are snapshots the package's own tests build (helpers_test.go and the rule tests),
// so the golden also pins the registers and notices the demo household and the case files do not
// reach: the sheet's mapping, an assessment notice, the Arbeitszimmer, the insurance register,
// loss harvesting, medical costs, a Nebenkosten statement, Unterhalt, trips and RSU. They are the
// tests' fixtures, not copies: a change to one of them changes this golden too, and that diff is
// reviewed like any other.
func goldenFixtures() []struct {
	name string
	snap func() Snapshot
} {
	return []struct {
		name string
		snap func() Snapshot
	}{
		{"sheet", sheetSnapshot},
		{"notice", func() Snapshot {
			s := bescheidSnapshot()
			s.Notices = []TaxNotice{assessmentNotice(map[string][]decimal.Decimal{FigBrutto: {dec("41500"), dec("62000")},
				FigWerbungskosten: {dec("2140"), dec("1230")}, FigFestgesetzt: {dec("15800"), dec("0"), dec("0")}})}
			return s
		}},
		{"arbeitszimmer", azSnapshot},
		{"insurance-low-basis", func() Snapshot { return withPolicy(lowBasis()) }},
		{"insurance-absorbed", lowCapAbsorbed},
		{"loss-harvest", func() Snapshot { return harvestSnapshot(time.November) }},
		{"medical", func() Snapshot {
			return medSnap(medItem(ownerID, uid(ownerID), "8000", scope.Private), medItem(ownerID, uid(ownerID), "-500", scope.Private))
		}},
		{"nebenkosten", func() Snapshot { return nkSnapshot(certifiedStatement(scope.Household)) }},
		{"unterhalt", func() Snapshot {
			r := detectedRecipient(RecipientCandidate)
			return unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{r},
				Payments: upays(r, 2025, time.January, time.December, "400")})
		}},
		{"trips", func() Snapshot {
			trip := mkTrip(day(2025, 3, 3), day(2025, 3, 7), func(t *Trip) {
				t.Status, t.Destination = TripSuggested, "Hamburg"
				t.Costs = []TripCost{cost(CostTransport, "180"), cost(CostLodging, "480")}
			})
			laptop := Item{ID: uuid.New(), PersonUserID: ptr(ownerID), Category: CatArbeitsmittel, Amount: dec("1500"),
				DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Visibility: scope.Household}
			return tripsSnapshot(2025, TripFacts{Trips: []Trip{trip}, Claims: []WorkClaim{{Kind: ClaimTrips, Status: ClaimSuggested}}},
				laptop)
		}},
		{"rsu-basis-mismatch", func() Snapshot { // R133's test: the vest booked at the plan's value, 5 % below the payslip's
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Record.ValueEUR, t.Record.PriceEUR = dec("9600"), dec("96")
				t.Lots[0].CostEUR = dptr("9600")
			})}})
		}},
	}
}

// stableIDs gives every id in *v a stable one, named after prefix and the given name or else the
// order the ids first appear in, and rewrites the ids inside strings the same way: the fixtures
// make theirs with uuid.New, and the rules sort by some of them. The year's parameters are left alone (they hold
// no ids, and a fixture's copy shares its lists with the package's tables).
func (l *goldenLabels) stableIDs(v any, prefix string, names map[uuid.UUID]string) {
	renamed := map[uuid.UUID]uuid.UUID{}
	stable := map[uuid.UUID]bool{}
	for id, name := range names {
		n := l.id(prefix + "/" + name)
		renamed[id], stable[n] = n, true
	}
	numbered := 0
	rename := func(id uuid.UUID) uuid.UUID {
		if id == uuid.Nil || stable[id] {
			return id
		}
		if n, ok := renamed[id]; ok {
			return n
		}
		numbered++
		n := l.id(fmt.Sprintf("%s/id-%d", prefix, numbered))
		renamed[id], stable[n] = n, true
		return n
	}
	// Every list, pointer and map on the way is copied before it changes: the fixtures share some
	// with the package's own variables (a pointer to ownerID), which must stay as they are.
	type ref struct {
		t reflect.Type
		p uintptr
	}
	copies := map[ref]reflect.Value{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Type() {
		case goldenUUIDType:
			if id := v.Interface().(uuid.UUID); rename(id) != id {
				v.Set(reflect.ValueOf(rename(id)))
			}
			return
		case goldenDecimalType, goldenTimeType, goldenParamsType:
			return
		}
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() {
				return
			}
			r := ref{v.Type(), v.Pointer()}
			if c, ok := copies[r]; ok {
				v.Set(c)
				return
			}
			c := reflect.New(v.Type().Elem())
			c.Elem().Set(v.Elem())
			copies[r] = c
			walk(c.Elem())
			v.Set(c)
		case reflect.Interface:
			if v.IsNil() {
				return
			}
			c := reflect.New(v.Elem().Type()).Elem()
			c.Set(v.Elem())
			walk(c)
			v.Set(c)
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Slice:
			if v.IsNil() {
				return
			}
			c := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			reflect.Copy(c, v)
			for i := range c.Len() {
				walk(c.Index(i))
			}
			v.Set(c)
		case reflect.Map:
			if v.IsNil() {
				return
			}
			keys := v.MapKeys()
			order := func(k reflect.Value) string {
				return fmt.Sprint(v.MapIndex(k).Interface()) + "\x00" + fmt.Sprint(k.Interface())
			}
			slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(order(a), order(b)) })
			c := reflect.MakeMapWithSize(v.Type(), len(keys))
			for _, k := range keys {
				nk, nv := reflect.New(k.Type()).Elem(), reflect.New(v.Type().Elem()).Elem()
				nk.Set(k)
				nv.Set(v.MapIndex(k))
				walk(nk)
				walk(nv)
				c.SetMapIndex(nk, nv)
			}
			v.Set(c)
		case reflect.String:
			s := goldenUUIDPattern.ReplaceAllStringFunc(v.String(), func(m string) string {
				id, err := uuid.Parse(m)
				if err != nil {
					return m
				}
				return rename(id).String()
			})
			if s != v.String() {
				v.SetString(s)
			}
		}
	}
	walk(reflect.ValueOf(v).Elem())
}

// doc is the scenario's golden: the drafts of an evaluation, the sheet with the drafts as open
// findings, the result and chosen variant, and the estimate tool on the household's data.
func (sc goldenScenario) doc() any {
	lab := sc.lab
	rc := NewRuleContext(sc.snap)
	drafts := Evaluate(NewRuleContext(sc.snap))
	var open []Finding
	for _, d := range drafts {
		open = append(open, Finding{Status: FindingOpen, Severity: d.Severity, Form: d.Form, PersonUserID: d.Person})
	}
	sheet := BuildSheet(NewRuleContext(sc.snap), openByForm(open))
	ctx := context.Background()
	viewer := scope.Scope{UserID: sc.snap.Viewer}
	current, err1 := estimate(ctx, goldenToolUC{sc.snap}, viewer, ScenarioInput{Year: sc.year, BaseOnCurrent: true})
	whatIf, err2 := estimate(ctx, goldenToolUC{sc.snap}, viewer, ScenarioInput{Year: sc.year, BaseOnCurrent: true,
		Persons: []ScenarioPerson{{Role: string(RoleOwner), ExtraWerbungskosten: 1000, Ruerup: 2000}}, Donations: 100, Handwerker: 500})
	return map[string]any{
		"year":     sc.year,
		"today":    lab.canon(sc.snap.Today),
		"viewer":   lab.of(sc.snap.Viewer),
		"persons":  lab.canon(sc.snap.Persons),
		"drafts":   lab.drafts(drafts),
		"result":   lab.canon(rc.Result),
		"chosen":   string(rc.Result.Chosen(sc.snap.Choice()).Kind),
		"sheet":    lab.sheet(sheet),
		"estimate": map[string]any{"current": goldenEstimate(lab, current, err1), "what_if": goldenEstimate(lab, whatIf, err2)},
	}
}

// goldenEstimate is an estimate tool answer, or its error.
func goldenEstimate(lab *goldenLabels, out ScenarioOutput, err error) any {
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return lab.canon(out)
}

// goldenToolUC answers the estimate tool with a fixed snapshot.
type goldenToolUC struct{ snap Snapshot }

func (goldenToolUC) Overview(context.Context, scope.Scope, int) (Overview, error) {
	return Overview{}, errors.New("golden: no overview")
}

func (goldenToolUC) Findings(context.Context, scope.Scope, int, bool) ([]Finding, Locale, error) {
	return nil, "", errors.New("golden: no findings")
}

func (goldenToolUC) FindingsFreshness(context.Context, scope.Scope, int) (Year, Freshness, error) {
	return Year{}, Freshness{}, errors.New("golden: no freshness")
}

func (u goldenToolUC) Snapshot(context.Context, scope.Scope, int) (Snapshot, error) {
	return u.snap, nil
}

// goldenYearCatalogue is what a year brings regardless of any household: the rules in evaluation order,
// the thirteen parameter families, the deadlines, the sheet's fields and the estimate of two
// households given only by their wages (the joint and the separate variant).
func goldenYearCatalogue(y int) any {
	lab := newGoldenLabels()
	var rules []string
	for _, r := range Rules() {
		id := taxtest.LocalRuleID(goldenNamespace, r.ID)
		if lateRules[r.ID] {
			id += " (late)"
		}
		rules = append(rules, id)
	}
	params := map[string]any{}
	add := func(name string, p any, ok bool) {
		if ok {
			params[name] = lab.canon(p)
		}
	}
	p, ok := ParamsFor(y)
	add("core", p, ok)
	add("core.list", p.List(), ok)
	az, ok := AZParamsFor(y)
	add("arbeitszimmer", az, ok)
	b, ok := BescheidParamsFor(y)
	add("bescheid", b, ok)
	e, ok := ExtraParamsFor(y)
	add("extra", e, ok)
	m, ok := MedicalParamsFor(y)
	add("medical", m, ok)
	mi, ok := MiscParamsFor(y)
	add("misc", mi, ok)
	nk, ok := NebenkostenParamsFor(y)
	add("nebenkosten", nk, ok)
	pr, ok := PayrollParamsFor(y)
	add("payroll", pr, ok)
	wk, ok := WKClassParamsFor(y)
	add("purchases", wk, ok)
	rsu, ok := RSUParamsFor(y)
	add("rsu", rsu, ok)
	sm, ok := SmallParamsFor(y)
	add("small", sm, ok)
	tr, ok := TripParamsFor(y)
	add("trips", tr, ok)
	uh, ok := UnterhaltParamsFor(y)
	add("unterhalt", uh, ok)
	var fields []map[string]any
	for _, f := range fieldsByYear[y] {
		fields = append(fields, map[string]any{"form": f.form, "key": f.key, "kz": f.kz, "label": f.label, "unit": f.unit,
			"required": f.req})
	}
	ctx := context.Background()
	gross := func(v float64) *float64 { return &v }
	church := true
	couple, err1 := estimate(ctx, goldenToolUC{}, scope.Scope{}, ScenarioInput{Year: y, Persons: []ScenarioPerson{
		{Role: string(RoleOwner), GrossWage: gross(60000)}, {Role: string(RoleSpouse), GrossWage: gross(20000)}}})
	single, err2 := estimate(ctx, goldenToolUC{}, scope.Scope{}, ScenarioInput{Year: y, Persons: []ScenarioPerson{
		{Role: string(RoleOwner), GrossWage: gross(45000), Church: &church, State: "BY", CapitalIncome: gross(2500), MultiYearPay: 10000}}})
	return map[string]any{
		"year":          y,
		"rules_version": RulesVersion,
		"rules":         rules,
		"params":        params,
		"deadlines":     lab.canon(slices.Concat(Deadlines(y), MoreDeadlines(y))),
		"sheet_fields":  fields,
		"estimate":      map[string]any{"couple": goldenEstimate(lab, couple, err1), "single": goldenEstimate(lab, single, err2)},
	}
}

// ---- R1's demo household, in the tax module's terms ----

// goldenDemo is the tax part of R1's demo household (seed_demo.go, demo_seeder.go) for one year:
// Anna alone (class I, the seed's one-member household), or Anna and Boris filing jointly (and
// Clara, a third member without tax data of her own); their wage certificates, the persons and
// items of seedTaxYear, Anna's purchase register as the refresh and the classifier leave it
// (undecided), her Telekom subscription at 20 % work use, and Boris's hosting on the joint
// account. Not modelled: the insurance register (the seed's policies of both and the liability
// insurer's certificate); Anna's liability insurance stands in as a confirmed manual Versicherung
// item of 66 EUR without evidence, which R005 reports. The fixture scenarios cover the register.
type goldenDemo struct {
	year               int
	anna, boris, clara uuid.UUID
	members            int
	wages              []WageSummary
	subs               []SubscriptionTax
	purchases          []goldenPurchase
	persons            []goldenPerson
	items              []goldenItem
	assessment         AssessmentChoice
}

type goldenPerson struct {
	user  uuid.UUID
	patch PersonPatch
}

type goldenItem struct {
	owner uuid.UUID
	item  NewItem
}

// goldenPurchase is a register purchase with its lines, owned by one member.
type goldenPurchase struct {
	key   string
	owner uuid.UUID
	p     Purchase
}

func goldenDemoHousehold(y, members int, lab *goldenLabels) goldenDemo {
	h := goldenDemo{year: y, anna: lab.id("anna"), boris: lab.id("boris"), clara: lab.id("clara"), members: members,
		assessment: ChoiceJoint}
	if members == 1 {
		h.assessment = ChoiceAuto // the seed sets the joint assessment for two or more
	}
	day := func(m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	cert := func(user uuid.UUID, name, employer string, a [8]string) WageSummary {
		w := WageSummary{UserID: user, Employer: employer, Gross: dec(a[0]), Lohnsteuer: dec(a[1]), Soli: dec(a[2]),
			RVEmployee: dec(a[3]), RVEmployer: dec(a[4]), KVEmployee: dec(a[5]), PVEmployee: dec(a[6]), AVEmployee: dec(a[7]),
			Certificate: true, Visibility: scope.Household, Evidence: []EvidenceKey{{Kind: "document", ID: lab.id(fmt.Sprintf("%d/lstb-%s", y, name))}}}
		w.CertificateSpans = []MonthSpan{{From: 1, To: 12, FromDay: 1, ToDay: 31, Gross: w.Gross, Lohnsteuer: w.Lohnsteuer}}
		return w
	}
	h.wages = []WageSummary{
		cert(h.anna, "anna", "Beispiel Software GmbH", [8]string{"64000.00", "12480.00", "0.00", "5952.00", "5952.00", "5280.00", "1152.00", "832.00"}),
		cert(h.boris, "boris", "Muster Logistik AG", [8]string{"52000.00", "8960.00", "0.00", "4836.00", "4836.00", "4290.00", "936.00", "676.00"}),
	}
	h.wages = h.wages[:min(members, 2)]
	telekom := lab.id(fmt.Sprintf("%d/telekom", y))
	sub := SubscriptionTax{ID: telekom, UserID: h.anna, Name: "Telekom MagentaZuhause", Kind: "werbungskosten", Category: "telecom",
		Share: dec("0.2"), Charges: 12, PeriodMonths: 1, Monthly: dec("41.30"), Visibility: scope.Private,
		Evidence: []EvidenceKey{{Kind: "subscription", ID: telekom}}}
	for m := range 12 {
		on := day(time.Month(m+1), 5)
		tx := lab.id(fmt.Sprintf("%d/telekom.payment-%02d", y, m+1))
		sub.ChargeList = append(sub.ChargeList, SubscriptionCharge{On: on, Amount: sub.Monthly})
		sub.Evidence = append(sub.Evidence, EvidenceKey{Kind: "transaction", ID: tx})
		sub.Paid, sub.LastPaid = sub.Paid.Add(sub.Monthly), &on
	}
	sub.Deductible = sub.Paid.Mul(sub.Share).Round(2)
	h.subs = []SubscriptionTax{sub}

	type line struct {
		desc, amount string
		cat          LineCategory
		sub          string
		labour       string
		refunded     string
	}
	buy := func(key string, owner uuid.UUID, v scope.Visibility, merchant string, paid time.Time, currency string, source string,
		status PurchaseStatus, flags []string, acquired *time.Time, lines ...line) {
		key = fmt.Sprintf("%d/%s", y, key)
		total := decimal.Zero
		for _, l := range lines {
			total = total.Add(dec(l.amount))
		}
		p := Purchase{Visibility: v, Year: paid.Year(), Merchant: merchant, MerchantNorm: normMerchant(merchant), PurchasedOn: &paid,
			AcquiredOn: acquired, PaidOn: paid, AmountOrig: total, Currency: currency, Status: status, Flags: flags,
			PaymentChannel: "bank", LineSource: source, Fingerprint: "golden:" + key}
		if currency == "EUR" {
			p.AmountEUR = ptr(total)
		}
		p.Members = []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: lab.id(key + ".payment"), Role: rolePayment, Visibility: v},
			{SubjectKind: memberExtraction, SubjectID: lab.id(key + ".receipt"), Role: roleReceipt, Visibility: v}}
		for i, l := range lines {
			pl := PurchaseLine{Visibility: v, LineNo: i + 1, Description: l.desc, AmountOrig: ptr(dec(l.amount)),
				TextHash: lineTextHash(p.MerchantNorm, l.desc), Decision: DecisionPending,
				Class: LineClass{Category: l.cat, Subcategory: l.sub, Confidence: ptr(dec("0.9")), Classifier: "llm:golden", Version: classVersion}}
			if currency == "EUR" {
				pl.AmountEUR = ptr(dec(l.amount))
			}
			if l.labour != "" {
				pl.LabourEUR = ptr(dec(l.labour))
			}
			if l.refunded != "" {
				pl.RefundedEUR = dec(l.refunded)
				p.RefundedEUR = p.RefundedEUR.Add(pl.RefundedEUR)
			}
			p.Lines = append(p.Lines, pl)
		}
		h.purchases = append(h.purchases, goldenPurchase{key: key, owner: owner, p: p})
	}
	private, shared := scope.Private, scope.Household
	webcam := time.Date(y+1, time.January, 4, 0, 0, 0, 0, time.UTC)
	buy("macbook", h.anna, private, "Amazon", day(3, 12), "EUR", "order", PurchasePaid, nil, nil,
		line{desc: "Apple MacBook Air 13 M4, 16 GB, 512 GB", amount: "1299.00", cat: LineArbeitsmittel, sub: "computer"})
	buy("klarna-order", h.anna, private, "Amazon", day(4, 8), "EUR", "order", PurchasePaid, nil, nil,
		line{desc: "Logitech MX Keys Tastatur", amount: "119.00", cat: LineArbeitsmittel, sub: "peripheral"},
		line{desc: "Bio Kaffee 1kg", amount: "19.00", cat: LineNone},
		line{desc: "Dell 27 Monitor P2725H", amount: "349.00", cat: LineArbeitsmittel, sub: "peripheral"})
	buy("refunded", h.anna, private, "Amazon", day(6, 10), "EUR", "order", PurchaseRefunded, nil, nil,
		line{desc: "JBL Bluetooth Lautsprecher", amount: "129.00", cat: LineNone, refunded: "129.00"})
	buy("rewe", h.anna, private, "REWE", day(5, 3), "EUR", "receipt", PurchasePaid, nil, nil,
		line{desc: "Lebensmittel", amount: "54.00", cat: LineNone})
	buy("chair", h.anna, private, "IKEA", day(9, 15), "EUR", "receipt", PurchasePaid, nil, nil,
		line{desc: "MARKUS Bürostuhl ergonomisch", amount: "1190.00", cat: LineArbeitsmittel, sub: "furniture"})
	buy("udemy", h.anna, private, "Udemy", day(7, 7), "USD", "receipt", PurchasePaid, []string{FlagNeedsFX}, nil,
		line{desc: "Udemy Kurs: Go Concurrency in Practice", amount: "14.99", cat: LineFortbildung})
	buy("painter", h.anna, private, "Malermeister Schulz GmbH", day(10, 20), "EUR", "document", PurchasePaid, nil, nil,
		line{desc: "Arbeitskosten Malerarbeiten Wohnzimmer", amount: "600.00", cat: LineHandwerker, labour: "600.00"},
		line{desc: "Material (Farbe, Abdeckung)", amount: "400.00", cat: LineNone})
	buy("webcam", h.anna, private, "Amazon", day(12, 30), "EUR", "order", PurchasePaid, []string{FlagYearBoundary}, &webcam,
		line{desc: "Logitech Brio 4K Webcam", amount: "89.00", cat: LineArbeitsmittel, sub: "peripheral"})
	for m := 1; m <= 12 && members > 1; m++ {
		buy(fmt.Sprintf("hosting-%02d", m), h.boris, shared, "DigitalOcean LLC", day(time.Month(m), 2), "EUR", "transaction",
			PurchasePaid, nil, nil, line{desc: fmt.Sprintf("DigitalOcean Cloud Rechnung R%d%02d", y, m), amount: "5.60", cat: LineWKOther,
				sub: "hosting"})
	}

	ivClass, none, auto, employed, state := "IV", ChurchNone, CommuteAuto, true, "BE"
	km := []decimal.Decimal{decimal.NewFromInt(14), decimal.NewFromInt(22)}
	h.persons = []goldenPerson{
		{h.anna, PersonPatch{TaxClass: &ivClass, Church: &none, State: &state, CommuteKm: &km[0], CommuteMode: &auto, Employed: &employed}},
		{h.boris, PersonPatch{TaxClass: &ivClass, Church: &none, State: &state, CommuteKm: &km[1], CommuteMode: &auto, Employed: &employed}},
	}
	if members == 1 {
		iClass := "I"
		h.persons = []goldenPerson{
			{h.anna, PersonPatch{TaxClass: &iClass, Church: &none, State: &state, CommuteKm: &km[0], CommuteMode: &auto, Employed: &employed}},
		}
	}
	paid := day(11, 12)
	h.items = []goldenItem{
		{h.anna, NewItem{Category: CatSpende, Description: "Spende Tafel Beispielstadt e.V.", Amount: decimal.NewFromInt(150), PaidOn: &paid,
			PersonUserID: &h.anna}},
		{h.boris, NewItem{Category: CatGewerkschaft, Description: fmt.Sprintf("Gewerkschaftsbeitrag %d", y), Amount: decimal.NewFromInt(216),
			PersonUserID: &h.boris}},
		{h.anna, NewItem{Category: CatVersicherung, Description: "Privathaftpflicht Muster Versicherung AG (Beitragsbescheinigung)",
			Amount: decimal.NewFromInt(66), PersonUserID: &h.anna}},
	}
	if members == 1 {
		h.items = slices.DeleteFunc(h.items, func(it goldenItem) bool { return it.owner == h.boris })
	}
	return h
}

// snapshot is the demo year as Anna sees it on 20 November 2026 (the Service golden's last day),
// built the way Service.Snapshot assembles it.
func (h goldenDemo) snapshot(lab *goldenLabels) Snapshot {
	p, _ := ParamsFor(h.year)
	y := Year{ID: lab.id(fmt.Sprintf("year-%d", h.year)), OwnerID: h.anna, Year: h.year, Status: StatusOpen, Assessment: h.assessment,
		Visibility: scope.Household}
	names := map[uuid.UUID]string{h.anna: "Anna Beispiel", h.boris: "Boris Beispiel", h.clara: "Clara Beispiel"}
	snap := Snapshot{Viewer: h.anna, Params: p, Year: y, Today: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)}
	for i, u := range []uuid.UUID{h.anna, h.boris, h.clara}[:h.members] {
		per := Person{UserID: u, Role: RoleSpouse, DisplayName: names[u], Church: ChurchNone, CommuteMode: CommuteAuto, Employed: true}
		if i == 0 {
			per.Role = RoleOwner
		}
		for _, gp := range h.persons {
			if gp.user == u {
				per.ID = lab.id(lab.of(u) + ".person")
				per.TaxClass, per.Church, per.State, per.CommuteKm = *gp.patch.TaxClass, *gp.patch.Church, *gp.patch.State, *gp.patch.CommuteKm
				per.CommuteMode, per.Employed = *gp.patch.CommuteMode, *gp.patch.Employed
			}
		}
		snap.Persons = append(snap.Persons, per)
	}
	for i, it := range h.items {
		share := decimal.NewFromInt(1)
		snap.Items = append(snap.Items, Item{ID: lab.id(fmt.Sprintf("item-%d", i+1)), OwnerID: it.owner, Visibility: scope.Household,
			YearID: y.ID, PersonUserID: it.item.PersonUserID, Category: it.item.Category, Description: it.item.Description,
			Amount: it.item.Amount, DeductibleShare: share, PaidOn: it.item.PaidOn, Status: ItemConfirmed, Origin: "manual"})
	}
	snap.Facts.Wages = h.wages
	snap.Facts.Subscriptions = slices.DeleteFunc(slices.Clone(h.subs), func(s SubscriptionTax) bool {
		return s.Visibility == scope.Private && s.UserID != snap.Viewer
	})
	for _, gp := range h.purchases {
		if gp.p.Visibility == scope.Private && gp.owner != snap.Viewer {
			continue
		}
		p := gp.p
		p.ID, p.OwnerID = lab.id(gp.key), gp.owner
		p.Members, p.Lines = slices.Clone(p.Members), slices.Clone(p.Lines)
		for i := range p.Members {
			p.Members[i].ID, p.Members[i].PurchaseID, p.Members[i].OwnerID = lab.id(fmt.Sprintf("%s.member-%d", gp.key, i+1)), p.ID, gp.owner
		}
		for i := range p.Lines {
			p.Lines[i].ID, p.Lines[i].PurchaseID, p.Lines[i].OwnerID = lab.id(fmt.Sprintf("%s#%d", gp.key, i+1)), p.ID, gp.owner
		}
		snap.Facts.Purchases = append(snap.Facts.Purchases, p)
	}
	return snap
}

// ---- the Service golden: the demo household through the store and the evaluation ----

// TestGermanTaxGoldenService runs the demo household through the Service on the test database:
// both members evaluate 2025 and 2026 on two days of 2026 (mid-June, before the 2025 filing
// deadline; 20 November, before the §39a date and the voluntary horizon of 2022), and the golden
// keeps what each run changed, the deadlines announced (the year's list and the events), and at
// the end each member's findings, items, sheet, overview and estimate.
func TestGermanTaxGoldenService(t *testing.T) {
	g := newGoldenFiles(t)
	d := dbtest.New(t)
	ctx := context.Background()
	lab := newGoldenLabels()
	anna, boris := goldenSeedHousehold(t, d, lab)
	src := &goldenSources{wages: map[int][]WageSummary{}}
	clk := clock.NewFake(time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC))
	jobs := &recordingInserter{}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	svc := withModules(NewService(d, events.NewOutbox(catalog, jobs, clk), Sources{Wages: src, Capital: src, Subscriptions: src},
		clk, discard)).WithPurchases(PurchaseOptions{Jobs: jobs})
	for _, y := range goldenYears {
		h := goldenDemoHousehold(y, 2, lab)
		src.wages[y] = h.wages
		src.subs = append(src.subs, h.subs...)
		if _, err := svc.UpdateYear(ctx, anna, y, YearPatch{Assessment: &h.assessment}); err != nil {
			t.Fatal(err)
		}
		for _, p := range h.persons {
			if _, err := svc.UpdatePerson(ctx, anna, y, p.user, p.patch); err != nil {
				t.Fatal(err)
			}
		}
		for _, it := range h.items {
			if _, err := svc.CreateItem(ctx, map[uuid.UUID]scope.Scope{anna.UserID: anna, boris.UserID: boris}[it.owner], y, it.item); err != nil {
				t.Fatal(err)
			}
		}
		for _, gp := range h.purchases {
			goldenSeedPurchase(t, d, map[uuid.UUID]scope.Scope{anna.UserID: anna, boris.UserID: boris}[gp.owner], gp, lab)
		}
	}
	who := []struct {
		name string
		sc   scope.Scope
	}{{"anna", anna}, {"boris", boris}}
	var steps []any
	for _, at := range []time.Time{time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)} {
		clk.Set(at)
		var runs []any
		for _, y := range goldenYears {
			for _, w := range who {
				res, err := svc.Evaluate(ctx, w.sc, y, "system")
				if err != nil {
					t.Fatalf("evaluate %d as %s: %v", y, w.name, err)
				}
				runs = append(runs, map[string]any{"year": y, "as": w.name, "result": lab.canon(res)})
				clk.Advance(time.Minute)
			}
		}
		years, err := svc.ListYears(ctx, anna)
		if err != nil {
			t.Fatal(err)
		}
		announced := map[string]any{}
		for _, y := range years {
			lab.set(y.ID, fmt.Sprintf("year-%d", y.Year))
			announced[fmt.Sprint(y.Year)] = lab.canon(y.Announced)
		}
		upcoming := map[string]any{}
		for _, w := range who {
			upcoming[w.name] = goldenDeadlineEvents(t, d, w.sc)
		}
		steps = append(steps, map[string]any{"at": lab.canon(at), "evaluations": runs, "announced": announced, "deadline_events": upcoming})
	}
	final := map[string]any{}
	for _, y := range goldenYears {
		goldenLabelItems(t, svc, y, lab, anna, boris)
		for _, w := range who {
			final[fmt.Sprintf("%d/%s", y, w.name)] = goldenServiceView(t, svc, w.sc, y, lab)
		}
	}
	g.check("service/demo-household.json", map[string]any{"steps": steps, "final": final})
}

// goldenSeedHousehold is the demo's two members with fixed ids (the first is the owner).
func goldenSeedHousehold(t *testing.T, d *dbtest.DB, lab *goldenLabels) (anna, boris scope.Scope) {
	t.Helper()
	hh := lab.id("household")
	anna = scope.Scope{UserID: lab.id("anna"), HouseholdID: hh}
	boris = scope.Scope{UserID: lab.id("boris"), HouseholdID: hh}
	err := d.AsSystem(context.Background(), "golden household", func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `INSERT INTO households (id, name, country, timezone)
			VALUES ($1, 'Beispiel', 'DE', 'Europe/Berlin')`, hh); err != nil {
			return err
		}
		for _, u := range []struct {
			id          uuid.UUID
			email, name string
			role        string
		}{{anna.UserID, "anna@example.test", "Anna Beispiel", "owner"}, {boris.UserID, "boris@example.test", "Boris Beispiel", "member"}} {
			if _, err := tx.Exec(context.Background(), `INSERT INTO users (id, household_id, email, display_name, role, locale)
				VALUES ($1, $2, $3, $4, $5, 'en')`, u.id, hh, u.email, u.name, u.role); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Their persons and marriage, as identity's start and the members leave them (a tax year is written
	// with its unit since the contract release, T10).
	for _, p := range []struct {
		s    scope.Scope
		id   uuid.UUID
		name string
	}{{anna, lab.id("anna-person"), "Anna Beispiel"}, {boris, lab.id("boris-person"), "Boris Beispiel"}} {
		if err := d.InScope(context.Background(), p.s, func(tx pgx.Tx) error {
			_, err := tx.Exec(context.Background(), `INSERT INTO household_persons (id, owner_id, household_id, user_id, kind, display_name)
				VALUES ($1, $2, $3, $2, 'adult', $4)`, p.id, p.s.UserID, p.s.HouseholdID, p.name)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.InScope(context.Background(), anna, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO household_relationships (id, owner_id, household_id, person_a, person_b,
			kind, source, confirmed_at, confirmed_by) VALUES ($1, $2, $3, $4, $5, 'married', 'user', now(), $2)`,
			lab.id("marriage"), anna.UserID, hh, lab.id("anna-person"), lab.id("boris-person"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return anna, boris
}

// goldenSeedPurchase writes a register purchase as the refresh and the classifier leave it.
func goldenSeedPurchase(t *testing.T, d *dbtest.DB, s scope.Scope, gp goldenPurchase, lab *goldenLabels) {
	t.Helper()
	ctx := context.Background()
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		id, err := purStore.InsertPurchase(ctx, tx, s, gp.p)
		if err != nil {
			return err
		}
		lab.set(id, gp.key)
		if err := purStore.ReplacePurchaseMembers(ctx, tx, s, id, gp.p.Members); err != nil {
			return err
		}
		for i, l := range gp.p.Lines {
			l.PurchaseID = id
			lid, err := purStore.UpsertPurchaseLine(ctx, tx, s, l)
			if err != nil {
				return err
			}
			lab.set(lid, fmt.Sprintf("%s#%d", gp.key, i+1))
			if _, err := purStore.SetLineClass(ctx, tx, lid, l.Class); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("purchase %s: %v", gp.key, err)
	}
}

// goldenSources answers wages and subscriptions as the providers do under RLS: the caller's own
// records and the household's.
type goldenSources struct {
	wages map[int][]WageSummary
	subs  []SubscriptionTax
}

func (g *goldenSources) AnnualWages(_ context.Context, s scope.Scope, year int) ([]WageSummary, error) {
	var out []WageSummary
	for _, w := range g.wages[year] {
		if visibleTo(s, w.UserID, w.Visibility) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (g *goldenSources) CapitalIncome(context.Context, scope.Scope, int) ([]BrokerYear, error) {
	return nil, nil
}

func (g *goldenSources) TaxSubscriptions(_ context.Context, s scope.Scope, year int) ([]SubscriptionTax, error) {
	var out []SubscriptionTax
	for _, x := range g.subs {
		if visibleTo(s, x.UserID, x.Visibility) && x.LastPaid != nil && x.LastPaid.Year() == year {
			out = append(out, x)
		}
	}
	return out, nil
}

// goldenDeadlineEvents are the tax.deadline_upcoming events the member sees, in publication order.
func goldenDeadlineEvents(t *testing.T, d *dbtest.DB, s scope.Scope) []any {
	t.Helper()
	var out []any
	if err := d.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT visibility, payload::text FROM events WHERE kind = $1 ORDER BY id`,
			KindDeadlineUpcoming)
		if err != nil {
			return err
		}
		evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (map[string]any, error) {
			var vis, raw string
			if err := r.Scan(&vis, &raw); err != nil {
				return nil, err
			}
			m := map[string]any{}
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return nil, err
			}
			m["visibility"] = vis
			return m, nil
		})
		for _, e := range evs {
			out = append(out, e)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// goldenServiceView is a member's view of a year after the evaluations: findings (every status), items,
// the sheet, the overview's chosen variant and deadlines, and the estimate tool on the stored year.
func goldenServiceView(t *testing.T, svc *Service, s scope.Scope, y int, lab *goldenLabels) any {
	t.Helper()
	ctx := context.Background()
	items, err := svc.Items(ctx, s, y)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(goldenItemSortKey(a, lab), goldenItemSortKey(b, lab)) })
	findings, _, err := svc.Findings(ctx, s, y, true)
	if err != nil {
		t.Fatal(err)
	}
	ov, err := svc.Overview(ctx, s, y)
	if err != nil {
		t.Fatal(err)
	}
	est, err := estimate(ctx, svc, s, ScenarioInput{Year: y, BaseOnCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"items":     lab.items(items),
		"findings":  lab.findings(findings),
		"sheet":     lab.sheet(ov.Sheet),
		"chosen":    string(ov.Chosen.Kind),
		"total":     lab.canon(ov.Chosen.Total),
		"refund":    lab.canon(ov.Chosen.Refund),
		"deadlines": lab.canon(ov.Deadlines),
		"estimate":  lab.canon(est),
	}
}

// goldenLabelItems names a year's items by what they are, the same in every member's view.
func goldenLabelItems(t *testing.T, svc *Service, y int, lab *goldenLabels, members ...scope.Scope) {
	t.Helper()
	seen := map[uuid.UUID]Item{}
	for _, s := range members {
		items, err := svc.Items(context.Background(), s, y)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			seen[it.ID] = it
		}
	}
	all := slices.Collect(maps.Values(seen))
	slices.SortFunc(all, func(a, b Item) int { return strings.Compare(goldenItemSortKey(a, lab), goldenItemSortKey(b, lab)) })
	for i, it := range all {
		lab.set(it.ID, fmt.Sprintf("%d/item-%d", y, i+1))
	}
}

func goldenItemSortKey(it Item, lab *goldenLabels) string {
	return strings.Join([]string{taxtest.LocalOrigin(goldenNamespace, it.Origin), lab.text(it.OriginKey), string(it.Category),
		it.Description, it.Amount.String(), string(it.Visibility), lab.of(it.OwnerID)}, "\x00")
}

// ---- canonical JSON ----

var (
	goldenDecimalType = reflect.TypeFor[decimal.Decimal]()
	goldenTimeType    = reflect.TypeFor[time.Time]()
	goldenUUIDType    = reflect.TypeFor[uuid.UUID]()
	goldenParamsType  = reflect.TypeFor[Params]()
	goldenUUIDPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	// goldenNS derives the golden's stable ids from their names.
	goldenNS = uuid.MustParse("6f1c2a5e-2b8e-4c39-9a57-0d3e1f6b7c10")
)

// goldenLabels names the ids of a golden: fixture ids by the name they were made from, ids the
// database made by what they belong to, any other id by its order of appearance.
type goldenLabels struct {
	names   map[uuid.UUID]string
	unknown map[uuid.UUID]string
}

func newGoldenLabels() *goldenLabels {
	return &goldenLabels{names: map[uuid.UUID]string{}, unknown: map[uuid.UUID]string{}}
}

// id is the stable id of a name.
func (l *goldenLabels) id(name string) uuid.UUID {
	id := uuid.NewSHA1(goldenNS, []byte(name))
	l.names[id] = name
	return id
}

func (l *goldenLabels) set(id uuid.UUID, name string) { l.names[id] = name }

func (l *goldenLabels) of(id uuid.UUID) string {
	if id == uuid.Nil {
		return "nil" // the pure fixtures' viewer
	}
	if n, ok := l.names[id]; ok {
		return n
	}
	if n, ok := l.unknown[id]; ok {
		return n
	}
	n := fmt.Sprintf("uuid#%d", len(l.unknown)+1)
	l.unknown[id] = n
	return n
}

// text is s with the ids in it labelled.
func (l *goldenLabels) text(s string) string {
	return goldenUUIDPattern.ReplaceAllStringFunc(s, func(m string) string {
		id, err := uuid.Parse(m)
		if err != nil {
			return m
		}
		return l.of(id)
	})
}

// canon turns v into JSON values: exported fields by name with zero values left out (so a field
// added with its zero value changes nothing), decimals as their exact text, days as YYYY-MM-DD,
// ids and the ids inside strings as labels. A value behind a pointer or in a list keeps its zero.
func (l *goldenLabels) canon(v any) any { return l.value(reflect.ValueOf(v), true) }

func (l *goldenLabels) value(v reflect.Value, keep bool) any {
	if !v.IsValid() {
		return nil
	}
	switch v.Type() {
	case goldenDecimalType:
		d := v.Interface().(decimal.Decimal)
		if d.IsZero() && !keep {
			return nil
		}
		return d.String()
	case goldenTimeType:
		t := v.Interface().(time.Time)
		if t.IsZero() {
			return nil
		}
		if t = t.UTC(); t.Equal(t.Truncate(24 * time.Hour)) {
			return t.Format(time.DateOnly)
		}
		return t.Format(time.RFC3339Nano)
	case goldenUUIDType:
		id := v.Interface().(uuid.UUID)
		if id == uuid.Nil && !keep {
			return nil
		}
		return l.of(id)
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return l.value(v.Elem(), true)
	case reflect.Struct:
		out := map[string]any{}
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				if x := l.value(v.Field(i), false); x != nil {
					out[f.Name] = x
				}
			}
		}
		if len(out) == 0 && !keep {
			return nil
		}
		return out
	case reflect.Slice, reflect.Array:
		out := make([]any, v.Len())
		empty := true
		for i := range v.Len() {
			out[i] = l.value(v.Index(i), true)
			empty = empty && goldenZeroJSON(out[i])
		}
		if empty && !keep {
			return nil
		}
		return out
	case reflect.Map:
		if v.Len() == 0 && !keep {
			return nil
		}
		out := map[string]any{}
		for it := v.MapRange(); it.Next(); {
			out[fmt.Sprint(l.value(it.Key(), true))] = l.value(it.Value(), true)
		}
		return out
	case reflect.String:
		if v.String() == "" && !keep {
			return nil
		}
		return l.text(v.String())
	case reflect.Bool:
		if !v.Bool() && !keep {
			return nil
		}
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.Int() == 0 && !keep {
			return nil
		}
		return v.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if v.Uint() == 0 && !keep {
			return nil
		}
		return v.Uint()
	case reflect.Float32, reflect.Float64:
		if v.Float() == 0 && !keep {
			return nil
		}
		return v.Float()
	}
	panic(fmt.Sprintf("golden: cannot encode %s", v.Type()))
}

// goldenZeroJSON reports an encoded zero: an array of all-zero values is left out like a zero field.
func goldenZeroJSON(x any) bool {
	switch x := x.(type) {
	case nil:
		return true
	case string:
		return x == "" || x == "0"
	case bool:
		return !x
	case int64:
		return x == 0
	case uint64:
		return x == 0
	case float64:
		return x == 0
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}

// drafts are an evaluation's drafts with their rule ids local, sorted by rule, key and variant
// (Evaluate's order is the rules' order, which the golden does not pin).
func (l *goldenLabels) drafts(ds []Draft) []any {
	docs := make([]goldenSortedDoc, 0, len(ds))
	for _, d := range ds {
		d.RuleID = taxtest.LocalRuleID(goldenNamespace, d.RuleID)
		person := ""
		if d.Person != nil {
			person = l.of(*d.Person)
		}
		docs = append(docs, l.sorted(l.canon(d), d.RuleID, l.text(d.Key), d.Variant, person, fmt.Sprint(d.Private)))
	}
	return goldenSortDocs(docs)
}

// findings are stored findings without their row ids, timestamps and rules version (params.json
// has it), rule ids local, sorted like drafts.
func (l *goldenLabels) findings(fs []Finding) []any {
	docs := make([]goldenSortedDoc, 0, len(fs))
	for _, f := range fs {
		f.ID, f.YearID, f.FirstSeenAt, f.LastSeenAt, f.RuleVersion = uuid.Nil, uuid.Nil, time.Time{}, time.Time{}, ""
		f.RuleID = taxtest.LocalRuleID(goldenNamespace, f.RuleID)
		docs = append(docs, l.sorted(l.canon(f), f.RuleID, l.text(f.Key), f.Variant, string(f.Visibility), l.of(f.OwnerID)))
	}
	return goldenSortDocs(docs)
}

type goldenSortedDoc struct {
	key string
	doc any
}

// sorted keys doc by the given fields and then its whole rendering.
func (l *goldenLabels) sorted(doc any, fields ...string) goldenSortedDoc {
	b, _ := json.Marshal(doc)
	return goldenSortedDoc{key: strings.Join(append(fields, string(b)), "\x00"), doc: doc}
}

func goldenSortDocs(docs []goldenSortedDoc) []any {
	slices.SortFunc(docs, func(a, b goldenSortedDoc) int { return strings.Compare(a.key, b.key) })
	out := make([]any, len(docs))
	for i, d := range docs {
		out[i] = d.doc
	}
	return out
}

// items are stored items without row ids and timestamps, origins with local rule ids.
func (l *goldenLabels) items(its []Item) []any {
	out := make([]any, 0, len(its))
	for _, it := range its {
		it.ID, it.YearID, it.HouseholdID, it.CreatedAt, it.UpdatedAt = uuid.Nil, uuid.Nil, uuid.Nil, time.Time{}, time.Time{}
		it.Origin = taxtest.LocalOrigin(goldenNamespace, it.Origin)
		it.Evidence = slices.Clone(it.Evidence)
		for i := range it.Evidence {
			it.Evidence[i].ID = uuid.Nil
		}
		// The store lists an item's evidence by row id, which is random.
		slices.SortFunc(it.Evidence, func(a, b EvidenceLink) int {
			return strings.Compare(a.Kind+"\x00"+l.of(a.ToID)+"\x00"+a.Role, b.Kind+"\x00"+l.of(b.ToID)+"\x00"+b.Role)
		})
		out = append(out, l.canon(it))
	}
	return out
}

// sheet is the filling sheet without the fields' labels (the year's params.json has them).
func (l *goldenLabels) sheet(s Sheet) any {
	m := l.canon(s).(map[string]any)
	if lines, ok := m["Lines"].([]any); ok {
		for _, x := range lines {
			delete(x.(map[string]any), "Label")
		}
	}
	return m
}

// ---- golden files ----

type goldenFiles struct {
	t       *testing.T
	written map[string]bool
}

func newGoldenFiles(t *testing.T) *goldenFiles {
	return &goldenFiles{t: t, written: map[string]bool{}}
}

func goldenJSON(doc any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(doc)
	return b.Bytes(), err
}

// check compares doc with the golden file rel (or writes it with -update-tax-golden).
func (g *goldenFiles) check(rel string, doc any) {
	g.t.Helper()
	g.written[rel] = true
	got, err := goldenJSON(doc)
	if err != nil {
		g.t.Fatalf("%s: %v", rel, err)
	}
	path := filepath.Join(goldenDir, filepath.FromSlash(rel))
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			g.t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			g.t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		g.t.Fatalf("%s: %v (go test ./internal/tax -run TestGermanTax -update-tax-golden writes it)", path, err)
	}
	if !bytes.Equal(want, got) {
		g.t.Errorf("%s: today's German tax system differs from the golden (an intended change: -update-tax-golden, "+
			"and the diff is part of the review):\n%s", path, goldenLineDiff(want, got))
	}
}

// orphans reports (or, with -update-tax-golden, removes) golden files no scenario wrote, outside the
// directories other tests own.
func (g *goldenFiles) orphans(skip ...string) {
	g.t.Helper()
	err := filepath.WalkDir(goldenDir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, goldenDir+string(filepath.Separator)))
		if g.written[rel] || slices.ContainsFunc(skip, func(s string) bool { return strings.HasPrefix(rel, s+"/") }) {
			return nil
		}
		if *updateGolden {
			return os.Remove(path)
		}
		g.t.Errorf("%s: no scenario writes it (a removed case?); -update-tax-golden removes it", path)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		g.t.Fatal(err)
	}
}

// goldenLineDiff shows where two renderings part: the first differing lines with some context, and
// how many lines differ.
func goldenLineDiff(want, got []byte) string {
	a, b := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
	first := 0
	for first < len(a) && first < len(b) && a[first] == b[first] {
		first++
	}
	n := 0
	for i := range max(len(a), len(b)) {
		if i >= len(a) || i >= len(b) || a[i] != b[i] {
			n++
		}
	}
	var s strings.Builder
	fmt.Fprintf(&s, "first difference at line %d (%d lines differ by position):\n", first+1, n)
	for i := max(0, first-3); i < min(len(a), first+8); i++ {
		fmt.Fprintf(&s, "- %s\n", a[i])
	}
	for i := max(0, first-3); i < min(len(b), first+8); i++ {
		fmt.Fprintf(&s, "+ %s\n", b[i])
	}
	return s.String()
}
