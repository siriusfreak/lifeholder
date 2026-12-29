package tax

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// unitHousehold builds a unit input of n logins with persons, in order, and the relationships rels
// make from the persons' ids.
func unitHousehold(n int, rels func(p []uuid.UUID) []taxsys.UnitRelationship) taxsys.UnitInput {
	in := taxsys.UnitInput{Year: 2025}
	ids := make([]uuid.UUID, n)
	for i := range n {
		ids[i] = uuid.New()
		p := taxsys.UnitPerson{ID: ids[i], UserID: uuid.New(), Adult: true}
		in.Persons = append(in.Persons, p)
		in.Taxpayers = append(in.Taxpayers, taxsys.UnitPerson{UserID: p.UserID, Adult: true})
	}
	if rels != nil {
		in.Relationships = rels(ids)
	}
	return in
}

func unitDay(y int, m time.Month, d int) *time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return &t
}

// TestDeriveUnit: the German policy over 1-, 2- and 3-member households (ADR 0006 §4).
func TestDeriveUnit(t *testing.T) {
	rel := func(kind string, from, to *time.Time, pending bool) func([]uuid.UUID) []taxsys.UnitRelationship {
		return func(p []uuid.UUID) []taxsys.UnitRelationship {
			return []taxsys.UnitRelationship{{ID: uuid.New(), PersonA: p[1], PersonB: p[0], Kind: kind, ValidFrom: from, ValidTo: to,
				Pending: pending}}
		}
	}
	for _, tc := range []struct {
		name   string
		in     taxsys.UnitInput
		kind   string
		basis  UnitBasis
		roles  []string
		couple bool
		ask    bool
	}{
		{"one member", unitHousehold(1, nil), UnitSingle, UnitBasisRelationship, []string{UnitRoleTaxpayer}, false, false},
		{"two married", unitHousehold(2, rel(partnerMarried, nil, nil, false)), UnitCouple, UnitBasisRelationship,
			[]string{UnitRoleTaxpayer, UnitRoleSpouse}, true, false},
		{"two registered partners", unitHousehold(2, rel(partnerRegistered, unitDay(2020, 5, 1), nil, false)), UnitCouple,
			UnitBasisRelationship, []string{UnitRoleTaxpayer, UnitRoleSpouse}, true, false},
		{"two, the migrated marriage", unitHousehold(2, rel(partnerMarried, nil, nil, true)), UnitCouple, UnitBasisPending,
			[]string{UnitRoleTaxpayer, UnitRoleSpouse}, true, true},
		{"two married on 31 December", unitHousehold(2, rel(partnerMarried, unitDay(2025, 12, 31), nil, false)), UnitCouple,
			UnitBasisRelationship, []string{UnitRoleTaxpayer, UnitRoleSpouse}, true, false},
		{"two married from the next year", unitHousehold(2, rel(partnerMarried, unitDay(2026, 1, 1), nil, false)), UnitSingle,
			UnitBasisRelationship, []string{UnitRoleTaxpayer, UnitRoleTaxpayer}, false, false},
		{"two divorced the year before", unitHousehold(2, rel(partnerMarried, nil, unitDay(2024, 12, 31), false)), UnitSingle,
			UnitBasisRelationship, []string{UnitRoleTaxpayer, UnitRoleTaxpayer}, false, false},
		{"two cohabiting", unitHousehold(2, rel("cohabiting", nil, nil, false)), UnitSingle, UnitBasisRelationship,
			[]string{UnitRoleTaxpayer, UnitRoleTaxpayer}, false, false},
		{"two, parent and adult child", unitHousehold(2, rel("parent_of", nil, nil, false)), UnitSingle, UnitBasisRelationship,
			[]string{UnitRoleTaxpayer, UnitRoleTaxpayer}, false, false},
		{"two without a relationship", unitHousehold(2, nil), UnitCouple, UnitBasisAssumed,
			[]string{UnitRoleTaxpayer, UnitRoleSpouse}, true, true},
		{"three, two of them married", unitHousehold(3, rel(partnerMarried, nil, nil, false)), UnitSingle, UnitBasisRelationship,
			[]string{UnitRoleTaxpayer, UnitRoleTaxpayer, UnitRoleTaxpayer}, false, false},
		{"two logins, no persons yet", func() taxsys.UnitInput {
			in := unitHousehold(2, nil)
			in.Persons = nil
			return in
		}(), UnitCouple, UnitBasisLogins, []string{UnitRoleTaxpayer, UnitRoleSpouse}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := deriveUnit(tc.in)
			if u.Kind != tc.kind || u.Basis != tc.basis || u.Couple() != tc.couple || u.NeedsConfirmation() != tc.ask {
				t.Fatalf("unit = %s/%s couple=%v ask=%v, want %s/%s couple=%v ask=%v", u.Kind, u.Basis, u.Couple(),
					u.NeedsConfirmation(), tc.kind, tc.basis, tc.couple, tc.ask)
			}
			if len(u.Members) != len(tc.roles) {
				t.Fatalf("members = %+v", u.Members)
			}
			for i, m := range u.Members {
				if m.Role != tc.roles[i] || m.UserID != tc.in.Taxpayers[i].UserID {
					t.Errorf("member %d = %+v, want role %s of taxpayer %d", i, m, tc.roles[i], i)
				}
			}
			if u.Storable() != (tc.basis != UnitBasisLogins) {
				t.Errorf("storable = %v", u.Storable())
			}
		})
	}
}

// TestUnitDecidesJointAssessment: the same two persons compute jointly only as a de:couple; a
// what-if that adds a person falls back to the persons alone.
func TestUnitDecidesJointAssessment(t *testing.T) {
	p, _ := ParamsFor(2025)
	a, b := uuid.New(), uuid.New()
	persons := []PersonInput{{UserID: a, Gross: dec("70000")}, {UserID: b, Gross: dec("10000")}}
	couple := unitFromLogins(2025, []uuid.UUID{a, b})
	single := couple
	single.Kind = UnitSingle
	single.Members = []taxsys.UnitMember{{UserID: a, Role: UnitRoleTaxpayer}, {UserID: b, Role: UnitRoleTaxpayer}}
	if r := Compute(p, Input{Persons: persons, Unit: couple}); r.Joint == nil {
		t.Error("a couple has no joint variant")
	}
	r := Compute(p, Input{Persons: persons, Unit: single, Donations: dec("1000")})
	if r.Joint != nil {
		t.Error("two persons assessed alone have a joint variant")
	}
	// Household donations split between the two, as before units.
	legacy := Compute(p, Input{Persons: persons, Donations: dec("1000")})
	if !r.Separate.Total.Equal(legacy.Separate.Total) {
		t.Errorf("separate total %s, want the legacy split's %s", r.Separate.Total, legacy.Separate.Total)
	}
	three := Input{Persons: append(persons, PersonInput{UserID: uuid.New()}), Unit: single}
	if three.unit().Kind != UnitSingle || len(three.unit().Members) != 3 {
		t.Errorf("a what-if with a third person keeps the stale unit: %+v", three.unit())
	}
	if _, _, ok := (Input{Persons: persons, Unit: single}).spouses(); ok {
		t.Error("spouses outside a couple")
	}
	if ti, si, ok := (Input{Persons: []PersonInput{persons[1], persons[0]}, Unit: couple}).spouses(); !ok || ti != 1 || si != 0 {
		t.Errorf("spouses = %d, %d, %v: read by role, not position", ti, si, ok)
	}
}

// TestUnitConfirmFinding: de:UNIT_CONFIRM on a couple that rests on no confirmed relationship, with
// texts in both locales; none on a confirmed couple or a snapshot without persons.
func TestUnitConfirmFinding(t *testing.T) {
	p, _ := ParamsFor(2025)
	a, b := uuid.New(), uuid.New()
	snap := Snapshot{Params: p, Year: Year{Year: 2025}, Persons: []Person{{UserID: a, DisplayName: "Vera"},
		{UserID: b, DisplayName: "Ilja"}}}
	if d := unitDrafts(NewRuleContext(snap)); len(d) != 0 {
		t.Fatalf("a snapshot without persons asks: %+v", d)
	}
	for basis, variant := range map[UnitBasis]string{UnitBasisPending: "pending", UnitBasisAssumed: "assumed"} {
		u := unitFromLogins(2025, []uuid.UUID{a, b})
		u.Basis = basis
		snap.Unit = &u
		d := unitDrafts(NewRuleContext(snap))
		if len(d) != 1 || d[0].RuleID != RuleUnitConfirm || d[0].Variant != variant || d[0].Private || d[0].Severity != SevInfo {
			t.Fatalf("%s: drafts = %+v", basis, d)
		}
		if storedRule(d[0].RuleID) != "de:UNIT_CONFIRM" || !taxsys.ValidRuleID(storedRule(d[0].RuleID)) {
			t.Errorf("stored id %q", storedRule(d[0].RuleID))
		}
		for _, loc := range []Locale{LocaleRU, LocaleEN} {
			title, detail := RenderFinding(Finding{RuleID: d[0].RuleID, Variant: d[0].Variant, Params: d[0].Params}, loc)
			if title == "" || !strings.Contains(detail, "Vera") || !strings.Contains(detail, "Ilja") || strings.Contains(detail, "{") {
				t.Errorf("%s %s: %q / %q", basis, loc, title, detail)
			}
		}
	}
	u := unitFromLogins(2025, []uuid.UUID{a, b})
	u.Basis = UnitBasisRelationship
	snap.Unit = &u
	if d := unitDrafts(NewRuleContext(snap)); len(d) != 0 {
		t.Errorf("a confirmed couple asks: %+v", d)
	}
}
