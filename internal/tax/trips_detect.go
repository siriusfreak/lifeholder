package tax

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Detection of the trips register (pure; trips_service.go feeds it the owner's own sources).
// Trips come from the calendar's business-trip runs (calendar/port.Trip: away days joined by
// overnight stays, with the marking event's title and location); costs from the owner's mail
// receipts, documents and bookings whose merchant is a carrier, a hotel or a parking/toll operator
// and whose date fits the trip (tickets and hotel bookings are often bought weeks ahead: those count
// only when they name the destination); employer reimbursements from credits whose text says
// Reisekosten/Spesen in the weeks after a trip. Nothing here is certain: every match is a
// suggestion the owner can exclude.

var (
	reTransport = regexp.MustCompile(`deutsche bahn|db fernverkehr|db vertrieb|db regio|bahn\.de|\bdb\b|flixbus|flixtrain|` +
		`lufthansa|eurowings|ryanair|easyjet|condor|wizz ?air|\bklm\b|air france|british airways|swiss intl|swiss air|` +
		`austrian airlines|turkish airlines|\bsas\b|norwegian air|tuifly|\bomio\b|trainline|(?:^|[^\p{L}\p{N}_])öbb\b|\boebb\b|\bsbb\b|sncf|` +
		`trenitalia|renfe|eurostar|nightjet|\bsixt\b|europcar|hertz|\bavis\b|enterprise rent|\buber\b|\bbolt\b|free ?now|\btaxi\b|` +
		`miles mobility|share now|bahncard`)
	reLodging = regexp.MustCompile(`hotel|motel one|marriott|hilton|accor|\bibis\b|novotel|mercure|nh hotel|b&b|premier inn|` +
		`holiday inn|radisson|hyatt|best western|leonardo hotel|meininger|a&o hostel|hostel|\bpension\b|booking\.com|airbnb|\bhrs\b|` +
		`expedia|hotels\.com|gästehaus|aparthotel|übernachtung|uebernachtung`)
	reTravelOther = regexp.MustCompile(`parkhaus|parkgebühr|parken|park ?& ?ride|apcoa|contipark|q-park|easypark|parkster|` +
		`\bmaut\b|\btoll\b|gepäck|luggage`)
	// reNotTravel are payments a travel word appears in that are no travel cost: pension funds and
	// insurers (bAV is R035), food delivery.
	reNotTravel = regexp.MustCompile(`pensionskasse|pensionsfonds|\bbav\b|altersvorsorge|versicherung|insurance|` +
		`allianz|pension ?partners|uber ?eats|bolt ?food|lieferando|\bwolt\b|deliveroo|\brente\b`)
	reRemoval = regexp.MustCompile(`umzug|spedition|möbeltransport|moebeltransport|movinga|moving company|umzugshelfer|` +
		`transporter ?miete|transportermiete|umzugswagen|umzugskarton`)
	reReimbursement = regexp.MustCompile(`reisekosten|spesen|reisekostenabrechnung|travel expense|expense reimbursement|` +
		`auslagenerstattung|erstattung reise|reiseabrechnung`)
	reBreakfast = regexp.MustCompile(`frühstück|fruehstueck|breakfast|inkl\.? ?fr\b`)
	rePostcode  = regexp.MustCompile(`\b\d{4,5}\s+([\p{L}][\p{L} .\-]+)`)
)

// travelKind classifies a merchant text; "" = not a travel cost.
func travelKind(text string) CostKind {
	t := strings.ToLower(text)
	switch {
	case reNotTravel.MatchString(t):
		return ""
	case reLodging.MatchString(t):
		return CostLodging
	case reTransport.MatchString(t):
		return CostTransport
	case reTravelOther.MatchString(t):
		return CostOther
	}
	return ""
}

// placeAliases maps lower-case names of places (German, English, Russian; capitals and the cities
// with their own BMF rate) to the BMF key. Germany maps to "".
var placeAliases = map[string]string{
	"deutschland": "", "germany": "", "германия": "",
	"österreich": "Österreich", "oesterreich": "Österreich", "austria": "Österreich", "австрия": "Österreich", "wien": "Österreich", "vienna": "Österreich", "вена": "Österreich",
	"schweiz": "Schweiz | im Übrigen", "switzerland": "Schweiz | im Übrigen", "швейцария": "Schweiz | im Übrigen", "zürich": "Schweiz | im Übrigen", "zurich": "Schweiz | im Übrigen",
	"genf": "Schweiz | Genf", "geneva": "Schweiz | Genf", "genève": "Schweiz | Genf", "женева": "Schweiz | Genf", "bern": "Schweiz | Bern", "берн": "Schweiz | Bern",
	"frankreich": "Frankreich | im Übrigen", "france": "Frankreich | im Übrigen", "франция": "Frankreich | im Übrigen",
	"paris": "Frankreich | Paris sowie die Departments 77, 78, 91 bis 95", "париж": "Frankreich | Paris sowie die Departments 77, 78, 91 bis 95",
	"italien": "Italien | im Übrigen", "italy": "Italien | im Übrigen", "италия": "Italien | im Übrigen",
	"mailand": "Italien | Mailand", "milan": "Italien | Mailand", "milano": "Italien | Mailand", "милан": "Italien | Mailand",
	"rom": "Italien | Rom", "rome": "Italien | Rom", "roma": "Italien | Rom", "рим": "Italien | Rom",
	"spanien": "Spanien | im Übrigen", "spain": "Spanien | im Übrigen", "испания": "Spanien | im Übrigen",
	"madrid": "Spanien | Madrid", "мадрид": "Spanien | Madrid", "barcelona": "Spanien | Barcelona", "барселона": "Spanien | Barcelona",
	"palma": "Spanien | Palma de Mallorca", "mallorca": "Spanien | Palma de Mallorca",
	"niederlande": "Niederlande", "netherlands": "Niederlande", "нидерланды": "Niederlande", "amsterdam": "Niederlande", "амстердам": "Niederlande", "rotterdam": "Niederlande",
	"belgien": "Belgien", "belgium": "Belgien", "бельгия": "Belgien", "brüssel": "Belgien", "brussels": "Belgien", "брюссель": "Belgien",
	"luxemburg": "Luxemburg", "luxembourg": "Luxemburg", "люксембург": "Luxemburg",
	"polen": "Polen | im Übrigen", "poland": "Polen | im Übrigen", "польша": "Polen | im Übrigen",
	"warschau": "Polen | Warschau", "warsaw": "Polen | Warschau", "варшава": "Polen | Warschau",
	"breslau": "Polen | Breslau", "wrocław": "Polen | Breslau", "wroclaw": "Polen | Breslau", "вроцлав": "Polen | Breslau",
	"tschechien": "Tschechische Republik", "czech republic": "Tschechische Republik", "czechia": "Tschechische Republik", "чехия": "Tschechische Republik", "prag": "Tschechische Republik", "prague": "Tschechische Republik", "прага": "Tschechische Republik",
	"dänemark": "Dänemark", "denmark": "Dänemark", "дания": "Dänemark", "kopenhagen": "Dänemark", "copenhagen": "Dänemark",
	"schweden": "Schweden", "sweden": "Schweden", "швеция": "Schweden", "stockholm": "Schweden",
	"norwegen": "Norwegen", "norway": "Norwegen", "норвегия": "Norwegen", "oslo": "Norwegen",
	"finnland": "Finnland", "finland": "Finnland", "финляндия": "Finnland", "helsinki": "Finnland",
	"irland": "Irland", "ireland": "Irland", "ирландия": "Irland", "dublin": "Irland",
	"portugal": "Portugal", "португалия": "Portugal", "lissabon": "Portugal", "lisbon": "Portugal",
	"griechenland": "Griechenland | im Übrigen", "greece": "Griechenland | im Übrigen", "греция": "Griechenland | im Übrigen", "athen": "Griechenland | Athen", "athens": "Griechenland | Athen",
	"ungarn": "Ungarn", "hungary": "Ungarn", "венгрия": "Ungarn", "budapest": "Ungarn",
	"kroatien": "Kroatien", "croatia": "Kroatien", "хорватия": "Kroatien", "zagreb": "Kroatien",
	"rumänien": "Rumänien | im Übrigen", "romania": "Rumänien | im Übrigen", "румыния": "Rumänien | im Übrigen", "bukarest": "Rumänien | Bukarest", "bucharest": "Rumänien | Bukarest",
	"bulgarien": "Bulgarien", "bulgaria": "Bulgarien", "болгария": "Bulgarien", "sofia": "Bulgarien",
	"serbien": "Serbien", "serbia": "Serbien", "сербия": "Serbien", "belgrad": "Serbien", "belgrade": "Serbien",
	"slowakei": "Slowakische Republik", "slovakia": "Slowakische Republik", "bratislava": "Slowakische Republik",
	"slowenien": "Slowenien", "slovenia": "Slowenien", "ljubljana": "Slowenien",
	"estland": "Estland", "estonia": "Estland", "эстония": "Estland", "tallinn": "Estland",
	"lettland": "Lettland", "latvia": "Lettland", "латвия": "Lettland", "riga": "Lettland", "рига": "Lettland",
	"litauen": "Litauen", "lithuania": "Litauen", "литва": "Litauen", "vilnius": "Litauen", "вильнюс": "Litauen",
	"zypern": "Zypern", "cyprus": "Zypern", "кипр": "Zypern", "limassol": "Zypern",
	"malta": "Malta", "мальта": "Malta", "montenegro": "Montenegro", "черногория": "Montenegro",
	"türkei": "Türkei | im Übrigen", "turkey": "Türkei | im Übrigen", "türkiye": "Türkei | im Übrigen", "турция": "Türkei | im Übrigen", "istanbul": "Türkei | im Übrigen", "стамбул": "Türkei | im Übrigen",
	"ankara": "Türkei | Ankara", "izmir": "Türkei | Izmir",
	"vereinigtes königreich": "Vereinigtes Königreich von Großbritannien und Nordirland | im Übrigen", "united kingdom": "Vereinigtes Königreich von Großbritannien und Nordirland | im Übrigen",
	"großbritannien": "Vereinigtes Königreich von Großbritannien und Nordirland | im Übrigen", "england": "Vereinigtes Königreich von Großbritannien und Nordirland | im Übrigen", "великобритания": "Vereinigtes Königreich von Großbritannien und Nordirland | im Übrigen",
	"london": "Vereinigtes Königreich von Großbritannien und Nordirland | London", "лондон": "Vereinigtes Königreich von Großbritannien und Nordirland | London",
	"usa": "Vereinigte Staaten von Amerika (USA) | im Übrigen", "united states": "Vereinigte Staaten von Amerika (USA) | im Übrigen", "сша": "Vereinigte Staaten von Amerika (USA) | im Übrigen",
	"new york": "Vereinigte Staaten von Amerika (USA) | New York City", "нью-йорк": "Vereinigte Staaten von Amerika (USA) | New York City",
	"san francisco": "Vereinigte Staaten von Amerika (USA) | San Francisco", "boston": "Vereinigte Staaten von Amerika (USA) | Boston",
	"chicago": "Vereinigte Staaten von Amerika (USA) | Chicago", "los angeles": "Vereinigte Staaten von Amerika (USA) | Los Angeles",
	"miami": "Vereinigte Staaten von Amerika (USA) | Miami", "houston": "Vereinigte Staaten von Amerika (USA) | Houston",
	"atlanta": "Vereinigte Staaten von Amerika (USA) | Atlanta", "washington": "Vereinigte Staaten von Amerika (USA) | Washington, D. C.",
	"kanada": "Kanada | im Übrigen", "canada": "Kanada | im Übrigen", "toronto": "Kanada | Toronto", "vancouver": "Kanada | Vancouver", "ottawa": "Kanada | Ottawa",
	"russland": "Russische Föderation | im Übrigen", "russia": "Russische Föderation | im Übrigen", "россия": "Russische Föderation | im Übrigen",
	"moskau": "Russische Föderation | Moskau", "moscow": "Russische Föderation | Moskau", "москва": "Russische Föderation | Moskau",
	"sankt petersburg": "Russische Föderation | St. Petersburg", "st. petersburg": "Russische Föderation | St. Petersburg", "saint petersburg": "Russische Föderation | St. Petersburg", "санкт-петербург": "Russische Föderation | St. Petersburg",
	"ukraine": "Ukraine", "украина": "Ukraine", "kiew": "Ukraine", "kyiv": "Ukraine", "киев": "Ukraine",
	"weißrussland": "Weißrussland", "belarus": "Weißrussland", "беларусь": "Weißrussland", "minsk": "Weißrussland",
	"kasachstan": "Kasachstan", "kazakhstan": "Kasachstan", "казахстан": "Kasachstan", "almaty": "Kasachstan", "astana": "Kasachstan",
	"georgien": "Georgien", "georgia": "Georgien", "грузия": "Georgien", "tiflis": "Georgien", "tbilisi": "Georgien", "тбилиси": "Georgien",
	"armenien": "Armenien", "armenia": "Armenien", "армения": "Armenien", "eriwan": "Armenien", "yerevan": "Armenien", "ереван": "Armenien",
	"usbekistan": "Usbekistan", "uzbekistan": "Usbekistan", "узбекистан": "Usbekistan", "taschkent": "Usbekistan", "tashkent": "Usbekistan",
	"israel": "Israel", "израиль": "Israel", "tel aviv": "Israel",
	"vereinigte arabische emirate": "Vereinigte Arabische Emirate", "uae": "Vereinigte Arabische Emirate", "dubai": "Vereinigte Arabische Emirate", "дубай": "Vereinigte Arabische Emirate", "abu dhabi": "Vereinigte Arabische Emirate",
	"japan": "Japan | im Übrigen", "япония": "Japan | im Übrigen", "tokio": "Japan | Tokio", "tokyo": "Japan | Tokio", "osaka": "Japan | Osaka",
	"china": "China | im Übrigen", "китай": "China | im Übrigen", "peking": "China | Peking", "beijing": "China | Peking", "shanghai": "China | Shanghai", "hongkong": "China | Hongkong", "hong kong": "China | Hongkong",
	"indien": "Indien | im Übrigen", "india": "Indien | im Übrigen", "mumbai": "Indien | Mumbai", "bangalore": "Indien | Bangalore", "bengaluru": "Indien | Bangalore", "neu delhi": "Indien | Neu Delhi", "new delhi": "Indien | Neu Delhi",
	"singapur": "Singapur", "singapore": "Singapur", "сингапур": "Singapur",
}

// germanPlace matches a German address ("20095 Hamburg") or a German city in the text.
var germanCities = []string{"berlin", "hamburg", "münchen", "munich", "köln", "cologne", "frankfurt", "stuttgart", "düsseldorf",
	"leipzig", "dresden", "hannover", "nürnberg", "bremen", "essen", "dortmund", "bonn", "mannheim", "karlsruhe", "potsdam"}

// guessPlace reads the destination and its BMF key from a calendar trip's location and title. The
// key is "" for Germany or when no foreign place is named (the owner corrects it).
func guessPlace(title, location string) (destination, rateKey string) {
	text := strings.ToLower(location + " " + title)
	// A city with its own rate beats its country ("Paris, France"); otherwise the longest name wins.
	best, bestScore := "", 0
	found := false
	for alias, key := range placeAliases {
		if !containsWord(text, alias) {
			continue
		}
		score := len(alias)
		if isCityKey(key) {
			score += 1000
		}
		if score > bestScore || (score == bestScore && key < best) {
			best, bestScore, found = key, score, true
		}
	}
	destination = placeName(location)
	if destination == "" {
		destination = strings.TrimSpace(title)
	}
	if !found {
		return truncate(destination, 200), ""
	}
	return truncate(destination, 200), best
}

// isCityKey reports whether a BMF key is a city with its own rate (not a country or its rest).
func isCityKey(key string) bool {
	return strings.Contains(key, " | ") && !strings.HasSuffix(key, " | im Übrigen")
}

// placeName is the city of a location: the place after a postcode, else the last part that is not
// a country, else the first part.
func placeName(loc string) string {
	loc = strings.TrimSpace(loc)
	if loc == "" {
		return ""
	}
	if m := rePostcode.FindStringSubmatch(loc); m != nil {
		return strings.TrimSpace(strings.Split(m[1], ",")[0])
	}
	parts := strings.Split(loc, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		p := strings.TrimSpace(parts[i])
		if p == "" {
			continue
		}
		if key, ok := placeAliases[strings.ToLower(p)]; ok && !isCityKey(key) && key != "" && i > 0 {
			continue // a country after the city
		}
		if strings.EqualFold(p, "germany") || strings.EqualFold(p, "deutschland") {
			continue
		}
		return p
	}
	return strings.TrimSpace(parts[0])
}

// containsWord reports whether text contains word on word boundaries (letters and digits of any
// script are word characters).
func containsWord(text, word string) bool {
	t, w := []rune(text), []rune(word)
	isWord := func(i int) bool { return i >= 0 && i < len(t) && (unicode.IsLetter(t[i]) || unicode.IsDigit(t[i])) }
	for i := 0; i+len(w) <= len(t); i++ {
		if string(t[i:i+len(w)]) == word && !isWord(i-1) && !isWord(i+len(w)) {
			return true
		}
	}
	return false
}

// placeTokens are the words of a destination that identify it in a receipt (≥ 4 letters).
func placeTokens(dest string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(dest), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len([]rune(f)) >= 4 && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// CostCandidate is a possible trip cost from one of the owner's sources.
type CostCandidate struct {
	SourceKind string
	SourceID   uuid.UUID
	Label      string
	On         time.Time
	Amount     decimal.Decimal
	Kind       CostKind
	Text       string // lower-case merchant and line text, to find the destination
	Breakfast  bool
	Docs       []uuid.UUID // a mail's documents made from its attachments (the same receipt)
}

// CandidateFromMail turns a mail receipt/invoice into a candidate (ok false when not travel or
// without a total).
func CandidateFromMail(m MailPurchase) (CostCandidate, bool) {
	if m.Total == nil || m.Date == nil || !m.Total.IsPositive() || (m.Currency != "" && m.Currency != "EUR") {
		return CostCandidate{}, false
	}
	text := m.Merchant
	for _, it := range m.Items {
		text += " " + it.Desc
	}
	c, ok := candidate(CostSourceMail, m.ID, m.Merchant, *m.Date, *m.Total, text)
	c.Docs = m.DocumentIDs
	return c, ok
}

// CandidateFromDocument turns a receipt/invoice document into a candidate.
func CandidateFromDocument(d DocumentPurchase) (CostCandidate, bool) {
	if d.Total == nil || d.IssuedOn == nil || !d.Total.IsPositive() || (d.Currency != "" && d.Currency != "EUR") {
		return CostCandidate{}, false
	}
	text := d.IssuerName + " " + d.Title
	for _, it := range d.Items {
		text += " " + it.Desc
	}
	label := d.IssuerName
	if label == "" {
		label = d.Title
	}
	return candidate(CostSourceDocument, d.ID, label, *d.IssuedOn, *d.Total, text)
}

// CandidateFromOutflow turns a booking into a cost (a payment) or a reimbursement (a credit whose
// text says Reisekosten/Spesen).
func CandidateFromOutflow(o Outflow) (CostCandidate, bool) {
	if o.IsTransfer || o.StoryNone || (o.Currency != "" && o.Currency != "EUR") {
		return CostCandidate{}, false
	}
	text := o.Name + " " + o.MerchantName + " " + o.Purpose
	label := o.MerchantName
	if label == "" {
		label = o.Name
	}
	if o.Amount.IsPositive() {
		if !reReimbursement.MatchString(strings.ToLower(text)) {
			return CostCandidate{}, false
		}
		return CostCandidate{SourceKind: CostSourceTransaction, SourceID: o.ID, Label: truncate(label, 200), On: o.BookingDate,
			Amount: o.Amount, Kind: CostReimbursement, Text: strings.ToLower(text)}, true
	}
	return candidate(CostSourceTransaction, o.ID, label, o.BookingDate, o.Amount.Neg(), text)
}

func candidate(kind string, id uuid.UUID, label string, on time.Time, amount decimal.Decimal, text string) (CostCandidate, bool) {
	k := travelKind(text)
	removal := reRemoval.MatchString(strings.ToLower(text))
	if k == "" && !removal {
		return CostCandidate{}, false
	}
	if k == "" {
		k = CostRemoval
	}
	lt := strings.ToLower(text)
	return CostCandidate{SourceKind: kind, SourceID: id, Label: truncate(strings.TrimSpace(label), 200), On: on,
		Amount: amount, Kind: k, Text: lt, Breakfast: k == CostLodging && reBreakfast.MatchString(lt)}, true
}

// dedupeCandidates keeps one candidate per payment:
//   - a document made from a mail's attachment is the mail's receipt (MailPurchase.DocumentIDs);
//   - two receipts of the same kind and amount within a day are one payment when they are a mail and
//     a document, or two mails of one merchant (a booking confirmation and its invoice); the mail,
//     then the earlier, is kept (two tickets of one price bought separately stay two when their
//     merchant is unknown);
//   - a booking whose amount equals a receipt's within a week is that receipt's payment.
func dedupeCandidates(cands []CostCandidate) []CostCandidate {
	attached := map[uuid.UUID]bool{}
	for _, c := range cands {
		for _, d := range c.Docs {
			attached[d] = true
		}
	}
	receipt := func(c CostCandidate) bool {
		return c.SourceKind != CostSourceTransaction && !(c.SourceKind == CostSourceDocument && attached[c.SourceID])
	}
	before := func(a, b CostCandidate) bool { // a is kept rather than b
		if (a.SourceKind == CostSourceMail) != (b.SourceKind == CostSourceMail) {
			return a.SourceKind == CostSourceMail
		}
		if !a.On.Equal(b.On) {
			return a.On.Before(b.On)
		}
		return a.SourceID.String() < b.SourceID.String()
	}
	var out []CostCandidate
	for _, c := range cands {
		switch {
		case c.Kind == CostReimbursement && c.SourceKind == CostSourceTransaction:
			// The payout of an expense statement in mail (§9.85) is that statement's reimbursement:
			// the same amount credited in the weeks after the trip's end.
			if slices.ContainsFunc(cands, func(o CostCandidate) bool {
				return o.Kind == CostReimbursement && o.SourceKind == CostSourceEmail && o.Amount.Equal(c.Amount) &&
					!c.On.Before(o.On.AddDate(0, 0, -7)) && !c.On.After(o.On.AddDate(0, 0, reimbursementWindow))
			}) {
				continue
			}
		case c.Kind == CostReimbursement:
		case c.SourceKind == CostSourceDocument && attached[c.SourceID]:
			continue
		case c.SourceKind != CostSourceTransaction:
			if slices.ContainsFunc(cands, func(o CostCandidate) bool {
				return receipt(o) && o.SourceID != c.SourceID && o.Kind == c.Kind && o.Amount.Equal(c.Amount) &&
					absDays(o.On, c.On) <= 1 && sameSender(o, c) && before(o, c)
			}) {
				continue
			}
		default:
			if slices.ContainsFunc(cands, func(o CostCandidate) bool {
				return o.SourceKind != CostSourceTransaction && o.Amount.Equal(c.Amount) && absDays(o.On, c.On) <= 7
			}) {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// sameSender reports whether two receipts can be the same payment's: a mail and a document, or two
// receipts with the same known merchant.
func sameSender(a, b CostCandidate) bool {
	if a.SourceKind != b.SourceKind {
		return true
	}
	la, lb := normEmployer(a.Label), normEmployer(b.Label)
	return la != "" && la == lb
}

// earlyBooking is how far ahead a ticket or a hotel may be bought and still count for a trip, when
// its text names the destination.
const earlyBooking = 60

// reimbursementWindow is how long after a trip an employer's credit is linked to it.
const reimbursementWindow = 75

// tripDistance is how well a candidate fits a trip: 0 inside, a small number of days around it,
// -1 when it does not fit.
func tripDistance(t Trip, c CostCandidate) int {
	day := func(x time.Time) time.Time { return time.Date(x.Year(), x.Month(), x.Day(), 0, 0, 0, 0, time.UTC) }
	on, start, end := day(c.On), day(t.StartOn), day(t.EndOn)
	before := int(start.Sub(on).Hours() / 24) // > 0: bought before the trip
	after := int(on.Sub(end).Hours() / 24)    // > 0: after the trip
	names := false
	for _, tok := range placeTokens(t.Destination) {
		if strings.Contains(c.Text, tok) {
			names = true
		}
	}
	switch c.Kind {
	case CostReimbursement:
		if c.SourceKind == CostSourceEmail {
			// An expense statement is dated on the last day of the trip it settles: it belongs to the
			// trip that day falls in (the calendar's trip may differ by a travel day).
			if before <= 1 && after <= 1 {
				return max(0, before, after)
			}
			return -1
		}
		if after >= 0 && after <= reimbursementWindow {
			return after
		}
		return -1
	case CostLodging:
		if before <= 1 && after <= 3 {
			return max(0, before, after)
		}
	case CostTransport:
		if before <= 3 && after <= 1 {
			return max(0, before, after)
		}
	case CostOther:
		if before <= 0 && after <= 0 {
			return 0
		}
		return -1
	default:
		return -1
	}
	if names && before > 0 && before <= earlyBooking {
		return before
	}
	return -1
}

// MatchCosts assigns each candidate to the trip it fits best (ties: the earlier trip). Removal
// costs never go to a trip.
func MatchCosts(trips []Trip, cands []CostCandidate) map[int][]CostCandidate {
	out := map[int][]CostCandidate{}
	for _, c := range dedupeCandidates(cands) {
		if c.Kind == CostRemoval {
			continue
		}
		best, bestD := -1, 0
		for i, t := range trips {
			d := tripDistance(t, c)
			if d < 0 {
				continue
			}
			if best < 0 || d < bestD {
				best, bestD = i, d
			}
		}
		if best >= 0 {
			out[best] = append(out[best], c)
		}
	}
	return out
}

// moveWindow is how far a removal invoice may be from the moving day.
const moveWindow = 45

// MatchRemoval returns the removal candidates around a moving day.
func MatchRemoval(day time.Time, cands []CostCandidate) []CostCandidate {
	var out []CostCandidate
	for _, c := range dedupeCandidates(cands) {
		if c.Kind == CostRemoval && absDays(c.On, day) <= moveWindow {
			out = append(out, c)
		}
	}
	return out
}

// --- moves: an address change that coincides with a new employer ---

// RentContract is a rent contract of the household (contracts register): when its charges started
// and stopped.
type RentContract struct {
	ID          uuid.UUID
	FirstCharge *time.Time
	LastCharge  *time.Time
	Ended       bool
}

// EmployerStart is when the owner's wages from an employer start in the payroll data.
type EmployerStart struct {
	Employer string
	Start    time.Time // first day of the first month with wages
	New      bool      // no wages from this employer in the year before
}

// employerStarts reads, from this and last year's wage summaries of the owner, each employer of the
// year with its first month; New when it paid nothing the year before.
func employerStarts(owner uuid.UUID, year int, cur, prev []WageSummary) []EmployerStart {
	prevNames := map[string]bool{}
	for _, w := range prev {
		if w.UserID == owner {
			prevNames[normEmployer(w.Employer)] = true
		}
	}
	var out []EmployerStart
	for _, w := range cur {
		if w.UserID != owner || w.Employer == "" {
			continue
		}
		first := 13
		for _, m := range w.PayslipMonths {
			first = min(first, m)
		}
		for _, s := range w.CertificateSpans {
			first = min(first, s.From)
		}
		if first == 13 {
			first = 1
		}
		out = append(out, EmployerStart{Employer: w.Employer, Start: time.Date(year, time.Month(first), 1, 0, 0, 0, 0, time.UTC),
			New: !prevNames[normEmployer(w.Employer)]})
	}
	return out
}

func normEmployer(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// moveCoincidence is how close a new rent and a new employer must be (months) to suggest a move
// for the job.
const moveCoincidence = 6

// DetectMoves returns the moving days in year: a rent contract whose charges start in the year
// while another one's stop within three months, within six months of a new employer's first wages
// (R 9.9 LStR: a move for a new job is beruflich veranlasst; the owner confirms the reason).
func DetectMoves(year int, rents []RentContract, employers []EmployerStart) []time.Time {
	var out []time.Time
	for _, r := range rents {
		if r.FirstCharge == nil || r.FirstCharge.Year() != year {
			continue
		}
		moved := false
		for _, o := range rents {
			if o.ID == r.ID || o.LastCharge == nil {
				continue
			}
			if absDays(*o.LastCharge, *r.FirstCharge) <= 92 {
				moved = true
			}
		}
		if !moved {
			continue
		}
		job := slices.ContainsFunc(employers, func(e EmployerStart) bool {
			return e.New && absDays(e.Start, *r.FirstCharge) <= moveCoincidence*31
		})
		if !job {
			continue
		}
		day := time.Date(r.FirstCharge.Year(), r.FirstCharge.Month(), r.FirstCharge.Day(), 0, 0, 0, 0, time.UTC)
		if !slices.ContainsFunc(out, func(d time.Time) bool { return d.Equal(day) }) {
			out = append(out, day)
		}
	}
	return out
}
