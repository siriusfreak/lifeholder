package finance

// Split a purchase by line items (ARCHITECTURE.md §9.47). One bank payment (a dm, Amazon or IKEA
// charge) becomes parts with their own category, tax tag and optionally the member whose spending a
// part is. The booking stays one payment: the parts sum to its amount exactly and replace its
// category wherever spending is counted — the Money totals (summary.go, splitJoin), budgets, the
// review and its Sankey, the forecast's planned spending and the tax purchase register read them
// through port.Outflow.Parts — so nothing counts twice. The booking itself keeps the largest part's
// category with category_source split: rules, the review queue and the stories run leave it alone,
// a category set by hand replaces the split, and undo restores what the booking had before.
//
// Privacy: parts follow the booking's visibility (both members' totals must agree); item names live
// in finance_tx_split_labels, owned by whoever wrote them and private unless that person shares them
// — so the line items of the owner's private mail reach nobody else (§9.11), and the spouse sees a
// shared booking's split categories only.

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

// SourceSplit: a person split the booking into parts; its category is the largest part's.
const SourceSplit CategorySource = "split"

// Split sources: where the parts' names came from.
const (
	SplitManual   = "manual"
	SplitMail     = SourceMail
	SplitDocument = SourceDocument
)

// Split bounds.
const (
	minSplitParts  = 2
	maxSplitParts  = 60
	maxSplitLabel  = 200
	maxItemIndex   = 999
	splitFallback  = "shopping.other"
	splitMiscOther = "other.misc"
)

// SplitPart is one part of a split booking. Amount is signed like the booking.
type SplitPart struct {
	Category  string
	Amount    decimal.Decimal
	TaxTag    TaxTag
	PersonID  uuid.UUID
	Remainder bool
	// Label, Source, SourceID and ItemIndex only when the caller may see the item name; Labelled
	// says the part has a name at all (perhaps one the caller may not see).
	Label    string
	Labelled bool
	// LabelShared: the visible name is household-visible.
	LabelShared bool
	Source      string
	SourceID    uuid.UUID
	ItemIndex   int // -1: none
}

// SplitSuggestion is a proposed split from one receipt or document the caller sees linked to the
// booking: a part per line with its gross amount, and the remainder.
type SplitSuggestion struct {
	Source   string
	SourceID uuid.UUID
	Merchant string
	Mine     bool
	Parts    []SplitPart
	// ItemsTotal is the gross sum of the lines (positive); Exceeds: more than the booking (an order
	// charged in parts) — no remainder then.
	ItemsTotal decimal.Decimal
	Exceeds    bool
	// NetLines counts e-invoice net lines made gross with their VAT rate.
	NetLines int
}

// TxSplit is a booking's split as the caller sees it, with suggestions.
type TxSplit struct {
	TxID     uuid.UUID
	Currency string
	CanEdit  bool
	Parts    []SplitPart
	ByMe     bool
	// LabelsMine: the caller wrote item names; LabelsShared: those are household-visible;
	// LabelsHidden: parts carry names the caller may not see.
	LabelsMine   bool
	LabelsShared bool
	LabelsHidden bool
	PrevCategory string
	Suggestions  []SplitSuggestion
}

// SplitInput is a split to store.
type SplitInput struct {
	Parts       []SplitPart
	Source      string
	SourceID    uuid.UUID
	ShareLabels bool
}

// normalizeSplit validates the parts against the booking (amount and currency) and returns them
// cleaned: known non-transfer categories, non-zero cent amounts summing to the booking, valid tags
// (empty → the category's default), trimmed labels, at most one remainder.
func normalizeSplit(in SplitInput, amount decimal.Decimal) (SplitInput, error) {
	bad := func(what string) (SplitInput, error) { return SplitInput{}, fmt.Errorf("%w: %s", ErrInvalid, what) }
	if len(in.Parts) < minSplitParts || len(in.Parts) > maxSplitParts {
		return bad("a split has 2 to 60 parts")
	}
	switch in.Source {
	case "", SplitManual:
		in.Source, in.SourceID = SplitManual, uuid.Nil
	case SplitMail, SplitDocument:
		if in.SourceID == uuid.Nil {
			return bad("source id")
		}
	default:
		return bad("source")
	}
	sum := decimal.Zero
	remainders := 0
	out := make([]SplitPart, len(in.Parts))
	for i, p := range in.Parts {
		cat, ok := LookupCategory(p.Category)
		if !ok || Top(cat.Key) == "transfers" {
			return bad(fmt.Sprintf("part %d: category", i+1))
		}
		if p.Amount.IsZero() || !p.Amount.Equal(p.Amount.Round(2)) {
			return bad(fmt.Sprintf("part %d: amount", i+1))
		}
		if p.TaxTag == "" {
			p.TaxTag = DefaultTaxTag(cat.Key)
		} else if !knownTaxTag(p.TaxTag) {
			return bad(fmt.Sprintf("part %d: tax tag", i+1))
		}
		p.Label = strings.Join(strings.Fields(p.Label), " ")
		if len([]rune(p.Label)) > maxSplitLabel {
			return bad(fmt.Sprintf("part %d: label", i+1))
		}
		if p.ItemIndex < -1 || p.ItemIndex > maxItemIndex {
			return bad(fmt.Sprintf("part %d: item", i+1))
		}
		if p.Remainder {
			remainders++
		}
		p.Labelled = p.Label != ""
		sum = sum.Add(p.Amount)
		out[i] = p
	}
	if remainders > 1 {
		return bad("one remainder at most")
	}
	if !sum.Equal(amount) {
		return bad(fmt.Sprintf("the parts sum to %s, the booking is %s", sum.StringFixed(2), amount.StringFixed(2)))
	}
	in.Parts = out
	return in, nil
}

// mainPart is the index of the part whose category the booking shows: the largest absolute amount,
// the first on a tie.
func mainPart(ps []SplitPart) int {
	best := 0
	for i, p := range ps {
		if p.Amount.Abs().GreaterThan(ps[best].Amount.Abs()) {
			best = i
		}
	}
	return best
}

// ---- suggestions from line items ----

var hundred = decimal.NewFromInt(100)

// suggestSplit proposes parts for a payment of amount (negative) from a receipt's lines: e-invoice
// net lines are made gross with their VAT rate (net lines without a rate share what the gross lines
// leave of the total, which carries their VAT), lines without an amount are left to the remainder,
// and the remainder (discounts, deposit, shipping) is a part of its own in the fallback category. A
// cent of VAT rounding goes into the largest line. Categories come from learnt item names, then the
// item keywords, then fallback.
func suggestSplit(amount decimal.Decimal, items []mailport.PayableItem, fallback string, learnt map[string]string) SplitSuggestion {
	var out SplitSuggestion
	total := amount.Neg()
	type line struct {
		desc  string
		index int
		gross decimal.Decimal
		net   *decimal.Decimal // net line without a rate
	}
	var lines []line
	known, unknownNet := decimal.Zero, decimal.Zero
	for i, it := range items {
		desc := strings.Join(strings.Fields(it.Desc), " ")
		if desc == "" || it.Amount == nil || it.Amount.IsZero() || i > maxItemIndex {
			continue
		}
		l := line{desc: desc, index: i, gross: it.Amount.Round(2)}
		if it.Net {
			if it.VATRate != nil && !it.VATRate.IsNegative() && it.VATRate.LessThan(decimal.NewFromInt(30)) {
				l.gross = it.Amount.Mul(hundred.Add(*it.VATRate)).Div(hundred).Round(2)
				out.NetLines++
			} else {
				n := *it.Amount
				l.net = &n
				unknownNet = unknownNet.Add(n)
			}
		}
		if l.net == nil {
			known = known.Add(l.gross)
		}
		lines = append(lines, l)
	}
	if unknownNet.IsPositive() {
		rest := total.Sub(known)
		factor := decimal.NewFromInt(1)
		if rest.GreaterThan(unknownNet) {
			factor = rest.Div(unknownNet)
		}
		for i := range lines {
			if lines[i].net != nil {
				lines[i].gross = lines[i].net.Mul(factor).Round(2)
				known = known.Add(lines[i].gross)
				out.NetLines++
			}
		}
	}
	if len(lines) == 0 {
		return out
	}
	out.ItemsTotal = known
	rem := total.Sub(known)
	// VAT rounding of net lines: up to a cent per line goes into the largest line.
	if out.NetLines > 0 && !rem.IsZero() && rem.Abs().LessThanOrEqual(decimal.New(int64(out.NetLines), -2)) {
		big := 0
		for i := range lines {
			if lines[i].gross.Abs().GreaterThan(lines[big].gross.Abs()) {
				big = i
			}
		}
		lines[big].gross = lines[big].gross.Add(rem)
		rem = decimal.Zero
	}
	if rem.IsNegative() {
		out.Exceeds = true
	}
	for _, l := range lines {
		out.Parts = append(out.Parts, SplitPart{Category: guessItemCategory(l.desc, fallback, learnt), Amount: l.gross.Neg(),
			Label: clipLabel(l.desc), Labelled: true, ItemIndex: l.index})
	}
	if len(out.Parts) > maxSplitParts-1 {
		out.Parts = foldParts(out.Parts, maxSplitParts-1)
	}
	if rem.IsPositive() {
		out.Parts = append(out.Parts, SplitPart{Category: fallback, Amount: rem.Neg(), Remainder: true, ItemIndex: -1})
	}
	for i := range out.Parts {
		out.Parts[i].TaxTag = DefaultTaxTag(out.Parts[i].Category)
	}
	return out
}

// foldParts keeps the first n-1 lines and folds the rest by category, so a long receipt fits.
func foldParts(ps []SplitPart, n int) []SplitPart {
	head := slices.Clone(ps[:n-1])
	byCat := map[string]int{}
	var tail []SplitPart
	for _, p := range ps[n-1:] {
		if i, ok := byCat[p.Category]; ok {
			tail[i].Amount = tail[i].Amount.Add(p.Amount)
			tail[i].Label = clipLabel(tail[i].Label + ", " + p.Label)
			continue
		}
		byCat[p.Category] = len(tail)
		p.ItemIndex = -1
		tail = append(tail, p)
	}
	if len(head)+len(tail) > n { // many categories: one part for the rest
		rest := tail[0]
		for _, p := range tail[1:] {
			rest.Amount = rest.Amount.Add(p.Amount)
		}
		rest.Label = clipLabel(rest.Label)
		tail = []SplitPart{rest}
	}
	return append(head, tail...)
}

func clipLabel(s string) string {
	r := []rune(s)
	if len(r) > maxSplitLabel {
		return strings.TrimSpace(string(r[:maxSplitLabel-1])) + "…"
	}
	return s
}

// splitFallbackCategory is the category of a suggestion's lines no keyword names and of its
// remainder: the booking's own (or what it had before the split), unless that says nothing.
func splitFallbackCategory(current, prev string) string {
	for _, c := range []string{current, prev} {
		if c == "" || Top(c) == "transfers" || Top(c) == "income" || c == splitMiscOther {
			continue
		}
		if _, ok := LookupCategory(c); ok {
			return c
		}
	}
	return splitFallback
}

// itemKey is how a line's name is remembered: lower case, letters only, words joined.
func itemKey(desc string) string {
	words := strings.FieldsFunc(strings.ToLower(desc), func(r rune) bool { return !unicode.IsLetter(r) })
	words = slices.DeleteFunc(words, func(w string) bool { return len([]rune(w)) < 2 })
	if len(words) > 6 {
		words = words[:6]
	}
	return strings.Join(words, " ")
}

// itemKeywords name the categories a line of a mixed purchase most often belongs to (drugstore items
// in a supermarket receipt, a cable or printer paper in an Amazon order). A keyword matches a word
// that is it or ends with it (German compounds: «Hafermilch», «Kinderbuch»).
var itemKeywords = []struct {
	category string
	words    []string
}{
	{"work.equipment", []string{"druckerpapier", "toner", "druckerpatrone", "tintenpatrone", "bürostuhl", "schreibtisch",
		"bürobedarf", "aktenordner", "ordner", "headset", "dockingstation", "webcam"}},
	{"health.pharmacy", []string{"ibuprofen", "paracetamol", "aspirin", "tabletten", "nasenspray", "hustensaft", "pflaster",
		"lutschtabletten", "kapseln", "salbe"}},
	{"groceries.drugstore", []string{"shampoo", "duschgel", "zahnpasta", "zahncreme", "zahnbürste", "deo", "deodorant",
		"seife", "windeln", "toilettenpapier", "klopapier", "taschentücher", "waschmittel", "spülmittel", "rasierer",
		"rasierklingen", "spülung", "bodylotion", "sonnencreme", "wattepads", "tampons", "binden", "feuchttücher"}},
	{"shopping.electronics", []string{"usb", "kabel", "ladegerät", "ladekabel", "adapter", "hdmi", "kopfhörer", "maus",
		"tastatur", "monitor", "ssd", "festplatte", "powerbank", "batterien", "akku", "speicherkarte", "router"}},
	{"education.books", []string{"buch", "taschenbuch", "roman", "kalender", "zeitschrift"}},
	{"shopping.clothing", []string{"shirt", "hose", "jeans", "socken", "jacke", "pullover", "schuhe", "sneaker", "kleid",
		"unterhose", "strumpfhose", "mütze", "handschuhe", "schal"}},
	{"shopping.home", []string{"glühbirne", "leuchtmittel", "lampe", "reiniger", "müllbeutel", "schwamm", "besen",
		"schrauben", "dübel", "bohrer", "werkzeug", "topf", "pfanne", "kerzen", "teelichter", "handtuch", "bettwäsche",
		"aufbewahrung", "kleiderbügel"}},
	{"children.other", []string{"spielzeug", "lego", "puzzle", "kuscheltier", "malbuch", "buntstifte"}},
	{"groceries.supermarket", []string{"milch", "brot", "brötchen", "käse", "butter", "eier", "joghurt", "quark", "nudeln",
		"reis", "kaffee", "tee", "wasser", "saft", "bier", "wein", "äpfel", "bananen", "tomaten", "kartoffeln", "gurke",
		"zwiebeln", "mehl", "zucker", "schokolade", "müsli", "wurst", "schinken", "hähnchen", "lachs", "aufschnitt"}},
}

// guessItemCategory picks a line's category: what the caller chose for that item before, else a
// keyword, else fallback. Deposit and returnable lines keep the fallback.
func guessItemCategory(desc, fallback string, learnt map[string]string) string {
	if c, ok := learnt[itemKey(desc)]; ok {
		if _, known := LookupCategory(c); known {
			return c
		}
	}
	words := strings.FieldsFunc(strings.ToLower(desc), func(r rune) bool { return !unicode.IsLetter(r) })
	for _, w := range words {
		if w == "pfand" || w == "leergut" || strings.HasSuffix(w, "pfand") {
			return fallback
		}
	}
	for _, k := range itemKeywords {
		for _, kw := range k.words {
			for _, w := range words {
				if w == kw || (len([]rune(kw)) >= 4 && strings.HasSuffix(w, kw)) {
					return k.category
				}
			}
		}
	}
	return fallback
}

// sortSuggestions puts the caller's own receipts first, then the ones with the most lines.
func sortSuggestions(ss []SplitSuggestion) {
	slices.SortStableFunc(ss, func(a, b SplitSuggestion) int {
		if a.Mine != b.Mine {
			if a.Mine {
				return -1
			}
			return 1
		}
		return cmp.Compare(len(b.Parts), len(a.Parts))
	})
}
