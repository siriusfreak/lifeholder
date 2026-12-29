package rent

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// de is the German rent law under test.
var de Law

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func step(from, net, kind string) Step {
	return Step{From: day(from), Net: dp(net), Kind: kind, Status: StepConfirmed}
}

func berlinLease(steps ...Step) Lease {
	return Lease{City: CityBerlin, RentKind: KindStandard, AreaM2: dp("70"), Steps: steps}
}

func eqAmt(t *testing.T, what string, got *decimal.Decimal, want string) {
	t.Helper()
	if got == nil || !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("%s = %v, want %s", what, got, want)
	}
}

func TestDates(t *testing.T) {
	for _, c := range []struct{ recv, reply string }{
		{"2026-11-20", "2027-01-31"}, {"2026-12-31", "2027-02-28"}, {"2027-12-01", "2028-02-29"}, {"2026-01-31", "2026-03-31"},
	} {
		if got := replyDeadline(day(c.recv)); !got.Equal(day(c.reply)) {
			t.Errorf("reply deadline for %s = %s, want %s", c.recv, got.Format(time.DateOnly), c.reply)
		}
	}
	if got := addMonths(day("2025-01-31"), 1); !got.Equal(day("2025-02-28")) {
		t.Errorf("addMonths = %s", got)
	}
}

func TestCheck558KappungAndMietspiegel(t *testing.T) {
	l := berlinLease(step("2022-03-01", "800", StepStart), step("2024-06-01", "880", Step558))
	l.MS = Mietspiegel{Edition: "Berliner Mietspiegel 2026", Field: "H4", Lower: dp("10.10"), Mid: dp("13.50"), Upper: dp("15.90")}
	c := de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2025-11-20"), RequestedRent: decimal.RequireFromString("960"),
		RequestedFrom: dayPtr(day("2026-02-01"))})
	if c.Void || !c.OwedFrom.Equal(day("2026-02-01")) {
		t.Fatalf("owed from %s void %v", c.OwedFrom, c.Void)
	}
	if !c.ReplyBy.Equal(day("2026-01-31")) || !c.SueBy.Equal(day("2026-04-30")) {
		t.Errorf("reply %s sue %s", c.ReplyBy, c.SueBy)
	}
	eqAmt(t, "current", c.Current, "880")
	eqAmt(t, "cap base", c.CapBase, "800") // the rent on 01.02.2023
	eqAmt(t, "cap limit", c.CapLimit, "920")
	eqAmt(t, "ref limit", c.RefLimit, "945")
	eqAmt(t, "upper limit", c.UpperLimit, "1113")
	eqAmt(t, "per m2", c.RequestedPerM2, "13.71")
	if !c.CapReduced || !c.CapPct.Equal(decimal.NewFromInt(15)) {
		t.Errorf("Berlin cap %s reduced %v", c.CapPct, c.CapReduced)
	}
	if !c.Has(IssueOverCap) || !c.Has(IssueOverRef) || c.Has(IssueOverUpper) || c.Has(IssueSperrfrist) {
		t.Errorf("issues %v", c.Issues)
	}
	if !c.Allowed.Equal(decimal.NewFromInt(920)) {
		t.Errorf("allowed %s, want 920", c.Allowed)
	}
	// The person's own placement wins over the mean.
	l.MS.Own = dp("12.80")
	c = de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2025-11-20"), RequestedRent: decimal.RequireFromString("960")})
	if c.RefSource != "own" || !c.Allowed.Equal(decimal.NewFromInt(896)) {
		t.Errorf("own placement: %s %s", c.RefSource, c.Allowed)
	}
	// Elsewhere 20 %.
	l.City, l.MS.Own = CityOther, nil
	c = de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2025-11-20"), RequestedRent: decimal.RequireFromString("960")})
	eqAmt(t, "cap limit 20%", c.CapLimit, "960")
	if c.Has(IssueOverCap) || c.CapReduced {
		t.Errorf("other city: %v", c.Issues)
	}
}

func TestCheck558Sperrfrist(t *testing.T) {
	l := berlinLease(step("2022-03-01", "800", StepStart), step("2024-06-01", "880", Step558))
	c := de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2025-03-01"), RequestedRent: decimal.RequireFromString("900")})
	if !c.Void || !c.Has(IssueSperrfrist) || !c.Allowed.Equal(decimal.NewFromInt(880)) {
		t.Errorf("void %v issues %v allowed %s", c.Void, c.Issues, c.Allowed)
	}
	// Within a year of the start the request is void too (§558 Abs. 1 Satz 2; BGH VIII ARZ 2/93).
	l = berlinLease(step("2025-05-01", "800", StepStart))
	c = de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2026-02-10"), RequestedRent: decimal.RequireFromString("850")})
	if !c.Void || !c.Has(IssueEarlyAfterStart) || !c.Allowed.Equal(decimal.NewFromInt(800)) {
		t.Errorf("after start: void %v %v allowed %s", c.Void, c.Issues, c.Allowed)
	}
	// The review's case: start 01.01.2025 at 700 €, request received 10.06.2025 for 800 €, Mietspiegel
	// mean 12 €/m² × 70 m² = 840 €: nothing to accept, and the letter names the ground.
	l = berlinLease(step("2025-01-01", "700", StepStart))
	l.MS = Mietspiegel{Mid: dp("12")}
	r := Request{Kind: Req558, ReceivedOn: day("2025-06-10"), RequestedRent: decimal.RequireFromString("800")}
	c = de.CheckRequest(l, r)
	if !c.Void || !c.Has(IssueEarlyAfterStart) || !c.Allowed.Equal(decimal.NewFromInt(700)) {
		t.Errorf("first year: void %v %v allowed %s", c.Void, c.Issues, c.Allowed)
	}
	if !strings.Contains(strings.Join(reasonsDE(l, c), " "), "ein Jahr nach Beginn des Mietverhältnisses") {
		t.Errorf("letter ground missing: %v", reasonsDE(l, c))
	}
	// Exactly a year after the start: allowed again.
	if c = de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2026-01-01"), RequestedRent: decimal.RequireFromString("800")}); c.Void {
		t.Errorf("a year after the start: %v", c.Issues)
	}
	if o := de.Outlook(l, day("2025-06-10")); o.EarliestRequest == nil || !o.EarliestRequest.Equal(day("2026-01-01")) {
		t.Errorf("outlook earliest request %v", o.EarliestRequest)
	}
}

func TestCheck558Wait15(t *testing.T) {
	l := berlinLease(step("2020-01-01", "700", StepStart), step("2025-02-15", "750", Step558))
	c := de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2026-02-20"), RequestedRent: decimal.RequireFromString("780")})
	if c.Void || !c.Has(IssueWait15) || !c.OwedFrom.Equal(day("2026-06-01")) {
		t.Errorf("issues %v owed %s", c.Issues, c.OwedFrom)
	}
	// Asking for a day before the third month after the Zugang.
	c = de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2026-05-20"), RequestedRent: decimal.RequireFromString("780"),
		RequestedFrom: dayPtr(day("2026-07-01"))})
	if !c.Has(IssueEarlyEffective) || !c.OwedFrom.Equal(day("2026-08-01")) {
		t.Errorf("early effective: %v %s", c.Issues, c.OwedFrom)
	}
}

func TestCheck558Leaves559OutOfTheCap(t *testing.T) {
	l := berlinLease(step("2022-01-01", "800", StepStart), step("2024-01-01", "850", Step559))
	c := de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2025-10-01"), RequestedRent: decimal.RequireFromString("970")})
	eqAmt(t, "cap limit", c.CapLimit, "970") // 800 × 1.15 + 50
	if c.Has(IssueOverCap) || c.Has(IssueSperrfrist) || c.LastChange == nil || !c.LastChange.Equal(day("2022-01-01")) {
		t.Errorf("issues %v last %v", c.Issues, c.LastChange)
	}
}

func TestCheck558Excluded(t *testing.T) {
	l := berlinLease(step("2022-01-01", "800", StepStart))
	for kind, issue := range map[string]string{KindIndex: IssueExcludedIndex, KindStaffel: IssueExcludedStaffel} {
		l.RentKind = kind
		c := de.CheckRequest(l, Request{Kind: Req558, ReceivedOn: day("2025-10-01"), RequestedRent: decimal.RequireFromString("850")})
		if !c.Void || !c.Has(issue) {
			t.Errorf("%s: %v", kind, c.Issues)
		}
	}
}

func TestCheckIndex(t *testing.T) {
	l := berlinLease(step("2023-01-01", "950", StepStart), step("2025-06-01", "1000", Step557b))
	l.RentKind = KindIndex
	c := de.CheckRequest(l, Request{Kind: Req557b, ReceivedOn: day("2026-03-10"), RequestedRent: decimal.RequireFromString("1060"),
		IndexOld: dp("110.0"), IndexNew: dp("115.5")})
	eqAmt(t, "index limit", c.IndexLimit, "1050")
	if !c.Has(IssueOverIndex) || !c.Has(IssueIndexTooSoon) || !c.OwedFrom.Equal(day("2026-06-01")) || c.ReplyBy != nil {
		t.Errorf("issues %v owed %s", c.Issues, c.OwedFrom)
	}
	if !c.Allowed.Equal(decimal.NewFromInt(1050)) {
		t.Errorf("allowed %s", c.Allowed)
	}
	c = de.CheckRequest(l, Request{Kind: Req557b, ReceivedOn: day("2026-07-10"), RequestedRent: decimal.RequireFromString("1040"),
		IndexNew: dp("115.5")})
	if !slices.Contains(c.Issues, IssueNoIndex) || !c.OwedFrom.Equal(day("2026-09-01")) {
		t.Errorf("without the old index: %v %s", c.Issues, c.OwedFrom)
	}
	l.IndexBaseValue = dp("110")
	c = de.CheckRequest(l, Request{Kind: Req557b, ReceivedOn: day("2026-07-10"), RequestedRent: decimal.RequireFromString("1040"),
		IndexNew: dp("115.5")})
	if len(c.Issues) != 0 {
		t.Errorf("base from the tenancy: %v", c.Issues)
	}
	l.RentKind = KindStandard
	if c = de.CheckRequest(l, Request{Kind: Req557b, ReceivedOn: day("2026-07-10"), RequestedRent: decimal.RequireFromString("1040")}); !c.Has(IssueNotIndex) {
		t.Errorf("not an index rent: %v", c.Issues)
	}
}

func TestCheckMPB(t *testing.T) {
	today := day("2025-01-10")
	l := Lease{City: CityBerlin, AreaM2: dp("60"), StartOn: dayPtr(day("2023-04-01")), StartRef: dp("10.00"),
		Steps: []Step{step("2023-04-01", "750", StepStart)}}
	c := de.CheckStart(l, today)
	if !c.Applies || !c.Over || c.RuegeBy == nil || !c.RuegeBy.Equal(day("2025-09-30")) {
		t.Fatalf("mpb %+v", c)
	}
	eqAmt(t, "limit", c.Limit, "660")
	eqAmt(t, "excess", c.Excess, "90")
	if slices.Contains(c.Issues, IssueRuegeLate) {
		t.Error("not late yet")
	}
	if c = de.CheckStart(l, day("2026-01-10")); !slices.Contains(c.Issues, IssueRuegeLate) {
		t.Error("late after 30 months")
	}
	// §§187 Abs. 2, 188 Abs. 2 BGB: start 01.06.2024 → the 30 months end on 30.11.2026.
	l2 := l
	l2.StartOn, l2.Steps = dayPtr(day("2024-06-01")), []Step{step("2024-06-01", "750", StepStart)}
	if c = de.CheckStart(l2, day("2026-11-30")); c.RuegeBy == nil || !c.RuegeBy.Equal(day("2026-11-30")) || slices.Contains(c.Issues, IssueRuegeLate) {
		t.Errorf("last day: %+v", c)
	}
	c = de.CheckStart(l2, day("2026-12-01"))
	if !slices.Contains(c.Issues, IssueRuegeLate) {
		t.Errorf("a day late: %+v", c)
	}
	if lt, err := de.RuegeLetter(l2, c, day("2026-12-01"), "ru"); err != nil || strings.Contains(lt.Body, "seit Beginn") {
		t.Errorf("late Rüge letter: %v %q", err, lt.Body)
	}
	l.PrevRent = dp("760") // §556e: the previous tenant's rent stays allowed
	if c = de.CheckStart(l, today); c.Over {
		t.Errorf("previous rent: %+v", c)
	}
	l.PrevRent, l.NewBuild = nil, true
	if c = de.CheckStart(l, today); c.Applies || c.Reason != "new_build" {
		t.Errorf("new build: %+v", c)
	}
	l.NewBuild, l.StartOn = false, dayPtr(day("2014-05-01"))
	if c = de.CheckStart(l, today); c.Applies || c.Reason != "outside" {
		t.Errorf("before the Verordnung: %+v", c)
	}
	l.StartOn, l.City = dayPtr(day("2023-04-01")), CityOther
	if c = de.CheckStart(l, today); c.Applies || c.Reason != "not_berlin" {
		t.Errorf("other city: %+v", c)
	}
}

func TestOutlook(t *testing.T) {
	l := berlinLease(step("2022-03-01", "800", StepStart), step("2024-06-01", "880", Step558))
	l.MS.Mid = dp("13.50")
	o := de.Outlook(l, day("2025-01-15"))
	if !o.EarliestRequest.Equal(day("2025-06-01")) || !o.EarliestEffective.Equal(day("2025-09-01")) {
		t.Errorf("earliest %s / %s", o.EarliestRequest, o.EarliestEffective)
	}
	eqAmt(t, "current", o.Current, "880")
	eqAmt(t, "per m2", o.PerM2, "12.57")
	eqAmt(t, "cap", o.CapLimit, "920") // 800 on 01.09.2022 × 1.15
	eqAmt(t, "ref", o.RefLimit, "945")
	// Today later: the request can come today, owed from the third month.
	o = de.Outlook(l, day("2026-11-21"))
	if !o.EarliestRequest.Equal(day("2026-11-21")) || !o.EarliestEffective.Equal(day("2027-02-01")) {
		t.Errorf("later: %s / %s", o.EarliestRequest, o.EarliestEffective)
	}
	s := Lease{RentKind: KindStaffel, Steps: []Step{step("2024-01-01", "900", StepStart), step("2024-10-01", "950", Step557a),
		step("2027-01-01", "1000", Step557a)}}
	o = de.Outlook(s, day("2026-11-21"))
	if !slices.Contains(o.Issues, IssueStaffelGap) || o.NextStaffel == nil || !o.NextStaffel.From.Equal(day("2027-01-01")) {
		t.Errorf("staffel: %v %+v", o.Issues, o.NextStaffel)
	}
}
