package contracts

import (
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
)

func TestRules(t *testing.T) {
	d := func(s string) *time.Time { v, _ := time.Parse(time.DateOnly, s); return &v }
	three := contractlaw.Notice{Value: 3, Unit: contractlaw.Months}
	stated := contractlaw.Stated(three, 24)
	for _, tc := range []struct {
		name string
		c    contractlaw.Contract
		want contractlaw.Rules
	}{
		{"not a consumer contract", contractlaw.Contract{Start: d("2023-01-01")}, stated},
		{"consumer contract from 2022-03", contractlaw.Contract{Start: d("2023-01-01"), Consumer: true},
			contractlaw.Rules{Notice: oneMonth, RenewalMonths: 24, Indefinite: true, AfterNotice: oneMonth}},
		{"older consumer contract", contractlaw.Contract{Start: d("2021-01-01"), Consumer: true},
			contractlaw.Rules{Notice: three, RenewalMonths: 12, AfterNotice: three}},
		{"older consumer telecom contract", contractlaw.Contract{Start: d("2021-01-01"), Consumer: true, Telecom: true},
			contractlaw.Rules{Notice: three, RenewalMonths: 12, Indefinite: true, AfterNotice: oneMonth}},
	} {
		if got := (Law{}).Rules(tc.c, stated); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestSaleIsTheEUMinimum(t *testing.T) {
	de, eu := Law{}.Sale(), contractlaw.EU()
	if de.Withdrawal != eu.Withdrawal || de.Warranty != eu.Warranty || de.PresumptionMonths != eu.PresumptionMonths {
		t.Errorf("German %+v, EU %+v", de, eu)
	}
}

func TestLetterLanguage(t *testing.T) {
	l := Law{}.CancellationLetter(contractlaw.LetterContract{Name: "Muster Fitness"}, contractlaw.LetterInput{SenderName: "A"},
		time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	if l.Lang != "de" || l.Subject != "Kündigung Muster Fitness" {
		t.Errorf("letter %+v", l)
	}
}
