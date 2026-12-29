package utilities

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// story is the generic switch story (§9.71): the discounter stopped supplying on 31.03.2027, the basic supplier
// took over on 01.04.2027, the person switched via a portal to a new supplier from 05.05.2027 (18 months
// minimum term, bonus after 12 months), the new supplier cancelled the basic supply to 04.05.2027.
type story struct {
	meter          uuid.UUID
	old, basic, nu Contract
	sw             Switch
	readings       []Reading
	letters        []Letter
	marks          map[string]StepMark
	recv           map[string]string
}

func newStory() *story {
	m := uuid.New()
	s := &story{meter: m, marks: map[string]StepMark{}, recv: map[string]string{}}
	s.old = Contract{ID: uuid.New(), MeterID: m, Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", SupplyType: SupplyNormal,
		SupplyFrom: ptr(day("2026-01-01")), SupplyTo: ptr(day("2027-03-31")), CreatedAt: day("2026-01-01"),
		Bonus: Bonus{Amount: dec("50"), DueOn: ptr(day("2027-03-01"))}}
	s.basic = Contract{ID: uuid.New(), MeterID: m, Kind: KindElectricity, Provider: "Stadtwerke Musterstadt", SupplyType: SupplyBasic,
		SupplyFrom: ptr(day("2027-04-01")), ConfirmedOn: ptr(day("2027-04-10")), CreatedAt: day("2027-04-10")}
	s.nu = Contract{ID: uuid.New(), MeterID: m, Kind: KindElectricity, Provider: "Neustrom AG", SupplyType: SupplyNormal,
		SupplyFrom: ptr(day("2027-05-05")), CreatedAt: day("2027-04-10"), MinTermUntil: ptr(day("2028-11-04")),
		Notice: Notice{Value: ptr(1), Unit: "month"}, Bonus: Bonus{Amount: dec("100"), ConditionMonths: ptr(12)}}
	s.sw = Switch{ID: uuid.New(), MeterID: m, FromID: &s.old.ID, ViaID: &s.basic.ID, RequestedOn: ptr(day("2027-04-08")),
		ExpectedStart: ptr(day("2027-05-05"))}
	return s
}

func (s *story) input(today string, withTo bool) switchInput {
	in := switchInput{Law: de, Sw: s.sw, From: &s.old, Via: &s.basic, Readings: s.readings, Letters: s.letters, Marks: s.marks, Recv: s.recv,
		Today: day(today), Locale: "en"}
	if withTo {
		in.To = &s.nu
		in.Sw.ToID = &s.nu.ID
	}
	return in
}

func (s *story) letter(kind string, c Contract) {
	doc := uuid.New()
	s.letters = append(s.letters, Letter{ID: uuid.New(), Kind: kind, Status: LetterApplied, ContractID: &c.ID, MeterID: &s.meter,
		DocumentID: &doc})
}

func stepByName(steps []Step, name string) Step {
	for _, st := range steps {
		if st.Name == name {
			return st
		}
	}
	return Step{Name: name, State: "absent"}
}

func expect(t *testing.T, when string, steps []Step, want map[string]string) {
	t.Helper()
	for name, st := range want {
		if got := stepByName(steps, name); got.State != st {
			t.Errorf("%s: %s is %s (due %v), want %s", when, name, got.State, got.Due, st)
		}
	}
}

func TestSwitchStoryTimeline(t *testing.T) {
	s := newStory()
	// 05.04.: in the basic supply, nothing picked yet.
	in := s.input("2027-04-05", false)
	steps := switchSteps(in)
	if st := switchState(in, steps); st != SwitchInBasicSupply {
		t.Errorf("state %s", st)
	}
	expect(t, "04-05", steps, map[string]string{StepReadingBasic: StepDue, StepFinalBillFrom: StepDue, StepFinalLateFrom: StepWaiting,
		StepRefundFrom: StepWaiting, StepFinalBillVia: StepWaiting, StepConfirm: "absent", StepBonusOld: StepOverdue})
	rb := stepByName(steps, StepReadingBasic)
	if rb.TaskKey != "utilities.reading:"+s.meter.String()+":2027-04-01" || !rb.Due.Equal(day("2027-04-12")) {
		t.Errorf("basic reading %+v", rb)
	}
	fb := stepByName(steps, StepFinalBillFrom)
	if fb.TaskKey != "utilities.final_bill:"+s.old.ID.String() || !fb.Due.Equal(day("2027-05-12")) {
		t.Errorf("final bill %+v", fb)
	}
	// A reading near the basic start (a letter's) settles the reading step; the old bonus is marked n/a.
	s.readings = []Reading{{ID: uuid.New(), MeterID: s.meter, ReadOn: day("2027-04-03"), Value: decimal.NewFromInt(10910)}}
	s.marks[StepBonusOld] = StepMark{Step: StepBonusOld, Dismissed: true}
	// 20.04.: the new contract was ordered on 08.04. and is not confirmed: the confirmation is due on 22.04.
	in = s.input("2027-04-20", true)
	steps = switchSteps(in)
	if st := switchState(in, steps); st != SwitchRequested {
		t.Errorf("state %s", st)
	}
	expect(t, "04-20", steps, map[string]string{StepConfirm: StepDue, StepStart: StepWaiting, StepCancelPrev: StepWaiting,
		StepReadingBasic: StepDone, StepBonusOld: StepDismissed, StepBonusNew: StepWaiting})
	c := stepByName(steps, StepConfirm)
	if c.TaskKey != "utilities.switch:"+s.sw.ID.String()+":confirm" || !c.Due.Equal(day("2027-04-22")) || c.Escalated {
		t.Errorf("confirm %+v", c)
	}
	// 30.04.: confirmed (12.04.), the start not yet confirmed by a letter, the basic supply not cancelled.
	s.nu.ConfirmedOn = ptr(day("2027-04-12"))
	in = s.input("2027-04-30", true)
	steps = switchSteps(in)
	if st := switchState(in, steps); st != SwitchConfirmed {
		t.Errorf("state %s", st)
	}
	expect(t, "04-30", steps, map[string]string{StepConfirm: StepDone, StepStart: StepOverdue, StepCancelPrev: StepDue})
	if cp := stepByName(steps, StepCancelPrev); cp.TaskKey != "utilities.switch:"+s.sw.ID.String()+":cancel_prev" ||
		!cp.Due.Equal(day("2027-05-02")) || *cp.ContractID != s.basic.ID || !strings.Contains(cp.Notes, "two weeks") {
		t.Errorf("cancel_prev %+v", cp)
	}
	// The supply-start letter and the basic supplier's cancellation confirmation arrive.
	s.letter(LetterSupplyStart, s.nu)
	s.letter(LetterCancellation, s.basic)
	s.basic.SupplyTo = ptr(day("2027-05-04"))
	// 06.05.: the new supply runs; no reading on the switch day yet; the old final bill came with a refund.
	s.old.FinalBill = FinalBill{On: ptr(day("2027-05-01")), Balance: dec("120")}
	in = s.input("2027-05-06", true)
	steps = switchSteps(in)
	if st := switchState(in, steps); st != SwitchSupplying {
		t.Errorf("state %s", st)
	}
	expect(t, "05-06", steps, map[string]string{StepStart: StepDone, StepCancelPrev: StepDone, StepReadingNew: StepDue,
		StepFinalBillFrom: StepDone, StepFinalLateFrom: StepNA, StepRefundFrom: StepDue, StepFinalBillVia: StepDue})
	rn := stepByName(steps, StepReadingNew)
	if rn.TaskKey != "utilities.reading:"+s.meter.String()+":2027-05-05" {
		t.Errorf("reading key %s", rn.TaskKey)
	}
	if r := stepByName(steps, StepRefundFrom); r.RecvKey != "utilities.refund:"+s.old.ID.String() || !r.Due.Equal(day("2027-05-15")) {
		t.Errorf("refund %+v", r)
	}
	s.readings = append(s.readings, Reading{ID: uuid.New(), MeterID: s.meter, ReadOn: day("2027-05-06"), Value: decimal.NewFromInt(11250)})
	// 20.06.: the basic supplier's final bill is late (due 15.06.): the late step with the complaint path.
	in = s.input("2027-06-20", true)
	steps = switchSteps(in)
	expect(t, "06-20", steps, map[string]string{StepReadingNew: StepDone, StepFinalBillVia: StepOverdue, StepFinalLateVia: StepOverdue,
		StepRefundFrom: StepOverdue})
	late := stepByName(steps, StepFinalLateVia)
	if late.TaskKey != "utilities.final_bill_late:"+s.basic.ID.String() || !strings.Contains(late.Notes, "§111b EnWG") ||
		!strings.Contains(late.Notes, "four weeks") {
		t.Errorf("late %+v", late)
	}
	// 01.07.: the basic bill came (Nachzahlung), the old refund arrived: only the bonus is open.
	s.basic.FinalBill = FinalBill{On: ptr(day("2027-06-10")), Balance: dec("-40")}
	s.recv["utilities.refund:"+s.old.ID.String()] = "paid"
	in = s.input("2027-07-01", true)
	steps = switchSteps(in)
	if st := switchState(in, steps); st != SwitchSettling {
		t.Errorf("state %s", st)
	}
	expect(t, "07-01", steps, map[string]string{StepRefundFrom: StepDone, StepRefundVia: StepNA, StepFinalLateVia: StepNA,
		StepBonusNew: StepWaiting})
	if b := stepByName(steps, StepBonusNew); !b.Due.Equal(day("2028-06-30")) || b.RecvKey != "utilities.bonus:"+s.nu.ID.String() {
		t.Errorf("bonus %+v", b)
	}
	// 20.07.2028: the bonus is overdue; paid, the switch is done.
	in = s.input("2028-07-20", true)
	expect(t, "2028-07-20", switchSteps(in), map[string]string{StepBonusNew: StepOverdue})
	s.nu.Bonus.PaidOn = ptr(day("2028-07-21"))
	in = s.input("2028-07-22", true)
	steps = switchSteps(in)
	if st := switchState(in, steps); st != SwitchDone {
		t.Errorf("state %s (%+v)", st, nextStep(steps))
	}
	// The withdrawn new contract cancels the switch.
	s.nu.WithdrawnOn = ptr(day("2027-04-20"))
	in = s.input("2027-04-21", true)
	if st := switchState(in, switchSteps(in)); st != SwitchCancelled {
		t.Errorf("withdrawn: %s", st)
	}
}

func TestContractAlerts(t *testing.T) {
	s := newStory()
	// Grundversorgung: an alert while it runs and no confirmed switch away exists.
	a := contractAlerts(alertInput{Law: de, C: s.basic, Today: day("2027-04-12"), Locale: "en"})
	if len(a) != 1 || a[0].TaskKey != "utilities.basic_supply:"+s.basic.ID.String() || !a[0].Due.Equal(day("2027-04-15")) ||
		!strings.Contains(a[0].Notes, "two weeks") {
		t.Fatalf("basic alert %+v", a)
	}
	if a := contractAlerts(alertInput{Law: de, C: s.basic, Today: day("2027-04-12"), ConfirmedSwitch: true}); len(a) != 0 {
		t.Errorf("basic alert with a confirmed switch %+v", a)
	}
	// Ersatzversorgung: due three months − four weeks after its start.
	sub := Contract{ID: uuid.New(), Provider: "Gasversorgung Musterstadt", SupplyType: SupplySubstitute, SupplyFrom: ptr(day("2027-02-01"))}
	a = contractAlerts(alertInput{Law: de, C: sub, Today: day("2027-02-05"), Locale: "en"})
	if len(a) != 1 || a[0].TaskKey != "utilities.substitute_supply:"+sub.ID.String() || !a[0].Due.Equal(day("2027-04-03")) ||
		a[0].State != StepDue {
		t.Fatalf("substitute alert %+v", a)
	}
	// Switch again: the minimum term ends 04.11.2028, one month's notice → 04.10., due 21 days before.
	a = contractAlerts(alertInput{Law: de, C: s.nu, Today: day("2028-09-01"), Locale: "en"})
	if len(a) != 1 || a[0].TaskKey != "utilities.reswitch:"+s.nu.ID.String()+":2028-11-04" || !a[0].Due.Equal(day("2028-09-13")) ||
		a[0].State != StepDue || !strings.Contains(a[0].Notes, "§309 Nr. 9 BGB") {
		t.Fatalf("reswitch %+v", a)
	}
	if a := contractAlerts(alertInput{Law: de, C: s.nu, Today: day("2028-09-01"), NewerSwitch: true}); len(a) != 0 {
		t.Errorf("reswitch after a newer switch %+v", a)
	}
	// A price increase notified late: Sonderkündigung due on the letter's last day, the objection noted.
	prices := []Price{{ValidFrom: day("2027-05-05"), UnitPriceCt: dec("30"), BasePriceMonth: dec("12"), Cause: CauseInitial},
		{ValidFrom: day("2028-09-01"), UnitPriceCt: dec("34"), BasePriceMonth: dec("13"), Cause: CauseAdjustment,
			NotifiedOn: ptr(day("2028-08-20")), SpecialUntil: ptr(day("2028-08-31"))}}
	a = contractAlerts(alertInput{Law: de, C: s.nu, Prices: prices, Today: day("2028-08-22"), Locale: "en", NewerSwitch: true})
	if len(a) != 1 || a[0].TaskKey != "utilities.price_change:"+s.nu.ID.String()+":2028-09-01" || !a[0].Due.Equal(day("2028-08-31")) ||
		!strings.Contains(a[0].Notes, "§41 Abs. 5 EnWG") || !strings.Contains(a[0].Notes, "objected") {
		t.Fatalf("price change %+v", a)
	}
	// A lower price or an initial step raises nothing.
	prices[1].UnitPriceCt, prices[1].BasePriceMonth = dec("28"), dec("12")
	if a := contractAlerts(alertInput{Law: de, C: s.nu, Prices: prices, Today: day("2028-08-22"), NewerSwitch: true}); len(a) != 0 {
		t.Errorf("price decrease alerted %+v", a)
	}
	// A debit after the end: due eight weeks − seven days after the booking.
	old := s.old
	b := uuid.New()
	old.LateDebits = []LateDebit{{Payer: uuid.New(), Booking: b, On: day("2027-04-15"), Amount: decimal.NewFromInt(90)}}
	a = contractAlerts(alertInput{Law: de, C: old, Today: day("2027-04-16"), Locale: "en"})
	if len(a) != 1 || a[0].TaskKey != "utilities.debit_after_end:"+old.ID.String()+":"+b.String() || !a[0].Due.Equal(day("2027-06-03")) ||
		!strings.Contains(a[0].Notes, "eight weeks") {
		t.Fatalf("debit alert %+v", a)
	}
}

// Debits after the end: an Abschlag after the end alerts; the stated Nachzahlung does not; one in the window does not.
func TestLateDebit(t *testing.T) {
	c := Contract{SupplyTo: ptr(day("2027-03-31")), Abschlag: dec("90"), FinalBill: FinalBill{On: ptr(day("2027-05-01")), Balance: dec("-140")}}
	limit := decimal.NewFromInt(270)
	for _, x := range []struct {
		on     string
		amount int64
		want   bool
	}{
		{"2027-04-15", 90, true},   // an Abschlag two weeks after the end
		{"2027-04-03", 90, false},  // the last one, within five days
		{"2027-03-15", 90, false},  // inside the supply
		{"2027-05-20", 140, false}, // the stated Nachzahlung
		{"2027-05-20", 141, false}, // within 1 €
		{"2027-05-20", 400, false}, // above the cap after the final bill: a Nachzahlung
		{"2027-04-20", 400, true},  // above the cap before any final bill
	} {
		cc := c
		if x.on == "2027-04-20" {
			cc.FinalBill = FinalBill{}
		}
		if got := lateDebit(cc, day(x.on), decimal.NewFromInt(x.amount), &limit); got != x.want {
			t.Errorf("%s %d €: %v, want %v", x.on, x.amount, got, x.want)
		}
	}
	if lateDebit(Contract{}, day("2030-01-01"), decimal.NewFromInt(90), nil) {
		t.Error("an open contract alerted")
	}
}

// The estimate across two price steps, with the window's ends interpolated between readings; MeterYears across
// three contracts on one meter.
func TestEstimateAndMeterYears(t *testing.T) {
	c := Contract{Kind: KindElectricity, Unit: UnitKWh, SupplyFrom: ptr(day("2027-01-01")), SupplyTo: ptr(day("2027-06-30"))}
	prices := []Price{{ValidFrom: day("2027-01-01"), UnitPriceCt: dec("30"), BasePriceMonth: dec("10")},
		{ValidFrom: day("2027-04-01"), UnitPriceCt: dec("40"), BasePriceMonth: dec("10")}}
	// 10 kWh a day; readings around the ends, none on them.
	rs := []Reading{reading("2026-12-22", "9900"), reading("2027-01-11", "10100"), reading("2027-04-01", "10900"),
		reading("2027-06-20", "11700"), reading("2027-07-10", "11900")}
	var paid []MonthPaid
	for m := day("2027-01-01"); m.Before(day("2027-08-01")); m = m.AddDate(0, 1, 0) {
		paid = append(paid, MonthPaid{Month: m, Amount: decimal.NewFromInt(80), Count: 1})
	}
	paid = append(paid, MonthPaid{Month: day("2027-09-01"), Amount: decimal.NewFromInt(80), Count: 1}) // after +45 days
	e, why := EstimateSettlement(c, prices, rs, paid, day("2027-09-15"))
	if why != "" {
		t.Fatal(why)
	}
	// Units 01.01.–01.07. = 1810 kWh: Jan–Mar 900 × 0.30 + Apr–Jun 910 × 0.40 + 181 days × 120 € / 365.
	if !e.Units.Equal(decimal.NewFromInt(1810)) || !e.Interpolated || e.Open {
		t.Errorf("units %s interpolated %v", e.Units, e.Interpolated)
	}
	wantCost := 900*0.30 + 910*0.40 + 181*120.0/365
	if got, _ := e.Cost.Float64(); got < wantCost-0.5 || got > wantCost+0.5 {
		t.Errorf("cost %.2f, want %.2f", got, wantCost)
	}
	if !e.Paid.Equal(decimal.NewFromInt(560)) || !e.Low.LessThan(e.Balance) || !e.High.GreaterThan(e.Balance) {
		t.Errorf("paid %s balance %s [%s, %s]", e.Paid, e.Balance, e.Low, e.High)
	}
	if !e.deviates(e.Balance.Add(decimal.NewFromInt(100))) || e.deviates(e.Balance.Add(decimal.NewFromInt(10))) {
		t.Error("deviation rule")
	}
	if _, why := EstimateSettlement(Contract{Kind: KindElectricity}, nil, rs, paid, day("2027-09-15")); why != NoEstWindow {
		t.Errorf("no window: %q", why)
	}
	// Three contracts on one meter, one reading series: 2025 is extrapolated (no readings near its ends), 2026 is
	// interpolated between the readings around 01.01.
	series := []Reading{reading("2024-12-20", "1000"), reading("2025-06-01", "2600"), reading("2025-12-10", "4300"),
		reading("2026-01-05", "4500"), reading("2026-07-01", "6300"), reading("2026-12-15", "7950"), reading("2027-01-10", "8200")}
	ys := MeterYears(KindElectricity, series, day("2027-01-20"))
	got := map[string]MeterYear{}
	for _, y := range ys {
		k := y.From.Format("2006")
		if y.Rolling {
			k = "rolling"
		}
		got[k] = y
	}
	if y, ok := got["2025"]; !ok || !y.Estimated || y.Units.LessThan(decimal.NewFromInt(3300)) || y.Units.GreaterThan(decimal.NewFromInt(3700)) {
		t.Errorf("2025 %+v (all %+v)", y, ys)
	}
	if y, ok := got["2026"]; !ok || y.Estimated {
		t.Errorf("2026 %+v", y)
	}
	if y, ok := got["rolling"]; !ok || !y.To.Equal(day("2027-01-11")) {
		t.Errorf("rolling %+v", y)
	}
	_ = time.Now
}

// The reswitch fallback without a notice period counts back one month by §188 BGB (31.03 → 29.02, not 02.03), and
// its note says what is true of the bonus; the Grundversorgung alert carries no price-increase law text.
func TestReswitchFallbackAndWording(t *testing.T) {
	c := Contract{ID: uuid.New(), Kind: KindElectricity, Provider: "Neustrom AG", SupplyType: SupplyNormal,
		SupplyFrom: ptr(day("2026-10-01")), MinTermUntil: ptr(day("2028-03-31"))}
	a := contractAlerts(alertInput{Law: de, C: c, Today: day("2028-02-01"), Locale: "en"})
	if len(a) != 1 || !strings.Contains(a[0].Title, "29.02.2028") || !a[0].Due.Equal(day("2028-02-08")) {
		t.Fatalf("reswitch %+v", a)
	}
	if strings.Contains(a[0].Notes, "bonus") || strings.Contains(a[0].Notes, "Bonus") {
		t.Errorf("a contract without a bonus: %s", a[0].Notes)
	}
	c.Bonus = Bonus{Amount: dec("100"), DueOn: ptr(day("2028-04-15"))}
	if a := contractAlerts(alertInput{Law: de, C: c, Today: day("2028-02-01"), Locale: "en"}); !strings.Contains(a[0].Notes, "expected by 15.04.2028") ||
		strings.Contains(a[0].Notes, "was paid") {
		t.Errorf("a bonus still due: %s", a[0].Notes)
	}
	c.Bonus.PaidOn = ptr(day("2027-11-02"))
	if a := contractAlerts(alertInput{Law: de, C: c, Today: day("2028-02-01"), Locale: "en"}); !strings.Contains(a[0].Notes, "paid on 02.11.2027") {
		t.Errorf("a paid bonus: %s", a[0].Notes)
	}
	basic := Contract{ID: uuid.New(), Provider: "Stadtwerke Musterstadt", SupplyType: SupplyBasic, SupplyFrom: ptr(day("2027-04-01"))}
	a = contractAlerts(alertInput{Law: de, C: basic, Today: day("2027-04-12"), Locale: "en", BasicLaw: basicLaw("en")})
	if len(a) != 1 || strings.Contains(a[0].Notes, "price increase") || strings.Contains(a[0].Notes, "§41") {
		t.Errorf("basic supply notes %+v", a)
	}
	prices := []Price{{ValidFrom: day("2027-04-01"), UnitPriceCt: dec("40")},
		{ValidFrom: day("2027-06-01"), UnitPriceCt: dec("44"), Cause: CauseAdjustment}}
	a = contractAlerts(alertInput{Law: de, C: basic, Prices: prices, Today: day("2027-05-10"), Locale: "en", BasicLaw: basicLaw("en"),
		ConfirmedSwitch: true})
	if len(a) != 1 || a[0].Name != "price_change" || !strings.Contains(a[0].Notes, "§5 Abs. 4") {
		t.Errorf("basic price change %+v", a)
	}
}

// A rejected suggestion (a closed tombstone) neither silences the Grundversorgung alert nor the reswitch reminder.
func TestAlertInputSkipsTombstones(t *testing.T) {
	s := newStory()
	letter := uuid.New()
	closed := time.Now()
	w := world{contracts: []Contract{s.old, s.basic, s.nu}, switches: []Switch{
		{ID: uuid.New(), MeterID: s.meter, FromID: &s.basic.ID, ToID: &s.nu.ID, Suggested: true, SuggestedBy: &letter, ClosedAt: &closed},
		{ID: uuid.New(), MeterID: s.meter, FromID: &s.nu.ID, Suggested: true, SuggestedBy: &letter},
	}}
	s.nu.ConfirmedOn = ptr(day("2027-04-10"))
	w.contracts[2] = s.nu
	svc := &Service{}
	if in := svc.alertInput(s.basic, w, day("2027-04-12")); in.ConfirmedSwitch {
		t.Error("a rejected suggestion confirmed the switch away from the basic supply")
	}
	if in := svc.alertInput(s.nu, w, day("2028-09-01")); in.NewerSwitch {
		t.Error("a suggested switch silenced the reswitch reminder")
	}
}

// An auto-added letter reading must fit the meter's readings around it.
func TestPlausibleReading(t *testing.T) {
	rs := []Reading{reading("2026-01-01", "10000"), reading("2026-07-01", "11800"), reading("2027-06-01", "15000")}
	for _, x := range []struct {
		on, v string
		want  bool
	}{
		{"2027-01-01", "13600", true},
		{"2027-01-01", "12.345", false}, // a copied thousands separator
		{"2027-01-01", "15100", false},  // above a later reading
		{"2025-06-01", "9000", true},    // before every reading
		{"2025-06-01", "10500", false},  // above the first one
		{"2027-09-01", "16000", true},   // after the last, at about the rate
		{"2027-09-01", "160000", false}, // ten times beyond the rate
	} {
		if got := plausibleReading(rs, day(x.on), decimal.RequireFromString(x.v)); got != x.want {
			t.Errorf("%s %s: %v, want %v", x.on, x.v, got, x.want)
		}
	}
}

// TestWithoutEnergyLaw: a household whose country has no energy-supply law keeps its contracts and
// switches, and gets no statutory step or alert (ADR 0004 §5): no final bill, refund, basic or
// substitute supply, price-notice or debit-after-end step; the contract's own minimum term still
// reminds.
func TestWithoutEnergyLaw(t *testing.T) {
	s := newStory()
	var none legal
	if a := contractAlerts(alertInput{Law: none, C: s.basic, Today: day("2027-04-12"), Locale: "en"}); len(a) != 0 {
		t.Errorf("basic supply alert without a law %+v", a)
	}
	sub := Contract{ID: uuid.New(), Provider: "Gasversorgung Musterstadt", SupplyType: SupplySubstitute, SupplyFrom: ptr(day("2027-02-01"))}
	if a := contractAlerts(alertInput{Law: none, C: sub, Today: day("2027-02-05"), Locale: "en"}); len(a) != 0 {
		t.Errorf("substitute supply alert without a law %+v", a)
	}
	if a := contractAlerts(alertInput{Law: none, C: s.nu, Today: day("2028-09-01"), Locale: "en"}); len(a) != 1 ||
		a[0].TaskKey != "utilities.reswitch:"+s.nu.ID.String()+":2028-11-04" {
		t.Errorf("the minimum term's reminder %+v", a)
	}
	end := s.old
	end.SupplyTo = ptr(day("2027-03-31"))
	in := switchInput{Law: none, Sw: s.sw, From: &end, Today: day("2027-04-20"), Locale: "en"}
	if steps := in.finalBillSteps(&end, StepFinalBillFrom, StepFinalLateFrom, StepRefundFrom); len(steps) != 0 {
		t.Errorf("final bill steps without a law %+v", steps)
	}
	if steps := switchSteps(in); slices.ContainsFunc(steps, func(st Step) bool { return st.Name == StepFinalBillFrom }) {
		t.Errorf("a switch without a law has a final bill step %+v", steps)
	}
	// Writes: a normal contract only, a meter-point id as given.
	c := Input{Kind: KindElectricity, Provider: "Stadtwerke Muster", SupplyType: SupplyBasic}
	if err := c.normalize(none); !errors.Is(err, ErrInvalid) {
		t.Errorf("a basic supply without a law: %v", err)
	}
	if err := c.normalize(de); err != nil {
		t.Errorf("a basic supply with the German law: %v", err)
	}
	m := MeterInput{Kind: KindElectricity, MaLo: "871 6800 0000 0000 0012 3"}
	if err := m.normalize(none); err != nil || m.MaLo != "87168000000000000123" {
		t.Errorf("a meter-point id without a law: %v %q", err, m.MaLo)
	}
	m = MeterInput{Kind: KindElectricity, MaLo: "871 6800 0000 0000 0012 3"}
	if err := m.normalize(de); !errors.Is(err, ErrInvalid) {
		t.Errorf("an EAN under the German law: %v", err)
	}
}
