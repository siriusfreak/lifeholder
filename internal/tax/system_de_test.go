package tax

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// seamSnapshots are German snapshots the seam tests run over: a couple and a single, each year,
// with wages, office days, capital income, a confirmed and a suggested item.
func seamSnapshots() map[string]Snapshot {
	out := map[string]Snapshot{}
	for _, y := range SupportedYears() {
		s := snapshot(y)
		s.Facts.Wages = []WageSummary{employee(ownerID, "72000", scope.Household), employee(spouseID, "31000", scope.Household)}
		s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: 120, HomeofficeDays: 90, CommuteKm: dec("23"),
			Visibility: scope.Household}}
		s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "X", Income: dec("2400"), KapESt: dec("350"),
			Soli: dec("19.25"), Visibility: scope.Household}}
		p := ownerID
		s.Items = []Item{
			{ID: uuid.New(), PersonUserID: &p, Category: CatArbeitsmittel, Description: "Laptop", Amount: dec("640"),
				DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Origin: "manual", Visibility: scope.Household},
			{ID: uuid.New(), Category: CatSpende, Description: "Spende", Amount: dec("300"), DeductibleShare: decimal.NewFromInt(1),
				Status: ItemSuggested, Origin: "rule:R032", Visibility: scope.Household},
		}
		out[strconv.Itoa(y)+"/couple"] = s
		single := s
		single.Persons, single.Facts.Wages = s.Persons[:1], s.Facts.Wages[:1]
		out[strconv.Itoa(y)+"/single"] = single
	}
	return out
}

func TestDESystemYears(t *testing.T) {
	sys := deSystem{}
	if sys.Jurisdiction() != "DE" || !taxsys.ValidJurisdiction(sys.Jurisdiction()) {
		t.Fatalf("jurisdiction %q", sys.Jurisdiction())
	}
	var years []int
	for _, yp := range sys.Years() {
		years = append(years, yp.Year)
		p, _ := ParamsFor(yp.Year)
		if yp.Version != "de-"+ParamsVersion || len(yp.Version) > 40 || yp.State != taxsys.ParamsFinal {
			t.Errorf("%d: version %q, state %q", yp.Year, yp.Version, yp.State)
		}
		list := p.List()
		if len(yp.List) != len(list) {
			t.Fatalf("%d: %d params, want %d", yp.Year, len(yp.List), len(list))
		}
		for i, np := range list {
			got := yp.List[i]
			if got.Key != np.Key || !got.Value.Equal(np.Value) || got.Unit != np.Unit || got.Source.Label != np.Source.Label ||
				got.Source.URL != np.Source.URL || got.Source.Verified != np.Source.Verified {
				t.Errorf("%d %s: %+v, want %+v", yp.Year, np.Key, got, np)
			}
		}
	}
	if !slices.Equal(years, SupportedYears()) {
		t.Errorf("years %v, want %v", years, SupportedYears())
	}
	// The years are a copy: a caller cannot change the next caller's list.
	sys.Years()[0].Version = "x"
	if sys.Years()[0].Version != deParamsVersion {
		t.Error("Years shares its slice")
	}
}

// TestDESystemEvaluateIsTheRules: Evaluate gives exactly the drafts of the rules over the same
// snapshot, the calculation's variants and the sheet's lines, and no more.
func TestDESystemEvaluateIsTheRules(t *testing.T) {
	for name, s := range seamSnapshots() {
		ev, err := deSystem{}.Evaluate(context.Background(), sysSnapshot(s))
		if err != nil {
			t.Fatal(err)
		}
		rc := NewRuleContext(s)
		want := Evaluate(rc)
		if got := draftsFromSys(ev.Drafts); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: drafts differ from the rules'", name)
		}
		if !reflect.DeepEqual(ev.Result.(deResult).r, rc.Result) {
			t.Errorf("%s: result differs from Compute", name)
		}
		// Every sheet line is in the section of its Anlage and person (the Hauptvordruck is the
		// household's), in the sheet's order.
		sheet := BuildSheet(NewRuleContext(s), nil)
		if lines := countLines(ev.Worksheet); lines != len(sheet.Lines) {
			t.Errorf("%s: worksheet has %d lines, the sheet %d", name, lines, len(sheet.Lines))
		}
		for _, sec := range ev.Worksheet.Sections {
			if sec.Ref == string(FormMain) && sec.Person != nil {
				t.Errorf("%s: the Hauptvordruck is per person", name)
			}
			var want []SheetLine
			for _, l := range sheet.Lines {
				if string(l.Form) == sec.Ref && (l.Form == FormMain || samePerson(l.Person, sec.Person)) {
					want = append(want, l)
				}
			}
			if len(want) != len(sec.Lines) {
				t.Fatalf("%s %s: %d lines, the sheet %d", name, sec.Ref, len(sec.Lines), len(want))
			}
			for i, l := range sec.Lines {
				w := want[i]
				if l.Key != w.Field || l.Ref != w.Kz || l.RefVerified != w.KzVerified || l.Label != w.Label || l.Value != w.Value ||
					l.Unit != w.Unit || l.Required != w.Required || !samePerson(l.Person, w.Person) || len(l.Sources) != len(w.Sources) {
					t.Errorf("%s %s: line %+v from %+v", name, sec.Ref, l, w)
				}
			}
		}
	}
	if _, err := (deSystem{}).Evaluate(context.Background(), taxsys.Snapshot{Native: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a foreign snapshot = %v", err)
	}
}

func countLines(ws taxsys.Worksheet) int {
	n := 0
	for _, s := range ws.Sections {
		n += len(s.Lines)
	}
	return n
}

// TestDraftsRoundTrip: the generic drafts carry every field of the German ones.
func TestDraftsRoundTrip(t *testing.T) {
	var all []Draft
	for _, s := range seamSnapshots() {
		all = append(all, Evaluate(NewRuleContext(s))...)
	}
	eff, lab, paid, dl := dec("12.5"), dec("80"), today, today.AddDate(0, 1, 0)
	line, asset, ins, p := uuid.New(), uuid.New(), uuid.New(), ownerID
	full := Draft{RuleID: "R999", Key: "k", Variant: "v", Severity: SevAction, Form: FormKAP, Person: &p, Effect: &eff,
		Deadline: &dl, Params: map[string]string{"a": "b"}, Cites: []Citation{{Kind: "law", Label: "§", URL: "u"}}, Private: true,
		Suggest: []ItemDraft{{Person: &p, Category: CatHandwerker, Description: "d", Amount: dec("100"), PaidOn: &paid,
			OriginKey: "transaction:1", Evidence: []EvidenceRef{{Kind: "transaction", ID: uuid.New(), Role: rolePayment}},
			Private: true, PurchaseLineID: &line, AssetID: &asset, InsuranceID: &ins, Kz: "213", DedupeKey: "x",
			Labour: &lab, Adjustment: true, Status: ItemConfirmed, Sync: true}, {}}}
	// Every field is set, so a field added to Draft or ItemDraft later fails here until the mapping
	// carries it (an unmapped field would be dropped silently on the way to the store).
	for _, v := range []any{full, full.Suggest[0]} {
		rv := reflect.ValueOf(v)
		for i := range rv.NumField() {
			if rv.Field(i).IsZero() {
				t.Errorf("%s.%s is not set in the round-trip draft", rv.Type().Name(), rv.Type().Field(i).Name)
			}
		}
	}
	all = append(all, full, Draft{})
	if len(all) < 10 {
		t.Fatalf("only %d drafts to round-trip", len(all))
	}
	if got := draftsFromSys(sysDrafts(all)); !reflect.DeepEqual(got, all) {
		t.Error("drafts do not round-trip through taxsys.Draft")
	}
	if draftsFromSys(sysDrafts(nil)) != nil {
		t.Error("nil drafts became non-nil")
	}
}

// TestDEVariantsAndChoice: de:joint (couples) and de:separate with their lines; each variant's
// Choice, written through the German settings codec, chooses that variant again; "auto" chooses
// the cheaper one.
func TestDEVariantsAndChoice(t *testing.T) {
	for name, s := range seamSnapshots() {
		rc := NewRuleContext(s)
		res := deResult{rc.Result}
		vs := res.Variants()
		keys := make([]string, len(vs))
		for i, v := range vs {
			keys[i] = v.Key
		}
		want := []string{"de:separate"}
		if rc.Result.Joint != nil {
			want = []string{"de:joint", "de:separate"}
		}
		if !slices.Equal(keys, want) {
			t.Fatalf("%s: variants %v, want %v", name, keys, want)
		}
		for _, v := range vs {
			gv := rc.Result.Separate
			if v.Key == "de:joint" {
				gv = *rc.Result.Joint
			}
			if !v.Total.Equal(gv.Total) || !v.Refund.Equal(gv.Refund) || !v.Withheld.Equal(gv.Withheld) ||
				!v.MarginalRate.Equal(gv.MarginalRate) || len(v.PerPerson) != len(gv.PerPerson) {
				t.Errorf("%s %s: %+v from %+v", name, v.Key, v, gv)
			}
			est := slices.IndexFunc(v.Lines, func(l taxsys.Line) bool { return l.Key == "de:est" })
			if est < 0 || !v.Lines[est].Amount.Equal(gv.ESt) {
				t.Errorf("%s %s: lines %+v", name, v.Key, v.Lines)
			}
			y := s.Year
			if err := applyDESettings(&y, v.Choice); err != nil {
				t.Fatal(err)
			}
			if got := res.Chosen(deSettings(y)); got.Key != v.Key {
				t.Errorf("%s: adopting %s (%s) chooses %s", name, v.Key, v.Choice, got.Key)
			}
			if string(y.Assessment) != v.Key[len("de:"):] {
				t.Errorf("%s: adopting %s stored assessment %q", name, v.Key, y.Assessment)
			}
		}
		best := sysVariant(rc.Result.Best()).Key
		for _, settings := range []string{`{"assessment":"auto"}`, `{}`, ``, `garbage`, `{"assessment":7}`} {
			if got := res.Chosen(json.RawMessage(settings)); got.Key != best {
				t.Errorf("%s: settings %s choose %s, want the cheaper %s", name, settings, got.Key, best)
			}
		}
	}
}

func TestDESettingsCodec(t *testing.T) {
	y := Year{Assessment: ChoiceSeparate, WithAdvisor: true, Settings: json.RawMessage(`{"other":1}`)}
	if got := string(deSettings(y)); got != `{"assessment":"separate","other":1,"with_advisor":true}` {
		t.Errorf("settings = %s", got)
	}
	if got := string(deSettings(Year{})); got != `{"assessment":"auto","with_advisor":false}` {
		t.Errorf("a new year's settings = %s", got)
	}
	if err := applyDESettings(&y, json.RawMessage(`{"assessment":"joint","with_advisor":false,"new":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if y.Assessment != ChoiceJoint || y.WithAdvisor || string(y.Settings) != `{"new":"x","other":1}` {
		t.Errorf("after the write: %+v %s", y, y.Settings)
	}
	// An empty choice changes nothing; the column keys never reach the settings column.
	before := y
	if err := applyDESettings(&y, nil); err != nil || !reflect.DeepEqual(y, before) {
		t.Errorf("an empty choice: %v, %+v", err, y)
	}
	for _, bad := range []string{`{"assessment":"both"}`, `{"assessment":1}`, `{"with_advisor":"yes"}`, `[1]`} {
		z := y
		if err := applyDESettings(&z, json.RawMessage(bad)); !errors.Is(err, ErrInvalid) || !reflect.DeepEqual(z, y) {
			t.Errorf("%s: %v, %+v", bad, err, z)
		}
	}
}

func TestDEDeadlines(t *testing.T) {
	for _, year := range []int{2024, 2025, 2026, 2027} {
		ds := deSystem{}.Deadlines(year, nil, nil)
		if got := listedDeadlines(ds); !reflect.DeepEqual(got, Deadlines(year)) {
			t.Errorf("%d: listed %+v, want %+v", year, got, Deadlines(year))
		}
		var more []Deadline
		for _, d := range ds {
			if d.Listed {
				continue
			}
			more = append(more, deadlineFromSys(d))
			want := time.Duration(0)
			switch DeadlineKind(d.Kind) {
			case DeadlinePrepayQ1, DeadlinePrepayQ2, DeadlinePrepayQ3, DeadlinePrepayQ4:
				want = prepayWindow
			case DeadlineBasisrente:
				want = basisrenteWindow(year)
			}
			if d.Window != want {
				t.Errorf("%d %s: window %v, want %v", year, d.Kind, d.Window, want)
			}
		}
		if !reflect.DeepEqual(more, MoreDeadlines(year)) {
			t.Errorf("%d: announced-only %+v, want %+v", year, more, MoreDeadlines(year))
		}
	}
}

// TestDEWanted: what an evaluation asks the engine to announce, and how yearPending hands it on.
func TestDEWanted(t *testing.T) {
	room := func(rule string, private bool, r, e string) Draft {
		return Draft{RuleID: rule, Private: private, Params: map[string]string{"room_eur": r, "full_effect_eur": e}}
	}
	run := func(year int, now time.Time, adv, prepaid bool, drafts ...Draft) map[string]string {
		s := Snapshot{Year: Year{Year: year, WithAdvisor: adv, Status: StatusOpen}, Today: now}
		s.Facts.SharedPrepayment = prepaid
		out := map[string]string{}
		for _, p := range yearPending(deSystem{}, s.Year, deWanted(s, drafts), nil) {
			v := ""
			switch {
			case p.Want:
				v = "shared"
			case p.Private:
				v = "private:" + p.Rule
			default:
				continue
			}
			for _, f := range p.Figures {
				v += " " + f.Key + "=" + strconv.FormatInt(f.Value, 10)
			}
			out[p.Key] = v
		}
		return out
	}
	running := time.Date(2026, 10, 2, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name      string
		got, want map[string]string
	}{
		{"a past year without findings", run(2025, running, false, false), map[string]string{"filing": "shared"}},
		{"with an advisor", run(2025, running, true, false), map[string]string{"advisor": "shared"}},
		{"the running year", run(2026, running, false, false), map[string]string{"filing": "shared", "lst_ermaessigung": "shared"}},
		{"a shared prepayment notice", run(2025, running, false, true), map[string]string{"filing": "shared",
			"vz_q1": "shared", "vz_q2": "shared", "vz_q3": "shared", "vz_q4": "shared"}},
		{"R021 shared beats private", run(2025, running, false, false, Draft{RuleID: "R021", Private: true}, Draft{RuleID: "R021"}),
			map[string]string{"filing": "shared", "verlustbesch": "shared"}},
		{"R021 private only", run(2025, running, false, false, Draft{RuleID: "R021", Private: true}),
			map[string]string{"filing": "shared", "verlustbesch": "private:R021"}},
		{"R021 of another variant", run(2025, running, false, false, Draft{RuleID: "R021", Variant: "x"}),
			map[string]string{"filing": "shared"}},
		{"voluntary", run(2025, running, false, false, Draft{RuleID: "R001", Key: "filing", Variant: "voluntary"}),
			map[string]string{"filing": "shared", "voluntary": "shared"}},
		{"Basisrente room of the household", run(2026, running, false, false, room("R030", false, "1200.4", "300.6"),
			room("R130", true, "50", "9")), map[string]string{"filing": "shared", "lst_ermaessigung": "shared",
			"basisrente": "shared room_eur=1200 effect_eur=301"}},
		{"Basisrente room of the viewer only", run(2026, running, false, false, room("R130", true, "800", "210"),
			room("R030", true, "200", "40")), map[string]string{"filing": "shared", "lst_ermaessigung": "shared",
			"basisrente": "private:R130 room_eur=1000 effect_eur=250"}},
		{"Basisrente of a past year", run(2025, running, false, false, room("R030", false, "1200", "300"), room("R130", true, "8", "2")),
			map[string]string{"filing": "shared"}},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
		}
	}
}

// TestDEEstimateIsTheTool: Estimate computes what estimate_tax computes.
func TestDEEstimateIsTheTool(t *testing.T) {
	for name, s := range seamSnapshots() {
		for _, base := range []bool{false, true} {
			in := ScenarioInput{Year: s.Year.Year, BaseOnCurrent: base, Persons: []ScenarioPerson{{Role: "owner",
				ExtraWerbungskosten: 1200, Ruerup: 3000}}, Donations: 250}
			out, err := estimate(context.Background(), t1Uses{s}, scope.Scope{UserID: ownerID}, in)
			if err != nil {
				t.Fatal(err)
			}
			changes, _ := json.Marshal(in)
			r, err := deSystem{}.Estimate(context.Background(), sysSnapshot(s), taxsys.Scenario{Base: base, Changes: changes})
			if err != nil {
				t.Fatal(err)
			}
			vs := r.Variants()
			if len(vs) != len(out.Variants) {
				t.Fatalf("%s base=%v: %d variants, the tool %d", name, base, len(vs), len(out.Variants))
			}
			for i, v := range vs {
				if money(v.Total) != out.Variants[i].Total || v.Key != "de:"+out.Variants[i].Assessment {
					t.Errorf("%s base=%v: %s %s, the tool %+v", name, base, v.Key, v.Total, out.Variants[i])
				}
			}
		}
	}
	s := seamSnapshots()["2026/couple"]
	if _, err := (deSystem{}).Estimate(context.Background(), sysSnapshot(s), taxsys.Scenario{Changes: json.RawMessage(`{`)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a broken scenario = %v", err)
	}
	if _, err := (deSystem{}).Estimate(context.Background(), sysSnapshot(s), taxsys.Scenario{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a scenario without persons = %v", err)
	}
	if _, err := (deSystem{}).Estimate(context.Background(), taxsys.Snapshot{Year: taxsys.Year{Year: 2019}}, taxsys.Scenario{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an unsupported year = %v", err)
	}
	if _, err := (deSystem{}).Estimate(context.Background(), taxsys.Snapshot{Year: taxsys.Year{Year: 2026}}, taxsys.Scenario{Base: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("base without a German snapshot = %v", err)
	}
}

type t1Uses struct{ snap Snapshot }

func (u t1Uses) Overview(context.Context, scope.Scope, int) (Overview, error) { return Overview{}, nil }
func (u t1Uses) Findings(context.Context, scope.Scope, int, bool) ([]Finding, Locale, error) {
	return nil, LocaleEN, nil
}
func (u t1Uses) FindingsFreshness(context.Context, scope.Scope, int) (Year, Freshness, error) {
	return Year{}, Freshness{}, nil
}
func (u t1Uses) Snapshot(context.Context, scope.Scope, int) (Snapshot, error) { return u.snap, nil }

// TestDEPrepayments: the instalments of a year are PrepaymentPlan's, positive when due; a notice
// made known after a quarter's day makes only its increase due, a month after the Bekanntgabe.
func TestDEPrepayments(t *testing.T) {
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	ptr := func(t time.Time) *time.Time { return &t }
	quarters := func(year int, amount string) []taxsys.Instalment {
		var out []taxsys.Instalment
		for _, m := range []time.Month{time.March, time.June, time.September, time.December} {
			out = append(out, taxsys.Instalment{Due: day(year, m, 10), Amount: dec(amount)})
		}
		return out
	}
	first := taxsys.Notice{ID: uuid.New(), Kind: string(NoticePrepayment), TaxYear: 2026, IssuedOn: ptr(day(2026, 1, 20)),
		ServedOn: ptr(day(2026, 1, 23)), Instalments: quarters(2026, "500")}
	// Raised in July: Q1 and Q2 were due at 500; their increase of 2 × 300 is due a month after the
	// Bekanntgabe, Q3 and Q4 at the new amount.
	raised := taxsys.Notice{ID: uuid.New(), Kind: string(NoticePrepayment), TaxYear: 2026, IssuedOn: ptr(day(2026, 7, 1)),
		ServedOn: ptr(day(2026, 7, 6)), Instalments: append(quarters(2026, "800"), quarters(2027, "800")...)}
	got := deSystem{}.Prepayments(2026, []taxsys.Notice{first, raised}, nil)
	type row struct {
		notice uuid.UUID
		due    string
		amount string
	}
	var rows []row
	for _, in := range got {
		if in.Year != 2026 {
			t.Errorf("instalment of %d in the 2026 list", in.Year)
		}
		rows = append(rows, row{in.Notice, in.Due.Format("2006-01-02"), in.Amount.StringFixed(2)})
	}
	want := []row{
		{first.ID, "2026-03-10", "500.00"},
		{first.ID, "2026-06-10", "500.00"},
		{raised.ID, "2026-08-06", "600.00"},
		{raised.ID, "2026-09-10", "800.00"},
		{raised.ID, "2026-12-10", "800.00"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("2026 instalments\n got %v\nwant %v", rows, want)
	}
	if n := len(deSystem{}.Prepayments(2027, []taxsys.Notice{first, raised}, nil)); n != 4 {
		t.Errorf("2027: %d instalments, want 4", n)
	}
	if got := (deSystem{}).Prepayments(2026, nil, nil); got != nil {
		t.Errorf("no notices: %v", got)
	}
}
