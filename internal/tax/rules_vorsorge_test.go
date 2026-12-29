package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// payslipWages is a year still on payslips: months 1..len(rv) with the given employee GRV each
// (synthetic figures), the gross a flat monthly wage.
func payslipWages(user uuid.UUID, monthly string, rv ...string) WageSummary {
	w := WageSummary{UserID: user, Employer: "Beispiel GmbH", Visibility: scope.Household,
		Evidence: []EvidenceKey{{Kind: "payslip", ID: uuid.New()}}}
	for i, v := range rv {
		m := i + 1
		w.PayslipMonths = append(w.PayslipMonths, m)
		w.Gross = w.Gross.Add(dec(monthly))
		w.RVByMonth[m] = dec(v)
		w.RVEmployee = w.RVEmployee.Add(dec(v))
		w.RVEmployerEstimate = w.RVEmployerEstimate.Add(dec(v))
	}
	return w
}

func repeat(v string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func single(s Snapshot) Snapshot {
	s.Persons = s.Persons[:1]
	return s
}

// The bug: payslip months carried only the employee's GRV (line 22a is certificate-only), so R030
// counted half the contributions, and the months to December were missing. 6,000 € a month in
// 2026, payslips Jan–Oct: 558 € employee share a month → 12 × 558 × 2 = 13,392 € for the year.
func TestR030SingleCountsEmployerShareAndYearEnd(t *testing.T) {
	s := single(withWages(snapshot(2026), payslipWages(ownerID, "6000", repeat("558", 10)...)))
	c := NewRuleContext(s)
	if pi := c.Input.Persons[0]; !pi.RVEmployer.Equal(dec("5580")) {
		t.Fatalf("employer share of payslip months %s, want 5580", pi.RVEmployer)
	}
	g := c.grvYear(0)
	if g.Projected != 2 || !g.Regular.Equal(dec("558")) || !g.Total().Equal(dec("13392")) || g.Capped {
		t.Fatalf("%+v", g)
	}
	ds := ruleRuerup(c)
	if len(ds) != 1 || ds[0].Params["room_eur"] != "17434.00" || ds[0].Params["grv_eur"] != "13392.00" ||
		ds[0].Params["cap_eur"] != "30826.00" || ds[0].Effect == nil {
		t.Fatalf("%+v", ds)
	}
	if full, _ := decimal.NewFromString(ds[0].Params["full_effect_eur"]); !full.GreaterThan(*ds[0].Effect) {
		t.Errorf("full effect %s ≤ per 1000 %s", full, ds[0].Effect)
	}
	if ruleJointRuerup(c) != nil {
		t.Error("R130 for a single person")
	}
	// A past year is not projected: what the sources say.
	s.Today = time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	if g := NewRuleContext(s).grvYear(0); g.Projected != 0 || !g.Total().Equal(dec("11160")) {
		t.Errorf("past year %+v", g)
	}
}

// Joint: one Höchstbetrag of 2 × 30,826 for the couple; a spouse without own GRV brings the whole
// share, so the room is 61,652 − 13,392 = 48,260, not the owner's 17,434.
func TestR130JointWithNonContributingSpouse(t *testing.T) {
	s := withWages(snapshot(2026), payslipWages(ownerID, "6000", repeat("558", 10)...))
	c := NewRuleContext(s)
	if !c.assessedJointly() || ruleRuerup(c) != nil {
		t.Fatal("joint couple must get R130, not R030")
	}
	ds := ruleJointRuerup(c)
	if len(ds) != 1 {
		t.Fatalf("%+v", ds)
	}
	p := ds[0].Params
	if p["room_eur"] != "48260.00" || p["cap_eur"] != "61652.00" || p["grv_eur"] != "13392.00" ||
		p["split_a_eur"] != "17434.00" || p["split_b_eur"] != "30826.00" || p["grv_b_eur"] != "0.00" || ds[0].Person != nil {
		t.Fatalf("%v", p)
	}
	// The calculation pools as well: a Rürup payment above the owner's own cap still counts jointly.
	in := c.Input.Clone()
	in.Persons[0].Ruerup = dec("40000")
	r := Compute(c.Params, in)
	if got := r.Joint.Altersvorsorge.Deductible; !got.Equal(dec("45580")) {
		t.Errorf("joint deductible %s, want min(11,160 + 40,000, 61,652) − 5,580 = 45,580", got)
	}
	if got := r.Separate.Altersvorsorge.Deductible; !got.Equal(dec("25246")) {
		t.Errorf("separate deductible %s, want 30,826 − 5,580 = 25,246", got)
	} // A year already over: the room can no longer be paid (§11 Abs. 2 EStG).
	s.Today = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	if ds := ruleJointRuerup(NewRuleContext(s)); ds != nil {
		t.Errorf("R130 for a past year: %+v", ds)
	}
}

// Joint, both paying GRV: 61,652 − 13,392 − 8,928 = 39,332; with 20,000 € Rürup already paid by
// the owner (beyond the own room) the pool still has 19,332, all suggested to the spouse.
func TestR130JointBothContributing(t *testing.T) {
	s := withWages(snapshot(2026), payslipWages(ownerID, "6000", repeat("558", 10)...),
		payslipWages(spouseID, "4000", repeat("372", 10)...))
	ds := run(ruleJointRuerup, s)
	if len(ds) != 1 || ds[0].Params["room_eur"] != "39332.00" || ds[0].Params["split_a_eur"] != "17434.00" ||
		ds[0].Params["split_b_eur"] != "21898.00" || ds[0].Params["grv_b_eur"] != "8928.00" {
		t.Fatalf("%+v", ds)
	}
	s.Items = append(s.Items, Item{ID: uuid.New(), Category: CatRuerup, Amount: dec("20000"), DeductibleShare: decimal.NewFromInt(1),
		Status: ItemConfirmed, PersonUserID: uid(ownerID), Visibility: scope.Household})
	ds = run(ruleJointRuerup, s)
	if len(ds) != 1 || ds[0].Params["room_eur"] != "19332.00" || ds[0].Params["ruerup_eur"] != "20000.00" ||
		ds[0].Params["split_a_eur"] != "0.00" || ds[0].Params["split_b_eur"] != "19332.00" {
		t.Fatalf("%+v", ds)
	}
	// Separately each keeps the own cap: only the spouse has room.
	s.Year.Assessment = ChoiceSeparate
	ds = run(ruleRuerup, s)
	if len(ds) != 1 || *ds[0].Person != spouseID || ds[0].Params["room_eur"] != "21898.00" || run(ruleJointRuerup, s) != nil {
		t.Fatalf("%+v", ds)
	}
}

// RSU months: the payroll applies the pro-rata annual BBG to a one-off payment, so the month's GRV
// is a spike; the projection takes the ordinary month (lower median), and once the annual BBG RV
// (101,400 € × 9.3 % = 9,430.20 € employee share in 2026) is reached later months add nothing.
func TestGRVProjectionRSUAndBBG(t *testing.T) {
	// 7,000 € a month, RSU in March and September: 651 ordinary, 1,055.55 and 1,460.10 in the RSU months.
	rv := repeat("651", 10)
	rv[2], rv[8] = "1055.55", "1460.10"
	g := NewRuleContext(single(withWages(snapshot(2026), payslipWages(ownerID, "7000", rv...)))).grvYear(0)
	if !g.Regular.Equal(dec("651")) || !g.Employee.Equal(dec("9025.65")) || !g.Total().Equal(dec("18051.30")) || g.Capped {
		t.Errorf("rsu %+v", g)
	}
	// Above the BBG: 785.85 a month (8,450 € monthly BBG × 9.3 %), RSU months add nothing.
	g = NewRuleContext(single(withWages(snapshot(2026), payslipWages(ownerID, "12000", repeat("785.85", 10)...)))).grvYear(0)
	if !g.Employee.Equal(dec("9430.20")) || !g.Total().Equal(dec("18860.40")) || !g.Capped {
		t.Errorf("above BBG %+v", g)
	}
	ds := run(ruleRuerup, single(withWages(snapshot(2026), payslipWages(ownerID, "12000", repeat("785.85", 10)...))))
	if len(ds) != 1 || ds[0].Params["room_eur"] != "11965.60" {
		t.Errorf("room above BBG %+v", ds)
	}
	// The BBG already reached in October (a big RSU and a catch-up): November and December add nothing,
	// and a payslip month above a twelfth of the cap does not count as ordinary.
	rv = repeat("700", 10)
	rv[9] = "3130.20"
	g = NewRuleContext(single(withWages(snapshot(2026), payslipWages(ownerID, "9000", rv...)))).grvYear(0)
	if !g.Employee.Equal(dec("9430.20")) || !g.Capped {
		t.Errorf("reached %+v", g)
	}
	g = NewRuleContext(single(withWages(snapshot(2026), payslipWages(ownerID, "15000", repeat("850", 10)...)))).grvYear(0)
	if !g.Regular.Equal(dec("785.85")) || !g.Employee.Equal(dec("9430.20")) {
		t.Errorf("misread month %+v", g)
	}
}

// The tools show the same room: estimate_tax (joint: one figure, split per person) and the variant pool.
func TestToolRuerupRoomJoint(t *testing.T) {
	s := withWages(snapshot(2026), payslipWages(ownerID, "6000", repeat("558", 10)...))
	r := toolRuerupRoom(NewRuleContext(s), displayNames(s.Persons))
	if r == nil || r.Assessment != "joint" || r.Room != "48260.00" || len(r.Persons) != 2 || r.Persons[0].Person != "Vera" ||
		r.Persons[0].ProjectedMonths != 2 || r.Persons[1].Suggested != "30826.00" {
		t.Fatalf("%+v", r)
	}
	v := toolVariant(*NewRuleContext(s).Result.Joint)
	if v.AltersvorsorgeCap != "61652.00" || v.RuerupRoom != "50492.00" { // paid so far: 61,652 − 11,160
		t.Errorf("%+v", v)
	}
}

func TestBasisrenteDeadline(t *testing.T) {
	var due time.Time
	for _, d := range MoreDeadlines(2028) {
		if d.Kind == DeadlineBasisrente {
			due = d.Due
		}
	}
	if date(due) != "2028-12-31" { // a Sunday: a payment date does not move
		t.Fatalf("due %s", date(due))
	}
	w := basisrenteWindow(2026)
	dec31 := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if dec31.Sub(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) > w || dec31.Sub(time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)) <= w {
		t.Errorf("window %s is not Q4", w)
	}
	shared, private := basisrenteRooms([]Draft{
		{RuleID: "R030", Params: map[string]string{"room_eur": "1000.00", "full_effect_eur": "420.00"}},
		{RuleID: "R030", Private: true, Params: map[string]string{"room_eur": "500.00", "full_effect_eur": "200.00"}},
		{RuleID: "R130", Params: map[string]string{"room_eur": "2000.00", "full_effect_eur": "800.00"}},
		{RuleID: "R035", Params: map[string]string{"room_eur": "9999"}},
	})
	if !shared.Room.Equal(dec("3000")) || !shared.Effect.Equal(dec("1220")) || shared.Rule != "R030" ||
		!private.Room.Equal(dec("500")) || private.Rule != "R030" {
		t.Errorf("shared %+v private %+v", shared, private)
	}
}

// DB: in Q4 of the running year a shared room is announced once with its room and effect.
func TestAnnounceBasisrente(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.src.wages = []WageSummary{payslipWages(f.hh.A.UserID, "6000", repeat("558", 10)...)}
	for range 2 {
		if _, err := f.svc.Evaluate(ctx, f.hh.A, 2026, "system"); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	for _, x := range announcements(t, f, f.hh.B) {
		if x.Kind == string(DeadlineBasisrente) {
			n++
			if x.Due != "2026-12-31" || x.Year != 2026 || x.vis != "household" {
				t.Errorf("%+v", x)
			}
		}
	}
	if n != 1 {
		t.Errorf("basisrente announced %d times", n)
	}
	fs, _, err := f.svc.Findings(ctx, f.hh.A, 2026, false)
	if err != nil {
		t.Fatal(err)
	}
	var r130 bool
	for _, x := range fs {
		r130 = r130 || (x.RuleID == "R130" && x.Params["room_eur"] != "")
	}
	if !r130 {
		t.Errorf("no R130 finding: %v", rules(fs))
	}
}
