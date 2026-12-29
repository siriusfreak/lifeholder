package finance

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Merchant aliases for the receipt matcher: one company under the names a receipt, a card
// descriptor and a payment processor give it. Two layers:
//
//   - the built-in groups: the receipts sections of the country pack's merchant catalogue
//     (finance/port.MerchantsKind; well-known spellings, next to the subscriptions module's brands
//     of the same catalogue, which decide subscription identity, while these only decide «may this
//     booking be this receipt»); none without a pack;
//   - finance_merchant_aliases, what a person taught by matching a receipt by hand to a booking
//     whose name did not look like the receipt's merchant (private to them, like the receipt).

// aliasGroup is one company's spellings: folded word sequences (matchKey), longest first.
type aliasGroup struct {
	key      string
	spelling []string
}

// merchantAliases are the built-in groups: the first group with a spelling in a name wins, so
// specific groups (AWS, Uber Eats) come before broad ones (Amazon, Uber).
func merchantAliases() []aliasGroup { return installedCatalog().aliases }

// aliasesFrom reads the receipts sections of a merchant catalogue file, in their precedence. A
// spelling must be folded as matchKey folds a name, or it could never match.
func aliasesFrom(path string, f *finport.MerchantsFile) ([]aliasGroup, error) {
	var out []aliasGroup
	var errs []error
	for _, m := range f.Ordered(finport.ConsumerReceipts) {
		g := aliasGroup{key: cmp.Or(m.Receipts.Group, m.Key), spelling: slices.Clone(m.Receipts.Spellings)}
		for _, sp := range g.spelling {
			if matchKey(sp) != sp {
				errs = append(errs, fmt.Errorf("%s: entry %q: receipts: spelling %q is not folded (%q)", path, m.Key, sp, matchKey(sp)))
			}
		}
		out = append(out, g)
	}
	return out, errors.Join(errs...)
}

// hasWords reports whether the folded text contains the folded phrase as whole words.
func hasWords(text, phrase string) bool {
	return phrase != "" && strings.Contains(" "+text+" ", " "+phrase+" ")
}

// aliasGroupOf is the built-in group a name belongs to, or nil.
func aliasGroupOf(name string) *aliasGroup {
	k := matchKey(name)
	if k == "" {
		return nil
	}
	groups := merchantAliases()
	for i := range groups {
		for _, s := range groups[i].spelling {
			if hasWords(k, s) {
				return &groups[i]
			}
		}
	}
	return nil
}

// walletPay drops «Apple Pay» / «Google Pay» from a booking text: a card payment through the
// phone's wallet names the phone's maker, not the merchant.
var walletPay = strings.NewReplacer(" apple pay ", " ", " google pay ", " ", " amazon pay ", " ")

// aliasSim is 1 when merchant belongs to a built-in group and text names that group, else 0.
func aliasSim(merchant, text string) float64 {
	g := aliasGroupOf(merchant)
	if g == nil {
		return 0
	}
	k := walletPay.Replace(" " + matchKey(text) + " ")
	for _, s := range g.spelling {
		if hasWords(k, s) {
			return 1
		}
	}
	return 0
}

// merchantGroupKey is a stable key of a receipt's merchant: its alias group, else its words.
func merchantGroupKey(merchant string) string {
	if g := aliasGroupOf(merchant); g != nil {
		return g.key
	}
	return strings.Join(nameTokens(merchant), " ")
}

// learnedAliases maps a merchant key (merchantGroupKey) to the booking names (folded words) a
// person matched it to.
type learnedAliases map[string][]string

// sim is 1 when every word of a learnt alias of merchant is in text (aliasName keeps the
// distinctive words only, so they need not be adjacent: «MOL*KRANICH ON 12 BERLIN» is «mol kranich
// berlin»).
func (l learnedAliases) sim(merchant, text string) float64 {
	if len(l) == 0 {
		return 0
	}
	names := l[merchantGroupKey(merchant)]
	if len(names) == 0 {
		return 0
	}
	have := map[string]bool{}
	for _, w := range nameTokens(text) {
		have[w] = true
	}
	for _, n := range names {
		ws := strings.Fields(n)
		if len(ws) > 0 && !slices.ContainsFunc(ws, func(w string) bool { return !have[w] }) {
			return 1
		}
	}
	return 0
}

// aliasNoise are words of a booking name that name no merchant: an intermediary's legal form and
// seat («Klarna Bank AB (publ)», «Google Payment Ireland Limited»), how it was paid.
var aliasNoise = map[string]bool{"bank": true, "publ": true, "ab": true, "limited": true, "ireland": true,
	"luxembourg": true, "sarl": true, "holding": true, "holdings": true, "international": true, "emea": true, "operations": true,
	"pay": true, "card": true, "karte": true, "kartenzahlung": true, "lastschrift": true, "sepa": true, "ec": true,
	"girocard": true, "visa": true, "mastercard": true, "debit": true, "purchase": true, "ref": true}

// aliasName is the part of a booking's name worth remembering: its words without payment
// intermediaries, their legal forms and card-processor noise («PAYPAL *KRANICH» → «kranich»);
// "" when nothing distinctive is left (a bare «Klarna Bank AB (publ)» teaches nothing).
func aliasName(name string) string {
	var out []string
	for _, w := range nameTokens(name) {
		if isIntermediary(w) || aliasNoise[w] || len(w) < 3 || strings.Trim(w, "0123456789") == "" {
			continue
		}
		out = append(out, w)
		if len(out) == 3 {
			break
		}
	}
	return strings.Join(out, " ")
}

// forgetAliases drops what a manual match taught when it is undone: the aliases its bookings'
// names gave the merchant (a wrong pick must not stay a permanent alias).
func forgetAliases(ctx context.Context, tx pgx.Tx, merchant string, names []string) error {
	key := merchantGroupKey(merchant)
	var aliases []string
	for _, n := range names {
		if a := aliasName(n); a != "" {
			aliases = append(aliases, truncate(a, 200))
		}
	}
	if key == "" || len(aliases) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM finance_merchant_aliases WHERE owner_id = lh_user_id() AND merchant_key = $1
		AND alias = ANY($2)`, truncate(key, 200), aliases)
	return err
}

// loadLearnedAliases reads the caller's own aliases.
func loadLearnedAliases(ctx context.Context, tx pgx.Tx) (learnedAliases, error) {
	rows, err := tx.Query(ctx, `SELECT merchant_key, alias FROM finance_merchant_aliases WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := learnedAliases{}
	for rows.Next() {
		var k, a string
		if err := rows.Scan(&k, &a); err != nil {
			return nil, err
		}
		out[k] = append(out[k], a)
	}
	return out, rows.Err()
}

// learnAliases records, for a manual match, the names of the picked bookings that the matcher
// would not have recognised as the merchant, so the next receipt of that merchant matches by
// itself. Always private: the merchant comes from the caller's receipt.
func learnAliases(ctx context.Context, tx pgx.Tx, sc scope.Scope, merchant string, total decimal.Decimal, picked []matchTx) error {
	key := merchantGroupKey(merchant)
	if key == "" {
		return nil
	}
	d := matchDoc{Merchant: merchant, Total: total}
	for _, t := range picked {
		if sim, _ := txSimWith(d, t, nil); sim >= strongMerch {
			continue
		}
		name := aliasName(t.Name)
		if name == "" {
			name = aliasName(t.Merchant)
		}
		if name == "" || name == key {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO finance_merchant_aliases (owner_id, household_id, merchant_key, alias)
			VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, merchant_key, alias) DO NOTHING`,
			sc.UserID, sc.HouseholdID, truncate(key, 200), truncate(name, 200)); err != nil {
			return err
		}
	}
	return nil
}
