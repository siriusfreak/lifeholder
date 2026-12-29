package subscriptions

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

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Subscription identity: who a subscription is with, independent of how a bank, a card network,
// a payment processor or a mail sender spells it. «ANTHROPIC* CLAUDE SUB» and «Anthropic, PBC»,
// «GOOGLE *YOUTUBE» and «Google Payment Ireland Ltd», «AWS EMEA» and «Amazon Web Services EMEA SARL»
// are one company each. Two layers, both in this file:
//
//   - brands: the well-known subscription merchants and the spellings that mean them, the
//     subscriptions sections of the country pack's merchant catalogue (finance/port.MerchantsKind,
//     the catalogue finance and prices read too; ADR 0004 §3); none without a pack;
//   - identity tokens: the words of a name that are left once legal forms, regions, processor and
//     card-descriptor noise are gone.

// brand is a well-known subscription merchant.
type brand struct {
	key     string
	display string
	// patterns are word sequences of the folded name (see foldName); the first brand with a
	// matching pattern wins, so more specific brands come first (AWS before Amazon, the
	// Deutschlandticket before DB).
	patterns []string
}

// brandCatalog is what subscriptions reads from the installation's packs: the brands of the
// merchant catalogue and the subscription rules (subscriptions/port.RulesKind: categories, tax
// hints, insurers paid through payroll). It is the installation's: the call sites run without a
// household, and an installation serves one country (owner decision 2; per household with K11).
type brandCatalog struct {
	brands []brand
	// exact maps names that mean a brand only as the whole name to its key; not are phrases that
	// contain a brand's spelling without meaning it, removed before brands are looked up.
	exact     map[string]string
	not       []string
	platforms map[string]bool
	names     map[string]string // a platform's neutral name
	// categories, taxHints and payroll are the subscription rules (detect.go).
	categories []categoryRule
	taxHints   []taxHintRule
	payroll    []payrollRule
	sources    []string
}

var (
	installedBrands atomic.Pointer[brandCatalog]
	installBrandsMu sync.Mutex
	neutralBrands   = &brandCatalog{exact: map[string]string{}, platforms: map[string]bool{}, names: map[string]string{}}
)

func brandsCatalog() *brandCatalog {
	if c := installedBrands.Load(); c != nil {
		return c
	}
	return neutralBrands
}

// brands are the installed brands, in the order they are tried.
func brands() []brand { return brandsCatalog().brands }

// platformBrands sell many subscriptions under one name: a creator on Patreon, Ko-fi or Substack,
// an app on the App Store or Google Play, a channel or Kindle on Amazon, a game on Steam (the
// brands with a platform name). Their bank descriptors name only the platform («Patreon*
// Membership»), so two subscriptions of one of them are one only when amount and cadence agree
// (merge.go), and their names need the product (the creator, the app) or the price to tell them
// apart (names.go). UseCatalogs sets it.
var platformBrands = map[string]bool{}

// platformNames are the neutral names of the platforms (the brand's display name may be one
// product of it: «Amazon Prime»). UseCatalogs sets it.
var platformNames = map[string]string{}

// UseCatalogs installs the brands and subscription rules of the installation's enabled packs (set
// merges their decoded files; nil installs none: no brand, category words, tax hint or payroll
// insurer). A pattern that is not folded as names are (so it could never match), a brand key given
// twice, an unknown category and a pattern that does not compile are errors naming the file and
// the entry, and install nothing. The composition root calls it once at the start, before anything
// serves.
func UseCatalogs(set *catalog.Set) error {
	c := &brandCatalog{exact: map[string]string{}, platforms: map[string]bool{}, names: map[string]string{}}
	var errs []error
	seen := map[string]string{}
	for _, l := range set.Files(finport.MerchantsKind.ID) {
		c.sources = append(c.sources, l.Path+"@"+l.Version())
		for _, m := range l.Doc.(*finport.MerchantsFile).Ordered(finport.ConsumerSubscriptions) {
			sub := m.Subscriptions
			fail := func(format string, args ...any) {
				errs = append(errs, fmt.Errorf("%s: entry %q: subscriptions: %s", l.Path, m.Key, fmt.Sprintf(format, args...)))
			}
			b := brand{key: cmp.Or(sub.Brand, m.Key), display: cmp.Or(sub.Name, m.Name), patterns: slices.Clone(sub.Patterns)}
			if !brandKey.MatchString(b.key) {
				fail("brand %q is not [a-z0-9] (give brand)", b.key)
			}
			if prev, dup := seen[b.key]; dup {
				fail("brand %q is entry %q's already", b.key, prev)
				continue
			}
			seen[b.key] = m.Key
			for _, p := range slices.Concat(sub.Patterns, sub.Exact, sub.Not) {
				if strings.TrimSpace(foldName(p)) != p {
					fail("%q is not folded (%q)", p, strings.TrimSpace(foldName(p)))
				}
			}
			for _, e := range sub.Exact {
				c.exact[e] = b.key
			}
			c.not = append(c.not, sub.Not...)
			if sub.Platform != "" {
				c.platforms[b.key], c.names[b.key] = true, sub.Platform
			}
			c.brands = append(c.brands, b)
		}
	}
	for _, l := range set.Files(subport.RulesKind.ID) {
		c.sources = append(c.sources, l.Path+"@"+l.Version())
		errs = append(errs, c.addRules(l.Path, l.Doc.(*subport.RulesFile)))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("subscriptions catalogues: %w", err)
	}
	installBrandsMu.Lock()
	defer installBrandsMu.Unlock()
	installedBrands.Store(c)
	// The maps that merge.go, names.go and contracts.go read directly change only when their
	// content does: every start installs the catalogues again (each test server of a process
	// does), and a write of the same content would race with the readers of another server.
	if !maps.Equal(platformBrands, c.platforms) {
		platformBrands = c.platforms
	}
	if !maps.Equal(platformNames, c.names) {
		platformNames = c.names
	}
	return nil
}

// CatalogSources lists the catalogue files subscriptions reads, empty without a pack.
func CatalogSources() []string { return slices.Clone(brandsCatalog().sources) }

var brandKey = regexp.MustCompile(`^[a-z0-9]{1,40}$`)

// platformOf is the platform a name means, or "".
func platformOf(s string) string {
	if b := brandOf(s); brandsCatalog().platforms[b] {
		return b
	}
	return ""
}

var (
	foldNonWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	oneAndOne   = regexp.MustCompile(`(?i)\b1\s*(?:&|und|and)\s*1\b`)
	plusSuffix  = regexp.MustCompile(`(?i)(\p{L})\+`) // «Disney+» → «disneyplus»
)

// foldName lowers, folds umlauts and turns everything that is not a letter or digit into single
// spaces, with a space at both ends («ANTHROPIC* CLAUDE SUB» → " anthropic claude sub ").
func foldName(s string) string {
	s = oneAndOne.ReplaceAllString(s, " einsundeins ")
	s = plusSuffix.ReplaceAllString(s, "${1}plus")
	s = strings.ToLower(s)
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(s)
	s = foldNonWord.ReplaceAllString(s, " ")
	return " " + strings.Join(strings.Fields(s), " ") + " "
}

// brandIn finds the well-known merchant a text names, or nil. A name that is one of the exact
// names («CLAUDE» is Anthropic, «Claude Müller» is a person) means its brand; the phrases that
// contain a brand's spelling without meaning it (the «O2 World» is an arena, not the telecom) are
// removed before the brands are looked up.
func brandIn(s string) *brand {
	f := foldName(s)
	if strings.TrimSpace(f) == "" {
		return nil
	}
	cat := brandsCatalog()
	if k, ok := cat.exact[strings.TrimSpace(f)]; ok {
		for i := range cat.brands {
			if cat.brands[i].key == k {
				return &cat.brands[i]
			}
		}
	}
	for _, n := range cat.not {
		f = strings.ReplaceAll(f, " "+n+" ", " ")
	}
	for i := range cat.brands {
		for _, p := range cat.brands[i].patterns {
			if strings.Contains(f, " "+p+" ") {
				return &cat.brands[i]
			}
		}
	}
	return nil
}

// brandOf is the key of the well-known merchant a name means, or "".
func brandOf(s string) string {
	if b := brandIn(s); b != nil {
		return b.key
	}
	return ""
}

// identityNoise are words that never tell two companies apart: legal forms, regions and
// countries, payment processors, card networks, and what bank and card descriptors add
// («SUB», «ITUNESAPPST», «Lastschrift»).
var identityNoise = setOf(
	// legal forms
	"gmbh", "mbh", "ag", "se", "kg", "kgaa", "ohg", "ug", "ev", "eg", "ek", "co", "cie", "et", "und", "and", "ltd", "limited",
	"inc", "incorporated", "llc", "llp", "lp", "pbc", "corp", "corporation", "company", "bv", "nv", "sarl", "sa", "sas", "sca",
	"srl", "spa", "plc", "ab", "as", "asa", "oy", "aps", "pty", "kft", "sro", "sp", "zoo", "holding", "holdings", "group",
	// regions and countries
	"emea", "europe", "european", "eu", "international", "intl", "global", "worldwide", "ireland", "irl", "ie",
	"luxembourg", "lux", "lu", "deutschland", "germany", "german", "de", "uk", "gb", "us", "usa", "nl", "netherlands",
	"schweiz", "switzerland", "ch", "austria", "oesterreich", "at", "emea1", "dublin", "berlin", "amsterdam",
	// processors, wallets and card networks
	"paypal", "pp", "klarna", "stripe", "adyen", "mollie", "sumup", "zettle", "visa", "mastercard", "maestro", "girocard",
	"debit", "credit", "card", "karte", "kartenzahlung", "lastschrift", "sepa", "ecom", "pos",
	// descriptor and billing words
	"sub", "subs", "subscription", "subscriptions", "abo", "abonnement", "membership", "member", "monthly", "yearly",
	"annual", "renewal", "payment", "payments", "billing", "bill", "invoice", "rechnung", "purchase", "einkauf", "order",
	"service", "services", "svcs", "online", "digital", "com", "net", "org", "www", "http", "https", "itunesappst",
	"ihr", "bei", "your", "the", "der", "die", "das", "fuer", "for",
)

// productWords name a kind of product or plan, not a company: two different companies share them
// all the time («Spotify Premium Family» / «YouTube Premium Family», «Odysso Prime» / «Amazon
// Prime», «Fitness First» / «John Reed Fitness»), so they never identify a subscription.
var productWords = setOf(
	"premium", "prime", "plus", "pro", "basic", "standard", "family", "familie", "duo", "student", "individual",
	"single", "max", "one", "team", "teams", "business", "home", "personal", "unlimited", "flat", "tarif", "plan",
	"cloud", "storage", "music", "musik", "video", "videos", "tv", "stream", "streaming", "radio", "news", "magazin",
	"zeitung", "games", "gaming", "app", "apps", "mobile", "mobil", "mobilfunk", "festnetz", "internet", "dsl", "kabel",
	"glasfaser", "fiber", "energie", "strom", "gas", "wasser", "fitness", "gym", "sport", "sports", "club", "studio",
	"verein", "schule", "musikschule", "kita", "versicherung", "ticket", "monatskarte", "creative", "office", "security",
	"vpn", "hosting", "domain", "domains", "web",
)

func setOf(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// identityTokens are the words that identify a company in a name: folded, without noise, numbers
// and reference codes, and without one- and two-letter words.
func identityTokens(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.Fields(foldName(s)) {
		if len(w) < 3 || identityNoise[w] || genericNameWords[w] || productWords[w] || seen[w] || digitRun.MatchString(w) || isNumber(w) {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

func isNumber(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// identityKey is a name's identity: its brand, else its identity tokens. Two names with the same
// non-empty key name the same company.
func identityKey(s string) string {
	if b := brandOf(s); b != "" {
		return "brand:" + b
	}
	return strings.Join(identityTokens(s), " ")
}

// sharesToken reports whether two names have an identity token in common.
func sharesToken(a, b string) bool {
	ta := identityTokens(a)
	if len(ta) == 0 {
		return false
	}
	tb := setOf(identityTokens(b)...)
	for _, w := range ta {
		if tb[w] {
			return true
		}
	}
	return false
}

// wrappedMerchant is the last resort for the merchant behind a processor booking, from the bank's
// own data only (never a receipt, so a shared booking stays named by what the household sees):
// finance's merchant normalisation of the booking (its party name or purpose, when that is not
// the processor itself), else a well-known brand in the purpose text. A merchant that is the
// processor's own brand («Google» behind «Google Pay») is no merchant.
func wrappedMerchant(b BookingIn) string {
	own := brandOf(b.Name)
	if n := strings.TrimSpace(b.MerchantName); n != "" {
		if proc, _ := processorOf(n, b.MerchantKey); proc == "" && (own == "" || brandOf(n) != own) {
			return n
		}
	}
	if m := brandsInText(b.Purpose); len(m) == 1 && m[0].key != own {
		return m[0].display
	}
	return ""
}

// brandsInText lists the well-known brands a bank text names by a distinctive spelling (four
// letters or more: «o2», «aws», «goog» are too short to trust inside a free text). A text that
// names two brands («Google Pay Apple») names none for sure.
func brandsInText(s string) []*brand {
	f := foldName(s)
	cat := brandsCatalog()
	for _, n := range cat.not {
		f = strings.ReplaceAll(f, " "+n+" ", " ")
	}
	var out []*brand
	for i := range cat.brands {
		for _, p := range cat.brands[i].patterns {
			if len(p) >= 4 && p != "goog" && strings.Contains(f, " "+p+" ") {
				out = append(out, &cat.brands[i])
				break
			}
		}
	}
	return out
}
