package subscriptions

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

// Names of subscriptions that share a merchant. Two creators on Patreon are both «Patreon*
// Membership» at the bank; the list tells them apart:
//
//   - a person's own name (name_manual) is shown as it is;
//   - the product the caller's own receipts name (the creator, the app: productOf, stored on the
//     receipt signal, read per caller, see productColumn): «Patreon · Lernkanal». The spouse never
//     sees it for a shared bank subscription: it comes from the owner's mail (§9.11);
//   - else, when two or more visible subscriptions share a merchant (groupKey), the price:
//     «Patreon · 4,50 € в месяц», and the day of the month when that is shared too.
//
// A platform (platformBrands) is named by its neutral name, not the bank descriptor.

// groupKey is the merchant a subscription is with, for telling same-merchant subscriptions apart.
func groupKey(x Subscription) string {
	for _, n := range []string{x.Merchant, x.Name} {
		if k := identityKey(n); k != "" {
			return k
		}
	}
	return normalizeName(firstNonEmpty(x.Merchant, x.Name))
}

// baseName is the name a list shows before any suffix: the platform's neutral name, else the
// merchant behind PayPal/Klarna and the name (withVia).
func baseName(x Subscription, withVia bool) string {
	if p := platformOf(x.Merchant); p != "" && (!withVia || x.ViaMerchant == "") {
		return platformNames[p]
	}
	if p := platformOf(x.Name); p != "" && (!withVia || x.ViaMerchant == "") {
		return platformNames[p]
	}
	if withVia && x.ViaMerchant != "" && !strings.Contains(strings.ToLower(x.Name), strings.ToLower(x.ViaMerchant)) {
		return x.ViaMerchant + " · " + x.Name
	}
	return x.Name
}

// labelSubs sets Display on each subscription, as the caller sees them among all of them (the
// visible list, merged duplicates left out). neutral leaves out what comes from the caller's
// receipts (product, the merchant behind PayPal): for texts the household sees, like to-dos.
//
// Two visible subscriptions never end up with one name unless a person chose it: names that
// still collide get the price, then the day of the month, then the month of the first charge, then
// a number (in order of the first charge) — two creators at one price on one day are two rows.
func labelSubs(subs []Subscription, locale string, neutral bool) {
	count := map[string]int{}
	twins := map[string]int{}
	for _, x := range subs {
		if x.MergedInto != nil {
			continue
		}
		count[groupKey(x)]++
		twins[twinKey(x)]++
	}
	priced := make([]bool, len(subs))
	dayed := make([]bool, len(subs))
	for i := range subs {
		x := &subs[i]
		switch {
		case x.NameManual:
			x.Display = x.Name
		case x.Product != "" && !neutral:
			x.Display = baseName(*x, false) + " · " + x.Product
		case count[groupKey(*x)] >= 2 && x.MergedInto == nil:
			x.Display = baseName(*x, !neutral) + " · " + priceLabel(x.Amount, x.Currency, x.Cadence, locale)
			priced[i] = true
			if twins[twinKey(*x)] >= 2 {
				if on := dayLabel(*x, locale); on != "" {
					x.Display += " · " + on
				}
				dayed[i] = true
			}
		case neutral:
			x.Display = x.Name
		default:
			x.Display = baseName(*x, true)
			if platformOf(x.Merchant) != "" || platformOf(x.Name) != "" {
				// One subscription of a platform keeps the bank's words for what it is.
				x.Display = viaName(*x)
			}
		}
		x.Display = clean(x.Display)
	}
	// Names that still collide, step by step.
	steps := []func(i int) string{
		func(i int) string {
			if priced[i] {
				return ""
			}
			priced[i] = true
			return priceLabel(subs[i].Amount, subs[i].Currency, subs[i].Cadence, locale)
		},
		func(i int) string {
			if dayed[i] {
				return ""
			}
			dayed[i] = true
			return dayLabel(subs[i], locale)
		},
		func(i int) string { return sinceLabel(subs[i], locale) },
	}
	for _, step := range steps {
		for _, g := range collisions(subs) {
			for _, i := range g {
				if s := step(i); s != "" {
					subs[i].Display += " · " + s
				}
			}
		}
	}
	for _, g := range collisions(subs) {
		slices.SortStableFunc(g, func(a, b int) int { return compareAge(subs[a], subs[b]) })
		for n, i := range g {
			subs[i].Display += fmt.Sprintf(" · №%d", n+1)
		}
	}
}

// collisions are the groups of visible subscriptions not named by a person that share a name with
// another visible one (indexes into subs, a group per name).
func collisions(subs []Subscription) [][]int {
	byName := map[string][]int{}
	var order []string
	for i, x := range subs {
		if x.MergedInto != nil {
			continue
		}
		k := strings.ToLower(x.Display)
		if _, ok := byName[k]; !ok {
			order = append(order, k)
		}
		byName[k] = append(byName[k], i)
	}
	var out [][]int
	for _, k := range order {
		g := slices.DeleteFunc(byName[k], func(i int) bool { return subs[i].NameManual })
		if len(byName[k]) >= 2 && len(g) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// compareAge orders subscriptions by their first charge, then when they were stored, then id.
func compareAge(a, b Subscription) int {
	switch {
	case a.FirstCharge != nil && b.FirstCharge != nil && !a.FirstCharge.Equal(*b.FirstCharge):
		return a.FirstCharge.Compare(*b.FirstCharge)
	case !a.CreatedAt.Equal(b.CreatedAt):
		return a.CreatedAt.Compare(b.CreatedAt)
	}
	return strings.Compare(a.ID.String(), b.ID.String())
}

// sinceLabel: the month of the first charge («с 03.2026» / «since Mar 2026»).
func sinceLabel(x Subscription, locale string) string {
	if x.FirstCharge == nil {
		return ""
	}
	if locale != "ru" {
		return "since " + x.FirstCharge.Format("Jan 2006")
	}
	return "с " + x.FirstCharge.Format("01.2006")
}

// viaName is the name with the merchant behind PayPal/Klarna in front.
func viaName(x Subscription) string {
	if x.ViaMerchant != "" && !strings.Contains(strings.ToLower(x.Name), strings.ToLower(x.ViaMerchant)) {
		return x.ViaMerchant + " · " + x.Name
	}
	return x.Name
}

func twinKey(x Subscription) string {
	return groupKey(x) + "|" + x.Amount.StringFixed(2) + "|" + string(x.Cadence)
}

var perCadence = map[string]map[Cadence]string{
	"ru": {Weekly: "в неделю", Monthly: "в месяц", Quarterly: "в квартал", HalfYearly: "в полгода", Yearly: "в год"},
	"en": {Weekly: "a week", Monthly: "a month", Quarterly: "a quarter", HalfYearly: "per half-year", Yearly: "a year"},
}

// priceLabel: «4,50 € в месяц» / «€4.50 a month».
func priceLabel(amount decimal.Decimal, currency string, c Cadence, locale string) string {
	if locale != "ru" {
		locale = "en"
	}
	return money(amount, currency, locale) + " " + perCadence[locale][c]
}

func money(amount decimal.Decimal, currency, locale string) string {
	sym := currency
	if currency == "" || currency == "EUR" {
		sym = "€"
	}
	n := amount.StringFixed(2)
	if locale != "ru" {
		if sym == "€" {
			return sym + n
		}
		return n + " " + sym
	}
	return strings.Replace(n, ".", ",", 1) + " " + sym
}

// dayLabel: the day of the month the subscription is charged on («3-го» / «on the 3rd»), for two
// subscriptions of one merchant, price and cadence.
func dayLabel(x Subscription, locale string) string {
	on := x.NextCharge
	if on == nil {
		on = x.LastCharge
	}
	if on == nil || x.Cadence == Weekly {
		return ""
	}
	n := on.Day()
	if x.Cadence != Monthly {
		if locale != "ru" {
			return "on " + on.Format("2 Jan")
		}
		return on.Format("02.01")
	}
	if locale != "ru" {
		suffix := "th"
		switch {
		case n%10 == 1 && n != 11:
			suffix = "st"
		case n%10 == 2 && n != 12:
			suffix = "nd"
		case n%10 == 3 && n != 13:
			suffix = "rd"
		}
		return fmt.Sprintf("on the %d%s", n, suffix)
	}
	return fmt.Sprintf("%d-го числа", n)
}

// ---- products from receipts ----

var (
	// «Your membership to Lernkanal», «You're now a patron of X», «Thank you for supporting X»,
	// «Deine Mitgliedschaft bei X», «Du unterstützt jetzt X», «Your subscription to X».
	productSubject = regexp.MustCompile(`(?i)(?:membership\s+(?:to|with|for|of)|mitgliedschaft\s+(?:bei|für|fuer|von)|` +
		`subscription\s+(?:to|for)|abonnement\s+(?:von|für|fuer|bei)|abo\s+(?:von|für|fuer|bei)|patron\s+of|` +
		`supporting|unterstützt(?:\s+jetzt)?|unterstuetzt(?:\s+jetzt)?|joined|beigetreten:?)\s+(.{2,80})`)
	// What follows the creator: «'s Patreon», «'s membership», « on Patreon», a parenthesis,
	// punctuation.
	productTail = regexp.MustCompile(`(?i)(?:['’]s\s+(?:patreon|membership|mitgliedschaft|subscription|abonnement|abo|page|seite)\b.*|` +
		`\s+(?:on|auf|bei)\s+patreon.*|\s*\(.*|[!.,;].*)$`)
	// Separators between a creator or app and its tier or plan: «Lernkanal – Supporter», «App: Pro».
	productSeps = regexp.MustCompile(`\s+[-–—|]\s+|:\s+`)
	// Receipt lines that are no product: plan and tier words alone («Membership», «Supporter»), …
	notProduct = regexp.MustCompile(`(?i)^(?:membership|mitgliedschaft|subscription|abonnement|abo|monthly|yearly|annual|` +
		`monatlich|jährlich|jaehrlich|supporter|unterstützer|unterstuetzer|patron|member|mitglied|plan|basic|standard|premium)\b`)
	// … and, anywhere in the line, tiers («€5 tier», «Tier 2»), tax, fees, totals, discounts, tips.
	notProductAny = regexp.MustCompile(`(?i)\b(?:tier|stufe|tax|taxes|vat|mwst|ust|umsatzsteuer|steuer|steuern|fee|fees|` +
		`gebühr|gebühren|gebuehr|gebuehren|subtotal|total|zwischensumme|summe|gesamt|gesamtbetrag|betrag|discount|rabatt|` +
		`credit|guthaben|tip|trinkgeld|refund|erstattung)\b`)
	// A subject's words that name nobody: «Supporting creators you love», «Your subscription to
	// Patreon has renewed».
	genericSubject = regexp.MustCompile(`(?i)^(?:creators?|kreative[nr]?|you|your|our|the|a|an|this|these|us|deine[nmr]?|ihre[nmr]?|unsere[nmr]?)\b`)
)

// productOf is the product a receipt names inside a platform subscription: its line items (the
// creator or the app, at most two), else the email subject («membership to X»; only for a receipt
// of the caller's own, private: the subject is the email's, §9.11). "" when it names none.
func productOf(p mailport.Payable, merchant string) string {
	var lines []string
	for _, it := range p.Items {
		if n := productName(it.Desc, merchant); n != "" && !containsFold(lines, n) {
			lines = append(lines, n)
		}
	}
	if len(lines) > 2 {
		lines = lines[:2]
	}
	if len(lines) > 0 {
		return truncateRunes(strings.Join(lines, " + "), 80)
	}
	if p.Visibility != "private" || p.EmailSubject == "" {
		return ""
	}
	m := productSubject.FindStringSubmatch(p.EmailSubject)
	if m == nil {
		return ""
	}
	n := productName(productTail.ReplaceAllString(strings.TrimSpace(m[1]), ""), merchant)
	// The subject speaks of the platform itself («… to Patreon has renewed») or of nobody.
	if n == "" || genericSubject.MatchString(n) || len(setOf(identityTokens(n)...)) == 0 {
		return ""
	}
	for _, w := range identityTokens(n) {
		if ownTokens(merchant)[w] {
			return ""
		}
	}
	return n
}

// ownTokens are the words of the merchant and its platform's neutral name.
func ownTokens(merchant string) map[string]bool {
	own := setOf(identityTokens(merchant)...)
	if p := platformOf(merchant); p != "" {
		for _, w := range identityTokens(platformNames[p]) {
			own[w] = true
		}
	}
	return own
}

// productName cleans one receipt line into a product name: without a tier or plan after it, the
// platform's own name, plan words, tax and totals; "" when nothing specific is left («Membership»,
// «Apple Services», «Patreon»).
func productName(s, merchant string) string {
	const trim = " \"'«»“”-–—:·"
	s = strings.Join(strings.Fields(s), " ")
	if m := productSubject.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	own := ownTokens(merchant)
	// The first part that names something specific: «Annual membership – Lernkanal» is Lernkanal.
	for _, seg := range productSeps.Split(s, -1) {
		seg = strings.Trim(productTail.ReplaceAllString(strings.Trim(seg, trim), ""), trim)
		if seg == "" || notProduct.MatchString(seg) || notProductAny.MatchString(seg) {
			continue
		}
		for _, w := range identityTokens(seg) {
			if !own[w] {
				return truncateRunes(seg, 60)
			}
		}
	}
	return ""
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
