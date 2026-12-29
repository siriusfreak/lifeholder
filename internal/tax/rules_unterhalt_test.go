package tax

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var unterhaltRuleVariants = map[string][]string{
	"R085": {""},
	"R086": {"", "capped", "accepted", "changed", "pending", "cash", "blocked_relation", "blocked_kindergeld",
		"blocked_assets", "blocked_erwerb", "orphan", "spouse"},
	"R087": {""},
	"R088": {"", "large"},
	"R089": {""},
}

// TestTextsComplete reads workRuleVariants; the Unterhalt rules join it here.
func init() { maps.Copy(workRuleVariants, unterhaltRuleVariants) }

// unterhaltSnap is 2025 for the owner (viewer) with wages and the given register.
func unterhaltSnap(f UnterhaltFacts) Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Private), employee(spouseID, "50000", scope.Household))
	s.Viewer = ownerID
	s.Facts.Unterhalt = f
	return s
}

func detectedRecipient(status string) UnterhaltRecipient {
	return UnterhaltRecipient{ID: uuid.New(), OwnerID: ownerID, MatchKey: "iban:" + strings.Repeat("a", 64), Label: "Ivan Petrov",
		IBANCountry: "TR", IBANTail: "1234", Status: status}
}

func TestR085UnterhaltCandidates(t *testing.T) {
	r := detectedRecipient(RecipientCandidate)
	runRuleCases(t, ruleUnterhaltCandidates, []ruleCase{
		{"candidate with transfers", func() Snapshot {
			return unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{r},
				Payments: upays(r, 2025, time.January, time.December, "400")})
		}, []string{""}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if !d.Private || d.Form != FormUnterhalt || d.Person == nil || *d.Person != ownerID {
				t.Fatalf("draft %+v", d)
			}
			// TR is Ländergruppe 3: up to 6,048 € for a full year; 4,800 € were sent.
			if d.Params["potential_eur"] != "4800.00" || d.Params["n"] != "12" || d.Params["where"] != "IBAN TR…1234" {
				t.Fatalf("params %v", d.Params)
			}
			if d.Effect == nil || !d.Effect.IsPositive() {
				t.Fatal("a candidate has an estimated effect")
			}
			ev := 0
			for _, c := range d.Cites {
				if c.Kind == "evidence" && strings.HasPrefix(c.Ref, "transaction:") {
					ev++
				}
			}
			if ev != 5 {
				t.Fatalf("evidence links %d, want 5 (capped)", ev)
			}
		}},
		{"confirmed and dismissed are not candidates", func() Snapshot {
			c, d := detectedRecipient(RecipientConfirmed), detectedRecipient(RecipientDismissed)
			return unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{c, d},
				Payments: append(upays(c, 2025, time.March, time.March, "500"), upays(d, 2025, time.March, time.March, "500")...)})
		}, nil, nil},
		{"no transfers this year", func() Snapshot {
			return unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{r}, Payments: upays(r, 2024, time.March, time.March, "500")})
		}, nil, nil},
	})
}

func TestR086UnterhaltResult(t *testing.T) {
	confirmed := func(mod func(*UnterhaltRecipient)) UnterhaltRecipient {
		r := detectedRecipient(RecipientConfirmed)
		r.Relation, r.Country, r.BirthYear, r.AssetsOK = RelParent, "TR", 1948, ptr(true)
		if mod != nil {
			mod(&r)
		}
		return r
	}
	snap := func(r UnterhaltRecipient, extra ...UnterhaltPayment) func() Snapshot {
		return func() Snapshot {
			return unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{r},
				Payments: append(upays(r, 2025, time.January, time.December, "400"), extra...)})
		}
	}
	ready := confirmed(nil)
	runRuleCases(t, ruleUnterhaltResult, []ruleCase{
		{"deductible", snap(ready), []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["amount_eur"] != "4800.00" || ds[0].Effect == nil || !ds[0].Private {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"accepted at the same amount", func() Snapshot {
			s := snap(ready)()
			item := uuid.New()
			s.Facts.Unterhalt.Years = []UnterhaltYear{{RecipientID: ready.ID, Year: 2025, AcceptedItemID: &item}}
			s.Items = []Item{{ID: item, OwnerID: ownerID, Visibility: scope.Household, Category: CatUnterhalt,
				Amount: dec("4800"), DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Origin: "rule:R086",
				OriginKey: "unterhalt:x", PersonUserID: uid(ownerID)}}
			return s
		}, []string{"accepted"}, nil},
		{"accepted, then more transfers", func() Snapshot {
			s := snap(ready)()
			item := uuid.New()
			s.Facts.Unterhalt.Years = []UnterhaltYear{{RecipientID: ready.ID, Year: 2025, AcceptedItemID: &item}}
			s.Items = []Item{{ID: item, OwnerID: ownerID, Visibility: scope.Household, Category: CatUnterhalt,
				Amount: dec("3000"), DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Origin: "rule:R086",
				OriginKey: "unterhalt:x", PersonUserID: uid(ownerID)}}
			return s
		}, []string{"changed"}, nil},
		{"the spouse's item is not the owner's; both claiming gets the once-per-person reminder", func() Snapshot {
			s := snap(ready)()
			item := uuid.New()
			s.Facts.Unterhalt.Years = []UnterhaltYear{{RecipientID: ready.ID, Year: 2025, AcceptedItemID: &item}}
			s.Items = []Item{{ID: item, OwnerID: spouseID, Visibility: scope.Household, Category: CatUnterhalt,
				Amount: dec("4800"), Status: ItemConfirmed, Origin: "rule:R086", OriginKey: "unterhalt:x"}}
			return s
		}, []string{"", "spouse"}, func(t *testing.T, ds []Draft) {
			if !ds[1].Private || len(ds[1].Params) != 0 {
				t.Fatalf("the reminder is private and names nobody: %+v", ds[1])
			}
		}},
		{"a person joining the household keeps the accepted item (no second accept)", func() Snapshot {
			// Regression: the item used to be keyed by the lowest member id; a new member with a
			// lower id made the group look unaccepted and a second item was created.
			a := ready
			a.ID = uuid.MustParse("ffffffff-ffff-4fff-bfff-ffffffffffff")
			a.HouseholdGroup = "eltern"
			b := confirmed(func(r *UnterhaltRecipient) {
				r.ID = uuid.MustParse("00000000-0000-4000-8000-000000000001")
				r.MatchKey, r.HouseholdGroup = "manual:b", "eltern"
			})
			item := uuid.New()
			s := unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{a, b},
				Payments: upays(a, 2025, time.January, time.December, "800"),
				Years:    []UnterhaltYear{{RecipientID: a.ID, Year: 2025, AcceptedItemID: &item}}})
			s.Items = []Item{{ID: item, OwnerID: ownerID, Visibility: scope.Household, Category: CatUnterhalt,
				Amount: dec("4800"), DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Origin: "rule:R086",
				OriginKey: "unterhalt:x", PersonUserID: uid(ownerID)}}
			return s
		}, []string{"changed"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["accepted_eur"] != "4800.00" || ds[0].Params["amount_eur"] != "9600.00" {
				t.Fatalf("%v", ds[0].Params)
			}
		}},
		{"an accepted item without a household any more", func() Snapshot {
			gone := confirmed(nil)
			gone.Status = RecipientDismissed
			item := uuid.New()
			s := unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{gone},
				Payments: upays(gone, 2025, time.January, time.December, "400"),
				Years:    []UnterhaltYear{{RecipientID: gone.ID, Year: 2025, AcceptedItemID: &item}}})
			s.Items = []Item{{ID: item, OwnerID: ownerID, Visibility: scope.Household, Category: CatUnterhalt,
				Amount: dec("4800"), Status: ItemConfirmed, Origin: "rule:R086", OriginKey: "unterhalt:x"}}
			return s
		}, []string{"orphan"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private || ds[0].Params["amount_eur"] != "4800.00" {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"net income unknown: the Opfergrenze cannot be applied, nothing to move yet", func() Snapshot {
			s := snapshot(2025) // no wage data and no net income typed
			s.Viewer = ownerID
			s.Facts.Unterhalt = UnterhaltFacts{Recipients: []UnterhaltRecipient{ready},
				Payments: upays(ready, 2025, time.January, time.December, "400")}
			return s
		}, []string{"pending"}, func(t *testing.T, ds []Draft) {
			if !strings.Contains(ds[0].Params["missing_en"], "net income") {
				t.Fatalf("%v", ds[0].Params)
			}
		}},
		{"country unanswered: the potential uses the IBAN's Ländergruppe, not the full amount", func() Snapshot {
			r := confirmed(func(r *UnterhaltRecipient) { r.Country = "" })
			s := unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{r},
				Payments: upays(r, 2025, time.January, time.December, "1000")})
			return s
		}, []string{"pending"}, func(t *testing.T, ds []Draft) {
			// TR: ½ of 12,096 = 6,048 (not 12,000 at factor 1).
			if ds[0].Params["potential_eur"] != "6048.00" {
				t.Fatalf("%v", ds[0].Params)
			}
		}},
		{"pending answers", snap(confirmed(func(r *UnterhaltRecipient) { r.AssetsOK = nil })), []string{"pending"},
			func(t *testing.T, ds []Draft) {
				if ds[0].Params["potential_eur"] != "4800.00" || !strings.Contains(ds[0].Params["missing_en"], "assets") {
					t.Fatalf("%v", ds[0].Params)
				}
			}},
		{"sibling", snap(confirmed(func(r *UnterhaltRecipient) { r.Relation = RelSibling })), []string{"blocked_relation"}, nil},
		{"working age", snap(confirmed(func(r *UnterhaltRecipient) { r.BirthYear = 1975 })), []string{"blocked_erwerb"}, nil},
		{"cash besides transfers", func() Snapshot {
			c := pay(ready, ud(2025, 7, 1), "1000")
			c.Channel = ChannelCash
			return snap(ready, c)()
		}, []string{"cash", ""}, nil},
		{"Opfergrenze caps", func() Snapshot {
			s := snap(ready)()
			s.Facts.Unterhalt.Settings.NetIncomeEUR = ptr(dec("8000"))
			return s
		}, []string{"capped"}, func(t *testing.T, ds []Draft) {
			// 16 % − 5 (spouse) = 11 % of 8,000 = 880.
			if ds[0].Params["amount_eur"] != "880.00" || ds[0].Params["opfer_pct"] != "11" {
				t.Fatalf("%v", ds[0].Params)
			}
		}},
	})
}

func TestR087Checklist(t *testing.T) {
	r := detectedRecipient(RecipientConfirmed)
	r.Relation, r.Country, r.BirthYear, r.AssetsOK = RelParent, "KZ", 1950, ptr(true)
	base := UnterhaltFacts{Recipients: []UnterhaltRecipient{r}, Payments: upays(r, 2025, time.May, time.May, "1000")}
	runRuleCases(t, ruleUnterhaltChecklist, []ruleCase{
		{"three items for a pensioner", func() Snapshot { return unterhaltSnap(base) }, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["n"] != "3" || !ds[0].Private {
				t.Fatalf("%v", ds[0].Params)
			}
		}},
		{"a reason not to work needs its proof", func() Snapshot {
			f := base
			rr := r
			rr.BirthYear, rr.Exemption = 1972, ExemptDisability
			f.Recipients = []UnterhaltRecipient{rr}
			f.Years = []UnterhaltYear{{RecipientID: r.ID, Erklaerung: true, Proof: true, Beduerftig: true}}
			return unterhaltSnap(f)
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["n"] != "1" || !strings.Contains(ds[0].Params["missing_en"], "cannot work") {
				t.Fatalf("%v", ds[0].Params)
			}
		}},
		{"all ticked", func() Snapshot {
			f := base
			f.Years = []UnterhaltYear{{RecipientID: r.ID, Erklaerung: true, Proof: true, Beduerftig: true}}
			return unterhaltSnap(f)
		}, nil, nil},
	})
}

func TestR088R089Donations(t *testing.T) {
	tx1, tx2, tx3 := uuid.New(), uuid.New(), uuid.New()
	small := Donation{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, TransactionID: tx1,
		BookingDate: ud(2025, 3, 1), AmountEUR: dec("50"), Payee: "UNICEF", Reason: "name", Status: DonationDetected}
	big := Donation{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, TransactionID: tx2,
		BookingDate: ud(2025, 4, 1), AmountEUR: dec("500"), Payee: "Tierheim e.V.", Reason: "purpose", Status: DonationDetected}
	gone := Donation{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, TransactionID: tx3,
		BookingDate: ud(2025, 5, 1), AmountEUR: dec("700"), Payee: "X", Reason: "purpose", Status: DonationDismissed}
	base := func() Snapshot {
		return unterhaltSnap(UnterhaltFacts{Donations: []Donation{small, big, gone}})
	}
	runRuleCases(t, ruleDonationsDetected, []ruleCase{
		{"both suggested, the large one needs a receipt", base, []string{"", "large"}, func(t *testing.T, ds []Draft) {
			hh, pr := ds[0].Suggest[0], ds[1].Suggest[0]
			if hh.Person != nil || hh.Private || pr.Person == nil || !pr.Private || !ds[1].Private {
				t.Fatalf("visibility: %+v / %+v", hh, pr)
			}
			if hh.DedupeKey != "transaction:"+tx1.String() || hh.Category != CatSpende || len(hh.Evidence) != 1 || !hh.Sync {
				t.Fatalf("item %+v", hh)
			}
		}},
		{"a booking already in the purchase register is skipped", func() Snapshot {
			s := base()
			s.Facts.Purchases = []Purchase{{ID: uuid.New(), Members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: tx2}}}}
			return s
		}, []string{""}, nil},
		{"an item of the payment exists (another rule)", func() Snapshot {
			s := base()
			s.Items = []Item{{ID: uuid.New(), Category: CatSpende, Origin: "manual", DedupeKey: "transaction:" + tx1.String()}}
			return s
		}, []string{"large"}, nil},
	})
	runRuleCases(t, ruleDonationReceipts, []ruleCase{
		{"above 300 without a receipt", base, []string{""}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private || ds[0].Params["amount_eur"] != "500.00" {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"Zuwendungsbestätigung on file", func() Snapshot {
			s := base()
			s.Facts.Documents = []TaxDocument{{ID: uuid.New(), DocType: "spende", Amount: ptr(dec("500.00"))}}
			return s
		}, nil, nil},
		{"a shared-account donation is not answered by a private receipt (no flip the spouse could read)", func() Snapshot {
			s := base()
			hh := big
			hh.Visibility = scope.Household
			s.Facts.Unterhalt.Donations = []Donation{hh}
			s.Facts.Documents = []TaxDocument{{ID: uuid.New(), DocType: "spende", Amount: ptr(dec("500.00")),
				Visibility: scope.Private}}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Private {
				t.Fatal("a shared account's finding is household")
			}
		}},
		{"a shared-account donation with a household receipt", func() Snapshot {
			s := base()
			hh := big
			hh.Visibility = scope.Household
			s.Facts.Unterhalt.Donations = []Donation{hh}
			s.Facts.Documents = []TaxDocument{{ID: uuid.New(), DocType: "spende", Amount: ptr(dec("500.00")),
				Visibility: scope.Household}}
			return s
		}, nil, nil},
		{"the purchase register handles it (R032), no finding and no to-do", func() Snapshot {
			s := base()
			s.Facts.Purchases = []Purchase{{ID: uuid.New(), Members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: tx2}}}}
			if NewRuleContext(s).donationNeedsReceipt(big) {
				t.Fatal("the to-do predicate must agree with R089")
			}
			return s
		}, nil, nil},
	})
}

// A spouse's snapshot holds no Unterhalt facts (RLS), so no rule says anything about the owner's
// transfers; and every Unterhalt draft of the owner is private.
func TestUnterhaltRulesPrivacy(t *testing.T) {
	r := detectedRecipient(RecipientConfirmed)
	r.Relation, r.Country, r.BirthYear, r.AssetsOK = RelParent, "UA", 1950, ptr(true)
	cand := detectedRecipient(RecipientCandidate)
	owner := unterhaltSnap(UnterhaltFacts{Recipients: []UnterhaltRecipient{r, cand},
		Payments: append(upays(r, 2025, time.January, time.June, "300"), upays(cand, 2025, time.January, time.June, "300")...)})
	n := 0
	for _, d := range Evaluate(NewRuleContext(owner)) {
		if d.RuleID >= "R085" && d.RuleID <= "R087" {
			n++
			if !d.Private {
				t.Errorf("%s.%s is not private", d.RuleID, d.Variant)
			}
		}
	}
	if n < 3 {
		t.Fatalf("owner drafts %d", n)
	}
	spouse := unterhaltSnap(UnterhaltFacts{})
	spouse.Viewer = spouseID
	for _, d := range Evaluate(NewRuleContext(spouse)) {
		if d.RuleID >= "R085" && d.RuleID <= "R089" {
			t.Errorf("spouse sees %s", d.RuleID)
		}
	}
}

// An accepted amount reduces the joint taxable income (the compute hook) and shows on Anlage
// Unterhalt for the person who bore it.
func TestUnterhaltComputeAndSheet(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "50000", scope.Household))
	before := Compute(s.Params, s.Input()).Chosen(AssessJoint)
	s.Items = []Item{{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, Category: CatUnterhalt,
		Amount: dec("6000"), DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Origin: "rule:R086",
		OriginKey: "unterhalt:x", PersonUserID: uid(ownerID)}}
	in := s.Input()
	if !in.Persons[0].Unterhalt.Equal(dec("6000")) {
		t.Fatalf("input %s", in.Persons[0].Unterhalt)
	}
	after := Compute(s.Params, in)
	if d := before.ZvE.Sub(after.Joint.ZvE); !d.Equal(dec("6000")) {
		t.Fatalf("joint zvE down by %s", d)
	}
	sep := after.Separate.PerPerson
	if sep[0].ZvE.GreaterThanOrEqual(Compute(s.Params, withWages(snapshot(2025), employee(ownerID, "60000", scope.Household),
		employee(spouseID, "50000", scope.Household)).Input()).Separate.PerPerson[0].ZvE) {
		t.Fatal("separate: the payer's zvE must drop")
	}
	sheet := BuildSheet(NewRuleContext(s), nil)
	found := false
	for _, l := range sheet.Lines {
		if l.Form == FormUnterhalt && l.Field == "unterhalt" && l.Person != nil && *l.Person == ownerID && l.Value == "6000.00" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no Anlage Unterhalt line: %+v", sheet.Lines)
	}
	if CatUnterhalt.Form() != FormUnterhalt || !CatUnterhalt.Valid() || CategoryLabel(CatUnterhalt) == string(CatUnterhalt) {
		t.Fatal("category wiring")
	}
}
