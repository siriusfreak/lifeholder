package finance

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Merchant normalisation (pipeline step 2): strip card-processor prefixes, PayPal/Klarna wrappers,
// store numbers, legal forms and locations from the counterparty, then map the rest to a
// canonical merchant. The directory of known merchants and their categories is the country pack's
// merchant catalogue (finance/port.MerchantsKind, its finance sections); without a pack there is
// none and every merchant is the cleaned name.

// Merchant is a canonical merchant: a stable key and a display name.
type Merchant struct {
	Key  string
	Name string
}

type knownMerchant struct {
	name     string
	category string
	// match: upper-cased tokens; the cleaned counterparty must start with one of them or contain
	// one as a whole word.
	match []string
}

// merchantDirectory is the built-in knowledge, in the order it is tried; a user's corrections and
// LLM answers per merchant live in finance_merchants and take precedence.
func merchantDirectory() []knownMerchant { return installedCatalog().merchants }

// financeCatalog is what finance reads from the installation's country packs (ADR 0004 §3): the
// merchant and institution catalogue, the statement profiles and MT940 dialect, the category
// labels and tax tags, and the built-in booking rules. It is the installation's, not a
// household's: the call sites that read it (merchant normalisation, the importers, the hard rules)
// run without a household, and an installation serves one country (owner decision 2; per
// household with K11). UseCatalogs installs it at the start, before anything serves, as
// UseVocabulary does the vocabulary; until then, and without a pack, the country-neutral catalogue
// applies.
type financeCatalog struct {
	merchants     []knownMerchant
	merchantByKey map[string]knownMerchant // the first entry per merchant key
	aliases       []aliasGroup
	institutions  []institution
	creditors     map[string]string // SEPA creditor id → institution key
	profiles      Importers         // CSV profiles, in the order they are tried
	xlsx          Importers         // profiles whose spreadsheet download has the same layout
	profileKeys   []string          // the CSV profiles' keys
	mt940         MT940             // the installed dialect (plain without one)
	mt940Key      string            // its key ("": none)
	categories    []Category
	categoryByKey map[string]Category
	codeRules     []codeRule
	keywordRules  []keywordRule
	unionRules    []unionPattern
	// sources are the catalogue files it was built from (path and version): CatalogSources.
	sources []string
}

var (
	installed     atomic.Pointer[financeCatalog]
	installMu     sync.Mutex
	neutralLoaded = sync.OnceValue(func() *financeCatalog {
		c, err := buildCatalog(nil)
		if err != nil {
			panic(err) // the core tree is static: a bug the module's tests catch
		}
		return c
	})
)

// installedCatalog is the catalogue UseCatalogs installed, else the country-neutral one.
// An MT940 reader without a dialect reads the installed pack's (statement files of the kit).
func init() { UseInstalledMT940(func() MT940 { return installedCatalog().mt940 }) }

func installedCatalog() *financeCatalog {
	if c := installed.Load(); c != nil {
		return c
	}
	return neutralLoaded()
}

// UseCatalogs installs the finance catalogues of the installation's enabled packs: set holds their
// decoded files (pack.Enabled.Catalogs of every enabled pack, merged); nil installs the
// country-neutral catalogue (no merchant directory, institutions, statement profiles or MT940
// dialect, the core category tree without labels in a pack language or tax tags, no built-in
// booking rules). An entry that refers to what finance does not have (an unknown category, account
// kind or finish step) is an error naming the file and the entry, and installs nothing. The
// composition root calls it once at the start, before the module is built (the importers take the
// statement profiles then); Categories changes with it.
func UseCatalogs(set *catalog.Set) error {
	c, err := buildCatalog(set)
	if err != nil {
		return err
	}
	installMu.Lock()
	defer installMu.Unlock()
	installed.Store(c)
	// The package variables that code outside this file reads directly change only when their
	// content does: every start installs the catalogues again (each test server of a process
	// does), and a write of the same content would race with the readers of another server.
	if !slices.Equal(Categories, c.categories) {
		Categories = c.categories
	}
	if !maps.Equal(creditorInstitutions, c.creditors) {
		creditorInstitutions = c.creditors
	}
	return nil
}

// CatalogSources lists the catalogue files finance reads ("merchants/merchants.yaml@2026-12-26"),
// empty for the country-neutral catalogue.
func CatalogSources() []string { return slices.Clone(installedCatalog().sources) }

// buildCatalog decodes set's finance kinds into a catalogue; nil set: the neutral one.
func buildCatalog(set *catalog.Set) (*financeCatalog, error) {
	c := &financeCatalog{merchantByKey: map[string]knownMerchant{}, creditors: map[string]string{}}
	var errs []error
	for _, kind := range []string{finport.MerchantsKind.ID, finport.BankCSVKind.ID, finport.MT940Kind.ID,
		finport.CategoriesKind.ID, finport.BookingRulesKind.ID} {
		for _, l := range set.Files(kind) {
			c.sources = append(c.sources, l.Path+"@"+l.Version())
		}
	}
	var err error
	if c.categories, err = categoriesFrom(set); err != nil {
		errs = append(errs, err)
	}
	c.categoryByKey = make(map[string]Category, len(c.categories))
	for _, cat := range c.categories {
		c.categoryByKey[cat.Key] = cat
	}
	knownCategory := func(key string) bool { _, ok := c.categoryByKey[key]; return ok }
	for _, l := range set.Files(finport.MerchantsKind.ID) {
		f := l.Doc.(*finport.MerchantsFile)
		for _, m := range f.Ordered(finport.ConsumerFinance) {
			s := m.Finance
			if !knownCategory(s.Category) {
				errs = append(errs, fmt.Errorf("%s: entry %q: finance: category %q is not in the category tree", l.Path, m.Key, s.Category))
				continue
			}
			name := cmp.Or(s.Name, m.Name)
			k := knownMerchant{name: name, category: s.Category, match: slices.Clone(s.Match)}
			c.merchants = append(c.merchants, k)
			if key := merchantKey(name); key == "" {
				errs = append(errs, fmt.Errorf("%s: entry %q: finance: the name %q gives no merchant key", l.Path, m.Key, name))
			} else if _, dup := c.merchantByKey[key]; !dup {
				c.merchantByKey[key] = k
			}
		}
		aliases, err := aliasesFrom(l.Path, f)
		errs = append(errs, err)
		c.aliases = append(c.aliases, aliases...)
		ins, err := institutionsFrom(l.Path, f, c.creditors)
		errs = append(errs, err)
		c.institutions = append(c.institutions, ins...)
	}
	for _, l := range set.Files(finport.BankCSVKind.ID) {
		layouts, err := ReadLayouts(l.Path, l.Doc.(*finport.BankCSVFile))
		errs = append(errs, err)
		c.profiles = append(c.profiles, layouts.CSV()...)
		c.xlsx = append(c.xlsx, layouts.XLSX()...)
		c.profileKeys = append(c.profileKeys, layouts.Keys()...)
	}
	for _, l := range set.Files(finport.MT940Kind.ID) {
		f := l.Doc.(*catalog.File[finport.MT940Dialect, *finport.MT940Dialect])
		for i := range f.Entries {
			if c.mt940Key != "" {
				errs = append(errs, fmt.Errorf("%s: entry %q: a second MT940 dialect (%s is installed); one per installation",
					l.Path, f.Entries[i].Key, c.mt940Key))
				continue
			}
			c.mt940, c.mt940Key = MT940In(&f.Entries[i]), f.Entries[i].Key
		}
	}
	for _, l := range set.Files(finport.BookingRulesKind.ID) {
		codes, words, unions, err := bookingRulesFrom(l.Path, l.Doc.(*catalog.File[finport.BookingRule, *finport.BookingRule]), knownCategory)
		errs = append(errs, err)
		c.codeRules = append(c.codeRules, codes...)
		c.keywordRules = append(c.keywordRules, words...)
		c.unionRules = append(c.unionRules, unions...)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("finance catalogues: %w", err)
	}
	return c, nil
}

var (
	// Card-processor and wallet prefixes ("SumUp *Cafe Bla", "VISA REWE", "ZETTLE_*Shop").
	merchantPrefix = regexp.MustCompile(`(?i)^(visa debit |visa |mastercard |maestro |girocard |gir |ec |sumup \*|sumup  ?\*?|zettle_\*|zettle \*|iz \*|sq \*|paypal \*|klarna \*|lsp\*|pp\*|crv\*|vr \*)\s*`)
	// A card payment through a wallet names the merchant after the star: "PAYPAL *SPOTIFY",
	// "PAYPAL *FOOBAR*P4A1B2C3" (a reference after a second star), "KLARNA * SHOP".
	walletDescriptor = regexp.MustCompile(`(?i)^\s*(?:paypal|klarna)\s*\*\s*([^*]*[^*\s])\s*(?:\*\s*[a-z0-9]*\s*)?$`)
	// "PayPal (Europe) S.a.r.l. et Cie, S.C.A." pays merchants for the user; the purpose names them.
	paypalPurpose = regexp.MustCompile(`(?i)(?:ihr einkauf bei|einkauf bei|purchase at|your purchase at)\s+([^,.;]+)`)
	legalForm     = regexp.MustCompile(`(?i)\b(gmbh\s*&\s*co\.?\s*kg|gmbh|ag|se|kg|ohg|e\.?\s?k\.?|e\.?\s?v\.?|ug|mbh|inc|ltd|s\.?a\.?r\.?l\.?|b\.?v\.?|s\.?a\.?|co\.?|et cie|s\.?c\.?a\.?|filiale|fil\.?|markt)\b\.?`)
	// From the first token with a digit on: store numbers, postcodes and the town after them.
	storeTail   = regexp.MustCompile(`[\s/,*]+\S*\d.*$`)
	dkbLocation = regexp.MustCompile(`//.*$`)
)

// normalizeMerchant derives the merchant from counterparty and purpose. ok is false when nothing
// merchant-like is left (a person, an empty field).
func normalizeMerchant(counterparty, purpose string) (Merchant, bool) {
	s := clean(counterparty)
	if s == "" {
		s = clean(purpose)
	}
	if s == "" {
		return Merchant{}, false
	}
	if m := walletDescriptor.FindStringSubmatch(s); m != nil && len([]rune(strings.TrimSpace(m[1]))) >= 2 {
		s = clean(m[1])
	}
	upper := strings.ToUpper(s)
	if strings.Contains(upper, "PAYPAL") {
		if m := paypalPurpose.FindStringSubmatch(purpose); m != nil {
			s = clean(m[1])
		} else {
			return Merchant{Key: "paypal", Name: "PayPal"}, true
		}
	}
	if strings.Contains(upper, "KLARNA") && purpose != "" {
		if m := paypalPurpose.FindStringSubmatch(purpose); m != nil {
			s = clean(m[1])
		}
	}
	s = dkbLocation.ReplaceAllString(s, "")
	for {
		next := merchantPrefix.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = next
	}
	if k, ok := lookupDirectory(s); ok {
		return Merchant{Key: merchantKey(k.name), Name: k.name}, true
	}
	s = clean(legalForm.ReplaceAllString(s, " "))
	s = storeTail.ReplaceAllString(s, "")
	s = strings.Trim(s, " .,-*/&")
	if len([]rune(s)) < 2 {
		return Merchant{}, false
	}
	name := truncate(s, 120)
	key := merchantKey(name)
	if key == "" {
		return Merchant{}, false
	}
	return Merchant{Key: key, Name: name}, true
}

// paymentIntermediaries are the keys of merchants that only pass money on for others (a wallet, a
// pay-later or card processor): what one booking through them is says nothing about the next, so
// their category is never learned or applied from what the pipeline learned.
var paymentIntermediaries = map[string]bool{"paypal": true, "klarna": true, "sumup": true, "stripe": true, "adyen": true,
	"mollie": true, "unzer": true, "computop": true, "wirecard": true, "payone": true, "amazon pay": true,
	"amazon payments": true, "zettle": true}

// intermediaryKey reports whether a merchant key is a payment intermediary's.
func intermediaryKey(key string) bool { return paymentIntermediaries[key] }

// lookupDirectory finds a known merchant in s.
func lookupDirectory(s string) (knownMerchant, bool) {
	u := " " + strings.ToUpper(strings.NewReplacer("*", " ", "_", " ").Replace(s)) + " "
	for _, k := range merchantDirectory() {
		for _, m := range k.match {
			for from := 0; ; {
				i := strings.Index(u[from:], " "+m)
				if i < 0 {
					break
				}
				end := from + i + 1 + len(m)
				if boundary(u, end) {
					return k, true
				}
				from += i + 1
			}
		}
	}
	return knownMerchant{}, false
}

// boundary reports whether u[i] ends a word (so "OBI" does not match "OBIKE").
func boundary(u string, i int) bool {
	if i >= len(u) {
		return true
	}
	r := rune(u[i])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// directoryCategory returns the built-in category of a canonical merchant key.
func directoryCategory(key string) (string, bool) {
	k, ok := installedCatalog().merchantByKey[key]
	return k.category, ok
}

// merchantKey is the stable lookup key of a merchant name: lower case, letters/digits and a few
// joiners, German umlauts folded.
func merchantKey(name string) string {
	s := strings.ToLower(strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "ae", "Ö", "oe", "Ü", "ue").Replace(name))
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("&.+-", r):
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		default:
			space = true
		}
	}
	out := strings.TrimLeft(b.String(), "&.+-")
	if len(out) > 80 {
		out = strings.TrimSpace(out[:80])
	}
	return out
}
