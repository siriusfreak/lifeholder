package settle

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }

// The acceptance case: a 60/40 split and 1,000 € of household costs paid by A: B owes A 400 €; a
// matching transfer brings the balance back to 0.
func TestLedgerSixtyForty(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	members := []uuid.UUID{a, b}
	st := Settings{Mode: ModeFixed, FixedUserID: a, FixedPct: d("60")}
	pct, reason := shares(st, members, nil)
	if reason != ReasonFixed || !pct[a].Equal(d("60")) || !pct[b].Equal(d("40")) {
		t.Fatalf("shares %v %s", pct, reason)
	}
	start := day(2026, 11, 1)
	contribs := []Contribution{{OwnerID: a, Month: start, Kind: KindCost, Category: "groceries", Amount: d("1000"), Count: 3}}
	months, bal := ledger(start, members, pct, contribs, nil)
	got := balanceOf(members, bal)
	if got.DebtorID != b || got.CreditorID != a || !got.Amount.Equal(d("400")) {
		t.Fatalf("balance %+v", got)
	}
	if len(months) != 1 || !months[0].Members[0].Share.Equal(d("600")) || !months[0].Members[1].Share.Equal(d("400")) {
		t.Fatalf("months %+v", months)
	}
	entries := []Entry{{OwnerID: b, Kind: EntryTransfer, Source: SourceBank, PayerID: b, PayeeID: a, Amount: d("400"),
		Day: day(2026, 11, 20), TxID: uuid.New()}}
	markCounted(entries)
	_, bal = ledger(start, members, pct, contribs, entries)
	if got := balanceOf(members, bal); !got.Settled() {
		t.Fatalf("after the transfer: %+v", got)
	}
}

// A transfer both runs recorded (B's debit and A's credit) counts once; the payer's record is kept.
func TestMarkCountedDedupes(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	entries := []Entry{
		{OwnerID: a, Source: SourceBank, PayerID: b, PayeeID: a, Amount: d("400"), Day: day(2026, 11, 21), TxID: uuid.New()},
		{OwnerID: b, Source: SourceBank, PayerID: b, PayeeID: a, Amount: d("400"), Day: day(2026, 11, 20), TxID: uuid.New()},
		// A second, separate transfer of the same amount weeks later counts.
		{OwnerID: b, Source: SourceBank, PayerID: b, PayeeID: a, Amount: d("400"), Day: day(2026, 12, 20), TxID: uuid.New()},
		{OwnerID: a, Source: SourceManual, Kind: EntryAdjustment, PayerID: a, PayeeID: b, Amount: d("25"), Day: day(2026, 11, 2)},
	}
	markCounted(entries)
	if entries[0].Counted || !entries[1].Counted || !entries[2].Counted || !entries[3].Counted {
		t.Fatalf("counted %v %v %v %v", entries[0].Counted, entries[1].Counted, entries[2].Counted, entries[3].Counted)
	}
}

func TestSharesByIncome(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	st := Settings{Mode: ModeIncome}
	pct, reason := shares(st, []uuid.UUID{a, b}, map[uuid.UUID]decimal.Decimal{a: d("3123.45"), b: d("2087.10")})
	// 3123.45 / 5210.55 = 59.9 % → 60, the rest 40: only whole percent leave the module.
	if reason != ReasonIncome || !pct[a].Equal(d("60")) || !pct[b].Equal(d("40")) {
		t.Fatalf("%v %s", pct, reason)
	}
	pct, reason = shares(st, []uuid.UUID{a, b}, map[uuid.UUID]decimal.Decimal{a: d("3000")})
	if reason != ReasonIncomeMissing || !pct[a].Equal(d("50")) {
		t.Fatalf("missing income: %v %s", pct, reason)
	}
	pct, reason = shares(Settings{Mode: ModeEqual}, []uuid.UUID{a}, nil)
	if reason != ReasonSingle || !pct[a].Equal(hundred) {
		t.Fatalf("single: %v %s", pct, reason)
	}
}

func TestClassify(t *testing.T) {
	me, spouse, hh := uuid.New(), uuid.New(), uuid.New()
	private, joint, payer := uuid.New(), uuid.New(), uuid.New()
	accounts := []Account{
		{ID: private, OwnerID: me, Name: "Giro", IBAN: "DE02120300000000202051"},
		{ID: joint, OwnerID: spouse, Name: "Gemeinsam", IBAN: "DE12 5001 0517 0648 4898 90", Shared: true},
		{ID: payer, OwnerID: me, Name: "Mein geteiltes", IBAN: "DE89370400440532013000", Shared: true},
	}
	spouseIBAN := "DE75512108001245126199"
	excluded := uuid.New()
	env := newEnv(me, hh, []string{"groceries", "housing"}, accounts, map[uuid.UUID]string{payer: AccountPayer},
		map[uuid.UUID][]string{spouse: {ibanHash(hh, spouseIBAN)}, me: {"x"}}, map[uuid.UUID]bool{excluded: false})
	nov := day(2026, 11, 5)
	cases := []struct {
		name string
		b    finport.Outflow
		role string
		sum  string
	}{
		{"grocery", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-80"),
			Currency: "EUR", CategoryKey: "groceries.supermarket"}, RoleCost, "80"},
		{"not counted", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-30"),
			Currency: "EUR", CategoryKey: "leisure"}, RoleNotCounted, "0"},
		{"split: only the groceries part", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov,
			Amount: d("-50"), Currency: "EUR", CategoryKey: "shopping.clothing", Parts: []finport.OutflowPart{
				{CategoryKey: "shopping.clothing", Amount: d("-30")}, {CategoryKey: "groceries", Amount: d("-20")}}}, RoleCost, "20"},
		{"refund lowers the cost", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov,
			Amount: d("10"), Currency: "EUR", CategoryKey: "groceries"}, RoleCost, "-10"},
		{"internal transfer", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-500"),
			Currency: "EUR", CategoryKey: "groceries", IsTransfer: true}, RoleTransfer, "0"},
		{"deposit into the joint account", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov,
			Amount: d("-600"), Currency: "EUR", CategoryKey: "transfers.internal", IsTransfer: true,
			CounterpartyIBAN: "DE12500105170648489890"}, RoleDeposit, "600"},
		{"to the spouse", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-400"),
			Currency: "EUR", CounterpartyIBAN: spouseIBAN}, RoleSettlementOut, "400"},
		{"from the spouse", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("150"),
			Currency: "EUR", CounterpartyIBAN: "de75 5121 0800 1245 1261 99"}, RoleSettlementIn, "150"},
		{"on the joint account", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: joint, Shared: true, BookingDate: nov,
			Amount: d("-90"), Currency: "EUR", CategoryKey: "groceries"}, RoleJoint, "0"},
		{"shared account paid by me", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: payer, Shared: true,
			BookingDate: nov, Amount: d("-70"), Currency: "EUR", CategoryKey: "housing.rent"}, RoleCost, "70"},
		{"excluded by hand", finport.Outflow{ID: excluded, OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-70"),
			Currency: "EUR", CategoryKey: "groceries"}, RoleExcluded, "0"},
		{"foreign currency", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-70"),
			Currency: "USD", CategoryKey: "groceries"}, RoleNotCounted, "0"},
		{"loan to a person", finport.Outflow{ID: uuid.New(), OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-70"),
			Currency: "EUR", CategoryKey: "groceries", StoryNet: finport.StoryNetNone}, RoleTransfer, "0"},
	}
	var all []classified
	for _, c := range cases {
		got := env.classify(c.b)
		if got.role != c.role || !got.counted().Equal(d(c.sum)) {
			t.Errorf("%s: role %s counted %s, want %s %s", c.name, got.role, got.counted(), c.role, c.sum)
		}
		all = append(all, got)
	}
	contribs, entries := aggregate(all)
	// groceries.supermarket 80; groceries 20 − 10 (the split part and the refund); housing.rent 70; deposit 600.
	sums := map[string]decimal.Decimal{}
	for _, c := range contribs {
		sums[c.Kind+"|"+c.Category] = c.Amount
	}
	if !sums["cost|groceries.supermarket"].Equal(d("80")) || !sums["cost|groceries"].Equal(d("10")) ||
		!sums["cost|housing.rent"].Equal(d("70")) || !sums["deposit|"].Equal(d("600")) || len(contribs) != 4 {
		t.Fatalf("contributions %+v", contribs)
	}
	if len(entries) != 2 {
		t.Fatalf("entries %+v", entries)
	}
	for _, e := range entries {
		if e.Amount.Equal(d("400")) && (e.PayerID != me || e.PayeeID != spouse) {
			t.Errorf("out %+v", e)
		}
		if e.Amount.Equal(d("150")) && (e.PayerID != spouse || e.PayeeID != me) {
			t.Errorf("in %+v", e)
		}
	}
	// Include by hand: an uncounted category counts.
	inc := uuid.New()
	env.overrides[inc] = true
	got := env.classify(finport.Outflow{ID: inc, OwnerID: me, AccountID: private, BookingDate: nov, Amount: d("-12"),
		Currency: "EUR", CategoryKey: "leisure"})
	if got.role != RoleCost || got.override != OverrideInclude || !got.counted().Equal(d("12")) {
		t.Fatalf("include: %+v", got)
	}
}

// A deposit into the joint account settles at the creditor's share; below the threshold nothing is
// proposed.
func TestProposal(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	pct := map[uuid.UUID]decimal.Decimal{a: d("60"), b: d("40")}
	jointID := uuid.New()
	p := proposalOf(Balance{Amount: d("400"), DebtorID: b, CreditorID: a}, d("20"), pct,
		[]SharedAccount{{ID: jointID, Name: "Gemeinsam"}})
	if p == nil || !p.Amount.Equal(d("400")) || p.JointAccountID != jointID || !p.JointAmount.Equal(d("666.67")) {
		t.Fatalf("%+v", p)
	}
	// Check: B deposits 666.67 → paid_B + 666.67, total + 666.67, B's delta = 666.67 − 40 % = 400.
	months, bal := ledger(day(2026, 11, 1), []uuid.UUID{a, b}, pct, []Contribution{
		{OwnerID: a, Month: day(2026, 11, 1), Kind: KindCost, Category: "groceries", Amount: d("1000")},
		{OwnerID: b, Month: day(2026, 11, 1), Kind: KindDeposit, Amount: d("666.67")},
	}, nil)
	if got := balanceOf([]uuid.UUID{a, b}, bal); got.Amount.GreaterThan(d("0.01")) || len(months) != 1 {
		t.Fatalf("after the deposit %+v", got)
	}
	if proposalOf(Balance{Amount: d("15"), DebtorID: b, CreditorID: a}, d("20"), pct, nil) != nil {
		t.Fatal("proposal below the threshold")
	}
}

func TestIBANHash(t *testing.T) {
	hh := uuid.New()
	if ibanHash(hh, "de02 1203 0000 0000 2020 51") != ibanHash(hh, "DE02120300000000202051") || ibanHash(hh, "12345") != "" {
		t.Fatal("normalisation")
	}
	if ibanHash(hh, "DE02120300000000202051") == ibanHash(uuid.New(), "DE02120300000000202051") {
		t.Fatal("the hash must be household-specific")
	}
	if !countedCategory([]string{"housing"}, "housing.rent") || countedCategory([]string{"housing"}, "housingx") {
		t.Fatal("countedCategory")
	}
}

func TestTaskText(t *testing.T) {
	p := Proposal{Amount: d("1400.5"), JointAccountName: "Gemeinsam", JointAmount: d("2334.17")}
	title, notes := taskText("ru", "Anna", p)
	if title != "Рассчитаться: перевести 1 400,50 € — Anna" || notes == "" {
		t.Fatalf("%q %q", title, notes)
	}
	title, _ = taskText("en", "", p)
	if title != "Settle up: transfer €1,400.50 to your partner" {
		t.Fatalf("%q", title)
	}
}

// An uncategorised booking counted by hand is stored under «other» (the column takes category keys only).
func TestClassifyUncategorisedInclude(t *testing.T) {
	me, id := uuid.New(), uuid.New()
	env := newEnv(me, uuid.New(), DefaultCategories, nil, nil, nil, map[uuid.UUID]bool{id: true})
	c := env.classify(finport.Outflow{ID: id, OwnerID: me, BookingDate: day(2026, 11, 1), Amount: d("-5"), Currency: "EUR"})
	if c.role != RoleCost || len(c.parts) != 1 || c.parts[0].Category != "other" {
		t.Fatalf("%+v", c)
	}
}

func TestAgreedCategories(t *testing.T) {
	for _, tc := range []struct {
		lists [][]string
		want  string
	}{
		{[][]string{{"groceries", "housing"}, {"groceries", "health"}}, "groceries"},
		{[][]string{{"groceries"}, {"groceries.supermarket", "housing"}}, "groceries.supermarket"},
		{[][]string{{"groceries", "groceries.supermarket"}, {"groceries"}}, "groceries"},
		{[][]string{{"housing"}, {}}, ""},
		{[][]string{{"health"}}, "health"},
	} {
		if got := strings.Join(agreedCategories(tc.lists), ","); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.lists, got, tc.want)
		}
	}
}

// Either member voiding their record of a transfer voids the other member's record of it too.
func TestMarkCountedVoided(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	for _, voidPayer := range []bool{true, false} {
		es := []Entry{
			{OwnerID: b, PayerID: b, PayeeID: a, Amount: d("400"), Day: day(2026, 11, 20), Source: SourceBank, Voided: voidPayer},
			{OwnerID: a, PayerID: b, PayeeID: a, Amount: d("400"), Day: day(2026, 11, 21), Source: SourceBank, Voided: !voidPayer},
			{OwnerID: a, PayerID: b, PayeeID: a, Amount: d("400"), Day: day(2026, 11, 22), Source: SourceManual},
		}
		markCounted(es)
		if es[0].Counted || es[1].Counted || !es[0].Voided || !es[1].Voided || !es[2].Counted {
			t.Fatalf("void payer=%v: %+v", voidPayer, es)
		}
	}
}
