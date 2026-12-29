package receivables

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
)

// rentCategory is finance's category of rent payments.
const rentCategory = "housing.rent"

// Kaution bounds: §551 Abs. 1 BGB allows up to three months' net rent; rent groups are warm rents,
// so the first transfer to the landlord between 1.5 and 3.5 rents is the Kaution.
var (
	depositMinFactor = decimal.RequireFromString("1.5")
	depositMaxFactor = decimal.RequireFromString("3.5")
	depositMinAmount = decimal.NewFromInt(200)
)

// depositWords name a Kaution in a booking's purpose or payee.
var depositWords = regexp.MustCompile(`(?i)(miet)?kaution|mietsicherheit|sicherheitsleistung|kautionskonto`)

// rentGroup is the rent paid to one IBAN.
type rentGroup struct {
	IBAN      string
	Name      string
	Rent      decimal.Decimal // median absolute amount
	First     time.Time
	Last      time.Time
	Count     int
	AccountID uuid.UUID
}

// rentGroups groups the caller's own rent debits by the payee's IBAN (at least two payments).
func rentGroups(own []finport.Booking) map[string]rentGroup {
	by := map[string][]finport.Booking{}
	for _, b := range own {
		iban := normIBAN(b.CounterpartyIBAN)
		if b.CategoryKey != rentCategory || !b.Amount.IsNegative() || iban == "" || b.IsTransfer {
			continue
		}
		by[iban] = append(by[iban], b)
	}
	out := map[string]rentGroup{}
	for iban, bs := range by {
		if len(bs) < 2 {
			continue
		}
		slices.SortFunc(bs, func(a, b finport.Booking) int { return a.BookingDate.Compare(b.BookingDate) })
		amounts := make([]decimal.Decimal, len(bs))
		for i, b := range bs {
			amounts[i] = b.Amount.Abs()
		}
		slices.SortFunc(amounts, func(a, b decimal.Decimal) int { return a.Cmp(b) })
		out[iban] = rentGroup{IBAN: iban, Name: bs[len(bs)-1].Name, Rent: amounts[len(amounts)/2], First: bs[0].BookingDate,
			Last: bs[len(bs)-1].BookingDate, Count: len(bs), AccountID: bs[len(bs)-1].AccountID}
	}
	return out
}

// depositCandidate is a booking that looks like a Kaution paid.
type depositCandidate struct {
	Booking finport.Booking
	IBAN    string
	// Amount is the Kaution in the booking: all of it, or without the first month's rent when one
	// transfer paid both (no separate rent that month).
	Amount decimal.Decimal
}

// detectDeposits finds Kautionen among the caller's own bookings: a debit naming a Kaution, or the
// first transfer to a landlord's IBAN (rent paid there at least twice) of 1.5–3.5 rents, from four
// months before the first rent to two months after it (a history that starts later says nothing).
func detectDeposits(own []finport.Booking) []depositCandidate {
	seen := map[uuid.UUID]bool{}
	var out []depositCandidate
	add := func(b finport.Booking, amount decimal.Decimal) {
		if !seen[b.ID] {
			seen[b.ID] = true
			out = append(out, depositCandidate{Booking: b, IBAN: normIBAN(b.CounterpartyIBAN), Amount: amount})
		}
	}
	for _, b := range own {
		if b.Amount.IsNegative() && !b.IsTransfer && b.Amount.Abs().GreaterThanOrEqual(depositMinAmount) &&
			b.Currency == "EUR" && depositWords.MatchString(b.Purpose+" "+b.Name) {
			add(b, b.Amount.Abs())
		}
	}
	groups := rentGroups(own)
	ibans := make([]string, 0, len(groups))
	for k := range groups {
		ibans = append(ibans, k)
	}
	slices.Sort(ibans)
	for _, iban := range ibans {
		g := groups[iban]
		lo, hi := g.Rent.Mul(depositMinFactor), g.Rent.Mul(depositMaxFactor)
		var best *finport.Booking
		for i, b := range own {
			a := b.Amount.Abs()
			if normIBAN(b.CounterpartyIBAN) != iban || !b.Amount.IsNegative() || b.IsTransfer || b.Currency != "EUR" ||
				a.LessThan(lo) || a.GreaterThan(hi) || a.LessThan(depositMinAmount) ||
				b.BookingDate.Before(g.First.AddDate(0, -4, 0)) || b.BookingDate.After(g.First.AddDate(0, 2, 0)) {
				continue
			}
			if best == nil || b.BookingDate.Before(best.BookingDate) {
				best = &own[i]
			}
		}
		if best != nil {
			add(*best, depositPart(*best, g, own))
		}
	}
	slices.SortFunc(out, func(a, b depositCandidate) int {
		return cmp.Or(a.Booking.BookingDate.Compare(b.Booking.BookingDate), cmp.Compare(a.Booking.ID.String(), b.Booking.ID.String()))
	})
	return out
}

// depositPart is the Kaution in the first transfer to a landlord: without the first month's rent
// only when the transfer is more than a Kaution can be (over three rents: the legal maximum is
// three cold rents), the regular rent starts within 45 days after it, and nothing else went to the
// landlord within 25 days of it (a separate or prorated first rent). The rent taken off is the
// first one paid, not the median (later rises), and what is left must still be a Kaution.
func depositPart(b finport.Booking, g rentGroup, own []finport.Booking) decimal.Decimal {
	a := b.Amount.Abs()
	// The first rent after the transfer (the transfer itself may be booked as rent).
	var first *finport.Booking
	for i, o := range own {
		if o.ID == b.ID || normIBAN(o.CounterpartyIBAN) != g.IBAN || o.CategoryKey != rentCategory || !o.Amount.IsNegative() ||
			o.IsTransfer || o.BookingDate.Before(b.BookingDate) {
			continue
		}
		if first == nil || o.BookingDate.Before(first.BookingDate) {
			first = &own[i]
		}
	}
	if first == nil || first.BookingDate.Sub(b.BookingDate).Hours()/24 > 45 {
		return a // the Kaution went long before the move-in
	}
	rent := first.Amount.Abs()
	if a.LessThanOrEqual(rent.Mul(decimal.NewFromInt(3))) {
		return a
	}
	rest := a.Sub(rent)
	if rest.LessThan(rent.Mul(depositMinFactor)) {
		return a
	}
	for _, o := range own {
		if o.ID == b.ID || normIBAN(o.CounterpartyIBAN) != g.IBAN || !o.Amount.IsNegative() {
			continue
		}
		if days := o.BookingDate.Sub(b.BookingDate).Hours() / 24; days > -25 && days < 25 {
			return a // the first rent (or a prorated part) went separately
		}
	}
	return rest
}

// rentStopGrace: rent paid to the IBAN stopped this long ago means the tenancy ended.
const rentStopGrace = 62

// moveOut decides when the tenancy of a Kaution ended: the rent contract's end (the contract set on
// the receivable, else the one whose name the landlord's shares, else the only one), else the end of
// the month of the last rent paid to the landlord's IBAN when it stopped two months ago (estimated).
// It also returns the contract it used. A tenancy that ended before the Kaution was paid is an
// earlier flat's: neither guessed for it nor taken as its move-out (the dates must follow the payment).
func moveOut(r Receivable, contracts []RentContract, groups map[string]rentGroup, today time.Time) (*time.Time, bool, *uuid.UUID) {
	afterOrigin := func(d time.Time) bool { return r.OriginOn == nil || !civil(d).Before(civil(*r.OriginOn)) }
	var c *RentContract
	for i := range contracts {
		if r.ContractID != nil && contracts[i].ID == *r.ContractID {
			c = &contracts[i]
		}
	}
	if c == nil {
		var named []int
		for i, x := range contracts {
			if x.Ends != nil && !afterOrigin(*x.Ends) {
				continue
			}
			if sharesWord(r.Counterparty, x.Merchant+" "+x.Name) {
				named = append(named, i)
			}
		}
		switch {
		case len(named) == 1:
			c = &contracts[named[0]]
		case len(named) == 0 && len(contracts) == 1 && (contracts[0].Ends == nil || afterOrigin(*contracts[0].Ends)):
			c = &contracts[0]
		}
	}
	var cid *uuid.UUID
	if c != nil {
		id := c.ID
		cid = &id
		if c.Ends != nil && afterOrigin(*c.Ends) {
			d := civil(*c.Ends)
			return &d, false, cid
		}
	}
	if g, ok := groups[normIBAN(r.CounterpartyIBAN)]; ok && g.Last.Before(today.AddDate(0, 0, -rentStopGrace)) {
		end := time.Date(g.Last.Year(), g.Last.Month()+1, 0, 0, 0, 0, 0, time.UTC)
		if afterOrigin(end) {
			return &end, true, cid
		}
	}
	return nil, false, cid
}

// ---- trips (calendar) ----

var (
	// Train numbers as DB Navigator and other railways write them into a calendar entry.
	railNumber = regexp.MustCompile(`\b(ICE|IC|EC|ECE|RJX?|NJ|FLX|TGV|EN)\s?\d{1,5}\b`)
	railWords  = wordRe(`zug|bahn|bahnfahrt|bahnreise|deutsche bahn|db navigator|train|поезд|электричка`)
	// A flight: a word, the plane emoji, or a flight number next to a route of airport codes.
	flightWords  = wordRe(`flug|flight|abflug|рейс|перелёт|перелет|самолёт|самолет`)
	flightNumber = regexp.MustCompile(`\b([A-Z]{2}|[A-Z][0-9]|[0-9][A-Z])\s?\d{2,4}\b`)
	airportRoute = regexp.MustCompile(`\b[A-Z]{3}\s*(→|->|–|-|—)\s*[A-Z]{3}\b`)
)

// wordRe matches any of the alternatives as whole words, also in Cyrillic (RE2's \b is ASCII only).
func wordRe(alts string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[^\p{L}])(` + alts + `)([^\p{L}]|$)`)
}

// tripKind recognises a train or flight trip in a calendar entry's title.
func tripKind(summary string) (string, bool) {
	switch {
	case flightWords.MatchString(summary) || strings.Contains(summary, "✈") ||
		(flightNumber.MatchString(summary) && airportRoute.MatchString(summary)):
		return port.KindFlightComp, true
	case railNumber.MatchString(summary) || railWords.MatchString(summary):
		return port.KindRailComp, true
	}
	return "", false
}

// dbTrain: DB's long-distance trains, whose Fahrgastrechte DB Fernverkehr pays.
var dbTrain = regexp.MustCompile(`\b(ICE|IC|EC|ECE)\s?\d{1,5}\b`)

// tripCarrier names who pays the compensation when the title says it (a DB train); "" otherwise.
func tripCarrier(summary string) string {
	if dbTrain.MatchString(summary) {
		return "DB Fernverkehr"
	}
	return ""
}

// tripLookback: trips of the last week are proposed (from the day after); older ones are not
// (the first run must not flood the list with last year's trips).
const tripLookback = 7

// tripKey dedupes a trip proposal per owner.
func tripKey(ref string, day time.Time) string {
	h := sha256.Sum256([]byte(ref + "|" + day.Format(time.DateOnly)))
	return "trip:" + hex.EncodeToString(h[:])
}

// ---- text helpers ----

func normIBAN(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s))
}

// fold lower-cases, writes umlauts out (ü → ue, ß → ss) and drops other accents.
func fold(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(s)
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// genericWords never identify a counterparty on their own.
var genericWords = map[string]bool{"gmbh": true, "mbh": true, "kg": true, "ag": true, "co": true, "und": true,
	"bank": true, "sparkasse": true, "deutsche": true, "deutschland": true, "berlin": true, "versicherung": true,
	"versicherungs": true, "hausverwaltung": true, "verwaltung": true, "immobilien": true, "wohnen": true,
	"wohnungsbau": true, "service": true, "services": true, "group": true, "holding": true, "online": true,
	"herr": true, "frau": true, "familie": true, "paypal": true, "europe": true, "payments": true, "airlines": true,
	"airline": true, "lines": true, "insurance": true, "kaution": true, "mietkaution": true, "miete": true}

// words are the distinctive words (at least four letters, not generic) of a name.
func words(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) >= 4 && !genericWords[w] {
			out = append(out, w)
		}
	}
	return out
}

// sharesWord reports whether a distinctive word of name is a whole word of text.
func sharesWord(name, text string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	have := map[string]bool{}
	for _, w := range strings.FieldsFunc(fold(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		have[w] = true
	}
	for _, w := range words(name) {
		if have[w] {
			return true
		}
	}
	return false
}

// alnum keeps letters and digits, upper-cased (references compare that way).
func alnum(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s))
}
