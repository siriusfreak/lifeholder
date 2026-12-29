package agenttools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// Masking classes of an MCP token (mcp_tokens.mask, AGENT-FIRST §3.5): the identifiers the LLM
// redaction finds (llm.Class values), and three of the result's shape.
const (
	// MaskAmount hides money fields (amount, total, balance, price, ... and *_amount, *_eur).
	MaskAmount = "amount"
	// MaskMemberName hides the other household members' names wherever they appear.
	MaskMemberName = "member_name"
	// MaskDocumentText hides free text the envelope marks as read from a scan.
	MaskDocumentText = "document_text"
)

// MaskClasses are every class a token can mask, in the order the app shows them.
var MaskClasses = []string{string(llm.ClassIBAN), string(llm.ClassCard), string(llm.ClassSocialSecurity), string(llm.ClassTaxID),
	string(llm.ClassIDDocument), string(llm.ClassPhone), MaskAmount, MaskMemberName, MaskDocumentText}

// DefaultMask is what a new token masks unless its owner chooses otherwise: the identifiers no
// agent needs to read (a plan names records by id, never by a masked value).
var DefaultMask = []string{string(llm.ClassIBAN), string(llm.ClassCard), string(llm.ClassSocialSecurity), string(llm.ClassTaxID),
	string(llm.ClassIDDocument)}

// CanonicalMask is in sorted in MaskClasses' order, unknown classes dropped; ok is false when in had
// an unknown one.
func CanonicalMask(in []string) (out []string, ok bool) {
	out = []string{}
	for _, c := range MaskClasses {
		if slices.Contains(in, c) {
			out = append(out, c)
		}
	}
	for _, c := range in {
		if !slices.Contains(MaskClasses, c) {
			return out, false
		}
	}
	return out, true
}

// Masking is what one call's result is masked with: the token's classes and, for MaskMemberName,
// the names to hide; for MaskAmount, the tool's money fields (MoneyPaths of its output schema).
type Masking struct {
	Classes []string
	Members []string
	Money   []string
}

// Active reports whether anything is masked.
func (m Masking) Active() bool { return len(m.Classes) > 0 }

func (m Masking) has(c string) bool { return slices.Contains(m.Classes, c) }

// Placeholders of the shape classes.
const (
	amountMask = "‹amount›"
	memberMask = "‹member›"
)

// amountKey is the name net for results without a typed schema (apply_changes' action results,
// plan previews): money by name. Typed outputs are covered by Masking.Money.
var amountKey = regexp.MustCompile(`^(amount|total|sum|balance|price|value|gross|net|paid|due_amount|cost|fee|limit|budget|refund|payout|` +
	`spent|soli|church_tax|income_tax|lohnsteuer|withheld|saving)(_[a-z0-9]+)?$|_(amount|total|sum|balance|price|eur|usd|cost|fee|tax)$`)

// MaskResult hides in out (a sealed tool result) what m names and returns the result as plain JSON
// values and the count per class of what it hid. The envelope itself is left as it is; a field the
// envelope marks as scan text is hidden whole (document_text). Ids, dates, enum values and the
// keys are never touched, so a plan still names its records.
func MaskResult(out map[string]any, env Envelope, m Masking) (map[string]any, map[string]int) {
	counts := map[string]int{}
	if !m.Active() || out == nil {
		return out, counts
	}
	var generic map[string]any
	if b, err := json.Marshal(out); err != nil || json.Unmarshal(b, &generic) != nil {
		return out, counts
	}
	var ids []llm.Class
	for _, c := range m.Classes {
		if llm.Class(c).Valid() {
			ids = append(ids, llm.Class(c))
		}
	}
	w := maskWalker{m: m, env: env, counts: counts, names: memberPattern(m), money: newMoneyIndex(m.Money)}
	if len(ids) > 0 {
		w.ids = llm.NewMasker(ids...)
	}
	for k, v := range generic {
		if k == EnvelopeKey {
			continue
		}
		generic[k] = w.walk(v, k, k, []string{k}, false)
	}
	if w.ids != nil {
		for c, n := range w.ids.Counts() {
			counts[string(c)] += n
		}
	}
	for k, n := range counts {
		if n == 0 {
			delete(counts, k)
		}
	}
	return generic, counts
}

// MaskError returns a copy of te with its message and hint masked as m says (one masker for
// both, so an identifier gets the same marker in each), and the count per class of what it hid.
// The code and retryable flag are the envelope's and are left as they are.
func MaskError(te *ToolError, m Masking) (*ToolError, map[string]int) {
	counts := map[string]int{}
	if te == nil || !m.Active() {
		return te, counts
	}
	w := maskWalker{m: m, counts: counts, names: memberPattern(m)}
	var ids []llm.Class
	for _, c := range m.Classes {
		if llm.Class(c).Valid() {
			ids = append(ids, llm.Class(c))
		}
	}
	if len(ids) > 0 {
		w.ids = llm.NewMasker(ids...)
	}
	out := *te
	out.Message = w.text(te.Message, "message", "message", false)
	out.Hint = w.text(te.Hint, "hint", "hint", false)
	if w.ids != nil {
		for c, n := range w.ids.Counts() {
			counts[string(c)] += n
		}
	}
	for k, n := range counts {
		if n == 0 {
			delete(counts, k)
		}
	}
	return &out, counts
}

// memberPattern matches the members' names (and first names of three letters or more) as words.
func memberPattern(m Masking) *regexp.Regexp {
	if !m.has(MaskMemberName) {
		return nil
	}
	var alts []string
	for _, n := range m.Members {
		n = strings.TrimSpace(n)
		if utf8.RuneCountInString(n) >= 3 {
			alts = append(alts, regexp.QuoteMeta(n))
		}
		if first, _, ok := strings.Cut(n, " "); ok && utf8.RuneCountInString(first) >= 3 {
			alts = append(alts, regexp.QuoteMeta(first))
		}
	}
	if len(alts) == 0 {
		return nil
	}
	// Longest first, so a full name wins over its first name.
	slices.SortFunc(alts, func(a, b string) int { return len(b) - len(a) })
	return regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(` + strings.Join(alts, "|") + `)([^\p{L}\p{N}]|$)`)
}

type maskWalker struct {
	m      Masking
	env    Envelope
	counts map[string]int
	ids    *llm.Masker
	names  *regexp.Regexp
	money  moneyIndex
}

// walk masks v found under key at path (the envelope's path convention: a.b, [] per element; segs
// is the same path split by key). inMoney: v is (inside) one of the tool's money fields.
func (w maskWalker) walk(v any, key, path string, segs []string, inMoney bool) any {
	inMoney = inMoney || (w.m.has(MaskAmount) && w.money.match(segs))
	switch x := v.(type) {
	case map[string]any:
		// A map of amounts under a money name (budget's spent per envelope) is money throughout.
		inMoney = inMoney || (w.m.has(MaskAmount) && amountKey.MatchString(key) && scalarsOnly(x))
		for k, c := range x {
			x[k] = w.walk(c, k, join(path, k), append(slices.Clip(segs), k), inMoney)
		}
		return x
	case []any:
		el := slices.Clone(segs)
		el[len(el)-1] += "[]"
		for i, c := range x {
			x[i] = w.walk(c, key, path+"[]", el, inMoney)
		}
		return x
	case float64:
		if w.m.has(MaskAmount) && (amountKey.MatchString(key) || inMoney && !currencyKey(key)) {
			w.counts[MaskAmount]++
			return amountMask
		}
		return x
	case string:
		return w.text(x, key, path, inMoney)
	}
	return v
}

func (w maskWalker) text(s, key, path string, inMoney bool) string {
	if s == "" {
		return s
	}
	if w.m.has(MaskDocumentText) && w.env.Untrusted[path].Source == SourceScan {
		w.counts[MaskDocumentText]++
		return "‹document text, " + strconv.Itoa(utf8.RuneCountInString(s)) + " chars›"
	}
	if w.m.has(MaskAmount) && (amountKey.MatchString(key) || inMoney && !currencyKey(key)) && looksNumeric(s) {
		w.counts[MaskAmount]++
		return amountMask
	}
	if w.ids != nil {
		s = w.ids.Text(s)
	}
	if w.names != nil {
		n := 0
		s = w.names.ReplaceAllStringFunc(s, func(match string) string {
			sub := w.names.FindStringSubmatch(match)
			n++
			return sub[1] + memberMask + sub[3]
		})
		w.counts[MaskMemberName] += n
	}
	return s
}

var numericRe = regexp.MustCompile(`^[-+]?[0-9][0-9.,' ]*( ?[A-Z]{3}| ?€)?$`)

func looksNumeric(s string) bool { return numericRe.MatchString(strings.TrimSpace(s)) }

// scalarsOnly reports whether every value of m is a string or a number.
func scalarsOnly(m map[string]any) bool {
	for _, v := range m {
		switch v.(type) {
		case string, float64:
		default:
			return false
		}
	}
	return len(m) > 0
}
