package paypal

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/ports/finance/statements"
)

// Finish completes a PayPal statement (moved unchanged from finance, where it was the finish step
// «paypal» of the German pack's profile):
//
//   - The account key is «paypal:» plus a digest of the account's own e-mail address (the most
//     frequent sender of debits and receiver of credits), never the address itself.
//   - A purchase in a foreign currency is three rows: the purchase and a conversion in that
//     currency, and the conversion in EUR. Only the account currency's rows are kept, and the
//     nameless EUR conversion row takes the name and item of the purchase it belongs to.
//   - Only the booking's own columns stay in a row's raw fields: e-mail addresses, delivery address
//     and phone of both sides are dropped (data minimisation, §9.66).
func Finish(st *statements.Statement) {
	field := func(t statements.RawTransaction, name string) string {
		v, _ := t.Raw[name].(string)
		return strings.TrimSpace(v)
	}
	names := map[string]statements.RawTransaction{}
	emails := map[string]int{}
	for _, t := range st.Transactions {
		if t.SourceTxID != "" && t.Counterparty != "" {
			names[t.SourceTxID] = t
		}
		own := field(t, "Absender E-Mail-Adresse")
		if t.Amount.Sign() > 0 {
			own = field(t, "Empfänger E-Mail-Adresse")
		}
		if own = strings.ToLower(own); strings.Contains(own, "@") {
			emails[own]++
		}
	}
	best, n := "", 0
	for e, c := range emails {
		if c > n || (c == n && e < best) {
			best, n = e, c
		}
	}
	uid := "paypal:file"
	if best != "" {
		sum := sha256.Sum256([]byte(best))
		uid = "paypal:" + hex.EncodeToString(sum[:8])
	}
	st.AccountUID, st.AccountUIDs, st.AccountName = uid, []string{uid}, "PayPal"
	kept := st.Transactions[:0]
	for _, t := range st.Transactions {
		if t.Currency != "" && t.Currency != st.Currency {
			continue
		}
		// Only a conversion takes the purchase's name: a funding line («Abbuchung – Bankkonto») must
		// keep reading as a top-up, or it would look like the shop's refund.
		if t.Counterparty == "" && strings.Contains(strings.ToLower(t.BankTxCode), "umrechnung") {
			if rel, ok := names[field(t, "Zugehöriger Transaktionscode")]; ok {
				t.Counterparty = rel.Counterparty
				if t.Purpose == "" || t.Purpose == t.BankTxCode {
					t.Purpose = clean(rel.Purpose + " " + t.BankTxCode)
				}
			}
		}
		for k := range t.Raw {
			if !rawKeep[k] {
				delete(t.Raw, k)
			}
		}
		kept = append(kept, t)
	}
	st.Transactions = kept
}

// rawKeep are the PayPal columns kept in a booking's raw row.
var rawKeep = map[string]bool{"format": true, "Datum": true, "Uhrzeit": true, "Zeitzone": true, "Name": true,
	"Typ": true, "Status": true, "Währung": true, "Brutto": true, "Gebühr": true, "Netto": true, "Transaktionscode": true,
	"Zugehöriger Transaktionscode": true, "Artikelbezeichnung": true, "Artikelnummer": true, "Betreff": true,
	"Hinweis": true, "Guthaben": true, "Auswirkung auf Guthaben": true}

// clean collapses whitespace, as finance's readers do.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }
