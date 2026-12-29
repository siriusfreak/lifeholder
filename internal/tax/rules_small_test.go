package tax

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestTextsComplete reads workRuleVariants; the small checks join it here.
func init() { maps.Copy(workRuleVariants, smallRuleVariants) }

func bavWage(user uuid.UUID, gross, bav, employer string, vis scope.Visibility) WageSummary {
	w := employee(user, gross, vis)
	w.Certificate = false
	w.PayslipMonths = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	w.BAV, w.BAVChecked, w.BAVEmployer, w.BAVMonths = dec(bav), dec(bav), dec(employer), 12
	return w
}

func TestR110BAVSubsidy(t *testing.T) {
	cases := []struct {
		name, gross, bav, employer string
		variant, due, shortfall    string
	}{
		{"no subsidy line", "60000", "2400", "0", "none", "360.00", "360.00"},
		{"below 15 %", "60000", "2400", "200", "below", "360.00", "160.00"},
		{"15 % but below 20 %", "60000", "2400", "400", "low", "360.00", "0.00"},
		{"25 %: fine", "60000", "2400", "600", "", "360.00", "0.00"},
		// Above the BBG KV 2026 (69,750 €) the employer saves only RV + AV (10.6 %).
		{"above BBG KV", "80000", "2400", "0", "none", "254.40", "254.40"},
		// Above the BBG RV (101,400 €) nothing is saved: no duty.
		{"above BBG RV", "120000", "2400", "0", "", "0.00", "0.00"},
		// Only the SV-free part (4 % of the BBG RV = 4,056 €) saves contributions.
		{"above the SV-free cap", "60000", "6000", "0", "none", "608.40", "608.40"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := withWages(snapshot(2026), bavWage(ownerID, tc.gross, tc.bav, tc.employer, scope.Private))
			rc := NewRuleContext(s)
			chs := rc.BAVChecks()
			if len(chs) != 1 || chs[0].Due.StringFixed(2) != tc.due || chs[0].Shortfall.StringFixed(2) != tc.shortfall {
				t.Fatalf("checks %+v", chs)
			}
			ds := ruleBAVSubsidy(rc)
			if tc.variant == "" {
				if len(ds) != 0 {
					t.Fatalf("drafts %+v", ds)
				}
				return
			}
			if len(ds) != 1 || ds[0].Variant != tc.variant || !ds[0].Private || *ds[0].Person != ownerID {
				t.Fatalf("drafts %+v", ds)
			}
		})
	}
	// Regression (review): a Gesamt-Brutto that already holds the conversion (BAVInGross) is not
	// counted twice — 68,000 € incl. 3,000 € stays below the BBG KV, so 15 % is due, not 10.6 %.
	w := bavWage(ownerID, "68000", "3000", "318", scope.Private)
	w.BAVInGross = dec("3000")
	chs := NewRuleContext(withWages(snapshot(2026), w)).BAVChecks()
	if len(chs) != 1 || chs[0].DueRate.String() != "0.15" || chs[0].Status != BAVBelow {
		t.Fatalf("Gesamt-Brutto %+v", chs)
	}
	// Regression (review): payslips the layout parser did not read (LLM, manual) cannot tell the
	// employer's line apart — no «none» hint from them.
	w = bavWage(ownerID, "60000", "2400", "0", scope.Private)
	w.BAVChecked, w.BAVMonths = dec("0"), 0
	if chs := NewRuleContext(withWages(snapshot(2026), w)).BAVChecks(); len(chs) != 0 {
		t.Errorf("unread payslips %+v", chs)
	}
	// No Entgeltumwandlung (or only a certificate, which prints none): no check.
	if chs := NewRuleContext(withWages(snapshot(2026), employee(ownerID, "60000", scope.Household))).BAVChecks(); len(chs) != 0 {
		t.Errorf("checks without bAV %+v", chs)
	}
}

func withItem(s Snapshot, person uuid.UUID, cat Category, amount string) Snapshot {
	it := Item{ID: uuid.New(), OwnerID: person, Visibility: scope.Household, YearID: s.Year.ID, Category: cat,
		Description: "x", Amount: dec(amount), DeductibleShare: dec("1"), Status: ItemConfirmed, Origin: "manual"}
	if cat.PerPerson() {
		it.PersonUserID = &person
	}
	s.Items = append(s.Items, it)
	return s
}

func TestR111Freibetrag(t *testing.T) {
	// Last year's figures for the running year, while 30.11. is still ahead: only December is left.
	s := withWages(snapshot(2025), employee(ownerID, "62000", scope.Household), employee(spouseID, "41500", scope.Household))
	s = withItem(s, ownerID, CatArbeitsmittel, "3000")
	s = withItem(s, ownerID, CatSpende, "500")
	rc := NewRuleContext(s)
	fp, ok := rc.FreibetragProjection()
	if !ok || fp.Variant != "current" || fp.TargetYear != 2026 || fp.Months != 1 || !fp.Deadline.Equal(day(2026, 11, 30)) {
		t.Fatalf("projection %+v", fp)
	}
	// Owner: 3,000 − 1,230 Pauschbetrag (2025) = 1,770; the donations 500 − 2 × 36 = 428 split in half.
	if fp.Persons[0].WKOver.StringFixed(2) != "1770.00" || fp.SA.StringFixed(2) != "428.00" ||
		fp.Persons[0].Total.StringFixed(2) != "1984.00" || fp.Persons[1].Total.StringFixed(2) != "214.00" || !fp.Eligible {
		t.Fatalf("amounts %+v", fp)
	}
	ds := ruleFreibetrag39a(rc)
	if len(ds) != 1 || ds[0].Variant != "current" || ds[0].Key != "2026" || ds[0].Params["amount_eur"] != "2198.00" ||
		!strings.Contains(ds[0].Params["split"], "Vera: 1984 €") || ds[0].Deadline == nil {
		t.Fatalf("drafts %+v", ds)
	}

	// Regression (review): applied in January the Freibetrag counts from 1 January (§39a Abs. 2
	// Satz 7): twelve months, not eleven.
	sj := s
	sj.Today = time.Date(2026, 1, 15, 9, 0, 0, 0, time.UTC)
	if fpj, ok := NewRuleContext(sj).FreibetragProjection(); !ok || fpj.Months != 12 {
		t.Fatalf("January %+v", fpj)
	}
	// Regression (review): a spouse without wages has no ELStAM to carry half (§39a Abs. 3 Satz 3):
	// the earner takes all 428 € of the shared items.
	ss := withWages(snapshot(2025), employee(ownerID, "62000", scope.Household))
	ss = withItem(ss, ownerID, CatArbeitsmittel, "3000")
	ss = withItem(ss, ownerID, CatSpende, "500")
	fps, ok := NewRuleContext(ss).FreibetragProjection()
	if !ok || len(fps.Persons) != 2 {
		t.Fatalf("sole earner %+v", fps)
	}
	for _, p := range fps.Persons {
		want := "0.00"
		if p.PersonID == ownerID {
			want = "2198.00"
		}
		if p.Total.StringFixed(2) != want {
			t.Errorf("sole earner %s total %s, want %s", p.Person, p.Total.StringFixed(2), want)
		}
	}

	// From 1 November the running year's figures project next year.
	s2 := withWages(snapshot(2026), employee(ownerID, "62000", scope.Household))
	s2 = withItem(s2, ownerID, CatArbeitsmittel, "3000")
	fp2, ok := NewRuleContext(s2).FreibetragProjection()
	if !ok || fp2.Variant != "next" || fp2.TargetYear != 2027 || fp2.Months != 12 || !fp2.OpensOn.Equal(day(2026, 11, 1)) ||
		fp2.Persons[0].WKOver.StringFixed(2) != "1770.00" {
		t.Fatalf("next %+v", fp2)
	}
	// Before November the running year is not projected yet; a year two back is not either.
	s2.Today = time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)
	if _, ok := NewRuleContext(s2).FreibetragProjection(); ok {
		t.Error("projected before 1 November")
	}
	s3 := snapshot(2025)
	s3.Today = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, ok := NewRuleContext(s3).FreibetragProjection(); ok {
		t.Error("projected the running year after 30.11.")
	}
	// Without wages the Antragsgrenze counts only the donations: below 600 €.
	s4 := withItem(snapshot(2025), ownerID, CatSpende, "400")
	ds4 := ruleFreibetrag39a(NewRuleContext(s4))
	if len(ds4) != 1 || ds4[0].Variant != "below_limit" {
		t.Fatalf("below limit %+v", ds4)
	}
	// Nothing worth applying for: no finding.
	if ds := ruleFreibetrag39a(NewRuleContext(withWages(snapshot(2025), employee(ownerID, "40000", scope.Household)))); len(ds) != 0 {
		t.Errorf("no deductions %+v", ds)
	}
}

func TestR112FSASplit(t *testing.T) {
	s := snapshot(2026)
	s.Facts.Capital = []BrokerYear{
		{UserID: ownerID, Broker: "Beispielbank", Income: dec("1500"), AllowanceUsed: dec("1000"), KapESt: dec("125"), Visibility: scope.Household},
		{UserID: spouseID, Broker: "ING", Income: dec("296"), AllowanceUsed: dec("296"), Visibility: scope.Household},
		{UserID: ownerID, Broker: "IBKR", Foreign: true, Income: dec("800"), Visibility: scope.Private},
	}
	rc := NewRuleContext(s)
	fp, ok := rc.FSAProposal()
	if !ok || !fp.Joint || len(fp.Rows) != 2 || fp.Rows[0].Broker != "Beispielbank" || fp.Rows[0].Proposed.StringFixed(2) != "1700.00" ||
		fp.Rows[1].Proposed.StringFixed(2) != "300.00" || !fp.NeedsChange || fp.Foreign.StringFixed(2) != "800.00" {
		t.Fatalf("proposal %+v", fp)
	}
	ds := ruleFSASplit(rc)
	if len(ds) != 1 || ds[0].Variant != "reallocate" || ds[0].Params["split"] != "Beispielbank 1700 €, ING 300 €" || ds[0].Private {
		t.Fatalf("drafts %+v", ds)
	}
	// Nothing withheld: the Q4 look ahead (and nothing before October).
	s.Facts.Capital[0].KapESt = dec("0")
	if ds := ruleFSASplit(NewRuleContext(s)); len(ds) != 1 || ds[0].Variant != "plan" {
		t.Fatalf("plan %+v", ds)
	}
	s.Today = time.Date(2026, 9, 30, 9, 0, 0, 0, time.UTC)
	if ds := ruleFSASplit(NewRuleContext(s)); len(ds) != 0 {
		t.Fatalf("before Q4 %+v", ds)
	}
	// A private account keeps the finding private; only foreign brokers: no proposal.
	s.Facts.Capital[0].KapESt, s.Facts.Capital[0].Visibility = dec("125"), scope.Private
	if ds := ruleFSASplit(NewRuleContext(s)); len(ds) != 1 || !ds[0].Private {
		t.Fatalf("private %+v", ds)
	}
	s.Facts.Capital = s.Facts.Capital[2:]
	if _, ok := NewRuleContext(s).FSAProposal(); ok {
		t.Error("proposal for a foreign broker only")
	}
}

func TestR113ChurchTax(t *testing.T) {
	s := snapshot(2026)
	s.Persons[1].Church = ChurchEv
	w := employee(ownerID, "60000", scope.Private)
	w.KiSt = dec("810")
	s = withWages(s, w, employee(spouseID, "40000", scope.Household))
	s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "Beispielbank", Income: dec("1500"), KiSt: dec("9"), Visibility: scope.Household}}
	ds := ruleChurchTax(NewRuleContext(s))
	got := map[string]Draft{}
	for _, d := range ds {
		got[d.Variant] = d
	}
	if len(ds) != 3 || !got["wage"].Private || got["wage"].Params["wage_eur"] != "810.00" || got["capital"].Form != FormKAP ||
		*got["not_withheld"].Person != spouseID || got["not_withheld"].Private {
		t.Fatalf("drafts %+v", ds)
	}
	// A member whose payroll withholds church tax: nothing.
	s.Persons[0].Church = ChurchRk
	s.Facts.Capital = nil
	s.Persons[1].Church = ChurchNone
	if ds := ruleChurchTax(NewRuleContext(s)); len(ds) != 0 {
		t.Fatalf("members %+v", ds)
	}
}

func TestSmallTextsRender(t *testing.T) {
	for _, loc := range []Locale{LocaleRU, LocaleEN} {
		title, detail := RenderFinding(Finding{RuleID: "R111", Variant: "next", Params: map[string]string{"target": "2027",
			"base": "2026", "amount_eur": "1984", "split": "Vera: 1984 €", "months": "12", "net_eur": "60", "test_eur": "9000",
			"limit_eur": "600", "deadline": "2027-11-30", "date": "2026-11-01"}}, loc)
		if strings.Contains(title+detail, "{") || !strings.Contains(detail, "2027") {
			t.Errorf("%s: %q %q", loc, title, detail)
		}
	}
	title, notes := elsterTaskText(LocaleEN, 2025, "23.11.2026", "23.12.2026")
	if !strings.Contains(title, "2025") || !strings.Contains(notes, "23.12.2026") || !strings.Contains(notes, "§122a") {
		t.Errorf("task %q %q", title, notes)
	}
}

func TestSmallChecksToAPI(t *testing.T) {
	s := withWages(snapshot(2026), bavWage(ownerID, "60000", "2400", "200", scope.Private))
	s = withItem(s, ownerID, CatArbeitsmittel, "3000")
	s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "Beispielbank", Income: dec("100"), Visibility: scope.Household}}
	rc := NewRuleContext(s)
	fp, _ := rc.FreibetragProjection()
	fsa, _ := rc.FSAProposal()
	issued := day(2026, 11, 17)
	out := smallChecksToAPI(SmallChecks{Year: 2026, Today: today, BAV: rc.BAVChecks(), Freibetrag: &fp, FSA: &fsa,
		Elster: []ElsterNotice{{EmailID: uuid.New(), ProvidedOn: day(2026, 11, 18), TaxYear: 2025, IssuedOn: &issued,
			Bekanntgabe: day(2026, 11, 23), AppealUntil: day(2026, 12, 23)}}})
	if len(out.Bav) != 1 || out.Bav[0].Status != "below" || out.Bav[0].Due != "360.00" || out.Freibetrag == nil ||
		out.Freibetrag.TargetYear != 2027 || out.Fsa == nil || out.Fsa.Rows[0].Proposed != "2000.00" ||
		len(out.Elster) != 1 || !out.Elster[0].AppealOpen || *out.Elster[0].TaxYear != 2025 || out.Kist == nil {
		t.Fatalf("api %+v", out)
	}
}
