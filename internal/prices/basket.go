package prices

import (
	"regexp"
	"strings"
)

// Baskets: the page leads with everyday purchases — groceries, drugstore, household — whose prices
// the owner wants to follow; every other product with a shelf price is «Прочее», shown apart and
// never mixed into the everyday summary or its inflation (§9.44).
const (
	BasketEveryday = "everyday"
	BasketOther    = "other"
)

// everydayByCategory decides a receipt's basket from the finance category of the booking that paid
// it: groceries (supermarket, drugstore, bakery and market) is everyday, any other spending
// category is not. decided=false when the category says nothing (none, cash withdrawals, transfers,
// income, «other»): the chain decides then.
func everydayByCategory(category string) (everyday, decided bool) {
	top, _, _ := strings.Cut(category, ".")
	switch top {
	case "":
		return false, false
	case "groceries":
		return true, true
	case "cash", "transfers", "income", "savings", "other":
		return false, false
	}
	// «Online shopping» and «other shopping» name how a payment went (a marketplace, PayPal), not
	// what it bought: a grocery delivery paid through PayPal is still groceries, so the chain decides.
	if category == "shopping.online" || category == "shopping.other" {
		return false, false
	}
	return false, true
}

// basketOf is a receipt's basket: by the category of its payment when finance has one, else by the
// chain (shop.go: REWE, EDEKA, Lidl, ALDI, dm, Rossmann…), else other. Mail extractions carry no
// merchant kind, so there is no third signal.
func basketOf(category string, shop Shop) string {
	if ev, ok := everydayByCategory(category); ok {
		if ev {
			return BasketEveryday
		}
		return BasketOther
	}
	if shop.Everyday {
		return BasketEveryday
	}
	return BasketOther
}

// Lines that are no repeatable product are left out altogether, in every basket: a ticket, a ride,
// a night or a city tax is another route, date or stay each time, and its «price change» says
// nothing about prices. Matched on the folded line (foldShop: lower case, umlauts folded, words
// between single spaces) as whole words, word prefixes (German compounds: «Fahrkartenautomat»)
// and word suffixes («Deutschlandticket», «Servicegebühr»).
var (
	travelWords = []string{"ticket", "tickets", "fahrkarte", "fahrschein", "fahrt", "einzelfahrt", "sparpreis",
		"supersparpreis", "flexpreis", "bahncard", "railcard", "flug", "flight", "flights", "boarding", "sitzplatz",
		"reservierung", "reservation", "gepaeck", "baggage", "luggage", "fare", "fares", "ride", "trip", "journey",
		"tageskarte", "wochenkarte", "monatskarte", "streifenkarte", "ovpay", "chipkaart",
		"uebernachtung", "uebernachtungen", "accommodation", "unterkunft", "hotel", "zimmer", "doppelzimmer",
		"einzelzimmer", "kurtaxe", "citytax", "kurbeitrag", "bettensteuer", "beherbergungssteuer",
		"tourismusabgabe", "gaestetaxe", "ortstaxe", "kulturfoerderabgabe", "fee", "fees", "surcharge", "zuschlag",
		"buchungsgebuehr", "servicegebuehr", "bearbeitungsgebuehr"}
	travelPrefixes = []string{"fahrkart", "fahrschein", "uebernachtung", "bahncard", "kurtaxe", "hotel", "ticket"}
	travelSuffixes = []string{"ticket", "tickets", "gebuehr", "reservierung", "fahrt", "taxe", "abgabe", "steuer", "karte"}
	// travelPhrases are word sequences («City Tax», «Pay as you go»).
	travelPhrases = []string{"city tax", "tourist tax", "taxe de sejour", "pay as you go", "seat reservation",
		"service fee", "booking fee", "service charge", "check in", "double room", "single room", "twin room",
		"standard room", "deluxe room", "room night"}
	// trainRe is a train number («ICE 597», «IC 2023»): the product code in capitals, the number
	// not followed by a decimal part («Lipton Ice 1,5l», «EC 1,5L» are drinks: trainNumber);
	// nightsRe a count of nights.
	trainRe  = regexp.MustCompile(`\b(?:ICE|IC|EC|IRE|TGV|RJ|NJ)\s?\d{1,4}\b`)
	nightsRe = regexp.MustCompile(`(?i)\b\d+\s*(?:x\s*)?(?:nights?|n[aä]chte|nacht|übernachtung(?:en)?|uebernachtung(?:en)?)\b`)
	// datedRe is a date or a date range in the line («04.05.2026», «07-05-2026», «2026-05-04»,
	// «04.05.–06.05.», «Mai 2026»): a line that carries its own date is a booking, not a product.
	// A range needs the date's closing dot or two-digit day and month: «Kartoffeln 1.5-2.5kg» is a
	// size. A month is a month's name («Marmelade 2024», «Mais 2000» are no dates).
	datedRe = regexp.MustCompile(`(?i)\b\d{1,2}[./-]\d{1,2}[./-](?:\d{4}|\d{2})\b|\b\d{4}-\d{2}-\d{2}\b|` +
		`\b\d{1,2}\.\d{1,2}\.\s*(?:-|–|bis)\s*\d{1,2}\.\d{1,2}\.?|\b\d{2}\.\d{2}\s*(?:-|–|bis)\s*\d{2}\.\d{2}\b|` +
		`\b(?:jan(?:uar|uary)?|feb(?:ruar|ruary)?|m(?:ä|ae)rz|mar(?:ch)?|apr(?:il)?|mai|may|jun[ie]?|jul[iy]?|` +
		`aug(?:ust)?|sep(?:t|tember)?|okt(?:ober)?|oct(?:ober)?|nov(?:ember)?|de[zc](?:ember)?)\.?\s+20\d{2}\b`)
)

// karteKeep are «…karte» words that are products (a greeting card, a SIM card, a memory card…):
// the suffix rule would take them for a pass.
var karteKeep = []string{"grusskarte", "glueckwunschkarte", "geburtstagskarte", "postkarte", "speicherkarte",
	"simkarte", "spielkarte", "landkarte", "weihnachtskarte", "geschenkkarte", "klappkarte", "trauerkarte"}

// notRepeatable says whether a line is no repeatable product: sold by a carrier, transit operator
// or place to stay, or a ticket, fare, ride, stay, tourist or city tax, service or booking fee, or
// a line that carries its own date — except a subscription's billing period («Speicherplan
// 01.05.–31.05.2026»): that is the same service every month, kept under «Подписки и сервисы».
// Fees, deposits and totals are already out (isProduct).
func notRepeatable(shop Shop, desc string) bool {
	if shop.Travel {
		return true
	}
	if trainNumber(desc) || nightsRe.MatchString(desc) {
		return true
	}
	if datedRe.MatchString(desc) && !isService(shop, desc) {
		return true
	}
	f := foldShop(desc)
	for _, p := range travelPhrases {
		if strings.Contains(f, " "+p+" ") {
			return true
		}
	}
	for _, w := range strings.Fields(f) {
		for _, t := range travelWords {
			if w == t {
				return true
			}
		}
		for _, p := range travelPrefixes {
			if strings.HasPrefix(w, p) {
				return true
			}
		}
		for _, sfx := range travelSuffixes {
			if len(w) > len(sfx)+2 && strings.HasSuffix(w, sfx) && !(sfx == "karte" && keepsKarte(w)) &&
				!(sfx == "steuer" && w == "mehrwertsteuer") {
				return true
			}
		}
	}
	return false
}

func keepsKarte(w string) bool {
	for _, k := range karteKeep {
		if strings.HasSuffix(w, k) {
			return true
		}
	}
	return false
}

// trainNumber says whether the line names a train («ICE 597»): a capitalised product code and a
// number with no decimal part after it.
func trainNumber(desc string) bool {
	for _, m := range trainRe.FindAllStringIndex(desc, -1) {
		rest := desc[m[1]:]
		if len(rest) >= 2 && (rest[0] == ',' || rest[0] == '.') && rest[1] >= '0' && rest[1] <= '9' {
			continue
		}
		return true
	}
	return false
}
