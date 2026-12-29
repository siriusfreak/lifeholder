package contracts

import (
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
)

func date(s string) *time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return &t
}

// TestRules: the Wet van Dam caps a consumer contract's notice at one month and turns the renewal
// into an indefinite continuation; an older consumer contract renews by at most a year with at
// most three months' notice; a telecom contract is indefinite after its first term whatever its
// start; a business contract keeps its terms.
func TestRules(t *testing.T) {
	three := contractlaw.Notice{Value: 3, Unit: contractlaw.Months}
	six := contractlaw.Notice{Value: 6, Unit: contractlaw.Months}
	twoWeeks := contractlaw.Notice{Value: 2, Unit: contractlaw.Weeks}
	for _, c := range []struct {
		name     string
		contract contractlaw.Contract
		stated   contractlaw.Rules
		want     contractlaw.Rules
	}{
		{"gym, 2024, three months' notice, yearly renewal",
			contractlaw.Contract{Start: date("2024-03-01"), Consumer: true},
			contractlaw.Stated(three, 12),
			contractlaw.Rules{Notice: oneMonth, RenewalMonths: 12, Indefinite: true, AfterNotice: oneMonth}},
		{"two weeks' notice stays",
			contractlaw.Contract{Start: date("2024-03-01"), Consumer: true},
			contractlaw.Stated(twoWeeks, 12),
			contractlaw.Rules{Notice: twoWeeks, RenewalMonths: 12, Indefinite: true, AfterNotice: twoWeeks}},
		{"from the Wet van Dam's first day",
			contractlaw.Contract{Start: date("2011-12-01"), Consumer: true},
			contractlaw.Stated(three, 24),
			contractlaw.Rules{Notice: oneMonth, RenewalMonths: 24, Indefinite: true, AfterNotice: oneMonth}},
		{"before the Wet van Dam: at most a year and three months",
			contractlaw.Contract{Start: date("2010-01-01"), Consumer: true},
			contractlaw.Stated(six, 24),
			contractlaw.Rules{Notice: three, RenewalMonths: 12, AfterNotice: three}},
		{"telecom of 2010: indefinite after the first term, one month",
			contractlaw.Contract{Start: date("2010-01-01"), Consumer: true, Telecom: true},
			contractlaw.Stated(three, 12),
			contractlaw.Rules{Notice: three, RenewalMonths: 12, Indefinite: true, AfterNotice: oneMonth}},
		{"business contract",
			contractlaw.Contract{Start: date("2024-03-01")},
			contractlaw.Stated(six, 24),
			contractlaw.Rules{Notice: six, RenewalMonths: 24, AfterNotice: six}},
	} {
		if got := (Law{}).Rules(c.contract, c.stated); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestSaleAndPriceRight(t *testing.T) {
	s := (Law{}).Sale()
	if s.Withdrawal.Length.Days != 14 || s.PresumptionMonths != 12 || s.Warranty.Length.Months != 24 || len(s.Sources) != 3 {
		t.Errorf("sale terms %+v", s)
	}
	for _, cat := range []string{"utilities", "telecom", "insurance", "rent"} {
		for _, loc := range []string{"en", "ru", "nl"} {
			if (Law{}).PriceRight(cat, true, loc) == "" {
				t.Errorf("%s in %s: no hint", cat, loc)
			}
		}
	}
	if (Law{}).PriceRight("utilities", false, "en") != "" || (Law{}).PriceRight("streaming", false, "en") != "" {
		t.Error("a hint for water or a category without a rule")
	}
	if got := (Law{}).PriceRight("telecom", false, "de"); !strings.Contains(got, "telecom") {
		t.Errorf("another locale reads English: %q", got)
	}
}

func TestCancellationLetter(t *testing.T) {
	today := *date("2026-03-10")
	end := date("2026-04-30")
	x := contractlaw.LetterContract{Name: "Sportschool Voorbeeld", Merchant: "Voorbeeld Fitness B.V.",
		ProviderAddress: "Postbus 1\n1000 AA Amsterdam", ContractNumber: "C-123", CustomerNumber: "K-9",
		MandateRef: "M-1", Category: "sport", TermEnd: end, CancelBy: date("2026-03-31"),
		Contract: contractlaw.Contract{Start: date("2025-05-01"), Consumer: true}}
	l := (Law{}).CancellationLetter(x, contractlaw.LetterInput{SenderName: "A. Voorbeeld", SenderAddress: "Straat 1\n1234 AB Plaats"}, today)
	for _, want := range []string{"Geachte heer, mevrouw,", "tegen 30-04-2026", "kenmerk M-1", "Met vriendelijke groet"} {
		if !strings.Contains(l.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, l.Body)
		}
	}
	if l.Lang != "nl" || l.PlaceDate != "10-03-2026" || !strings.HasPrefix(l.Recipient, "Voorbeeld Fitness B.V.\nPostbus 1") ||
		l.Subject != "Opzegging Sportschool Voorbeeld\nContractnummer: C-123\nKlantnummer: K-9" || l.End == nil || !l.End.Equal(*end) {
		t.Errorf("letter %+v", l)
	}
	if len(l.Law) != 1 || l.Law[0] != "art. 6:236 sub j BW" {
		t.Errorf("law %v", l.Law)
	}
	p := (Law{}).CancellationLetter(x, contractlaw.LetterInput{Reason: contractlaw.ReasonPriceIncrease, Place: "Utrecht",
		Effective: date("2026-04-01")}, today)
	if !strings.Contains(p.Body, "per 01-04-2026") || p.PlaceDate != "Utrecht, 10-03-2026" || !p.End.Equal(*date("2026-04-01")) {
		t.Errorf("price letter %+v", p)
	}
}
