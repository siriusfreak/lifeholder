package tax

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"

	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"

	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

// Deterministic classification of purchase lines (spec §3.1): pure and table-driven. Order is
// first match wins: the owner's merchant preference, the finance tax tag, the merchant table, the
// keyword layer (item-level merchants only). Whatever stays unclassified goes to the LLM queue.

// classVersion is the version of the classification (rules + LLM prompt). Bumping it makes the
// classify job re-classify every machine-classified line that is still undecided.
const classVersion = purport.ClassVersion

// Classifier ids of the deterministic layer.
const (
	classifierPref         = "pref"
	classifierUser         = "user"
	ruleTag                = "rule:tax_tag"
	ruleUnion              = "rule:union"
	ruleMerchant           = "rule:merchant"
	ruleKeyword            = "rule:keyword"
	ruleVoucher            = "rule:voucher"
	ruleDifference         = "rule:difference"
	ruleSubscriptionPath   = "rule:subscription_path"
	ruleSubscription       = "rule:subscription"
	ruleLLMFailed          = "rule:llm_failed"
	ruleTelecom            = "rule:telecom"
	constraintWK           = "wk"
	differenceLineNo       = 999
	differenceDescription  = "Versand/Rabatt/Differenz"
	maxItemLines           = 998
	maxDescriptionRunes    = 300
	maxMerchantNormRunes   = 80
	maxMerchantRunes       = 200
	unknownMerchantNorm    = "unknown"
	subcategoryUnspecified = ""
)

// ruleInput is what the deterministic layer sees of one line.
type ruleInput struct {
	Pref    *PurchasePref
	TaxTags []string // finance tax tags of the purchase's payment bookings
	// Union: a payment booking finance categorised work.union or whose creditor is a known union
	// (rules_union.go): the fee is wk.gewerkschaft without asking the LLM (what R064 read from the
	// bookings before the register).
	Union        bool
	MerchantNorm string
	Desc         string
	// LineNo 999 is the difference line (shipping, discount, rounding).
	LineNo int
	// InSubscription: a member is a charge of a subscription marked for Werbungskosten (§6.4).
	InSubscription bool
	// FinCategories are finance's categories of the line's payment bookings (the split part's for
	// a split booking): a phone or internet bill (housing.internet) is telekommunikation_20.
	FinCategories []string
}

// The Werbungskosten purchase classes with a rule of their own (purchase_calc.go): mixed tax
// advice costs (BMF 21.12.2007) and phone/internet at the flat 20 % (R 9.1 Abs. 5 LStR). Both are
// subcategories of wk.other (Kz 380). subTaxAdviceLegacy is the earlier name of steuerberatung,
// still on lines classified before it.
const (
	subSteuerberatung  = "steuerberatung"
	subTaxAdviceLegacy = "tax_advice"
	subTelecom         = "telekommunikation_20"
)

// isSteuerberatung reports the tax advice class (either spelling).
func isSteuerberatung(sub string) bool { return sub == subSteuerberatung || sub == subTaxAdviceLegacy }

// telecomBooking reports a payment finance filed as phone or internet.
func (in ruleInput) telecomBooking() bool {
	for _, c := range in.FinCategories {
		if categoryIn(c, telecomFinanceCategories) {
			return true
		}
	}
	return false
}

// ruleResult is the deterministic verdict. Final results are stored as the line's class; a
// non-final one leaves the line for the LLM with Hint/Constraint as extra context.
type ruleResult struct {
	Class      LineClass
	Final      bool
	Hint       string // subcategory hint for the LLM
	Constraint string // "wk": the LLM must pick a wk.* category
	Note       string // UI note code (subscription_path)
	WorkShare  *decimal.Decimal
}

func conf(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func final(cat LineCategory, sub, confidence, classifier string) ruleResult {
	return ruleResult{Class: LineClass{Category: cat, Subcategory: sub, Confidence: conf(confidence),
		Classifier: classifier, Version: classVersion}, Final: true}
}

// merchantRule is one row of the merchant table. ItemLevel rows send each line through the keyword
// layer and the LLM; LLMIf names description words that send an otherwise final row to the LLM.
type merchantRule struct {
	Pattern    *regexp.Regexp
	Category   LineCategory
	Sub        string
	Confidence string
	Final      bool
	ItemLevel  bool
	LLMIf      *regexp.Regexp
	LLMHint    string // the hint when LLMIf sends a line to the LLM ("" = Sub)
	Classifier string
	Note       string
}

// tokens anchors alternatives to whole merchant_norm tokens (separators . _ -): bare "dm" or "ns"
// must never match inside "admiral" or "transfer".
func tokens(alts string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[._-])(?:` + alts + `)(?:[._-]|$)`)
}

// telecomProviders are phone and internet providers (merchant_norm tokens).
var telecomProviders = tokens(`telekom|telekom-deutschland|t-mobile|vodafone|o2|telefonica|1und1|1-und-1|1-1-telecom|1-1-internet|` +
	`1-1-versatel|congstar|freenet|mobilcom|mobilcom-debitel|klarmobil|drillisch|simyo|fraenk|netcologne|m-net|pyur|` +
	`tele-columbus|ewe-tel|deutsche-glasfaser|unitymedia|kabel-deutschland|easybell|sipgate|ay-yildiz|lebara|lycamobile|` +
	`winsim|premiumsim|otelo|netzclub|wilhelm.tel|osnatel|glasfaser-plus`)

// merchantRules is the seed table (spec §3.1 step 3), first match wins.
var merchantRules = []merchantRule{
	// A pharmacy order through a delivery platform ("<Apotheke> via Wolt"): the pharmacy is the
	// seller, so not the platform's groceries row; such orders are mostly non-prescription items,
	// which §33 EStG only covers with a prescription (§64 Abs. 1 Nr. 1 EStDV), hence a low
	// confidence: listed as uncertain for the person, never suggested or accepted in bulk.
	{Pattern: regexp.MustCompile(`(?:^|[._-])(?:apotheke|apotheken|apotheek|pharmacy)(?:[._-].*)?[._-]via[._-]`),
		Category: LineKrankheit, Sub: "medical", Confidence: "0.45", Final: true},
	{Pattern: tokens(`rewe|edeka|lidl|aldi|netto|penny|kaufland|dm|rossmann|too-good-to-go|wolt|lieferando|uber-eats|flink|` +
		`getir|gorillas|picnic`),
		Category: LineNone, Confidence: "0.98", Final: true},
	{Pattern: tokens(`tk-maxx|rundfunk|beitragsservice|ard-zdf`), Category: LineNone, Confidence: "0.98", Final: true},
	{Pattern: tokens(`zalando|about-you|asos|shein|primark|h-m|deichmann`), Category: LineNone, Sub: "clothing",
		Confidence: "0.85", Final: true},
	// Phone and internet contracts: 20 % of the bill, at most 20 € a month (R 9.1 Abs. 5 LStR). A
	// device instalment on the bill is no Telekommunikation: the LLM decides (an Arbeitsmittel).
	// A subscription marked for Werbungskosten counts the bill already (R014, in_subscription).
	{Pattern: telecomProviders, Category: LineWKOther, Sub: subTelecom, Confidence: "0.85", Final: true, Classifier: ruleTelecom, Note: "telecom_flat",
		LLMIf:   regexp.MustCompile(`endgeraet|geraeterate|ratenzahlung geraet|smartphone|iphone|galaxy|ipad|tablet|airpods|smartwatch|hardware`),
		LLMHint: "phone"},
	// "Claude" alone is the Claude.ai plan only as the whole merchant (a person may be called so).
	{Pattern: regexp.MustCompile(tokens(`anthropic|claude\.ai|openai|github|jetbrains|hetzner|ionos|ovhcloud|`+
		`amazon-web-services|aws|google-cloud|digitalocean`).String() + `|^claude(?:[._-](?:ai|pro|max|team))?$`),
		Category: LineArbeitsmittel, Sub: "software_cloud", Confidence: "0.8", Final: true},
	{Pattern: tokens(`uber|bolt|freenow|booking\.com|airbnb`), Category: LineNone, Confidence: "0.9", Final: true},
	// Train and coach tickets: mostly private; a business trip is the LLM's (or the person's) call.
	{Pattern: tokens(`deutsche-bahn|db-vertrieb|ns-international|nederlandse-spoorwegen|flix|flixbus|flixtrain|flix-se`),
		Category: LineNone, Confidence: "0.6", Final: true,
		LLMIf: regexp.MustCompile(`dienstreise|bahncard business`)},
	{Pattern: tokens(`temu|wish`), Category: LineNone, Confidence: "0.7", Final: false},
	{Pattern: tokens(`spotify|netflix|disney|itunes|apple-services|steam|playstation|nintendo|dazn|audible|patreon|` +
		`patreon-membership|youtubepremium|youtube-premium|fitx`),
		Category: LineNone, Confidence: "0.9", Final: true},
	{Pattern: tokens(`oreilly|o-reilly|springer|haufe|beck-shop|thalia|hugendubel`), Category: LineArbeitsmittel, Sub: "literature",
		Confidence: "0.6", Final: true},
	{Pattern: tokens(`udemy|coursera|linkedin-learning|goethe|vhs`), Category: LineFortbildung, Sub: "course",
		Confidence: "0.7", Final: true},
	{Pattern: tokens(`apotheke|docmorris|shop-apotheke|medpex`), Category: LineKrankheit, Sub: "medical",
		Confidence: "0.8", Final: true},
	// Tax software, Steuerberater and Lohnsteuerhilfeverein: mixed tax advice costs (BMF 21.12.2007),
	// up to 100 € a year in full, above that 50 % by default (purchase_calc.go).
	{Pattern: tokens(`lohnsteuerhilfe|lohnsteuerhilfeverein|lohnsteuerhilfe-verein|vlh|wiso|wiso-steuer|smartsteuer|taxfix|` +
		`buhl|buhl-data|steuerbot|wundertax|zasta|taxman|steuersparerklaerung|steuertipps|steuerberater|` +
		`steuerberaterin|steuerberatung|steuerberatungsgesellschaft|steuerkanzlei|steuerbuero`),
		Category: LineWKOther, Sub: subSteuerberatung, Confidence: "0.9", Final: true},
	{Pattern: tokens(`amazon|apple|mediamarkt|saturn|cyberport|notebooksbilliger|thomann|ikea|otto`),
		ItemLevel: true},
}

// keywordHints never make a category on their own (accessories share the words): they hand the
// LLM a subcategory hint.
var keywordHints = []struct {
	re         *regexp.Regexp
	hint       string
	constraint LineCategory
}{
	{re: regexp.MustCompile(`montageservice|aufbauservice|installationsservice|anschlussservice`), hint: "service_labour",
		constraint: LineHandwerker},
	{re: regexp.MustCompile(`laptop|notebook|macbook|thinkpad`), hint: "computer"},
	{re: regexp.MustCompile(`monitor|bildschirm|tastatur|keyboard|maus\b|mouse|headset|webcam|docking`), hint: "peripheral"},
	{re: regexp.MustCompile(`burostuhl|buerostuhl|office chair|schreibtisch|standing desk`), hint: "furniture"},
	{re: regexp.MustCompile(`iphone|smartphone|galaxy s`), hint: "phone"},
	{re: regexp.MustCompile(`wiso steuer|steuer-?sparerklaerung|steuersoftware|steuer software|taxman|smartsteuer|steuererklaerung 20`),
		hint: subSteuerberatung},
}

// Final negative keywords: food and vouchers are never deductible.
var (
	voucherWords = regexp.MustCompile(`gutschein|geschenkkarte|gift ?card|guthaben aufladen`)
	groceryWords = regexp.MustCompile(`lebensmittel|\bbio |\bmilch|\bbrot\b|kaffee`)
)

// classifyDeterministic runs the layers over one line.
func classifyDeterministic(in ruleInput) ruleResult {
	desc := normText(in.Desc)
	if in.LineNo == differenceLineNo {
		return final(LineNone, "none", "1", ruleDifference)
	}
	// A bill of a subscription marked for Werbungskosten counts there (R014), even from a merchant
	// the person once accepted in bulk: before the preference, or the bill would count twice.
	if in.InSubscription {
		r := final(LineNone, "none", "1", ruleSubscription)
		r.Note = "in_subscription"
		return r
	}
	if in.Pref != nil {
		switch in.Pref.Action {
		case "ignore":
			return final(LineNone, "none", "1", classifierPref)
		case "classify":
			// A remembered merchant decides its lines, but never makes a voucher or groceries
			// deductible ("accept all from Amazon" is about the Amazon laptop, not the coffee).
			if in.Pref.Category.Valid() && in.Pref.Category != LineUnclassified &&
				!voucherWords.MatchString(desc) && !groceryWords.MatchString(desc) {
				r := final(in.Pref.Category, in.Pref.Subcategory, "1", classifierPref)
				r.WorkShare = in.Pref.WorkShare
				return r
			}
		}
	}
	if voucherWords.MatchString(desc) {
		return final(LineNone, "voucher", "0.95", ruleVoucher)
	}
	if in.Union { // before the tags: a werbungskosten tag only constrains the LLM
		return final(LineGewerkschaft, "union", "0.9", ruleUnion)
	}
	if r, ok := tagRule(in.TaxTags); ok {
		// A phone or internet bill tagged werbungskosten is the flat telecom class, not a question.
		if r.Constraint == constraintWK && in.telecomBooking() && !isItemLevelMerchant(in.MerchantNorm) {
			return telecomResult()
		}
		return r
	}
	for _, m := range merchantRules {
		if !m.Pattern.MatchString(in.MerchantNorm) {
			continue
		}
		if m.ItemLevel {
			return keywordLayer(desc)
		}
		if m.LLMIf != nil && m.LLMIf.MatchString(desc) {
			return ruleResult{Hint: firstNonEmpty(m.LLMHint, m.Sub)}
		}
		if !m.Final {
			return ruleResult{Hint: m.Sub}
		}
		classifier := m.Classifier
		if classifier == "" {
			classifier = ruleMerchant
		}
		sub := m.Sub
		if sub == "" {
			sub = "none"
		}
		r := final(m.Category, sub, m.Confidence, classifier)
		r.Note = m.Note
		return r
	}
	// A bill finance files as phone or internet from a provider the table does not know.
	if in.telecomBooking() {
		return telecomResult()
	}
	return ruleResult{}
}

// differenceClass is the class of a purchase's positive difference line (999) when every item
// line of the purchase is phone/internet (telekommunikation_20) or tax advice (steuerberatung):
// the difference of such a bill is its VAT on net item prices, a service fee or rounding, so it
// belongs to the bill — R 9.1 Abs. 5 LStR takes 20 % of the Rechnungsbetrag (gross), not of the
// net items. Other purchases keep the difference as «none» (shipping of a mixed order cannot be
// assigned, and an Arbeitsmittel's VAT belongs to its acquisition cost, not to a line of its own).
func differenceClass(items []LineClass, amount *decimal.Decimal) (LineClass, bool) {
	if amount == nil || !amount.IsPositive() || len(items) == 0 {
		return LineClass{}, false
	}
	sub := items[0].Subcategory
	if isSteuerberatung(sub) {
		sub = subSteuerberatung
	}
	for _, c := range items {
		s := c.Subcategory
		if isSteuerberatung(s) {
			s = subSteuerberatung
		}
		if c.Category != LineWKOther || s != sub || (s != subTelecom && s != subSteuerberatung) {
			return LineClass{}, false
		}
	}
	return LineClass{Category: LineWKOther, Subcategory: sub, Confidence: conf("0.8"), Classifier: ruleDifference,
		Version: classVersion}, true
}

// telecomResult is the flat telecom class of a phone or internet bill.
func telecomResult() ruleResult {
	r := final(LineWKOther, subTelecom, "0.8", ruleTelecom)
	r.Note = "telecom_flat"
	return r
}

// tagRule maps a finance tax tag on a payment booking.
func tagRule(tags []string) (ruleResult, bool) {
	for _, t := range tags {
		switch t {
		case "spende":
			return final(LineSpende, "donation", "0.9", ruleTag), true
		case "handwerker_35a":
			return final(LineHandwerker, "service_labour", "0.8", ruleTag), true
		case "haushaltsnah_35a":
			return final(LineHaushaltsnah, "cleaning", "0.8", ruleTag), true
		case "krankheitskosten":
			return final(LineKrankheit, "medical", "0.8", ruleTag), true
		case "werbungskosten":
			return ruleResult{Constraint: constraintWK}, true
		}
	}
	return ruleResult{}, false
}

// keywordLayer handles item-level merchants: negatives are final, positives are only hints.
func keywordLayer(desc string) ruleResult {
	if groceryWords.MatchString(desc) {
		return final(LineNone, "none", "0.9", ruleKeyword)
	}
	for _, k := range keywordHints {
		if k.re.MatchString(desc) {
			return ruleResult{Hint: k.hint}
		}
	}
	return ruleResult{}
}

// isItemLevelMerchant reports whether the merchant table sends the merchant's lines to the item
// layer (Amazon, IKEA, ...).
func isItemLevelMerchant(merchantNorm string) bool {
	for _, m := range merchantRules {
		if m.Pattern.MatchString(merchantNorm) {
			return m.ItemLevel
		}
	}
	return false
}

// merchantTableCandidate reports whether a bare booking of this merchant may be a purchase (§1.2):
// a table row that is not plainly private.
func merchantTableCandidate(merchantNorm string) bool {
	for _, m := range merchantRules {
		if m.Pattern.MatchString(merchantNorm) {
			return m.ItemLevel || m.Category != LineNone
		}
	}
	return false
}

var germanFold = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "ae", "Ö", "oe", "Ü", "ue", "ß", "ss")

// fold lowercases, spells German umlauts out and strips other diacritics.
func fold(s string) string {
	s = germanFold.Replace(strings.ToLower(s))
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// normText is a description for matching and hashing: folded, single spaces.
func normText(s string) string {
	return strings.Join(strings.Fields(fold(s)), " ")
}

// normMerchant is the merchant_norm key: folded, [a-z0-9.] runs joined by '-', at most 80 chars.
func normMerchant(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range fold(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	out := strings.Trim(b.String(), ".-")
	if len(out) > maxMerchantNormRunes {
		out = strings.Trim(out[:maxMerchantNormRunes], ".-")
	}
	if out == "" {
		return unknownMerchantNorm
	}
	return out
}

// brandKey is the first token of a merchant_norm ("amazon.de" and "amazon-eu-s.a-r.l" → "amazon"):
// what order refs and duplicate guards compare.
func brandKey(merchantNorm string) string {
	i := strings.IndexAny(merchantNorm, ".-_")
	if i <= 0 {
		return merchantNorm
	}
	return merchantNorm[:i]
}

// lineTextHash is sha256(merchant_norm|desc_norm), the key of classification reuse.
func lineTextHash(merchantNorm, desc string) string {
	h := sha256.Sum256([]byte(merchantNorm + "|" + normText(desc)))
	return hex.EncodeToString(h[:])
}

// clipRunes cuts s to n runes.
func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}

// Finance categories (keys and prefixes) of bookings that are never purchases (§1.1 step 5) and of
// bare bookings that may be one (§1.2).
var (
	ignoredFinanceCategories = []string{"income", "transfers", "housing.rent", "savings", "investments",
		"cash.withdrawal", "fees.bank", "taxes"}
	candidateFinanceCategories = []string{"work", "education", "shopping.electronics", "shopping.online",
		"shopping.books", "subscriptions.software", "donations", "housing.repairs", "housing.services", "health"}
)

// categoryIn reports whether key is one of the keys or below one of them ("income" matches
// "income.salary"; "donations" matches "donations.charity").
func categoryIn(key string, list []string) bool {
	for _, k := range list {
		if key == k || strings.HasPrefix(key, k+".") {
			return true
		}
	}
	return false
}

// isInsuranceCategory reports a finance insurance category: those bookings belong to the
// insurance register, never to purchases.
func isInsuranceCategory(key string) bool { return categoryIn(key, []string{"insurance"}) }

// intermediaries are payment services whose own debit is only a settlement of purchases booked
// elsewhere (the Klarna account) unless the purpose names the shop.
var intermediaryKeys = tokens(`klarna|paypal|amazon-pay|amazon.payments|american-express|amex|barclaycard|advanzia`)

// isIntermediarySettlement reports a bank debit to Klarna, PayPal or a card issuer that names no
// shop: counting it would double every purchase it settles.
func isIntermediarySettlement(o Outflow) bool {
	if o.AccountKind == AccountKlarna {
		return false
	}
	// Any of the names: finance's merchant key folds "AMAZON PAYMENTS EUROPE" into "amazon" once
	// the booking is categorised, which must not turn the settlement into a purchase of its own
	// (the outcome would depend on whether categorisation ran before the refresh).
	hit := false
	for _, n := range []string{o.MerchantKey, o.MerchantName, o.Name} {
		if strings.TrimSpace(n) != "" && intermediaryKeys.MatchString(normMerchant(n)) {
			hit = true
		}
	}
	if !hit {
		return false
	}
	p := fold(o.Purpose)
	return !strings.Contains(p, "einkauf bei") && !strings.Contains(p, "purchase at")
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
