package permits

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

func doc(h uuid.UUID, k Kind, issued, end *time.Time, basis string) Document {
	d := Document{ID: uuid.New(), HolderID: &h, Kind: k, IssuedOn: issued, LegalBasis: basis, Status: StatusConfirmed}
	switch {
	case k.Settled():
		d.Unlimited, d.ExpiresOn = true, end
	case k.Residence():
		d.ExpiresOn, d.TitleValidUntil = end, end
	default:
		d.ExpiresOn = end
	}
	return d
}

func months(from time.Time, n int) []time.Time {
	var out []time.Time
	for i := range n {
		out = append(out, residencelaw.AddMonths(time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC), i))
	}
	return out
}

func check(cs []Check, key string) Check {
	for _, c := range cs {
		if c.Key == key {
			return c
		}
	}
	return Check{Key: "missing"}
}

func TestBlueCardSettlement(t *testing.T) {
	h := Holder{ID: uuid.New(), IsSelf: true, GermanLevel: "a2", TestPassedOn: dp(2024, 10, 1), LivelihoodOK: true,
		RVMonthsManual: 24, RVManualThrough: dp(2025, 4, 30)}
	docs := []Document{doc(h.ID, KindBlueCard, dp(2023, 4, 11), dp(2027, 4, 10), "§ 18g Abs. 1 S. 1 AufenthG")}
	rv := months(d(2025, 3, 1), 4) // Mar–Jun 2025; Mar and Apr are in the typed DRV months
	today := d(2025, 7, 1)
	r := de.Assess(h, docs, nil, rv, false, today)
	ne := r.NE
	if r.Settled || ne == nil || ne.Track != "blue_card" || ne.RequiredMonths != 27 || ne.TitleMonths != 26 ||
		ne.RVFromPayslips != 2 || ne.RVMonths != 26 || ne.Ready {
		t.Fatalf("A2: %+v", ne)
	}
	// 27 months from 11.04.2023; one contribution month is still missing from today.
	if !ne.ReadyOn.Equal(d(2025, 8, 1)) {
		t.Errorf("ready on %s", ne.ReadyOn)
	}
	if c := check(ne.Checks, "language"); !c.OK || c.Level != "a1" {
		t.Errorf("A1 suffices for 27 months: %+v", c)
	}
	// With B1 the period is 21 months: ready now.
	h.GermanLevel = "b1"
	ne = de.Assess(h, docs, nil, rv, false, today).NE
	if ne.RequiredMonths != 21 || !ne.Ready || !ne.ReadyOn.Equal(d(2025, 1, 11)) {
		t.Errorf("B1: %+v", ne)
	}
	// Without German at all the language check fails.
	h.GermanLevel = ""
	if c := check(de.Assess(h, docs, nil, rv, false, today).NE.Checks, "language"); c.OK {
		t.Error("no German passed")
	}
}

func TestSettlementTracks(t *testing.T) {
	h := Holder{ID: uuid.New(), GermanLevel: "b1"}
	today := d(2026, 11, 21)
	skilled := []Document{doc(h.ID, KindResidencePermit, dp(2024, 1, 15), dp(2028, 1, 14), "§ 18b Abs. 1 AufenthG")}
	if ne := de.Assess(h, skilled, nil, nil, false, today).NE; ne.Track != "skilled" || ne.RequiredMonths != 36 || ne.Basis != "§ 18c Abs. 1 AufenthG" {
		t.Errorf("skilled %+v", ne)
	}
	family := []Document{doc(h.ID, KindResidencePermit, dp(2022, 10, 8), dp(2026, 8, 15), "§ 30 Abs. 1 S. 1 Nr. 3d Var. 2 AufenthG")}
	ne := de.Assess(h, family, nil, nil, false, today).NE
	if ne.Track != "general" || ne.RequiredMonths != 60 || ne.TitleMonths != 49 {
		t.Errorf("general %+v", ne)
	}
	// A Fiktionsbescheinigung keeps the track of the title before it.
	fik := append(family, doc(h.ID, KindFiktion, dp(2026, 8, 3), dp(2027, 2, 3), "§ 30 Abs. 1 AufenthG"))
	r := de.Assess(h, fik, nil, nil, false, today)
	if r.Current == nil || r.Current.Kind != KindFiktion || r.NE == nil || r.NE.Track != "general" {
		t.Errorf("fiktion %+v / %+v", r.Current, r.NE)
	}
}

func TestSettledAndNaturalisation(t *testing.T) {
	h := Holder{ID: uuid.New(), IsSelf: true, GermanLevel: "b1", TestPassedOn: dp(2024, 8, 1), LivelihoodOK: true}
	docs := []Document{
		doc(h.ID, KindBlueCard, dp(2023, 4, 11), dp(2027, 4, 10), ""),
		doc(h.ID, KindSettlementPermit, dp(2024, 11, 12), dp(2033, 8, 21), "§ 18c Abs. 2 S. 1 AufenthG"),
	}
	today := d(2027, 5, 21)
	r := de.Assess(h, docs, nil, nil, false, today)
	if !r.Settled || r.NE != nil || r.Current.Kind != KindSettlementPermit {
		t.Fatalf("settled %+v", r)
	}
	n := r.Naturalisation
	if !n.ResidenceStart.Equal(d(2023, 4, 11)) || n.ResidenceMonths != 49 || !n.ReadyOn.Equal(d(2028, 4, 11)) || n.Ready ||
		!check(n.Checks, "title").OK || check(n.Checks, "residence").OK {
		t.Errorf("naturalisation %+v", n)
	}
	// Typed residence start wins.
	h.ResidentSince = dp(2021, 9, 1)
	if n := de.Assess(h, docs, nil, nil, false, today).Naturalisation; !n.Ready {
		t.Errorf("five years since 2021: %+v", n)
	}
	// A stay abroad over six months restarts the count from the return (§12b StAG).
	back := d(2024, 1, 10)
	long := Trip{ID: uuid.New(), HolderID: h.ID, LeftOn: d(2023, 6, 5), ReturnedOn: &back, Status: StatusConfirmed}
	n = de.Assess(h, docs, []Trip{long}, nil, false, today).Naturalisation
	if !n.ResidenceStart.Equal(back) || n.InterruptedBy == nil || *n.InterruptedBy != long.ID || n.Ready {
		t.Errorf("interrupted %+v", n)
	}
	// Exactly six months do not interrupt; a proposal does not count.
	six := d(2023, 12, 5)
	short := Trip{ID: uuid.New(), HolderID: h.ID, LeftOn: d(2023, 6, 5), ReturnedOn: &six, Status: StatusConfirmed}
	prop := long
	prop.Status = StatusProposed
	if n := de.Assess(h, docs, []Trip{short, prop}, nil, false, today).Naturalisation; n.InterruptedBy != nil {
		t.Errorf("not interrupted %+v", n)
	}
	// A study permit does not lead to naturalisation.
	st := Holder{ID: uuid.New(), GermanLevel: "c1"}
	study := []Document{doc(st.ID, KindResidencePermit, dp(2020, 1, 1), dp(2027, 1, 1), "§ 16b Abs. 1 AufenthG")}
	if check(de.Assess(st, study, nil, nil, false, today).Naturalisation.Checks, "title").OK {
		t.Error("§16b counted as a qualifying title")
	}
}

func TestAbroad(t *testing.T) {
	today := d(2026, 11, 21)
	h := Holder{ID: uuid.New(), ResidentSince: dp(2023, 5, 15)}
	back := d(2026, 3, 11)
	trips := []Trip{
		{ID: uuid.New(), HolderID: h.ID, LeftOn: d(2026, 3, 4), ReturnedOn: &back, Status: StatusConfirmed},           // 8 days
		{ID: uuid.New(), HolderID: h.ID, LeftOn: d(2026, 11, 1), Status: StatusConfirmed},                             // ongoing, 21 days
		{ID: uuid.New(), HolderID: h.ID, LeftOn: d(2025, 1, 1), ReturnedOn: dp(2025, 1, 10), Status: StatusConfirmed}, // 10 days, > 12 months ago
		{ID: uuid.New(), HolderID: h.ID, LeftOn: d(2025, 6, 1), ReturnedOn: dp(2025, 6, 3), Status: StatusProposed},
	}
	ne := []Document{doc(h.ID, KindSettlementPermit, dp(2024, 11, 12), dp(2033, 8, 21), "")}
	a := de.Assess(h, ne, trips, nil, false, today).Abroad
	if a.LimitMonths != 6 || a.DaysLast12Months != 29 || a.DaysSinceStart != 39 || a.LongestDays != 21 || a.TripsCounted != 3 ||
		a.Proposed != 1 || a.CurrentTripID == nil || *a.CurrentTripID != trips[1].ID || !a.ReturnBy.Equal(d(2027, 5, 1)) {
		t.Errorf("abroad %+v", a)
	}
	bc := []Document{doc(h.ID, KindBlueCard, dp(2024, 1, 1), dp(2028, 1, 1), "")}
	if a := de.Assess(h, bc, trips, nil, false, today).Abroad; a.LimitMonths != 12 || a.LimitBasis != "§ 51 Abs. 10 S. 1 AufenthG" {
		t.Errorf("blue card %+v", a)
	}
	fam := []Document{doc(h.ID, KindResidencePermit, dp(2024, 1, 1), dp(2028, 1, 1), "§ 30 Abs. 1 S. 1 Nr. 3g AufenthG")}
	if a := de.Assess(h, fam, nil, nil, true, today).Abroad; a.LimitMonths != 12 {
		t.Errorf("family of a Blue Card holder %+v", a)
	}
	if a := de.Assess(h, fam, nil, nil, false, today).Abroad; a.LimitMonths != 6 {
		t.Errorf("family without a Blue Card holder %+v", a)
	}
	eu := []Document{doc(h.ID, KindEUPermanent, dp(2024, 1, 1), nil, "")}
	if a := de.Assess(h, eu, nil, nil, false, today).Abroad; a.LimitMonths != 12 || a.LimitBasis != "§ 51 Abs. 9 S. 1 Nr. 3 AufenthG" {
		t.Errorf("Daueraufenthalt-EU %+v", a)
	}
}

func TestDateHelpers(t *testing.T) {
	if !residencelaw.AddMonths(d(2024, 1, 31), 1).Equal(d(2024, 2, 29)) || !residencelaw.AddMonths(d(2026, 3, 31), -6).Equal(d(2025, 9, 30)) {
		t.Error("addMonths")
	}
	if residencelaw.MonthsBetween(d(2023, 4, 11), d(2025, 7, 1)) != 26 || residencelaw.MonthsBetween(d(2023, 4, 11), d(2025, 7, 11)) != 27 ||
		residencelaw.MonthsBetween(d(2025, 1, 1), d(2024, 1, 1)) != 0 {
		t.Error("monthsBetween")
	}
	if residencelaw.Overlap(d(2026, 1, 1), d(2026, 1, 10), d(2026, 1, 5), d(2026, 2, 1)) != 6 {
		t.Error("overlap")
	}
}

// TestExcludedFromNaturalisation follows the list in §10 Abs. 1 S. 1 Nr. 2 StAG (regression: § 25 Abs. 1
// and 2, § 19c, § 19d and § 16c were refused; § 18f, § 20a and § 104c were accepted).
func TestExcludedFromNaturalisation(t *testing.T) {
	for basis, want := range map[string]bool{
		"§ 25 Abs. 1 AufenthG": false, "§ 25 Abs. 2 S. 1 Alt. 1 AufenthG": false, "§ 19c Abs. 1 AufenthG": false,
		"§ 19d AufenthG": false, "§ 16c AufenthG": false, "§ 18b Abs. 2 AufenthG": false, "§ 18g AufenthG": false,
		"§ 30 Abs. 1 S. 1 Nr. 3g AufenthG": false, "§ 9 AufenthG": false, "§ 18c Abs. 2 S. 3 AufenthG": false,
		"§ 18f AufenthG": true, "§ 20a AufenthG": true, "§ 104c AufenthG": true, "§ 16b Abs. 1 AufenthG": true,
		"§ 17 AufenthG": true, "§ 19 AufenthG": true, "§ 19e AufenthG": true, "§ 23a AufenthG": true,
		"§ 24 AufenthG": true, "§ 25 Abs. 3 AufenthG": true, "§ 25 Absatz 4a AufenthG": true,
		"§ 25 Abs. 5 AufenthG": true, "§ 25 AufenthG": true, "§16a AufenthG": true,
	} {
		if got := excludedFromNaturalisation(basis); got != want {
			t.Errorf("%q: got %v, want %v", basis, got, want)
		}
	}
}
