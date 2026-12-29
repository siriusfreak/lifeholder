package finance

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Account kinds are guessed from what the bank says about an account (Enable Banking
// cash_account_type, product) and from the institution's name; a person may correct them.

// institution is a payment institution whose name shows up in other banks' booking texts.
type institution struct {
	key   string      // stable key
	words []string    // lower-case words of booking texts that name it
	kind  AccountKind // the kind of an account it holds, "" = depends on the account
	card  bool        // a card issuer: a debit naming it is a card settlement
}

// institutions are the payment institutions of the country pack's merchant catalogue (its
// institution sections, finance/port.MerchantsKind) in the order they are tried; anything else is
// matched by the distinctive words of the account's bank name (institutionWords). None without a
// pack.
func institutions() []institution { return installedCatalog().institutions }

// institutionsFrom reads the institution sections of a merchant catalogue file and adds their SEPA
// creditor ids to creditors (id → institution key; the first institution of an id keeps it).
func institutionsFrom(path string, f *finport.MerchantsFile, creditors map[string]string) ([]institution, error) {
	var out []institution
	var errs []error
	for _, m := range f.Ordered(finport.ConsumerInstitution) {
		s := m.Institution
		in := institution{key: cmp.Or(s.Key, m.Key), words: slices.Clone(s.Words), kind: AccountKind(s.Kind), card: s.Card}
		if in.kind != "" && !in.kind.Valid() {
			errs = append(errs, fmt.Errorf("%s: entry %q: institution: kind %q is not an account kind", path, m.Key, s.Kind))
		}
		for _, id := range s.CreditorIDs {
			if _, dup := creditors[id]; !dup {
				creditors[id] = in.key
			}
		}
		out = append(out, in)
	}
	return out, errors.Join(errs...)
}

// institutionOf finds the known institution named in text (lower case), if any.
func institutionOf(text string) (institution, bool) {
	t := " " + matchKey(text) + " "
	for _, in := range institutions() {
		for _, w := range in.words {
			if strings.Contains(t, " "+matchKey(w)+" ") {
				return in, true
			}
		}
	}
	return institution{}, false
}

// genericBankWords never identify an institution on their own.
var genericBankWords = map[string]bool{"bank": true, "banken": true, "berliner": true, "deutsche": true, "money": true,
	"europe": true, "germany": true, "deutschland": true, "card": true, "cards": true, "konto": true, "girokonto": true,
	"the": true, "und": true, "der": true, "die": true, "das": true, "gmbh": true, "ag": true, "s.a.": true,
	"sa": true, "se": true, "branch": true, "niederlassung": true, "private": true, "privat": true, "personal": true,
	"business": true, "online": true, "direkt": true, "kreditkarte": true, "credit": true,
	"mastercard": true, "visa": true, "debit": true, "eur": true}

// institutionWords are the words of an account's bank and name that identify it in another
// account's booking text: the known institution's words, else the bank name's distinctive words.
func institutionWords(bankName, accountName string) []string {
	if in, ok := institutionOf(bankName + " " + accountName); ok {
		return in.words
	}
	var out []string
	for _, w := range strings.Fields(matchKey(bankName)) {
		if len(w) >= 4 && !genericBankWords[w] {
			out = append(out, w)
		}
	}
	return out
}

// guessKind derives an account's kind from the bank name, the account (or product) name and the
// Enable Banking cash_account_type (CACC current, CARD card, SVGS savings, LOAN, CASH, OTHR).
func guessKind(bankName, name, product, providerType string) AccountKind {
	in, known := institutionOf(bankName + " " + name + " " + product)
	if known && in.kind != "" {
		return in.kind
	}
	switch strings.ToUpper(providerType) {
	case "CARD":
		return KindCard
	case "SVGS":
		return KindSavings
	}
	text := " " + strings.ToLower(name+" "+product) + " "
	for _, w := range []string{"kreditkarte", "credit card", "creditcard", "visa card", "mastercard gold", " karte "} {
		if strings.Contains(text, w) {
			return KindCard
		}
	}
	for _, w := range []string{"tagesgeld", "sparkonto", "festgeld", "savings", "sparbuch"} {
		if strings.Contains(text, w) {
			return KindSavings
		}
	}
	return KindChecking
}
