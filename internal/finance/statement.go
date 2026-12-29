package finance

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// normalizePurpose reduces a purpose to letters and digits so the same booking reported twice by
// one source (different spacing, line breaks, case) hashes alike. Across sources the texts differ
// more than that; ingest matches those by day and amount instead.
func normalizePurpose(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// dedupeHashes returns the dedupe hash of every transaction of one batch for account:
// sha256(account|booking date|amount|normalised purpose|counterparty IBAN), with "#n" added for
// the n-th identical booking within the batch, so two real identical payments on one day stay
// two rows while importing the same batch again adds nothing.
func dedupeHashes(account uuid.UUID, txs []RawTransaction) []string {
	seen := map[string]int{}
	out := make([]string, len(txs))
	for i, t := range txs {
		base := strings.Join([]string{account.String(), t.BookingDate.Format(time.DateOnly), t.Amount.StringFixed(2),
			normalizePurpose(t.Purpose), NormalizeIBAN(t.CounterpartyIBAN)}, "|")
		seen[base]++
		if n := seen[base]; n > 1 {
			base += "#" + strconv.Itoa(n)
		}
		sum := sha256.Sum256([]byte(base))
		out[i] = hex.EncodeToString(sum[:])
	}
	return out
}

// truncate cuts s to at most n runes.
func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}

// clean collapses whitespace (statement fields are often padded or wrapped).
func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
