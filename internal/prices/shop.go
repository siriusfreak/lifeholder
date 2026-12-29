package prices

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Shops: a receipt names the legal entity that runs a store («REWE Markt GmbH», «Rewe Markt
// Muster oHG» for a franchise, «dm-drogerie markt GmbH + Co. KG»), the history shows and groups the
// chain («REWE», «dm»). The chains a receipt line comes from, and the digital services the page
// must tell apart, are the prices sections of the country pack's merchant catalogue
// (finance/port.MerchantsKind), which finance and subscriptions read too: one entry per company
// with what each module needs of it (ADR 0004 §3). A price is a pure read with no port to ask, so
// the module holds the installation's catalogue (UseCatalogs) as finance does; without a pack it
// knows no chain and groups by a merchant's own words.

// shopKind is what a chain sells: everyday goods (groceries, drugstore, household — the basket the
// page leads with), other goods, services (subscriptions, apps, streaming, telecom — no shelf price)
// or travel (tickets, rides, stays — nothing a shelf repeats, left out altogether).
type shopKind int

const (
	shopGoods shopKind = iota
	shopEveryday
	shopService
	shopTravel
)

// shopKinds are the catalogue's values of what a chain sells.
var shopKinds = map[string]shopKind{finport.SellsGoods: shopGoods, finport.SellsEveryday: shopEveryday,
	finport.SellsService: shopService, finport.SellsTravel: shopTravel}

// shopEntry is a chain or service: its display name, what it sells and the folded word sequences
// that mean it.
type shopEntry struct {
	name     string
	kind     shopKind
	patterns []string
}

// shopCatalog is what prices reads from the installation's packs: the chains in the order they are
// tried (the first entry with a matching pattern wins, so longer, more specific names come before
// shorter ones that they contain) and the service names that mark a receipt line.
type shopCatalog struct {
	shops   []shopEntry
	inLine  []string
	sources []string
}

var (
	installedShops atomic.Pointer[shopCatalog]
	neutralShops   = &shopCatalog{}
)

func shops() *shopCatalog {
	if c := installedShops.Load(); c != nil {
		return c
	}
	return neutralShops
}

// shopDirectory are the installed chains, in the order they are tried.
func shopDirectory() []shopEntry { return shops().shops }

// UseCatalogs installs the chains of the installation's enabled packs (their merchant catalogues'
// prices sections; set merges the enabled packs' decoded files, nil installs none). A pattern that
// is not folded as receipt names are (so it could never match) is an error naming the file and the
// entry, and installs nothing. The composition root calls it once at the start.
func UseCatalogs(set *catalog.Set) error {
	c := &shopCatalog{}
	var errs []error
	for _, l := range set.Files(finport.MerchantsKind.ID) {
		c.sources = append(c.sources, l.Path+"@"+l.Version())
		for _, m := range l.Doc.(*finport.MerchantsFile).Ordered(finport.ConsumerPrices) {
			p := m.Prices
			e := shopEntry{name: cmp.Or(p.Name, m.Name), kind: shopKinds[p.Sells], patterns: slices.Clone(p.Patterns)}
			for _, pat := range slices.Concat(p.Patterns, p.InLine) {
				if strings.TrimSpace(foldShop(pat)) != pat {
					errs = append(errs, fmt.Errorf("%s: entry %q: prices: %q is not folded (%q)", l.Path, m.Key, pat,
						strings.TrimSpace(foldShop(pat))))
				}
			}
			c.shops = append(c.shops, e)
			c.inLine = append(c.inLine, p.InLine...)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("prices catalogues: %w", err)
	}
	installedShops.Store(c)
	return nil
}

// CatalogSources lists the catalogue files prices reads, empty without a pack.
func CatalogSources() []string { return slices.Clone(shops().sources) }

// serviceWords in a line's own text mark a subscription or service whatever shop sold it
// («Jahresabo», «Premium-Mitgliedschaft», «Monthly subscription»). Prefixes, for German compounds.
var serviceWords = []string{"abo", "abonnement", "subscription", "mitgliedschaft", "membership", "monatsbeitrag",
	"jahresbeitrag", "jahresabo", "monatsabo", "lizenz", "license", "licence"}

// serviceBrandsInLine are service names that, in a line's text, mean the line is that service even
// when the receipt's merchant is a platform or a payment processor («YouTube Premium» on a Google
// receipt): the catalogue's in_line names.
func serviceBrandsInLine() []string { return shops().inLine }

// travelMerchantWords in a merchant name that the directory does not know mean a carrier, a
// transit operator or a place to stay («Hotel Beispielhof», «Musterstadt Verkehrsbetriebe», «X
// Airlines»): travel too.
var travelMerchantWords = []string{"hotel", "hostel", "motel", "resort", "apartments", "ferienwohnung", "airlines",
	"airline", "airways", "airport", "flughafen", "verkehrsbetriebe", "verkehrsverbund", "nahverkehr", "mobilites",
	"mobility", "transit", "railway", "railways", "taxi", "carsharing", "parking", "parkhaus"}

// legalWords never name a chain: legal forms, «Markt», «Filiale», web noise.
var legalWords = map[string]bool{"gmbh": true, "ag": true, "se": true, "kg": true, "co": true, "ohg": true, "mbh": true,
	"ek": true, "ev": true, "ug": true, "inc": true, "ltd": true, "sarl": true, "bv": true, "sa": true, "markt": true,
	"filiale": true, "fil": true, "www": true, "de": true, "com": true, "eu": true, "und": true, "e": true, "k": true}

var foldWords = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// foldShop lowers, folds umlauts and turns everything else into single spaces, padded with a space
// at both ends so patterns match whole words only.
func foldShop(s string) string {
	s = fold.Replace(strings.ToLower(s))
	return " " + strings.Join(strings.Fields(foldWords.ReplaceAllString(s, " ")), " ") + " "
}

// Shop is the chain a merchant name means.
type Shop struct {
	Key      string // stable grouping key ("rewe")
	Name     string // display name ("REWE")
	Service  bool   // sells subscriptions or digital services
	Everyday bool   // a grocery, drugstore or household chain: the everyday basket
	Travel   bool   // a carrier, transit operator or place to stay: no repeatable product
}

// shopOf collapses a receipt's merchant to its chain. A name the directory does not know keeps its
// own words without legal forms, store numbers and «Markt» («Bäckerei Muster GmbH Filiale 12» →
// «Bäckerei Muster»): its first word alone would merge every bakery.
func shopOf(merchant string) Shop {
	f := foldShop(merchant)
	for _, e := range shopDirectory() {
		for _, p := range e.patterns {
			if strings.Contains(f, " "+p+" ") {
				return Shop{Key: strings.TrimSpace(foldShop(e.name)), Name: e.name, Service: e.kind == shopService,
					Everyday: e.kind == shopEveryday, Travel: e.kind == shopTravel}
			}
		}
	}
	travel := false
	for _, w := range travelMerchantWords {
		if strings.Contains(f, " "+w+" ") {
			travel = true
		}
	}
	var keep, shown []string
	for _, w := range strings.Fields(merchant) {
		k := strings.Trim(foldShop(w), " ")
		if k == "" {
			continue
		}
		if strings.IndexFunc(k, unicode.IsDigit) >= 0 {
			break // a store number, a postcode: the rest is the address
		}
		if legalWords[strings.ReplaceAll(k, " ", "")] {
			continue
		}
		keep = append(keep, k)
		shown = append(shown, strings.Trim(w, ",.;:-*"))
		if len(keep) == 3 {
			break
		}
	}
	if len(keep) == 0 {
		name := strings.TrimSpace(merchant)
		return Shop{Key: strings.TrimSpace(foldShop(name)), Name: name, Travel: travel}
	}
	return Shop{Key: strings.Join(keep, " "), Name: strings.Join(shown, " "), Travel: travel}
}

// isService says whether a line is a subscription or a digital service rather than a product with
// a shelf price: sold by a service (an app store, streaming, telecom), or its text says so.
func isService(shop Shop, desc string) bool {
	if shop.Service {
		return true
	}
	f := foldShop(desc)
	for _, b := range serviceBrandsInLine() {
		if strings.Contains(f, " "+b+" ") {
			return true
		}
	}
	for _, w := range strings.Fields(f) {
		for _, p := range serviceWords {
			if w == p || len(p) > 3 && (strings.HasPrefix(w, p) || strings.HasSuffix(w, p)) {
				return true
			}
		}
	}
	return false
}

// displayName makes a receipt line readable: a line printed in capitals («BRUSCHETTA SCHIN») reads
// in sentence case («Bruschetta schin»). Abbreviations stay as printed and a name with any lower
// case letter is left alone: there the case is the shop's (or the brand's) own.
func displayName(desc string) string {
	desc = strings.Join(strings.Fields(desc), " ")
	if strings.IndexFunc(desc, unicode.IsLower) >= 0 || strings.IndexFunc(desc, unicode.IsUpper) < 0 {
		return desc
	}
	// The first word that starts with a letter gets the capital: «2X JOGHURT» → «2x Joghurt».
	words := strings.Fields(strings.ToLower(desc))
	for i, w := range words {
		if r, size := utf8.DecodeRuneInString(w); unicode.IsLetter(r) {
			words[i] = string(unicode.ToUpper(r)) + w[size:]
			break
		}
	}
	return strings.Join(words, " ")
}
