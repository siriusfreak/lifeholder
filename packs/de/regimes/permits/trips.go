package permits

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

var (
	reTravel = regexp.MustCompile(`(?i)(\bflight\b|\bflug\b|рейс|перелёт|перелет|\btrain\b|\bzug\b|\bICE\b|\bEC\b|\bIC\b|` +
		`\bbus\b|\bferry\b|fähre|\btravel\b|->|→|=>)`)
	// Route planner entries («Travel to BER Airport», «Take transit from …») are the way to the station,
	// not the journey.
	reLocal = regexp.MustCompile(`(?i)^\s*(travel to|take transit|taxi|uber|drive to|walk to)\b`)
	reStay  = regexp.MustCompile(`(?i)^\s*(stay|hotel|übernachtung|отель|гостиница|проживание)\b`)
	// The route: «A -> B», «A → B», «A to B», «A nach B», «from A to B».
	reRoute = regexp.MustCompile(`(?i)^(.*?)\s*(?:->|→|=>|—>|\bto\b|\bnach\b)\s+(.+)$`)
	// Leading words that are not places.
	rePrefix = regexp.MustCompile(`(?i)^\s*(?:(?:departure|return|outbound|inbound)\s+)?(?:flight|flug|рейс|train|zug|bus|ferry|travel)` +
		`(?:\s*\d+)?\s*:?\s*(?:from\s+|von\s+)?`)
	reFlightNo = regexp.MustCompile(`^[A-Z0-9]{2,3}\s?\d{1,4}[A-Z]?$`)
	reParen    = regexp.MustCompile(`\([^)]*\)?`)
	// Places in Germany: cities with airports or main stations, the country's names, home; airport codes
	// only in capitals (STR, HAM, FRA are words elsewhere).
	reGerman = regexp.MustCompile(`(?i)\b(berlin|brandenburg|schönefeld|schoenefeld|deutschland|germany|` +
		`frankfurt|münchen|muenchen|munich|hamburg|düsseldorf|duesseldorf|köln|koeln|cologne|` +
		`dresden|leipzig|stuttgart|hannover|nürnberg|nuernberg|nuremberg|bremen|dortmund|` +
		`bonn|potsdam|karlsruhe|mannheim|freiburg|rostock|kiel|lübeck|luebeck|münster|muenster|` +
		`home\b|zuhause)|домой|берлин|германия|мюнхен|франкфурт|гамбург|дрезден|кёльн|лейпциг|баден|потсдам|дюссельдорф|штутгарт`)
	reGermanCode = regexp.MustCompile(`\b(BER|TXL|SXF|FRA|MUC|HAM|DUS|CGN|DRS|LEJ|STR|HAJ|NUE|BRE|DTM)\b`)
)

// leg is one journey read from an event: where from, where to, on which day.
type leg struct {
	day      time.Time
	from, to string
	ref      string
}

func german(place string) bool { return reGerman.MatchString(place) || reGermanCode.MatchString(place) }

// parseLeg reads «A → B» from a travel event; from defaults to the event's location («Flight to Paphos»
// at «Berlin BER»).
func parseLeg(e CalendarEvent) (leg, bool) {
	s := strings.TrimSpace(e.Summary)
	if !reTravel.MatchString(s) || reStay.MatchString(s) || reLocal.MatchString(s) {
		return leg{}, false
	}
	s = strings.TrimSpace(rePrefix.ReplaceAllString(s, ""))
	m := reRoute.FindStringSubmatch(s)
	if m == nil {
		return leg{}, false
	}
	from, to := place(m[1]), place(m[2])
	if from == "" || reFlightNo.MatchString(from) {
		from = place(e.Location)
		// «Lisbon to Porto» in the location: its first part is the origin.
		if r := reRoute.FindStringSubmatch(from); r != nil {
			from = place(r[1])
		}
	}
	if from == "" || to == "" {
		return leg{}, false
	}
	return leg{day: residencelaw.Civil(e.Start), from: from, to: to, ref: e.Ref}, true
}

func place(s string) string {
	s = reParen.ReplaceAllString(s, "")
	s = strings.Trim(strings.TrimSpace(s), ",.:;-")
	return residencelaw.Truncate(strings.Join(strings.Fields(s), " "), 120)
}

func tripRef(e string, day time.Time) string {
	h := sha256.Sum256([]byte(e + "|" + day.Format(time.DateOnly)))
	return hex.EncodeToString(h[:])
}

// ProposeTrips turns the member's travel events into stays abroad: a journey out of Germany opens a
// trip, the next journey back closes it; a hotel stay abroad no trip covers is a trip of its own. A
// journey out with no way back found stays open (the member adds the return).
func (Law) ProposeTrips(events []CalendarEvent) []TripProposal {
	var legs []leg
	type stay struct {
		from, to time.Time
		where    string
		ref      string
	}
	var stays []stay
	for _, e := range events {
		if l, ok := parseLeg(e); ok {
			legs = append(legs, l)
			continue
		}
		if reStay.MatchString(e.Summary) && e.End.After(e.Start) {
			where := place(e.Location)
			if where == "" || german(where) || german(e.Summary) {
				continue
			}
			stays = append(stays, stay{residencelaw.Civil(e.Start), residencelaw.Civil(e.End), where, e.Ref})
		}
	}
	sort.SliceStable(legs, func(i, j int) bool { return legs[i].day.Before(legs[j].day) })
	var out []TripProposal
	var open *TripProposal
	for _, l := range legs {
		fromDE, toDE := german(l.from), german(l.to)
		switch {
		case fromDE && !toDE:
			if open != nil && l.day.After(open.LeftOn) {
				// Leaving again: the way back of the open trip is not in the calendar (the member adds it).
				out = append(out, *open)
				open = nil
			}
			if open == nil {
				open = &TripProposal{Ref: tripRef(l.ref, l.day), LeftOn: l.day, Destination: l.to}
			}
		case !fromDE && toDE:
			if open != nil {
				r := l.day
				open.ReturnedOn = &r
				out = append(out, *open)
				open = nil
			}
		}
	}
	if open != nil {
		out = append(out, *open)
	}
	sort.SliceStable(stays, func(i, j int) bool { return stays[i].from.Before(stays[j].from) })
	for _, s := range stays {
		covered := false
		for _, t := range out {
			end := s.to
			if t.ReturnedOn != nil {
				end = *t.ReturnedOn
			}
			if !s.from.Before(t.LeftOn) && !s.from.After(end) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		r := s.to
		out = append(out, TripProposal{Ref: tripRef(s.ref, s.from), LeftOn: s.from, ReturnedOn: &r, Destination: s.where})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LeftOn.Before(out[j].LeftOn) })
	return out
}
