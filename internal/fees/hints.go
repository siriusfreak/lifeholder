package fees

import (
	"sort"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// hintCode maps an item to the «что сделать» it feeds ("" none).
func hintCode(it Item, accountKind string) string {
	switch it.Kind {
	case KindAccount:
		return HintFreeAccount
	case KindCard:
		return HintCardFee
	case KindFX, KindFXMarkup:
		if accountKind == "wallet" {
			return HintPayPalFX
		}
		return HintFXCard
	case KindATM:
		return HintATM
	case KindPayment:
		return HintPayment
	case KindReturnDebit:
		return HintReturnDebit
	case KindDunning:
		return HintDunning
	case KindBroker:
		return HintBroker
	case KindPriceRise:
		return HintPriceRise
	case KindInstalment:
		return HintPayYearly
	}
	return ""
}

// hintMin is the least a hint's fees must add up to in 12 months to be worth saying (EUR).
var hintMin = map[string]decimal.Decimal{
	HintFreeAccount: decimal.NewFromInt(5), HintCardFee: decimal.NewFromInt(5), HintFXCard: decimal.NewFromInt(3),
	HintPayPalFX: decimal.NewFromInt(2), HintATM: decimal.NewFromInt(3), HintPayment: decimal.NewFromInt(2),
	HintReturnDebit: decimal.NewFromInt(1), HintDunning: decimal.NewFromInt(1), HintBroker: decimal.NewFromInt(10),
	HintPriceRise: decimal.NewFromInt(6), HintPayYearly: decimal.NewFromInt(5),
}

// altCard is an account of the household that pays abroad without (much of) a markup.
type altCard struct {
	Key, Label string
	Shared     bool
}

// hintInput is what buildHints needs besides the items.
type hintInput struct {
	// AccountKinds: account:<id> → accounts.kind.
	AccountKinds map[string]string
	// YearlyExtra: subscription:<id> → what the price rise costs a year from now on (a cancelled
	// subscription costs nothing more).
	YearlyExtra map[string]decimal.Decimal
	// Alternatives: accounts that converted at (near) the ECB rate, best first.
	Alternatives []altCard
}

// buildHints derives the hints from the owner's live items (dismissed ones left out). A hint is
// household when every item behind it is (a shared account's); otherwise private.
func buildHints(items []Item, in hintInput) []Hint {
	type key struct{ code, account string }
	byKey := map[key]*Hint{}
	var order []key
	for _, it := range items {
		if it.Dismissed {
			continue
		}
		code := hintCode(it, in.AccountKinds[it.AccountKey])
		if code == "" {
			continue
		}
		k := key{code, it.AccountKey}
		h, ok := byKey[k]
		if !ok {
			h = &Hint{OwnerID: it.OwnerID, Code: code, AccountKey: it.AccountKey, AccountLabel: it.AccountLabel,
				Visibility: scope.Household}
			byKey[k] = h
			order = append(order, k)
		}
		h.Paid = h.Paid.Add(it.Amount)
		h.Count++
		if it.Visibility != scope.Household {
			h.Visibility = scope.Private
		}
	}
	var out []Hint
	for _, k := range order {
		h := byKey[k]
		if h.Paid.LessThan(hintMin[h.Code]) {
			continue
		}
		h.Saving = h.Paid
		switch h.Code {
		case HintPriceRise:
			extra, ok := in.YearlyExtra[h.AccountKey]
			if !ok || extra.Sign() <= 0 {
				continue // cancelled since: nothing to act on
			}
			h.Saving = extra
		case HintDunning:
			h.Visibility = scope.Private // letters are private (§9.42)
		case HintFXCard:
			for _, a := range in.Alternatives {
				if a.Key == h.AccountKey || (h.Visibility == scope.Household && !a.Shared) {
					continue
				}
				h.AltKey, h.AltLabel = a.Key, a.Label
				break
			}
		}
		out = append(out, *h)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Saving.GreaterThan(out[j].Saving) })
	return out
}

// Hints worth a to-do: the biggest savings of at least taskMin a year, at most taskTop of them.
var taskMin = decimal.NewFromInt(20)

const taskTop = 3

// taskHints picks the hints that get a to-do (hs sorted by saving, dismissed ones skipped).
func taskHints(hs []Hint) map[string]bool {
	out := map[string]bool{}
	for _, h := range hs {
		if len(out) == taskTop {
			break
		}
		if h.Dismissed || h.Saving.LessThan(taskMin) {
			continue
		}
		out[h.Code+"|"+h.AccountKey] = true
	}
	return out
}
