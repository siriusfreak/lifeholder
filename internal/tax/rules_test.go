package tax

import (
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Each rule gets a table of snapshots with the variant (or absence) it must produce.
type ruleCase struct {
	name  string
	snap  func() Snapshot
	want  []string // variants of the produced drafts, in order ("" = default text); nil = no draft
	check func(t *testing.T, ds []Draft)
}

func runRuleCases(t *testing.T, rule func(*RuleContext) []Draft, cases []ruleCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := run(rule, c.snap())
			var got []string
			for _, d := range ds {
				got = append(got, d.Variant)
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") || len(got) != len(c.want) {
				t.Fatalf("variants %q, want %q", got, c.want)
			}
			if c.check != nil {
				c.check(t, ds)
			}
		})
	}
}

func withWages(s Snapshot, ws ...WageSummary) Snapshot {
	s.Facts.Wages = append(s.Facts.Wages, ws...)
	return s
}

func TestR001Filing(t *testing.T) {
	runRuleCases(t, ruleFiling, []ruleCase{
		{"voluntary with refund", func() Snapshot {
			return withWages(snapshot(2025), employee(ownerID, "50000", scope.Household))
		}, []string{"voluntary"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect == nil || !ds[0].Effect.IsPositive() || date(*ds[0].Deadline) != "2029-12-31" {
				t.Errorf("effect %v deadline %v", ds[0].Effect, ds[0].Deadline)
			}
		}},
		{"III/V obliged, 2026 not yet due", func() Snapshot {
			s := snapshot(2026)
			s.Persons[0].TaxClass, s.Persons[1].TaxClass = "III", "V"
			return s
		}, []string{"obliged"}, func(t *testing.T, ds []Draft) {
			if ds[0].Severity != SevAction || ds[0].Params["classes"] != "III/V" || date(*ds[0].Deadline) != "2027-08-02" {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"III/V 2025 overdue without advisor", func() Snapshot {
			s := snapshot(2025)
			s.Persons[0].TaxClass, s.Persons[1].TaxClass = "III", "V"
			return s
		}, []string{"overdue"}, nil},
		{"with advisor the 2025 deadline is 01.03.2027", func() Snapshot {
			s := snapshot(2025)
			s.Persons[0].TaxClass = "IV_F"
			s.Year.WithAdvisor = true
			return s
		}, []string{"obliged"}, func(t *testing.T, ds []Draft) {
			if date(*ds[0].Deadline) != "2027-03-01" {
				t.Errorf("deadline %s", date(*ds[0].Deadline))
			}
		}},
		{"Faktor from payroll", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.Faktor = true
			return withWages(snapshot(2026), w)
		}, []string{"obliged"}, nil},
		{"filed year: nothing", func() Snapshot {
			s := snapshot(2025)
			s.Year.Status = StatusFiled
			return s
		}, nil, nil},
	})
}

func TestR002WageCertificate(t *testing.T) {
	runRuleCases(t, ruleWageCertificate, []ruleCase{
		{"no data for both", func() Snapshot { return snapshot(2025) }, []string{"missing", "missing"}, nil},
		{"certificate for owner, spouse not employed", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household))
			s.Persons[1].Employed = false
			return s
		}, nil, nil},
		{"payslips only (private)", func() Snapshot {
			w := employee(ownerID, "50000", scope.Private)
			w.Certificate = false
			s := withWages(snapshot(2025), w)
			s.Persons[1].Employed = false
			return s
		}, []string{"payslips"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private {
				t.Error("derived from private payslips but not private")
			}
		}},
		{"payslips only: employer and months in the text", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.Certificate, w.PayslipMonths = false, []int{1, 2, 3, 4, 5, 6}
			s := withWages(snapshot(2025), w)
			s.Persons[1].Employed = false
			return s
		}, []string{"payslips"}, func(t *testing.T, ds []Draft) {
			title, _ := RenderFinding(Finding{RuleID: "R002", Variant: ds[0].Variant, Params: ds[0].Params}, LocaleRU)
			if ds[0].Params["n"] != "6" || ds[0].Params["months"] != "01–06" || !strings.Contains(title, "ACME GmbH") ||
				!strings.Contains(title, "6 листкам") {
				t.Errorf("%v %q", ds[0].Params, title)
			}
		}},
		{"certificate for part of the year, payslips for the rest, a mismatch and a misread payslip", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.CertificateSpans, w.PayslipMonths = []MonthSpan{{From: 1, To: 6}}, []int{7, 8, 9, 11}
			w.Mismatch, w.NeedsReview = dec("-120.50"), 1
			s := withWages(snapshot(2025), w)
			s.Persons[1].Employed = false
			return s
		}, []string{"partial", "mismatch", "review"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["cert_months"] != "01.01.–30.06." || ds[0].Params["months"] != "07–09, 11" ||
				ds[1].Params["diff_eur"] != "120.50" || ds[2].Severity != SevWarn {
				t.Errorf("%v %v %v", ds[0].Params, ds[1].Params, ds[2])
			}
			// Findings are stored per (rule, key): the three must not overwrite each other.
			keys := map[string]bool{}
			for _, d := range ds {
				if keys[d.Key] {
					t.Errorf("key %q used twice", d.Key)
				}
				keys[d.Key] = true
			}
		}},
		{"payslips restated later, wages before the first payslip uncovered (audit 2026-11)", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.CertificateSpans, w.PayslipMonths = []MonthSpan{{From: 2, To: 12}}, []int{}
			w.Restated, w.Uncovered, w.UncoveredBefore, w.UncoveredMonth = dec("-770"), dec("9000"), 2, 12
			s := withWages(snapshot(2025), w)
			s.Persons[1].Employed = false
			return s
		}, []string{"nb_corrections", "gap"}, func(t *testing.T, ds []Draft) {
			if ds[0].Severity != SevInfo || ds[0].Params["diff_eur"] != "770.00" || ds[1].Severity != SevWarn ||
				ds[1].Params["gap_eur"] != "9000.00" || ds[1].Params["before"] != "02/2025" || ds[1].Params["month"] != "12/2025" ||
				ds[0].Key == ds[1].Key {
				t.Errorf("%+v %+v", ds[0], ds[1])
			}
			title, detail := RenderFinding(Finding{RuleID: "R002", Variant: "gap", Params: ds[1].Params}, LocaleEN)
			if !strings.Contains(title, "ACME GmbH") || !strings.Contains(detail, "02/2025") {
				t.Errorf("%q %q", title, detail)
			}
		}},
		{"two certificates sharing a month: the days are shown", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.CertificateSpans = []MonthSpan{{From: 1, To: 6, FromDay: 1, ToDay: 15}, {From: 6, To: 12, FromDay: 16, ToDay: 31}}
			w.PayslipMonths = []int{}
			s := withWages(snapshot(2025), w)
			s.Persons[1].Employed = false
			return s
		}, nil, nil},
		{"partial with day spans", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.CertificateSpans, w.PayslipMonths = []MonthSpan{{From: 1, To: 6, FromDay: 1, ToDay: 15}}, []int{7}
			s := withWages(snapshot(2025), w)
			s.Persons[1].Employed = false
			return s
		}, []string{"partial"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["cert_months"] != "01.01.–15.06." {
				t.Errorf("%v", ds[0].Params)
			}
		}},
		{"two employers: one certificate, one without", func() Snapshot {
			a := employee(ownerID, "20000", scope.Household)
			a.Employer, a.CertificateSpans = "Alpha GmbH", []MonthSpan{{From: 1, To: 3}}
			b := employee(ownerID, "30000", scope.Household)
			b.Employer, b.Certificate, b.PayslipMonths = "Beta AG", false, []int{4, 5, 6}
			s := withWages(snapshot(2025), a, b)
			s.Persons[1].Employed = false
			return s
		}, []string{"payslips"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["employer"] != "Beta AG" {
				t.Errorf("%v", ds[0].Params)
			}
		}},
		{"scan of the certificate only", func() Snapshot {
			s := snapshot(2025)
			s.Persons[1].Employed = false
			s.Facts.Documents = []TaxDocument{{ID: uuid.New(), UserID: ownerID, DocType: "lstb", Visibility: scope.Household}}
			return s
		}, []string{"document_only"}, nil},
	})
}

func TestR005ItemsWithoutEvidence(t *testing.T) {
	item := func(st ItemStatus, ev bool) Item {
		it := Item{ID: uuid.New(), Category: CatArbeitsmittel, Description: "Monitor", Amount: dec("279"),
			DeductibleShare: dec("1"), Status: st, Visibility: scope.Household, PersonUserID: &ownerID}
		if ev {
			it.Evidence = []EvidenceLink{{Kind: "transaction", ToID: uuid.New()}}
		}
		return it
	}
	runRuleCases(t, ruleItemsWithoutEvidence, []ruleCase{
		{"confirmed without evidence", func() Snapshot {
			s := snapshot(2025)
			s.Items = []Item{item(ItemConfirmed, false), item(ItemConfirmed, true), item(ItemSuggested, false)}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Form != FormN || ds[0].Severity != SevWarn {
				t.Errorf("%+v", ds[0])
			}
		}},
	})
}

func TestR010R011Workdays(t *testing.T) {
	workdays := func(office, home int, km string, vis scope.Visibility) Snapshot {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: office, HomeofficeDays: home, CommuteKm: dec(km), Visibility: vis}}
		return s
	}
	runRuleCases(t, ruleCommute, []ruleCase{
		{"office days with km", func() Snapshot { return workdays(72, 148, "14", scope.Household) }, []string{""},
			func(t *testing.T, ds []Draft) {
				if ds[0].Params["amount_eur"] != "302.40" || ds[0].Private {
					t.Errorf("%+v", ds[0])
				}
			}},
		{"km from the person settings win", func() Snapshot {
			s := workdays(72, 0, "0", scope.Household)
			s.Persons[0].CommuteKm = dec("14")
			return s
		}, []string{""}, nil},
		{"km unknown", func() Snapshot { return workdays(72, 0, "0", scope.Private) }, []string{"no_km"},
			func(t *testing.T, ds []Draft) {
				if !ds[0].Private {
					t.Error("private calendar data")
				}
			}},
		{"no office days", func() Snapshot { return workdays(0, 200, "14", scope.Household) }, nil, nil},
	})
	runRuleCases(t, ruleHomeoffice, []ruleCase{
		{"148 days", func() Snapshot { return workdays(72, 148, "30", scope.Household) }, []string{""},
			func(t *testing.T, ds []Draft) {
				if ds[0].Params["amount_eur"] != "888.00" {
					t.Errorf("%v", ds[0].Params)
				}
				// With the commute (72 × 9.80 = 705.60) the WK exceed the lump sum: home office saves tax.
				if ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
					t.Errorf("effect %v", ds[0].Effect)
				}
			}},
		{"capped and too many days", func() Snapshot { return workdays(30, 220, "14", scope.Household) }, []string{"capped", "too_many"}, nil},
		{"below the lump sum: no effect", func() Snapshot { return workdays(72, 148, "14", scope.Household) }, []string{""},
			func(t *testing.T, ds []Draft) {
				if ds[0].Effect != nil {
					t.Errorf("effect %s although 302.40 + 888 < 1,230", ds[0].Effect)
				}
			}},
		{"none", func() Snapshot { return workdays(72, 0, "14", scope.Household) }, nil, nil},
	})
}

func TestR012LumpSum(t *testing.T) {
	runRuleCases(t, ruleLumpSum, []ruleCase{
		{"lump sum applies", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household))
			s.Persons = s.Persons[:1]
			return s
		}, []string{"lump_sum"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect != nil {
				t.Error("no effect when the lump sum applies")
			}
		}},
		{"itemised", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household))
			s.Persons = s.Persons[:1]
			s.Items = []Item{{ID: uuid.New(), Category: CatArbeitsmittel, Description: "Laptop", Amount: dec("2000"),
				DeductibleShare: dec("1"), Status: ItemConfirmed, PersonUserID: &ownerID, Visibility: scope.Household}}
			return s
		}, []string{"itemised"}, func(t *testing.T, ds []Draft) {
			// 770 above the lump sum at the 2025 marginal rate of this income (~30 %).
			if ds[0].Params["above_eur"] != "770.00" || ds[0].Effect == nil || ds[0].Effect.LessThan(dec("150")) {
				t.Errorf("%v effect %v", ds[0].Params, ds[0].Effect)
			}
		}},
	})
}

func TestR014Subscriptions(t *testing.T) {
	ins, tel, tx1 := uuid.New(), uuid.New(), uuid.New()
	paid := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	base := func() Snapshot {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		s.Facts.Subscriptions = []SubscriptionTax{
			{ID: ins, UserID: ownerID, Name: "HUK Haftpflicht", Kind: "vorsorge", Share: dec("1"), Paid: dec("84"),
				Deductible: dec("84"), Charges: 12, LastPaid: &paid, Evidence: []EvidenceKey{{Kind: "transaction", ID: tx1}},
				Visibility: scope.Household},
			{ID: tel, UserID: ownerID, Name: "Telekom", Kind: "werbungskosten", Share: dec("0.2"), Paid: dec("480"),
				Deductible: dec("96"), Charges: 12, Visibility: scope.Private},
			{ID: uuid.New(), UserID: uuid.New(), Name: "not a person", Kind: "vorsorge", Share: dec("1"), Paid: dec("1"), Deductible: dec("1")},
			{ID: uuid.New(), UserID: ownerID, Name: "nothing paid", Kind: "vorsorge", Share: dec("1")},
		}
		return s
	}
	runRuleCases(t, ruleSubscriptions, []ruleCase{
		{"Werbungskosten only: insurances go through the register", base, []string{"werbungskosten"}, func(t *testing.T, ds []Draft) {
			w := ds[0]
			if w.Form != FormN || w.Suggest[0].Category != CatWKOther || !w.Suggest[0].Amount.Equal(dec("96")) ||
				!w.Suggest[0].Private || w.Params["share"] != "20" || !w.Private || w.Suggest[0].Kz != "380" {
				t.Fatalf("werbungskosten %+v", w)
			}
		}},
		{"decided items end the suggestion", func() Snapshot {
			s := base()
			s.Items = []Item{{OriginKey: "subscription:" + ins.String(), Status: ItemConfirmed},
				{OriginKey: "subscription:" + tel.String(), Status: ItemRejected}}
			return s
		}, nil, nil},
	})
	telecom := func(monthly, share string, cat string) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			paid := dec(monthly).Mul(dec("12"))
			s.Facts.Subscriptions = []SubscriptionTax{{ID: tel, UserID: ownerID, Name: "Telekom", Kind: "werbungskosten",
				Category: cat, Share: dec(share), Paid: paid, Deductible: paid.Mul(dec(share)), Charges: 12,
				Visibility: scope.Household}}
			return s
		}
	}
	amount := func(want string) func(t *testing.T, ds []Draft) {
		return func(t *testing.T, ds []Draft) {
			if got := ds[0].Suggest[0].Amount; !got.Equal(dec(want)) {
				t.Fatalf("amount %s, want %s", got, want)
			}
		}
	}
	runRuleCases(t, ruleSubscriptions, []ruleCase{
		{"telecom 50 €/month at 20 % → 120 € (under the cap)", telecom("50", "0.2", "telecom"), []string{"werbungskosten"}, amount("120")},
		{"telecom 150 €/month at 20 % → capped at 20 €/month", telecom("150", "0.2", "telecom"), []string{"werbungskosten"}, amount("240")},
		{"telecom at 50 % → as set, itemised record needed", telecom("50", "0.5", "telecom"), []string{"needs_itemised_record"}, amount("300")},
		{"software at 100 % → uncapped", telecom("150", "1", "software"), []string{"werbungskosten"}, amount("1800")},
		{"an insurance marked Werbungskosten counts through its policy (R036), not here", telecom("10", "1", "insurance"), nil, nil},
	})
}

// regPurchase is a stored purchase with one classified line per spec, for the pure rule tests.
func regPurchase(owner uuid.UUID, vis scope.Visibility, merchant string, paid time.Time, lines ...lineSpec) Purchase {
	p := Purchase{ID: uuid.New(), OwnerID: owner, Visibility: vis, Year: paid.Year(), Merchant: merchant,
		MerchantNorm: normMerchant(merchant), PaidOn: paid, Currency: "EUR", Status: PurchasePaid, PaymentChannel: "bank",
		LineSource: "receipt", Members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment, OwnerID: owner}}}
	for i, ls := range lines {
		l := PurchaseLine{ID: uuid.New(), OwnerID: owner, Visibility: vis, PurchaseID: p.ID, LineNo: i, Description: ls.desc,
			Decision: DecisionPending, Class: LineClass{Category: ls.cat, Subcategory: ls.sub, Confidence: conf("0.9"), Classifier: "llm:x"}}
		if ls.conf != "" {
			l.Class.Confidence = conf(ls.conf)
		}
		if ls.amount != "" {
			l.AmountEUR = ptr(dec(ls.amount))
		}
		if ls.refunded != "" {
			l.RefundedEUR = dec(ls.refunded)
		}
		p.Lines = append(p.Lines, l)
	}
	return p
}

func TestR013WorkExpenses(t *testing.T) {
	monitor := regPurchase(ownerID, scope.Private, "Amazon", time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Monitor 27\"", amount: "279", cat: LineArbeitsmittel, sub: "peripheral"},
		lineSpec{desc: "Bio Kaffee", amount: "19", cat: LineNone})
	mac := regPurchase(ownerID, scope.Household, "Apple", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "MacBook", amount: "2499", cat: LineArbeitsmittel, sub: "computer"})
	stranger := regPurchase(uuid.New(), scope.Household, "Thalia", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Buch", amount: "20", cat: LineArbeitsmittel, sub: "literature"})
	unsure := regPurchase(ownerID, scope.Private, "Otto", time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Lampe", amount: "40", cat: LineArbeitsmittel, sub: "other", conf: "0.3"})
	nextYear := regPurchase(ownerID, scope.Private, "Apple", time.Date(2025, 12, 29, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Webcam", amount: "89", cat: LineArbeitsmittel, sub: "peripheral"})
	nextYear.AcquiredOn = ptr(time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC))
	base := func() Snapshot {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: 100, CommuteKm: dec("20"), Visibility: scope.Household}}
		s.Facts.Purchases = []Purchase{monitor, mac, stranger, unsure, nextYear}
		return s
	}
	runRuleCases(t, ruleWorkExpenses, []ruleCase{
		{"suggests items with evidence, share and Kz", base, []string{""}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if len(d.Suggest) != 2 || d.Params["over_gwg"] != "2" || !d.Private {
				t.Fatalf("%+v", d)
			}
			m, a := d.Suggest[0], d.Suggest[1]
			if m.OriginKey != "purchase:"+monitor.ID.String()+":0" || m.Evidence[0].Role != rolePayment || !m.Private ||
				m.Kz != "320" || m.PurchaseLineID == nil || !m.Amount.Equal(dec("279")) || !m.Sync {
				t.Errorf("monitor %+v", m)
			}
			// MacBook: 1-year rule at the default 50 %.
			if !a.Amount.Equal(dec("1249.50")) || a.Private || !strings.Contains(a.Description, "(50 %)") ||
				a.DedupeKey != "transaction:"+mac.Members[0].SubjectID.String()+"#0" {
				t.Errorf("mac %+v", a)
			}
			if d.Effect == nil || !d.Effect.IsPositive() {
				t.Errorf("effect %v", d.Effect)
			}
		}},
		{"decided lines and items end the suggestion", func() Snapshot {
			s := base()
			s.Facts.Purchases[0].Lines[0].Decision = DecisionRejected
			s.Items = []Item{{PurchaseLineID: &s.Facts.Purchases[1].Lines[0].ID, Status: ItemConfirmed}}
			return s
		}, nil, nil},
		{"a legacy bank-rule item covers the payment", func() Snapshot {
			s := base()
			s.Facts.Purchases = s.Facts.Purchases[:1]
			s.Items = []Item{{OriginKey: "transaction:" + monitor.Members[0].SubjectID.String(), Status: ItemConfirmed}}
			return s
		}, nil, nil},
		{"delivery year", func() Snapshot {
			s := base()
			s.Year.Year, s.Params = 2026, mustParams(t, 2026)
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if len(ds[0].Suggest) != 1 || !strings.Contains(ds[0].Suggest[0].Description, "Webcam") {
				t.Errorf("%+v", ds[0].Suggest)
			}
		}},
	})
}

func TestRegisterHintsAndRefunds(t *testing.T) {
	fx := regPurchase(ownerID, scope.Private, "Udemy", time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Go course", cat: LineFortbildung, sub: "course"})
	fx.Flags, fx.AmountOrig, fx.Currency = []string{FlagNeedsFX}, dec("14.99"), "USD"
	webcam := regPurchase(ownerID, scope.Private, "Amazon", time.Date(2025, 12, 29, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Webcam", amount: "89", cat: LineArbeitsmittel, sub: "peripheral"})
	webcam.AcquiredOn = ptr(time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC))
	unpaid := regPurchase(ownerID, scope.Household, "Malermeister", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Malerarbeiten", amount: "1000", cat: LineHandwerker})
	unpaid.Status = PurchaseUnpaid
	runRuleCases(t, ruleRegisterHints, []ruleCase{
		{"fx, year boundary, unpaid", func() Snapshot {
			s := snapshot(2026)
			fx2 := fx
			fx2.Year, fx2.PaidOn = 2026, time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
			s.Facts.Purchases = []Purchase{fx2, webcam, unpaid}
			return s
		}, []string{"year_boundary", "fx", "unpaid"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private || ds[2].Private || ds[0].Params["tax_year"] != "2026" {
				t.Errorf("%+v", ds)
			}
		}},
	})
	// A foreign-currency line nobody classified yet (a dish, a hosting cent) asks for no EUR amount.
	dish := regPurchase(ownerID, scope.Private, "Trattoria", time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Pasta", cat: LineUnclassified})
	dish.Flags, dish.AmountOrig, dish.Currency, dish.Year = []string{FlagNeedsFX}, dec("18.50"), "CHF", 2026
	runRuleCases(t, ruleRegisterHints, []ruleCase{
		{"fx of an unclassified line", func() Snapshot {
			s := snapshot(2026)
			s.Facts.Purchases = []Purchase{dish}
			return s
		}, nil, nil},
	})
	// A refund booked the year after an accepted purchase: a negative adjustment in the refund year.
	monitor := regPurchase(ownerID, scope.Private, "Amazon", time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Monitor", amount: "300", refunded: "100", cat: LineArbeitsmittel, sub: "peripheral"})
	monitor.Flags = []string{FlagLateRefund}
	monitor.Lines[0].Decision = DecisionAccepted
	monitor.Lines[0].WorkShare = ptr(dec("0.5"))
	runRuleCases(t, ruleLateRefunds, []ruleCase{
		{"refund next year", func() Snapshot {
			s := snapshot(2026)
			s.Facts.Purchases = []Purchase{monitor}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			it := ds[0].Suggest[0]
			if !it.Adjustment || !it.Amount.Equal(dec("-50")) || it.Category != CatArbeitsmittel {
				t.Errorf("%+v", it)
			}
		}},
		{"nothing in the paid year", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Purchases = []Purchase{monitor}
			return s
		}, nil, nil},
	})
	// The paid year keeps the full amount.
	lc := calcLine(monitor, monitor.Lines[0], false, mustParams(t, 2025))
	if !lc.Deductible.Equal(dec("150")) || !lc.LateRefund.Equal(dec("100")) {
		t.Errorf("late refund calc %+v", lc)
	}
}

func TestR015AssetsAndR016(t *testing.T) {
	asset := Asset{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, PersonUserID: ownerID, LineID: ptr(uuid.New()),
		Description: "Bürostuhl", AcquiredOn: time.Date(2025, 9, 15, 0, 0, 0, 0, time.UTC), CostEUR: dec("1190"),
		WorkShare: dec("1"), UsefulLifeMonths: 156}
	runRuleCases(t, ruleAssets, []ruleCase{
		{"first year is the line's own item", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Assets = []Asset{asset}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if len(ds[0].Suggest) != 0 || ds[0].Params["amount_eur"] != "30.51" {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"second year confirmed by itself", func() Snapshot {
			s := snapshot(2026)
			s.Facts.Assets = []Asset{asset}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			it := ds[0].Suggest[0]
			if it.Status != ItemConfirmed || !it.Amount.Equal(dec("91.54")) || it.AssetID == nil || it.Private {
				t.Errorf("%+v", it)
			}
		}},
	})
	big := regPurchase(ownerID, scope.Household, "Apple", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "MacBook", amount: "2499", cat: LineArbeitsmittel, sub: "computer"})
	runRuleCases(t, rulePauschbetrag, []ruleCase{
		{"beats if accepted", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			s.Facts.Purchases = []Purchase{big}
			return s
		}, []string{"beats_if_accepted"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["suggested_eur"] != "1249.50" || ds[0].Effect != nil {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"nothing without register data", func() Snapshot {
			return withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		}, nil, nil},
	})
	rc := NewRuleContext(func() Snapshot {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		s.Facts.Purchases = []Purchase{big}
		return s
	}())
	v := rc.Pauschbetrag()[0]
	if v.Beats != "if_accepted" || !v.GainIfAccepted.IsPositive() || !v.Pauschbetrag.Equal(dec("1230")) {
		t.Errorf("pauschbetrag %+v", v)
	}
}

func TestDuplicateItemsLateAccept(t *testing.T) {
	booking := uuid.New()
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Viewer = ownerID
	lineA, lineB := uuid.New(), uuid.New()
	early := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Items = []Item{
		{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, Status: ItemConfirmed, Category: CatArbeitsmittel,
			PersonUserID: ptr(ownerID), Amount: dec("500"), DeductibleShare: dec("1"), PurchaseLineID: &lineA,
			DedupeKey: "transaction:" + booking.String() + "#0", CreatedAt: early},
		{ID: uuid.New(), OwnerID: spouseID, Visibility: scope.Household, Status: ItemConfirmed, Category: CatArbeitsmittel,
			PersonUserID: ptr(ownerID), Amount: dec("500"), DeductibleShare: dec("1"), PurchaseLineID: &lineB,
			DedupeKey: "transaction:" + booking.String() + "#0", CreatedAt: early.Add(time.Hour)},
	}
	if d := s.duplicateItems(); len(d) != 1 || d[s.Items[0].ID] != s.Items[1].ID {
		t.Fatalf("dups %v", d)
	}
	in := s.Input()
	if !in.Persons[0].WorkExpenses.Equal(dec("500")) {
		t.Errorf("counted %s, want once", in.Persons[0].WorkExpenses)
	}
	ds := run(ruleRegisterHints, s)
	if len(ds) != 1 || ds[0].Variant != "duplicate_item" || !ds[0].Private {
		t.Errorf("%+v", ds)
	}
	// The spouse's scope (other viewer) drops nothing.
	s.Viewer = spouseID
	if d := s.duplicateItems(); len(d) != 0 {
		t.Errorf("spouse dups %v", d)
	}
}

func TestR025CapitalWarnings(t *testing.T) {
	runRuleCases(t, ruleCapitalWarnings, []ruleCase{
		{"codes become findings", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "TR", Visibility: scope.Private,
				Warnings: []string{"missing_cost:US0378331005", "missing_price:IE00B4L5Y983:2025", "weird", "missing_cost:US0378331005"},
				Evidence: []EvidenceKey{{Kind: "broker_event", ID: uuid.New()}}}}
			return s
		}, []string{"missing_cost", "missing_price", "other"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["isin"] != "US0378331005" || !ds[0].Private || ds[0].Form != FormKAP || ds[0].Cites[0].URL != "/invest" {
				t.Errorf("%+v", ds[0])
			}
			f := Finding{RuleID: "R025", Variant: ds[0].Variant, Params: ds[0].Params}
			if title, _ := RenderFinding(f, LocaleRU); !strings.Contains(title, "Anschaffungskosten fehlen") {
				t.Errorf("title %q", title)
			}
		}},
	})
}

// The KAP checks invest emits become R025 findings: the year travels, Freistellungsaufträge are
// one finding per person, and a Verlustbescheinigung R021 already asks for is not repeated.
func TestR025KAPChecks(t *testing.T) {
	year := today.Year()
	y := strconv.Itoa(year)
	snap := func(gainElsewhere bool) func() Snapshot {
		return func() Snapshot {
			s := snapshot(year)
			s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "Beispielbank", Visibility: scope.Household, StockLosses: dec("800"),
				Warnings: []string{"wht_reclaim:CH0038863350", "vp_mismatch:IE00B4L5Y983:" + y, "vp_not_reported:IE00B5BMR087:" + y,
					"verlustbescheinigung:" + y, "fsa_over_allowance"}},
				{UserID: ownerID, Broker: "TR", Visibility: scope.Household, Warnings: []string{"fsa_over_allowance"}}}
			if gainElsewhere {
				s.Facts.Capital[1].StockGains, s.Facts.Capital[1].KapESt = dec("1000"), dec("250")
			}
			return s
		}
	}
	runRuleCases(t, ruleCapitalWarnings, []ruleCase{
		{"codes", snap(false), []string{"wht_reclaim", "vp_mismatch", "vp_not_reported", "verlustbescheinigung", "fsa_over_allowance"},
			func(t *testing.T, ds []Draft) {
				if ds[1].Params["year"] != y || ds[1].Params["isin"] != "IE00B4L5Y983" {
					t.Errorf("vp params %v", ds[1].Params)
				}
				if ds[3].Deadline == nil || date(*ds[3].Deadline) != y+"-12-15" || ds[3].Params["isin"] != "—" {
					t.Errorf("loss %+v", ds[3])
				}
				for _, loc := range []Locale{LocaleRU, LocaleEN} {
					f := Finding{RuleID: "R025", Variant: ds[3].Variant, Params: ds[3].Params}
					if title, body := RenderFinding(f, loc); !strings.Contains(title, "Beispielbank") || !strings.Contains(body, y) {
						t.Errorf("%s: %q %q", loc, title, body)
					}
				}
			}},
		{"R021 already asks", snap(true), []string{"wht_reclaim", "vp_mismatch", "vp_not_reported", "fsa_over_allowance"}, nil},
		// missing_price keeps main's per-ISIN key (no year): one finding for both years, and the
		// key of findings stored before the KAP checks stays the same.
		{"missing_price key stable", func() Snapshot {
			s := snapshot(year)
			s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "Beispielbank", Visibility: scope.Household,
				Warnings: []string{"missing_price:IE00B4L5Y983:" + strconv.Itoa(year-1), "missing_price:IE00B4L5Y983:" + y}}}
			return s
		}, []string{"missing_price"}, func(t *testing.T, ds []Draft) {
			if want := ownerID.String() + ":Beispielbank:missing_price:IE00B4L5Y983"; ds[0].Key != want {
				t.Errorf("key %q, want %q", ds[0].Key, want)
			}
		}},
	})
}

func TestR020R021R023R024Capital(t *testing.T) {
	broker := func(name string, foreign bool, income, losses, gains, kapest, used string) BrokerYear {
		return BrokerYear{UserID: ownerID, Broker: name, Foreign: foreign, Income: dec(income), StockLosses: dec(losses),
			StockGains: dec(gains), KapESt: dec(kapest), AllowanceUsed: dec(used), Visibility: scope.Private,
			Evidence: []EvidenceKey{{Kind: "broker_event", ID: uuid.New()}}}
	}
	capital := func(year int, bs ...BrokerYear) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(year), employee(ownerID, "60000", scope.Household))
			s.Facts.Capital = bs
			return s
		}
	}
	runRuleCases(t, ruleAllowance, []ruleCase{
		{"over-allocated", capital(2025, broker("ING", false, "120", "0", "0", "0", "1600"), broker("TR", false, "1480", "0", "0", "0", "800")),
			[]string{"over"}, nil},
		{"unused allowance while taxed", capital(2025, broker("TR", false, "600", "0", "0", "150", "0")), []string{"unused"},
			func(t *testing.T, ds []Draft) {
				// The pooled 2,000 covers the 600: withheld 150 comes back (capped by 26.375 % of the unused part).
				if ds[0].Effect == nil || !ds[0].Effect.Equal(dec("150")) || !ds[0].Private {
					t.Errorf("%+v", ds[0])
				}
			}},
		{"fully used", capital(2025, broker("TR", false, "3000", "0", "0", "260", "1000")), nil, nil},
	})
	runRuleCases(t, ruleLossCertificate, []ruleCase{
		{"loss at TR, gain at IBKR before 15.12.", capital(2026, broker("TR", false, "-1140", "1140", "0", "0", "0"),
			broker("IBKR", false, "3000", "0", "3000", "500", "0")), []string{""}, func(t *testing.T, ds []Draft) {
			if date(*ds[0].Deadline) != "2026-12-15" || ds[0].Severity != SevAction || !ds[0].Effect.Equal(dec("301")) {
				t.Errorf("%+v effect %s", ds[0], ds[0].Effect)
			}
		}},
		{"past tax year: nothing", capital(2025, broker("TR", false, "-1140", "1140", "0", "0", "0"),
			broker("IBKR", false, "3000", "0", "3000", "500", "0")), nil, nil},
		{"same broker", capital(2026, broker("TR", false, "0", "1140", "3000", "500", "0")), nil, nil},
	})
	runRuleCases(t, ruleForeignBroker, []ruleCase{
		{"foreign broker with funds", capital(2025, func() BrokerYear {
			b := broker("IBKR", true, "800", "0", "0", "0", "0")
			b.FundIncome = dec("300")
			return b
		}()), []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Form != FormKAPINV || len(ds[0].Cites) != 2 {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"German broker", capital(2025, broker("TR", false, "800", "0", "0", "0", "0")), nil, nil},
	})
	runRuleCases(t, ruleGuenstiger, []ruleCase{
		{"low income", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "14000", scope.Household))
			s.Persons = s.Persons[:1]
			s.Facts.Capital = []BrokerYear{broker("TR", false, "5000", "0", "0", "1000", "1000")}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
				t.Errorf("effect %v", ds[0].Effect)
			}
		}},
		{"high income", capital(2025, broker("TR", false, "5000", "0", "0", "1000", "1000")), nil, nil},
	})
}

func TestR030R035Pension(t *testing.T) {
	runRuleCases(t, ruleRuerup, []ruleCase{
		{"room left", func() Snapshot {
			s := withWages(snapshot(2026), employee(ownerID, "60000", scope.Household))
			s.Persons = s.Persons[:1]
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			// 30,826 − 2 × 5,580 = 19,666 room; 1,000 € saves the marginal rate (~33 %, plus nothing else).
			if ds[0].Params["room_eur"] != "19666.00" || ds[0].Effect.LessThan(dec("250")) || ds[0].Effect.GreaterThan(dec("450")) {
				t.Errorf("%v effect %s", ds[0].Params, ds[0].Effect)
			}
		}},
		{"no wage", func() Snapshot { return snapshot(2025) }, nil, nil},
		{"past year", func() Snapshot { // 2025 is over on 20.11.2026: its room can no longer be paid
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			s.Persons = s.Persons[:1]
			return s
		}, nil, nil},
	})
	runRuleCases(t, ruleBAV, []ruleCase{
		{"no bAV", func() Snapshot {
			s := withWages(snapshot(2026), employee(ownerID, "60000", scope.Private))
			s.Persons = s.Persons[:1]
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["cap_eur"] != "8112.00" || !ds[0].Private || ds[0].Effect == nil {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"converts already", func() Snapshot {
			w := employee(ownerID, "60000", scope.Household)
			w.BAV = dec("2400")
			s := withWages(snapshot(2026), w)
			s.Persons = s.Persons[:1]
			return s
		}, nil, nil},
	})
}

func TestR032Donations(t *testing.T) {
	small := regPurchase(ownerID, scope.Household, "Ärzte ohne Grenzen", time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Spende", amount: "150", cat: LineSpende})
	big := regPurchase(ownerID, scope.Private, "UNICEF", time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Spende", amount: "500", cat: LineSpende})
	base := func() Snapshot {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		s.Facts.Purchases = []Purchase{small, big}
		return s
	}
	runRuleCases(t, ruleDonations, []ruleCase{
		{"suggest both, receipt needed above 300", base, []string{"", "needs_receipt", ""}, func(t *testing.T, ds []Draft) {
			if ds[0].Suggest[0].Person != nil || ds[2].Suggest[0].Person == nil || *ds[2].Suggest[0].Person != ownerID {
				t.Error("household donation without person, private one with the payer")
			}
		}},
		{"receipt on file, decided", func() Snapshot {
			s := base()
			s.Facts.Documents = []TaxDocument{{ID: uuid.New(), DocType: "spende", Amount: ptr(dec("500"))}}
			s.Facts.Purchases[0].Lines[0].Decision = DecisionAccepted
			s.Items = []Item{{PurchaseLineID: &s.Facts.Purchases[0].Lines[0].ID, Status: ItemConfirmed},
				{PurchaseLineID: &s.Facts.Purchases[1].Lines[0].ID, Status: ItemRejected}}
			return s
		}, nil, nil},
	})
}

func Test35aRules(t *testing.T) {
	invoice, payment := uuid.New(), uuid.New()
	item := func(labour *decimal.Decimal, ev ...EvidenceLink) Item {
		return Item{ID: uuid.New(), Category: CatHandwerker, Description: "Malerarbeiten Flur", Amount: dec("620"),
			DeductibleShare: dec("1"), LabourAmount: labour, Status: ItemConfirmed, Visibility: scope.Household, Evidence: ev}
	}
	runRuleCases(t, rule35aPayment, []ruleCase{
		{"cash payment, a suggestion and a Klarna check", func() Snapshot {
			s := snapshot(2025)
			cash := regPurchase(ownerID, scope.Private, "Putzhilfe", time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC),
				lineSpec{desc: "Reinigung", amount: "80", cat: LineHaushaltsnah})
			cash.PaymentChannel = channelCash
			maler := regPurchase(ownerID, scope.Household, "Maler Müller", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC),
				lineSpec{desc: "Malerarbeiten", amount: "620", cat: LineHandwerker})
			maler.Lines[0].LabourEUR = ptr(dec("400"))
			klarna := regPurchase(ownerID, scope.Private, "Montage24", time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC),
				lineSpec{desc: "Aufbauservice", amount: "90", cat: LineHandwerker})
			klarna.PaymentChannel = channelKlarna
			s.Facts.Purchases = []Purchase{cash, maler, klarna}
			return s
		}, []string{"cash", "suggest", "needs_check"}, func(t *testing.T, ds []Draft) {
			it := ds[1].Suggest[0]
			if len(ds[0].Suggest) != 0 || it.Category != CatHandwerker || ds[1].Private || it.Person != nil ||
				!it.Labour.Equal(dec("400")) || !it.Amount.Equal(dec("620")) {
				t.Errorf("%+v", ds)
			}
		}},
		{"evidence states", func() Snapshot {
			s := snapshot(2025)
			s.Items = []Item{
				item(ptr(dec("400")), EvidenceLink{Kind: "document", ToID: invoice}, EvidenceLink{Kind: "transaction", ToID: payment}),
				item(ptr(dec("400")), EvidenceLink{Kind: "transaction", ToID: payment}),
				item(ptr(dec("400")), EvidenceLink{Kind: "document", ToID: invoice}),
				item(nil),
			}
			return s
		}, []string{"no_invoice", "no_payment", "no_evidence"}, nil},
	})
	runRuleCases(t, rule35aLabour, []ruleCase{
		{"labour share missing", func() Snapshot {
			s := snapshot(2025)
			s.Items = []Item{item(nil), item(ptr(dec("300")))}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if !ds[0].Effect.Equal(dec("124")) { // 20 % of 620 at most
				t.Errorf("effect %s", ds[0].Effect)
			}
		}},
	})
	nk := uuid.New()
	runRuleCases(t, ruleNebenkosten, []ruleCase{
		{"statement without item", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Documents = []TaxDocument{{ID: nk, DocType: "nk_abrechnung", Title: "Nebenkosten 2025", Amount: ptr(dec("412")), Visibility: scope.Household}}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if !ds[0].Effect.Equal(dec("82")) || ds[0].Cites[0].Ref != "document:"+nk.String() {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"already linked", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Documents = []TaxDocument{{ID: nk, DocType: "nk_abrechnung", Title: "Nebenkosten 2025"}}
			s.Items = []Item{{Category: CatHaushaltsnah, Evidence: []EvidenceLink{{Kind: "document", ToID: nk}}}}
			return s
		}, nil, nil},
	})
	runRuleCases(t, rule35aCap, []ruleCase{
		{"craftsman cap exceeded", func() Snapshot {
			s := snapshot(2025)
			s.Items = []Item{item(ptr(dec("7000")))}
			s.Items[0].Amount = dec("9000")
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["over_eur"] != "1000.00" {
				t.Errorf("%v", ds[0].Params)
			}
		}},
		{"under cap", func() Snapshot {
			s := snapshot(2025)
			s.Items = []Item{item(ptr(dec("400")))}
			return s
		}, nil, nil},
	})
}

func TestR070R071Household(t *testing.T) {
	runRuleCases(t, ruleJointVsSeparate, []ruleCase{
		{"one earner: joint", func() Snapshot {
			return withWages(snapshot(2025), employee(ownerID, "80000", scope.Household))
		}, []string{"joint"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect != nil || ds[0].Private {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"chose separate although joint is cheaper", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "80000", scope.Private))
			s.Year.Assessment = ChoiceSeparate
			return s
		}, []string{"joint"}, func(t *testing.T, ds []Draft) {
			if ds[0].Severity != SevHint || ds[0].Effect == nil || !ds[0].Private {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"single person", func() Snapshot {
			s := snapshot(2025)
			s.Persons = s.Persons[:1]
			return s
		}, nil, nil},
	})
	classes := func(a, b string, ga, gb string) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(2026), employee(ownerID, ga, scope.Household), employee(spouseID, gb, scope.Household))
			s.Persons[0].TaxClass, s.Persons[1].TaxClass = a, b
			return s
		}
	}
	runRuleCases(t, ruleTaxClasses, []ruleCase{
		{"III/V", classes("III", "V", "70000", "20000"), []string{"iii_v"}, nil},
		{"IV/IV uneven", classes("IV", "IV", "70000", "20000"), []string{"iv_iv_uneven"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["share"] != "78" {
				t.Errorf("%v", ds[0].Params)
			}
		}},
		{"IV/IV even", classes("IV", "IV", "50000", "45000"), nil, nil},
		{"unknown classes", classes("", "IV", "50000", "45000"), nil, nil},
	})
}

// Every variant a rule can produce has texts in both languages, and every rule is registered.
func TestTextsComplete(t *testing.T) {
	variants := map[string][]string{
		"R001": {"voluntary", "obliged", "overdue"}, "R002": {"missing", "document_only", "payslips", "partial", "mismatch", "review", "nb_corrections", "gap"}, "R005": {""},
		"R010": {"", "no_km", "transit", "pauschale", "two_tickets", "moved", "capped", "capped_pauschale", "car_only", "shared_pass"}, "R011": {"", "capped", "too_many", "arbeitszimmer", "capped_arbeitszimmer"}, "R012": {"lump_sum", "itemised"}, "R013": {"", "steuerberatung_full", "steuerberatung_split", "telekommunikation", "telekommunikation_subscription", "telecom_reimbursed", "telekommunikation_person", "telekommunikation_no_wages"}, "R015": {""}, "R016": {"below", "beats", "beats_if_accepted"},
		"R017": {"", "no_days"},
		"R019": {"fx", "estimated", "refunded_after_accept", "orphaned", "unpaid", "possible_duplicate", "payment_mismatch", "year_boundary", "duplicate_item"},
		"R018": {""}, "R025": {"missing_cost", "incomplete_cost", "altbestand", "fund_pre2018", "lots_reduced", "oversold",
			"missing_price", "unclassified_fund", "corporate_action", "fx_missing", "wht_reclaim", "vp_mismatch",
			"vp_not_reported", "verlustbescheinigung", "fsa_over_allowance", "other"},
		"R014": {"vorsorge", "vorsorge_estimated", "werbungskosten", "werbungskosten_estimated", "needs_itemised_record"},
		"R033": {""}, "R036": {"", "absorbed", "suggested", "absorbed_suggested", "basis", "werbungskosten"}, "R037": {"absorbed", "headroom", "unreliable"},
		"R038": {"unknown_type", "kfz_split", "rechtsschutz_split", "pkv_basis", "contract_start", "gkv_voluntary", "policyholder"},
		"R039": {"gkv_marked", "marked_not_deductible", "not_deductible", "mismatch", "dismissed_bookings", "subsidy_missing", "private_bookings"},
		"R020": {"over", "unused"}, "R021": {"", "late"}, "R023": {""}, "R024": {""}, "R030": {""}, "R130": {""}, "R032": {"", "needs_receipt"},
		"R035": {""}, "R040": {"cash", "suggest", "needs_check", "no_invoice", "no_payment", "no_evidence"}, "R041": {""}, "R042": {""},
		"R043": {""}, "R070": {"joint", "separate"}, "R071": {"iii_v", "iii_v_backpay", "iv_iv_uneven"},
	}
	maps.Copy(variants, workRuleVariants)
	maps.Copy(variants, medicalRuleVariants)
	maps.Copy(variants, bescheidRuleVariants)
	for _, r := range Rules() {
		if _, ok := variants[r.ID]; !ok {
			t.Errorf("rule %s has no variants listed in this test", r.ID)
		}
	}
	for rule, vs := range variants {
		for _, v := range vs {
			for _, loc := range []Locale{LocaleRU, LocaleEN} {
				f := Finding{RuleID: rule, Variant: v, Params: map[string]string{"person": "Vera", "amount_eur": "1234.5",
					"deadline": "2026-12-15", "category": string(CatHandwerker)}}
				title, detail := RenderFinding(f, loc)
				if title == rule || detail == "" {
					t.Errorf("%s.%s %s: no text", rule, v, loc)
				}
				if strings.Contains(title+detail, "{person}") || strings.Contains(title+detail, "{amount_eur}") {
					t.Errorf("%s.%s %s: unfilled placeholder", rule, v, loc)
				}
			}
		}
	}
}

func TestFormatting(t *testing.T) {
	if got := FormatEUR(dec("1234567.5"), LocaleRU); got != "1 234 567,50 €" {
		t.Errorf("ru %q", got)
	}
	if got := FormatEUR(dec("-82"), LocaleEN); got != "−€82.00" {
		t.Errorf("en %q", got)
	}
	d := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if FormatDate(d, LocaleRU) != "15.12.2026" || FormatDate(d, LocaleEN) != "15 Dec 2026" {
		t.Error("dates")
	}
	f := Finding{RuleID: "R021", Params: map[string]string{"person": "Vera", "loss_broker": "TR", "gain_broker": "IBKR",
		"loss_eur": "1140", "deadline": "2026-12-15"}}
	title, _ := RenderFinding(f, LocaleRU)
	if title != "Vera: Verlustbescheinigung у TR до 15.12.2026" {
		t.Errorf("title %q", title)
	}
}

// The whole catalogue on an empty household produces only the always-on drafts and no effects
// from thin air; and every draft carries a form.
func TestEvaluateEmptyHousehold(t *testing.T) {
	ds := Evaluate(NewRuleContext(snapshot(2026)))
	for _, d := range ds {
		if d.Form == "" || d.Severity == "" || d.Key == "" {
			t.Errorf("incomplete draft %+v", d)
		}
		if d.Effect != nil && d.RuleID != "R001" {
			t.Errorf("%s has an effect without data: %s", d.RuleID, d.Effect)
		}
	}
	if _, ok := findDraft(ds, "R002"); !ok {
		t.Error("missing wage data must be reported")
	}
}

// R019 estimated (§9.84): an accepted line whose price is the order total split evenly says so —
// the split amount, the order total and the item count — and the owner's amount ends it.
func TestR019EstimatedPrice(t *testing.T) {
	p := regPurchase(ownerID, scope.Private, "Versandhaus", time.Date(2025, 5, 6, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Headset", amount: "40", cat: LineArbeitsmittel, sub: "peripheral"},
		lineSpec{desc: "Notizbuch", amount: "40", cat: LineArbeitsmittel, sub: "books"},
		lineSpec{desc: "Kabel", amount: "20"}) // priced on the receipt: not part of the split
	for i := range p.Lines[:2] {
		p.Lines[i].AmountEstimated, p.Lines[i].Decision = true, DecisionAccepted
	}
	p.AmountEUR = ptr(dec("100"))
	s := snapshot(2025)
	s.Facts.Purchases = []Purchase{p}
	ds := run(ruleRegisterHints, s)
	if len(ds) != 2 || ds[0].Variant != "estimated" || ds[0].Params["line_eur"] != "40.00" ||
		ds[0].Params["total_eur"] != "100.00" || ds[0].Params["split_eur"] != "80.00" || ds[0].Params["items"] != "2" {
		t.Fatalf("drafts %+v", ds)
	}
	_, detail := RenderFinding(Finding{RuleID: "R019", Variant: "estimated", Params: ds[0].Params}, LocaleEN)
	if !strings.Contains(detail, "estimate, not the price paid") || !strings.Contains(detail, "€100.00") ||
		!strings.Contains(detail, "€80.00") ||
		strings.Contains(detail, "{") {
		t.Errorf("detail %q", detail)
	}
	p.Lines[0].AmountUser = true
	if ds := run(ruleRegisterHints, s); len(ds) != 1 || ds[0].Params["line"] != "Notizbuch" {
		t.Errorf("after the owner's amount %+v", ds)
	}
}
