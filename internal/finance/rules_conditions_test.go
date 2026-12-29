package finance

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dec(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func TestRuleConditions(t *testing.T) {
	acct, other := uuid.New(), uuid.New()
	c := candidate{AccountID: acct, Amount: decimal.RequireFromString("-12.99"), Counterparty: "PayPal Europe S.a.r.l. et Cie",
		Purpose: "1045263791234 PP.1234.PP . Spotify AB, Ihr Einkauf bei Spotify AB", CounterpartyIBAN: "LU89751000135104200E",
		CreditorID: "LU96ZZZ0000000000000000058", Merchant: Merchant{Key: "spotify", Name: "Spotify"}, HasMerchant: true}
	tests := []struct {
		name string
		r    Rule
		want bool
	}{
		{"regex purpose", Rule{Field: FieldPurpose, Op: OpRegex, Value: `einkauf bei (spotify|netflix)`}, true},
		{"regex is case-insensitive", Rule{Field: FieldCounterparty, Op: OpRegex, Value: `^PAYPAL\b`}, true},
		{"regex no match", Rule{Field: FieldPurpose, Op: OpRegex, Value: `^netflix`}, false},
		{"bad regex never matches", Rule{Field: FieldPurpose, Op: OpRegex, Value: `(`}, false},
		{"regex on merchant key", Rule{Field: FieldMerchant, Op: OpRegex, Value: `^spot`}, true},
		{"amount in range", Rule{Field: FieldMerchant, Op: OpEquals, Value: "Spotify", AmountMin: dec("10"), AmountMax: dec("15")}, true},
		{"amount below range", Rule{Field: FieldMerchant, Op: OpEquals, Value: "Spotify", AmountMin: dec("13")}, false},
		{"amount above range", Rule{Field: FieldMerchant, Op: OpEquals, Value: "Spotify", AmountMax: dec("12.98")}, false},
		{"debit", Rule{Field: FieldMerchant, Op: OpEquals, Value: "spotify", Direction: DirDebit}, true},
		{"credit only", Rule{Field: FieldMerchant, Op: OpEquals, Value: "spotify", Direction: DirCredit}, false},
		{"account", Rule{Field: FieldAny, AccountID: &acct, AmountMax: dec("20")}, true},
		{"other account", Rule{Field: FieldAny, AccountID: &other}, false},
		{"creditor id", Rule{Field: FieldCreditorID, Op: OpContains, Value: "lu96zzz"}, true},
		{"iban regex", Rule{Field: FieldIBAN, Op: OpRegex, Value: `^LU89`}, true},
	}
	for _, tc := range tests {
		if got := tc.r.matches(c); got != tc.want {
			t.Errorf("%s: matches = %v", tc.name, got)
		}
	}
}

func TestValidateRule(t *testing.T) {
	acct := uuid.New()
	bad := []Rule{
		{Field: FieldPurpose, Op: OpRegex, Value: "(", CategoryKey: "groceries"},
		{Field: FieldAny, CategoryKey: "groceries"},
		{Field: FieldAny, Direction: DirDebit, CategoryKey: "groceries"},
		{Field: FieldMerchant, Op: OpEquals, Value: "x", AmountMin: dec("10"), AmountMax: dec("5"), CategoryKey: "groceries"},
		{Field: FieldMerchant, Op: OpEquals, Value: "x", AmountMin: dec("-1"), CategoryKey: "groceries"},
		{Field: FieldMerchant, Op: "like", Value: "x", CategoryKey: "groceries"},
		{Field: FieldMerchant, Op: OpEquals, Value: "x", Direction: "up", CategoryKey: "groceries"},
		{Field: FieldMerchant, Op: OpEquals, Value: "x", CategoryKey: "nope"},
	}
	for _, r := range bad {
		if _, err := validateRule(r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	r, err := validateRule(Rule{Field: FieldAny, Op: OpContains, Value: "ignored", AccountID: &acct, CategoryKey: "groceries"})
	if err != nil || r.Value != "" || r.Op != OpEquals || r.Direction != DirAny || r.Visibility != scope.Private {
		t.Errorf("any rule = %+v %v", r, err)
	}
	r, err = validateRule(Rule{Field: FieldMerchant, Op: OpEquals, Value: "  REWE Markt ", CategoryKey: "groceries"})
	if err != nil || r.Value != "rewe markt" {
		t.Errorf("merchant rule = %+v %v", r, err)
	}
}

func TestOrderRulesPriority(t *testing.T) {
	me, spouse := uuid.New(), uuid.New()
	acct := uuid.New()
	rules := orderRules([]Rule{
		{OwnerID: spouse, Priority: 1, Op: OpEquals, Value: "spouse"},
		{OwnerID: me, Priority: 100, Op: OpEquals, Value: "late"},
		{OwnerID: me, Priority: 100, Op: OpEquals, Value: "narrow", AccountID: &acct},
		{OwnerID: me, Priority: 10, Op: OpContains, Value: "first"},
		{OwnerID: me, Priority: 100, Op: OpRegex, Value: "rx"},
		{OwnerID: me, Priority: 100, Field: FieldAny, AmountMax: dec("5")},
	}, me)
	// A text-free rule (account or amount only) runs after every rule with a text condition.
	want := []string{"first", "narrow", "late", "rx", "", "spouse"}
	for i, r := range rules {
		if r.Value != want[i] {
			t.Fatalf("order = %v", rules)
		}
	}
}

// Review finding: an "everything on account X" rule must not beat an exact merchant rule at the
// same priority, however many narrowing conditions it has.
func TestTextRuleBeatsTextFreeRule(t *testing.T) {
	me, amex := uuid.New(), uuid.New()
	exact := Rule{ID: uuid.New(), OwnerID: me, Priority: 100, Field: FieldMerchant, Op: OpEquals, Value: "lufthansa",
		CategoryKey: "travel.flights", Status: RuleActive}
	for _, broad := range []Rule{
		{ID: uuid.New(), OwnerID: me, Priority: 100, Field: FieldAny, AccountID: &amex, CategoryKey: "shopping.online", Status: RuleActive},
		{ID: uuid.New(), OwnerID: me, Priority: 100, Field: FieldAny, AccountID: &amex, AmountMax: dec("5000"), Direction: DirDebit,
			CategoryKey: "shopping.online", Status: RuleActive},
	} {
		c := candidate{AccountID: amex, Amount: decimal.RequireFromString("-412.30"), Merchant: Merchant{Key: "lufthansa"},
			HasMerchant: true}
		d, ok := userRule(c, orderRules([]Rule{broad, exact}, me))
		if !ok || d.Category != "travel.flights" {
			t.Errorf("%+v: got %+v", broad, d)
		}
	}
}

func TestUserRuleBeatsKeywordNotOwnIBAN(t *testing.T) {
	own := map[string]bool{"DE75512108001245126199": true}
	rules := []Rule{{ID: uuid.New(), Field: FieldCounterparty, Op: OpContains, Value: "apotheke", CategoryKey: "shopping.other",
		Status: RuleActive}}
	c := candidate{Amount: decimal.RequireFromString("-9.99"), Counterparty: "Apotheke am Markt"}
	if d, ok := deterministic(c, own, nil, nil); !ok || d.Category != "health.pharmacy" {
		t.Fatalf("keyword = %+v", d)
	}
	if d, ok := deterministic(c, own, rules, nil); !ok || d.Category != "shopping.other" || d.Source != SourceUserRule {
		t.Fatalf("user rule = %+v", d)
	}
	c.CounterpartyIBAN = "DE75 5121 0800 1245 1261 99"
	if d, ok := deterministic(c, own, rules, nil); !ok || d.Category != "transfers.internal" {
		t.Fatalf("own IBAN = %+v", d)
	}
}

func TestHardRuleWhy(t *testing.T) {
	c := candidate{Amount: decimal.RequireFromString("-55.08"), Counterparty: "ARD ZDF Deutschlandradio Beitragsservice"}
	if _, why, word, ok := hardRuleWhy(c, nil); !ok || why != HardKeyword || word != "beitragsservice" {
		t.Errorf("keyword: %s %q %v", why, word, ok)
	}
	c = candidate{Amount: decimal.RequireFromString("100"), BankTxCode: "NTRF+153+9310"}
	if _, why, _, ok := hardRuleWhy(c, nil); !ok || why != HardSalaryCode {
		t.Errorf("salary: %s %v", why, ok)
	}
}

func TestPreviewVerdicts(t *testing.T) {
	me, spouse := uuid.New(), uuid.New()
	r := Rule{ID: uuid.New(), OwnerID: me, Field: FieldMerchant, Op: OpEquals, Value: "rewe", CategoryKey: "groceries.supermarket",
		Status: RuleActive, Priority: 100, Visibility: scope.Household}
	earlier := Rule{ID: uuid.New(), OwnerID: me, Field: FieldMerchant, Op: OpEquals, Value: "rewe", AmountMax: dec("5"),
		CategoryKey: "dining.restaurant", Status: RuleActive, Priority: 10}
	target := func(owner uuid.UUID, amount, cat string, src CategorySource, paired bool) ruleTarget {
		return ruleTarget{candidate: candidate{ID: uuid.New(), OwnerID: owner, Amount: decimal.RequireFromString(amount),
			Merchant: Merchant{Key: "rewe"}, HasMerchant: true}, Category: cat, Source: src, Paired: paired, Date: time.Now()}
	}
	same := target(me, "-20", "groceries.supermarket", SourceUserRule, false)
	same.RuleID = &r.ID
	targets := []ruleTarget{
		target(me, "-20", "", "", false),                              // change (review)
		target(me, "-20", "shopping.other", SourceLLM, false),         // change
		target(me, "-20", "groceries", SourceUser, false),             // protected: by hand
		target(me, "-20", "transfers.internal", SourcePair, true),     // protected: pairing
		target(me, "-20", "income.reimbursement", SourceStory, false), // protected: a story
		target(me, "-3", "", "", false),                               // shadowed by the earlier rule
		target(spouse, "-20", "shopping.other", SourceLLM, false),     // change: spouse's shared booking
		same, // same
		{candidate: candidate{ID: uuid.New(), Amount: decimal.RequireFromString("-1")}}, // no match
	}
	targets[0].Review = true
	p := previewOf(newRuleJudge(me, r, []Rule{earlier}), targets)
	if p.Matches != 8 || p.Change != 3 || p.Protected != 3 || p.Shadowed != 1 || p.Same != 1 || p.Review != 1 {
		t.Fatalf("preview = %+v", p)
	}
	if p.Sample[0].Outcome != "change" || p.Sample[len(p.Sample)-1].Outcome == "change" {
		t.Errorf("changes first: %+v", p.Sample)
	}
	// A rule never makes the other member's booking a transfer.
	tr := r
	tr.CategoryKey = "transfers.internal"
	p = previewOf(newRuleJudge(me, tr, nil), []ruleTarget{target(spouse, "-20", "", "", false)})
	if p.Change != 0 || p.Sample[0].Outcome != "other_owner" {
		t.Errorf("transfer on spouse booking = %+v", p)
	}
}

func TestGroupQueue(t *testing.T) {
	d := func(s string) time.Time { return day(s) }
	row := func(id int, merchant, cp, date, amount, suggested string, review bool) queueRow {
		r := queueRow{ReviewItem: ReviewItem{ID: uuid.NewSHA1(uuid.Nil, []byte{byte(id)}), Date: d(date),
			Amount: decimal.RequireFromString(amount), Currency: "EUR", Name: cp, AccountName: "Giro", Suggested: suggested,
			Review: review}, MerchantKey: merchant, MerchantName: merchant, Counterparty: cp}
		if !review {
			r.Source, r.Category = SourceLLM, suggested
		}
		return r
	}
	q := groupQueue([]queueRow{
		row(1, "klarna", "Klarna Bank AB", "2026-11-03", "-20", "shopping.online", true),
		row(2, "", "Ivan P.", "2026-11-02", "-50", "", true),
		row(3, "klarna", "Klarna Bank AB", "2026-11-01", "-30.50", "shopping.online", false),
		row(4, "klarna", "Klarna", "2026-10-01", "-5", "shopping.other", true),
		row(5, "", "", "2026-10-02", "-1", "", true),
	})
	if q.Total != 5 || q.Review != 4 || q.Low != 1 || len(q.Groups) != 3 {
		t.Fatalf("queue = %+v", q)
	}
	g := q.Groups[0]
	if g.Kind != "merchant" || g.Count != 3 || g.LowCount != 1 || g.ReviewCount != 2 || !g.Total.Equal(decimal.RequireFromString("-55.5")) ||
		g.Suggested != "shopping.online" || g.RuleField != "" || g.RuleValue != "" || len(g.IDs) != 3 ||
		!g.First.Equal(d("2026-10-01")) || !g.Last.Equal(d("2026-11-03")) {
		t.Errorf("merchant group = %+v", g)
	}
	if q.Groups[1].Kind != "counterparty" || q.Groups[1].RuleField != FieldCounterparty || q.Groups[1].RuleValue != "Ivan P." {
		t.Errorf("counterparty group = %+v", q.Groups[1])
	}
	if q.Groups[2].Kind != "single" || q.Groups[2].RuleField != "" {
		t.Errorf("single = %+v", q.Groups[2])
	}
}
