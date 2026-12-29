package finance

import "testing"

// The vest's tax paid back says so in whole words; an employer that is an Aktiengesellschaft, an
// investment, a taxi or a tax adviser does not make a debit one. Invented wording.
func TestEquityTaxWorded(t *testing.T) {
	for text, want := range map[string]bool{
		"Example Tech Ltd RSU vesting September 2026 tax reimbursement": true,
		"Rueckzahlung Lohnsteuer Aktien 09/2026":                        true,
		"Stock vest taxes repaid":                                       true,
		"ESPP Steuer Erstattung":                                        true,
		"Example Aktiengesellschaft Rückzahlung Gehaltsvorschuss":       false,
		"Example Aktiengesellschaft Erstattung Kantine":                 false,
		"Investing club Steuerberater":                                  false,
		"Stockholm Taxi":                                                false,
		"RSU vesting September 2026":                                    false,
		"Lohnsteuer Rückzahlung":                                        false,
	} {
		if got := EquityTaxWorded(text); got != want {
			t.Errorf("EquityTaxWorded(%q) = %v, want %v", text, got, want)
		}
	}
}
