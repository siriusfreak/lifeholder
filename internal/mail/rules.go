package mail

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// ruleInput is what the deterministic stage looks at: headers and Gmail labels, plus the text
// for a keyword check. No LLM, no network.
type ruleInput struct {
	FromAddr        string
	Subject         string
	Body            string
	Labels          []string
	ListUnsubscribe bool
	// SenderVerified is DMARC pass for the From domain; a known sender is final only then.
	SenderVerified bool
}

// ruleResult is the deterministic verdict. Final means the LLM is not needed (and not paid);
// otherwise Kind is a hint passed on and Merchant names a known sender.
type ruleResult struct {
	Kind     Kind
	Final    bool
	Merchant string
}

type knownSender struct {
	domain   string
	kind     Kind
	final    bool
	merchant string
}

// The mail module's catalogues (ADR 0004 §3). The deterministic readers (the rule stage below,
// subscription, payable and application signals) read wordlists and known senders that a country
// pack contributes in packs/<id>/data/mail; the forwarded-header and month-name data belong to
// languages and come with the core (data/lang/<tag>/mail, forward.go).
//
//   - mail.senders: known sender domains (key = the domain) with the kind of their mail, whether a
//     verified sender's mail needs no LLM (final) and the merchant they name. Carriers need the LLM
//     for tracking numbers and status; banks and the payroll portal do not (their mail is a
//     notification, the data comes from the bank and payroll modules), but only when the sender is
//     verified: a forged From of a bank is merely a hint and goes to the LLM like any other mail.
//   - mail.freemail: free mail providers (key = the domain): a message from one of them without
//     List-Unsubscribe is a person writing. The core knows the international ones; packs and
//     languages add theirs.
//   - mail.patterns: the readers' regular expressions, by key (mailPatterns lists them with the
//     capturing groups each reader expects). A pattern may name another as {{key}}, which is
//     replaced by the other's text, so a shared fragment (the words that lead a payment deadline)
//     is written once.
//
// The readers take no household, so they read the catalogues of the installation's pack, bound
// at the start by UseCatalogs (one country per installation, owner decision 2); per-household
// selection (ADR 0004 §4 stage C1) moves the binding behind the household's pack. Unbound, or for
// an installation without a pack, the readers run on the country-neutral defaults: the core's
// freemail providers, no known senders, and no pattern matches (the LLM classifies alone, and no
// signal is read deterministically).
var (
	sendersKind = catalog.Kind[sendersFile, *sendersFile]{ID: "mail.senders", Schema: 1, UniqueKeys: true,
		Check: checkSenders}
	freemailKind = catalog.Kind[freemailFile, *freemailFile]{ID: "mail.freemail", Schema: 1, UniqueKeys: true}
	patternsKind = catalog.Kind[patternsFile, *patternsFile]{ID: "mail.patterns", Schema: 1, UniqueKeys: true,
		Check: checkPatterns}
)

func init() {
	catalog.Declare(sendersKind)
	catalog.Declare(freemailKind)
	catalog.Declare(patternsKind)
}

// senderEntry is one known sender (mail.senders); its key is the domain, matched with its
// subdomains.
type senderEntry struct {
	catalog.Entry `yaml:",inline"`
	Kind          Kind   `yaml:"kind"`
	Final         bool   `yaml:"final,omitempty"`
	Merchant      string `yaml:"merchant"`
}

type sendersFile = catalog.File[senderEntry, *senderEntry]

// freemailFile lists free mail domains as keys (mail.freemail).
type freemailFile = catalog.File[catalog.Entry, *catalog.Entry]

// patternEntry is one named pattern of the readers (mail.patterns).
type patternEntry struct {
	catalog.Entry `yaml:",inline"`
	Pattern       string `yaml:"pattern"`
}

type patternsFile = catalog.File[patternEntry, *patternEntry]

// senderKinds are the kinds a known sender's mail may have.
var senderKinds = []Kind{KindShipping, KindReceipt, KindBank, KindPayslipNotice, KindInvoice, KindOrder, KindNewsletter}

func checkSenders(f *sendersFile) error {
	var errs []error
	for _, e := range f.Entries {
		if !slices.Contains(senderKinds, e.Kind) {
			errs = append(errs, fmt.Errorf("entry %q: kind %q is not one of %v", e.Key, e.Kind, senderKinds))
		}
		if strings.TrimSpace(e.Merchant) == "" {
			errs = append(errs, fmt.Errorf("entry %q: merchant is empty", e.Key))
		}
	}
	return errors.Join(errs...)
}

func checkPatterns(f *patternsFile) error {
	var errs []error
	for _, e := range f.Entries {
		if _, known := mailPatterns[e.Key]; !known {
			errs = append(errs, fmt.Errorf("entry %q: no reader uses this pattern (known: %s)", e.Key, strings.Join(patternKeys(), ", ")))
		}
		if strings.TrimSpace(e.Pattern) == "" {
			errs = append(errs, fmt.Errorf("entry %q: pattern is empty", e.Key))
		}
	}
	return errors.Join(errs...)
}

// Pattern keys of mail.patterns and the capturing groups each reader reads (-1: a pattern only
// matched, a fragment other patterns name, or SQL: its groups are not counted).
const (
	patDealWords = "rules.deal_words"

	patSubscriptionWords = "subscriptions.sql_words"
	patSignalPrefix      = "subscriptions.signal." // + the signal kind
	patTrialEnding       = "subscriptions.trial_ending"
	patTrialPromo        = "subscriptions.trial_promo"
	patSigAmount         = "subscriptions.amount"
	patSigNewPrice       = "subscriptions.new_price"
	patSigDayMonth       = "subscriptions.date_day_month"
	patSigMonthDay       = "subscriptions.date_month_day"

	patDueLead       = "payables.due_lead"
	patDueAfter      = "payables.due_after"
	patDueDMY        = "payables.due_dmy"
	patDueISO        = "payables.due_iso"
	patDueDebit      = "payables.due_debit"
	patDueNameDMY    = "payables.due_name_dmy"
	patDueNameMDY    = "payables.due_name_mdy"
	patDueNameTrail  = "payables.due_name_trail"
	patDueDaysBefore = "payables.due_days_before"
	patDueDaysAfter  = "payables.due_days_after"
	patDueNow        = "payables.due_now"
	patDueNotPayment = "payables.not_payment"
	patHintPrefix    = "payables.hint." // + the payment hint
	patPayContext    = "payables.payment_context"
	patAdvertContext = "payables.advert_context"
	patCardLast4     = "payables.card_last4"
	patPaidStated    = "payables.paid_stated"
	patNotPaid       = "payables.not_paid"

	patApplicationWords = "applications.sql_words"
	patAppSent          = "applications.sent"
	patAppInterview     = "applications.interview"
	patAppNoise         = "applications.noise"
	patAppHousing       = "applications.housing"
	patHousingDomain    = "applications.housing_domain"
	patAppReply         = "applications.reply"
)

// signalKinds are the subscription signals in the order ReadSignal tries them: a cancellation
// that mentions the price is still a cancellation.
var signalKinds = []string{port.SignalCancellation, port.SignalPriceChange, port.SignalTrialEnd, port.SignalRenewal,
	port.SignalConfirmation}

// hintKinds are the payment hints in the order FindPaymentHint tries them: wallets and
// intermediaries first (a PayPal receipt also says «Kreditkarte» when PayPal charged a card), then
// direct debit, card, transfer and cash.
var hintKinds = []string{port.HintPayPal, port.HintKlarna, port.HintAmazonPay, port.HintApplePay, port.HintGooglePay,
	port.HintDebit, port.HintCard, port.HintTransfer, port.HintCash}

var mailPatterns = func() map[string]int {
	m := map[string]int{
		patDealWords:         -1,
		patSubscriptionWords: -1, patTrialEnding: -1, patTrialPromo: -1, patSigAmount: 2, patSigNewPrice: 2,
		patSigDayMonth: 3, patSigMonthDay: 3,
		patDueLead: -1, patDueAfter: -1, patDueDMY: 3, patDueISO: 3, patDueDebit: 3, patDueNameDMY: 3, patDueNameMDY: 3,
		patDueNameTrail: 3, patDueDaysBefore: 1, patDueDaysAfter: 1, patDueNow: -1, patDueNotPayment: -1,
		patPayContext: -1, patAdvertContext: -1, patCardLast4: 1, patPaidStated: -1, patNotPaid: -1,
		patApplicationWords: -1, patAppSent: -1, patAppInterview: -1, patAppNoise: -1, patAppHousing: -1,
		patHousingDomain: -1, patAppReply: -1,
	}
	for _, k := range signalKinds {
		m[patSignalPrefix+k] = -1
	}
	for _, k := range hintKinds {
		m[patHintPrefix+k] = -1
	}
	return m
}()

func patternKeys() []string {
	out := make([]string, 0, len(mailPatterns))
	for k := range mailPatterns {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// never is the pattern of a reader whose words no catalogue gives: it matches nothing, not even
// an empty text.
const never = `[^\x00-\x{10FFFF}]`

// lexicon is what the readers match with: one pack's mail catalogues, compiled, or the neutral
// defaults.
type lexicon struct {
	senders  []knownSender
	freemail map[string]bool
	re       map[string]*regexp.Regexp
	// sql are the SQL pre-filters (Postgres regular expressions); "" when the pack gives none,
	// and the scan then reads nothing.
	sql map[string]string
}

// pattern is the compiled pattern key, or one that never matches.
func (l *lexicon) pattern(key string) *regexp.Regexp {
	if re, ok := l.re[key]; ok {
		return re
	}
	return neverRe
}

var neverRe = regexp.MustCompile(never)

// coreFreemail are the international free mail providers every installation knows.
var coreFreemail = []string{"gmail.com", "googlemail.com", "yahoo.com", "outlook.com", "hotmail.com", "icloud.com",
	"me.com", "proton.me", "protonmail.com"}

// neutralLexicon is the country-neutral default: the core's and the languages' freemail
// providers, nothing else.
var neutralLexicon = mustLexicon(nil)

func mustLexicon(s *catalog.Set) *lexicon {
	l, err := newLexicon(s)
	if err != nil {
		panic("internal/mail: " + err.Error())
	}
	return l
}

// active is the lexicon UseCatalogs bound; nil is the neutral one.
var active atomic.Pointer[lexicon]

// lex is the readers' lexicon.
func lex() *lexicon {
	if l := active.Load(); l != nil {
		return l
	}
	return neutralLexicon
}

// UseCatalogs binds the mail catalogues of the installation's country pack (its catalogue set; nil
// for an installation without a pack: the country-neutral defaults). The composition root calls it
// once at the start, after the packs are enabled; an error (a pattern that does not compile, a
// reference to a pattern no file gives) stops the start.
func UseCatalogs(s *catalog.Set) error {
	l, err := newLexicon(s)
	if err != nil {
		return err
	}
	active.Store(l)
	return nil
}

// newLexicon compiles the catalogue set's mail catalogues over the core's and the languages' data.
func newLexicon(s *catalog.Set) (*lexicon, error) {
	l := &lexicon{freemail: map[string]bool{}, re: map[string]*regexp.Regexp{}, sql: map[string]string{}}
	for _, d := range coreFreemail {
		l.freemail[d] = true
	}
	for _, d := range langMail.freemail {
		l.freemail[d] = true
	}
	for _, f := range catalog.Docs(s, freemailKind) {
		for _, e := range f.Entries {
			l.freemail[e.Key] = true
		}
	}
	seen := map[string]bool{}
	for _, f := range catalog.Docs(s, sendersKind) {
		for _, e := range f.Entries {
			if seen[e.Key] {
				return nil, fmt.Errorf("mail.senders: %q is in two files", e.Key)
			}
			seen[e.Key] = true
			l.senders = append(l.senders, knownSender{domain: e.Key, kind: e.Kind, final: e.Final, merchant: e.Merchant})
		}
	}
	raw := namedDateFragments()
	for _, f := range catalog.Docs(s, patternsKind) {
		for _, e := range f.Entries {
			if _, dup := raw[e.Key]; dup {
				return nil, fmt.Errorf("mail.patterns: %q is in two files", e.Key)
			}
			raw[e.Key] = e.Pattern
		}
	}
	for key, groups := range mailPatterns {
		if _, ok := raw[key]; !ok {
			continue
		}
		text, err := expand(raw, key, 0)
		if err != nil {
			return nil, fmt.Errorf("mail.patterns: %q: %w", key, err)
		}
		if strings.HasSuffix(key, "sql_words") {
			l.sql[key] = text
		}
		re, err := regexp.Compile(text)
		if err != nil {
			return nil, fmt.Errorf("mail.patterns: %q: %w", key, err)
		}
		if groups >= 0 && re.NumSubexp() != groups {
			return nil, fmt.Errorf("mail.patterns: %q has %d capturing groups, the reader reads %d", key, re.NumSubexp(), groups)
		}
		l.re[key] = re
	}
	return l, nil
}

// refPattern is a reference to another pattern inside a pattern: {{key}}.
var refPattern = regexp.MustCompile(`\{\{([a-z0-9_.-]+)\}\}`)

// expand returns pattern key of raw with its references replaced, recursively (at most four
// levels deep: a cycle is an error).
func expand(raw map[string]string, key string, depth int) (string, error) {
	if depth > 4 {
		return "", errors.New("references nest too deep (a cycle?)")
	}
	text, ok := raw[key]
	if !ok {
		return "", fmt.Errorf("references %q, which no file gives", key)
	}
	var err error
	out := refPattern.ReplaceAllStringFunc(text, func(m string) string {
		sub, e := expand(raw, refPattern.FindStringSubmatch(m)[1], depth+1)
		if e != nil && err == nil {
			err = e
		}
		return sub
	})
	return out, err
}

// classifyByRules is the cheap first stage (§5.1): Gmail categories, List-Unsubscribe and
// known senders. When it is not final, the LLM decides.
func classifyByRules(in ruleInput) ruleResult {
	l := lex()
	domain := ""
	if _, d, ok := strings.Cut(in.FromAddr, "@"); ok {
		domain = strings.ToLower(d)
	}
	for _, k := range l.senders {
		if domain == k.domain || strings.HasSuffix(domain, "."+k.domain) {
			return ruleResult{Kind: k.kind, Final: k.final && in.SenderVerified, Merchant: k.merchant}
		}
	}
	if slices.Contains(in.Labels, "CATEGORY_SOCIAL") || slices.Contains(in.Labels, "CATEGORY_FORUMS") {
		return ruleResult{Kind: KindNewsletter, Final: true}
	}
	if !in.ListUnsubscribe && l.freemail[domain] {
		return ruleResult{Kind: KindPersonal, Final: true}
	}
	if in.ListUnsubscribe && slices.Contains(in.Labels, "CATEGORY_PROMOTIONS") {
		deal, known := l.re[patDealWords]
		if !known {
			return ruleResult{Kind: KindOffer} // no deal words to tell a newsletter: the LLM decides
		}
		if !deal.MatchString(in.Subject) && !deal.MatchString(firstRunes(in.Body, 4000)) {
			return ruleResult{Kind: KindNewsletter, Final: true}
		}
		return ruleResult{Kind: KindOffer}
	}
	return ruleResult{}
}

func firstRunes(s string, n int) string { return truncateRunes(s, n) }
