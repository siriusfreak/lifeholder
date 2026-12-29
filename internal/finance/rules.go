package finance

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RuleField is what a user rule matches on.
type RuleField string

// Rule fields. FieldAny matches no text: the rule decides by amount, direction and account.
const (
	FieldMerchant     RuleField = "merchant"
	FieldCounterparty RuleField = "counterparty"
	FieldPurpose      RuleField = "purpose"
	FieldIBAN         RuleField = "iban"
	FieldCreditorID   RuleField = "creditor_id"
	FieldAny          RuleField = "any"
)

// RuleOp is how a rule compares.
type RuleOp string

// Rule operators. OpRegex is a case-insensitive RE2 expression searched in the field.
const (
	OpEquals   RuleOp = "equals"
	OpContains RuleOp = "contains"
	OpRegex    RuleOp = "regex"
)

// RuleStatus of a rule.
type RuleStatus string

// Rule statuses: suggestions come from corrections and do nothing until accepted; a disabled rule
// stays listed and does nothing.
const (
	RuleActive    RuleStatus = "active"
	RuleSuggested RuleStatus = "suggested"
	RuleDismissed RuleStatus = "dismissed"
	RuleDisabled  RuleStatus = "disabled"
)

// RuleDirection narrows a rule to money spent or received.
type RuleDirection string

// Rule directions.
const (
	DirAny    RuleDirection = "any"
	DirDebit  RuleDirection = "debit"
	DirCredit RuleDirection = "credit"
)

// defaultPriority is a new rule's priority (lower runs first).
const defaultPriority = 100

// Rule is a user categorisation rule.
type Rule struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility
	Name        string
	Field       RuleField
	Op          RuleOp
	Value       string
	// AmountMin/AmountMax bound the absolute amount (nil: open).
	AmountMin *decimal.Decimal
	AmountMax *decimal.Decimal
	Direction RuleDirection
	// AccountID limits the rule to one account (nil: any).
	AccountID   *uuid.UUID
	CategoryKey string
	TaxTag      TaxTag
	Status      RuleStatus
	Priority    int
	Hits        int64
	AppliedAt   *time.Time
	CreatedAt   time.Time
	// AccountName is the account's name when the caller sees it.
	AccountName string
}

// candidate is what the deterministic steps of the pipeline look at.
type candidate struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	AccountID        uuid.UUID
	Amount           decimal.Decimal
	Counterparty     string
	CounterpartyIBAN string
	CreditorID       string
	Purpose          string
	BankTxCode       string
	Merchant         Merchant
	HasMerchant      bool
}

// decision is a category the pipeline settled on.
type decision struct {
	Category   string
	Source     CategorySource
	Confidence float64
	RuleID     *uuid.UUID
	Transfer   bool
	TaxTag     TaxTag
	Model      string
}

// confident is the threshold below which a result goes to the review queue.
const confident = 0.75

// gvcPattern finds a three-digit business transaction code in a bank transaction code: "153",
// "NMSC+153+9310" (CAMT Prtry, DK issuer) or the MT940 :86: prefix. Which codes mean what is the
// country pack's (finance/port.BookingRulesKind).
var gvcPattern = regexp.MustCompile(`(?:^|\+)(\d{3})(?:\+|$)`)

func gvc(code string) string {
	if m := gvcPattern.FindStringSubmatch(strings.TrimSpace(code)); m != nil {
		return m[1]
	}
	return ""
}

type keywordRule struct {
	words    []string // any of them, lower case, in counterparty or purpose
	category string
	sign     int // 1 = credits only, -1 = debits only, 0 = both
	conf     float64
}

// codeRule gives a category to bookings with one of its bank transaction codes.
type codeRule struct {
	codes    []string
	category string
	sign     int // as keywordRule's
	conf     float64
	reason   string // HardSalaryCode, HardCashCode, HardFeeCode
}

// keywordRules are the stable wordings the country's banks and public bodies use (the country
// pack's booking rules), in the order they are tried; none without a pack.
func keywordRules() []keywordRule { return installedCatalog().keywordRules }

// signOf is a rule direction as keywordRule.sign.
func signOf(direction string) int {
	switch direction {
	case "debit":
		return -1
	case "credit":
		return 1
	}
	return 0
}

// bookingRulesFrom reads a booking rules file: its code rules, keyword rules and union patterns,
// each in file order. A rule's category must be in the tree.
func bookingRulesFrom(path string, f *catalog.File[finport.BookingRule, *finport.BookingRule],
	knownCategory func(string) bool) (codes []codeRule, words []keywordRule, unions []unionPattern, err error) {
	var errs []error
	for _, r := range f.Entries {
		if !knownCategory(r.Category) {
			errs = append(errs, fmt.Errorf("%s: entry %q: category %q is not in the category tree", path, r.Key, r.Category))
			continue
		}
		sign := signOf(r.Direction)
		switch {
		case len(r.Codes) > 0:
			codes = append(codes, codeRule{codes: slices.Clone(r.Codes), category: r.Category, sign: sign, conf: r.Confidence,
				reason: r.Reason})
		case len(r.Words) > 0:
			words = append(words, keywordRule{words: slices.Clone(r.Words), category: r.Category, sign: sign, conf: r.Confidence})
		case r.Union != nil:
			u, err := unionPatternOf(r.Union, r.Category, sign, r.Confidence)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: entry %q: union: %w", path, r.Key, err))
				continue
			}
			unions = append(unions, u)
		}
	}
	return codes, words, unions, errors.Join(errs...)
}

// Why a hard rule decided (the drawer's «why this category»).
const (
	HardOwnIBAN       = "own_iban"
	HardSalaryCode    = "salary_code"
	HardCashCode      = "cash_code"
	HardFeeCode       = "fee_code"
	HardKeyword       = "keyword"
	HardUnion         = "union"
	HardCardNotLinked = "card_settlement"
)

// ownIBANRule: a booking to or from an IBAN of an account the owner can see is a transfer between
// own accounts. It runs before the person's rules: a rule never makes it spending (only the
// owner's explicit decision on the booking does).
func ownIBANRule(c candidate, ownIBANs map[string]bool) (decision, bool) {
	if iban := NormalizeIBAN(c.CounterpartyIBAN); iban != "" && ownIBANs[iban] {
		return decision{Category: "transfers.internal", Source: SourceHardRule, Confidence: 1, Transfer: true}, true
	}
	return decision{}, false
}

// hardRule is pipeline step 1: own IBANs (internal transfer), the salary/cash/fee transaction
// codes and stable wordings. ownIBANs are the IBANs of every account the owner can see.
func hardRule(c candidate, ownIBANs map[string]bool) (decision, bool) {
	d, _, _, ok := hardRuleWhy(c, ownIBANs)
	return d, ok
}

// hardRuleWhy is hardRule with its reason (Hard*) and, for a keyword, the word that matched.
func hardRuleWhy(c candidate, ownIBANs map[string]bool) (decision, string, string, bool) {
	if d, ok := ownIBANRule(c, ownIBANs); ok {
		return d, HardOwnIBAN, "", true
	}
	return codeOrKeywordRule(c)
}

// codeOrKeywordRule is the hard rule without own IBANs: the bank transaction code, then the
// keyword list (the country pack's booking rules, each in order).
func codeOrKeywordRule(c candidate) (decision, string, string, bool) {
	sign := c.Amount.Sign()
	cat := installedCatalog()
	if code := gvc(c.BankTxCode); code != "" {
		for _, r := range cat.codeRules {
			if (r.sign == 0 || r.sign == sign) && slices.Contains(r.codes, code) {
				return decision{Category: r.category, Source: SourceHardRule, Confidence: r.conf}, r.reason, "", true
			}
		}
	}
	text := " " + strings.ToLower(c.Counterparty+" "+c.Purpose) + " "
	for _, k := range cat.keywordRules {
		if k.sign != 0 && k.sign != sign {
			continue
		}
		for _, w := range k.words {
			if strings.Contains(text, w) {
				return decision{Category: k.category, Source: SourceHardRule, Confidence: k.conf}, HardKeyword,
					strings.TrimSpace(w), true
			}
		}
	}
	return decision{}, "", "", false
}

// regexCache keeps compiled rule expressions (rules are few and change rarely).
var regexCache sync.Map // pattern → *regexp.Regexp (nil: invalid)

// ruleRegexp compiles a rule's expression case-insensitively; nil when it does not compile.
func ruleRegexp(pattern string) *regexp.Regexp {
	if v, ok := regexCache.Load(pattern); ok {
		re, _ := v.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		re = nil
	}
	regexCache.Store(pattern, re)
	return re
}

// matchText reports whether the rule's text condition holds.
func (r Rule) matchText(c candidate) bool {
	var have string
	value := r.Value
	switch r.Field {
	case FieldAny:
		return true
	case FieldMerchant:
		if !c.HasMerchant {
			return false
		}
		have = c.Merchant.Key
		if r.Op != OpRegex {
			value = merchantKey(value)
		}
	case FieldCounterparty:
		have = c.Counterparty
	case FieldPurpose:
		have = c.Purpose
	case FieldIBAN:
		have = NormalizeIBAN(c.CounterpartyIBAN)
		if r.Op != OpRegex {
			value = NormalizeIBAN(value)
		}
	case FieldCreditorID:
		have = strings.TrimSpace(c.CreditorID)
		if r.Op != OpRegex {
			value = strings.TrimSpace(value)
		}
	default:
		return false
	}
	if have == "" || value == "" {
		return false
	}
	switch r.Op {
	case OpEquals:
		return strings.EqualFold(have, value)
	case OpContains:
		return strings.Contains(strings.ToLower(have), strings.ToLower(value))
	case OpRegex:
		re := ruleRegexp(value)
		return re != nil && re.MatchString(have)
	}
	return false
}

// matches reports whether user rule r applies to c: the text condition and every narrowing one.
func (r Rule) matches(c candidate) bool {
	if r.AccountID != nil && *r.AccountID != c.AccountID {
		return false
	}
	switch r.Direction {
	case DirDebit:
		if c.Amount.Sign() >= 0 {
			return false
		}
	case DirCredit:
		if c.Amount.Sign() <= 0 {
			return false
		}
	}
	abs := c.Amount.Abs()
	if r.AmountMin != nil && abs.LessThan(*r.AmountMin) {
		return false
	}
	if r.AmountMax != nil && abs.GreaterThan(*r.AmountMax) {
		return false
	}
	return r.matchText(c)
}

// specificity ranks how narrow a rule is (more conditions first).
func (r Rule) specificity() int {
	n := 0
	if r.AccountID != nil {
		n++
	}
	if r.AmountMin != nil || r.AmountMax != nil {
		n++
	}
	if r.Direction != "" && r.Direction != DirAny {
		n++
	}
	return n
}

// orderRules sorts rules for evaluation: the caller's own before household ones of the spouse,
// then by priority (lower first), then rules with a text condition before text-free ones (an
// account or amount range alone names no counterparty), then more conditions first, exact
// matches before regular expressions before "contains", longer (more specific) values first.
func orderRules(rules []Rule, owner uuid.UUID) []Rule {
	out := slices.Clone(rules)
	opRank := func(r Rule) int {
		switch {
		case r.Field == FieldAny:
			return 3
		case r.Op == OpEquals:
			return 0
		case r.Op == OpRegex:
			return 1
		}
		return 2
	}
	key := func(r Rule) [6]int {
		own, textFree := 1, 0
		if r.OwnerID == owner {
			own = 0
		}
		if r.Field == FieldAny {
			textFree = 1
		}
		return [6]int{own, r.Priority, textFree, -r.specificity(), opRank(r), -len(r.Value)}
	}
	slices.SortStableFunc(out, func(a, b Rule) int {
		ka, kb := key(a), key(b)
		for i := range ka {
			if ka[i] != kb[i] {
				return ka[i] - kb[i]
			}
		}
		return 0
	})
	return out
}

// userRule is pipeline step 3.
func userRule(c candidate, rules []Rule) (decision, bool) {
	for _, r := range rules {
		if r.Status == RuleActive && r.matches(c) {
			id := r.ID
			return decision{Category: r.CategoryKey, Source: SourceUserRule, Confidence: 1, RuleID: &id, TaxTag: r.TaxTag,
				Transfer: Top(r.CategoryKey) == "transfers"}, true
		}
	}
	return decision{}, false
}

// learnedMerchant is a finance_merchants row: what corrections and the LLM taught about a merchant.
type learnedMerchant struct {
	Category   string
	Source     string
	Confidence float64
}

// merchantRule is the merchant step: learned knowledge first, then the built-in directory.
// guessedTransfer reports whether a category the kNN, LLM or learned-merchant step picks makes the
// booking a transfer: everything under transfers but transfers.people, which stays in spending and
// income until the stories run nets it (it only works on non-transfers).
func guessedTransfer(cat string) bool { return Top(cat) == "transfers" && cat != catP2P }

func merchantRule(c candidate, learned map[string]learnedMerchant) (decision, bool) {
	if !c.HasMerchant {
		return decision{}, false
	}
	if l, ok := learned[c.Merchant.Key]; ok && (l.Source == "user" || !intermediaryKey(c.Merchant.Key)) {
		return decision{Category: l.Category, Source: SourceMerchant, Confidence: l.Confidence,
			Transfer: guessedTransfer(l.Category)}, true
	}
	if cat, ok := directoryCategory(c.Merchant.Key); ok {
		return decision{Category: cat, Source: SourceMerchant, Confidence: 0.9}, true
	}
	return decision{}, false
}

// deterministic runs the steps that need no model: own IBANs, (merchant normalisation already
// done in c), user rules, the other hard rules, merchant knowledge. Results below the threshold do not count.
func deterministic(c candidate, ownIBANs map[string]bool, rules []Rule, learned map[string]learnedMerchant) (decision, bool) {
	return deterministicWithCards(c, ownIBANs, rules, learned, nil)
}

// deterministicWithCards is deterministic with the settlement of a credit card that is not
// connected (cardSettlementRule) named after the hard rules (own IBANs) and the user's rules.
func deterministicWithCards(c candidate, ownIBANs map[string]bool, rules []Rule, learned map[string]learnedMerchant,
	connected map[string]bool) (decision, bool) {
	if d, ok := ownIBANRule(c, ownIBANs); ok {
		return d, true
	}
	// The person's rules beat the built-in codes and keywords (but not their own IBANs).
	if d, ok := userRule(c, rules); ok {
		return d, true
	}
	if d, _, _, ok := codeOrKeywordRule(c); ok && d.Confidence >= confident {
		return d, true
	}
	// Union fees go by the creditor's name: after the person's rules, which may correct them.
	if d, ok := unionRule(c); ok {
		return d, true
	}
	if connected != nil {
		if d, ok := cardSettlementRule(c, connected); ok {
			return d, true
		}
	}
	if d, ok := merchantRule(c, learned); ok && d.Confidence >= confident {
		return d, true
	}
	return decision{}, false
}

// cardSettlementRule names the settlement debit of a credit card whose account is neither
// connected nor imported: the purchases behind it are unknown, so it stays spending, as «credit
// card (not connected)». With the card's account present the pairing makes it a transfer.
func cardSettlementRule(c candidate, connected map[string]bool) (decision, bool) {
	if c.Amount.Sign() >= 0 {
		return decision{}, false
	}
	in, ok := institutionOf(c.Counterparty + " " + c.Purpose)
	if !ok || !in.card || connected[in.key] {
		return decision{}, false
	}
	return decision{Category: "other.credit_card", Source: SourceHardRule, Confidence: 0.9}, true
}
