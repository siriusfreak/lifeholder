package finance

import (
	"strings"
	"unicode"
)

// Strong pairing signals besides amount, date and the other account's name or IBAN:
//
//   - a reference both bookings carry and no other booking does: the SEPA end-to-end id the sender
//     set (it reaches the receiving bank unchanged), a PayPal transaction id in the bank's purpose
//     and in the PayPal booking, a Klarna order or mandate reference. A reference on more than two
//     bookings (a PayPal mandate, a customer number) identifies a series, not one movement, and is
//     ignored;
//   - the SEPA creditor id of a direct debit, which names the collecting institution even when the
//     purpose does not (PayPal collects as LU96ZZZ0000000000000000058).
//
// A shared reference outranks every other kind of evidence (refEvidence > mentions), so it settles
// same-amount ambiguity and stands in for the payment-wording check on a card or wallet side.

// refEvidence is the evidence strength of a shared reference (mentions gives 1 or 2).
const refEvidence = 3

// creditorInstitutions maps SEPA creditor ids to the institution that collects with them: the
// installed merchant catalogue's (UseCatalogs sets it), none without a pack.
var creditorInstitutions = map[string]string{}

// creditorNames reports whether creditor id cred belongs to the institution key inst: the SEPA
// creditor ids of the merchant catalogue's institutions (PayPal collects as
// LU96ZZZ0000000000000000058), none without a pack.
func creditorNames(cred, inst string) bool {
	return inst != "" && installedCatalog().creditors[strings.ToUpper(strings.TrimSpace(cred))] == inst
}

// notProvided are placeholders banks put into empty SEPA reference fields.
var notProvided = map[string]bool{"NOTPROVIDED": true, "NOTAVAILABLE": true, "NONREF": true, "NONE": true, "NA": true}

// refTokens are the distinctive references of a booking: its whole end-to-end id and mandate
// reference, and the long alphanumeric words (at least ten characters, three of them digits, not an
// IBAN) of its texts and of the provider's own transaction id. Upper case, deduplicated.
func refTokens(e2e, mandate, sourceID string, texts ...string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(tok string) {
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	for _, whole := range []string{e2e, mandate} {
		w := strings.ToUpper(strings.Join(strings.Fields(whole), ""))
		if len(w) >= 8 && !notProvided[w] && digitCount(w) >= 2 {
			add(w)
		}
	}
	for _, s := range append([]string{sourceID, e2e}, texts...) {
		for _, w := range strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
		}) {
			if len(w) >= 10 && len(w) <= 40 && digitCount(w) >= 3 && !ibanLike(w) && !notProvided[w] {
				add(w)
			}
		}
	}
	return out
}

func digitCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// ibanLike: two letters, two check digits and at least ten more characters (an account named by
// IBAN is matched by mentions, not as a reference).
func ibanLike(w string) bool {
	return len(w) >= 15 && len(w) <= 34 && w[0] >= 'A' && w[0] <= 'Z' && w[1] >= 'A' && w[1] <= 'Z' &&
		w[2] >= '0' && w[2] <= '9' && w[3] >= '0' && w[3] <= '9'
}

// refIndex counts on how many bookings each reference occurs.
func refIndex(txs []pairTx) map[string]int {
	out := map[string]int{}
	for _, t := range txs {
		for _, r := range t.Refs {
			out[r]++
		}
	}
	return out
}

// sharesRef reports whether x and y carry a reference no other booking carries.
func sharesRef(x, y pairTx, count map[string]int) bool {
	if len(x.Refs) == 0 || len(y.Refs) == 0 {
		return false
	}
	for _, a := range x.Refs {
		if count[a] != 2 {
			continue
		}
		for _, b := range y.Refs {
			if a == b {
				return true
			}
		}
	}
	return false
}
