package subscriptions

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Matching of incoming credits to the participants of shared subscriptions (the evidence logic of
// receivables/match.go, adapted): a credit is a participant's payment when
//   - it comes from one of their IBANs and the amount is one share (to the cent) or the purpose
//     names the subscription or says «Abo»/«подписка» (a round 12 € from a friend's IBAN may be a
//     dinner: several shares without a word are left for the owner); or
//   - a distinctive word of their name (or their match words) is a word of the payer's name and the
//     purpose names the subscription or says «Abo»/«подписка».
//
// Transfers between own accounts never count, nor credits that settle a receivable or that a
// person (or the other member's run) gave to a pool already. A credit two participants fit equally
// well (the same friend in two pools, two friends with one surname) is left for the owner to assign.

// Evidence weights.
const (
	pevIBAN    = 4
	pevName    = 2 // +1 with a second word of the name
	pevSubWord = 2 // a distinctive word of the subscription's name or merchant in the purpose
	pevGeneric = 1 // «Abo», «Abonnement», «subscription», «подписка», «складчина», «Anteil»
	pevAmount  = 1 // a whole number of shares
)

// poolLookBefore is how long before joining a participant may pay (the first share in advance);
// poolLookAfter how long after leaving (the last share late).
const (
	poolLookBefore = 31
	poolLookAfter  = 92
)

// genericPoolWords mark a payment for a subscription share in any purpose.
var genericPoolWords = regexp.MustCompile(`^(abo|abos|abonnement|abonnements|subscription|subscriptions|anteil|abogebuehr|abobeitrag|подписк\p{L}*|складчин\p{L}*|абонемент\p{L}*)$`)

// poolGenericNames are words of subscription names that identify nothing.
var poolGenericNames = map[string]bool{"gmbh": true, "mbh": true, "kg": true, "ag": true, "co": true, "und": true,
	"premium": true, "family": true, "familie": true, "plus": true, "basic": true, "standard": true, "duo": true,
	"abo": true, "abonnement": true, "monat": true, "month": true, "monthly": true, "jahr": true, "year": true,
	"paypal": true, "klarna": true, "europe": true, "payments": true, "service": true, "services": true,
	"online": true, "deutschland": true, "deutsche": true, "berlin": true, "herr": true, "frau": true,
	"subscription": true, "mitgliedschaft": true}

// poolFold lower-cases, writes umlauts out (ü → ue, ß → ss) and drops other accents.
func poolFold(s string) string {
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

func poolTokens(s string) []string {
	return strings.FieldsFunc(poolFold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// poolWords are the distinctive words (at least three letters, not generic) of a name.
func poolWords(s string) []string {
	var out []string
	for _, w := range poolTokens(s) {
		if len([]rune(w)) >= 3 && !poolGenericNames[w] && !genericPoolWords.MatchString(w) {
			out = append(out, w)
		}
	}
	return out
}

// poolShares reports whether a distinctive word of name is a whole word of text.
func poolShares(name, text string) bool { return poolSharedWords(name, text) > 0 }

// poolSharedWords counts the distinct distinctive words of name that are whole words of text.
func poolSharedWords(name, text string) int {
	have := map[string]bool{}
	for _, w := range poolTokens(text) {
		have[w] = true
	}
	n := 0
	seen := map[string]bool{}
	for _, w := range poolWords(name) {
		if have[w] && !seen[w] {
			seen[w] = true
			n++
		}
	}
	return n
}

func poolGeneric(purpose string) bool {
	for _, w := range poolTokens(purpose) {
		if genericPoolWords.MatchString(w) {
			return true
		}
	}
	return false
}

// normPoolIBAN upper-cases an IBAN and drops its spaces.
func normPoolIBAN(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s))
}

var poolIBANRe = regexp.MustCompile(`^[A-Z]{2}[0-9]{2}[A-Z0-9]{10,30}$`)

// poolTolerance is how far a transfer may be off a whole number of shares.
func poolTolerance(a decimal.Decimal) decimal.Decimal {
	return decimal.Max(decimal.RequireFromString("0.01"), decimal.Min(decimal.NewFromInt(1), a.Mul(decimal.RequireFromString("0.02"))))
}

// wholeShares reports whether amount is 1–12 times share (within the tolerance).
func wholeShares(amount, share decimal.Decimal) bool {
	if !share.IsPositive() {
		return false
	}
	for k := int64(1); k <= 12; k++ {
		x := share.Mul(decimal.NewFromInt(k))
		if amount.Sub(x).Abs().LessThanOrEqual(poolTolerance(x)) {
			return true
		}
	}
	return false
}

// poolCtx is one pool the run matches for: the subscription, its participants and their dues.
type poolCtx struct {
	Sub Subscription
	// Currency is the pool's (poolTerms): credits in another one never pay it.
	Currency string
	Members  []poolMemberState
	// Rejected credits a person said are not for this pool.
	Rejected map[uuid.UUID]bool
}

// poolEvidence scores credit b for member s of pool p; ok reports whether it may be matched
// automatically.
func poolEvidence(p poolCtx, s poolMemberState, b finport.Booking) (int, bool) {
	m := s.Member
	from := m.JoinedOn.AddDate(0, 0, -poolLookBefore)
	if b.BookingDate.Before(from) || (m.LeftOn != nil && b.BookingDate.After(m.LeftOn.AddDate(0, 0, poolLookAfter))) {
		return 0, false
	}
	iban := false
	if x := normPoolIBAN(b.CounterpartyIBAN); x != "" {
		for _, y := range m.IBANs {
			if normPoolIBAN(y) == x {
				iban = true
			}
		}
	}
	words := 0
	if !iban {
		words = poolSharedWords(m.Name+" "+m.MatchWords, b.Name)
	}
	name := words > 0
	subWord := poolShares(p.Sub.Name+" "+p.Sub.Merchant+" "+p.Sub.Display, b.Purpose)
	generic := poolGeneric(b.Purpose)
	share := s.shareAt(day(b.BookingDate))
	fit := wholeShares(b.Amount, share)
	one := share.IsPositive() && b.Amount.Sub(share).Abs().LessThanOrEqual(decimal.RequireFromString("0.01"))
	ev := 0
	switch {
	case iban:
		ev = pevIBAN
	case name:
		// A second word (the first name with the surname) tells two family members apart.
		ev = pevName + min(words-1, 1)
	}
	if subWord {
		ev += pevSubWord
	}
	if generic {
		ev += pevGeneric
	}
	if fit {
		ev += pevAmount
	}
	ok := (iban && (one || subWord || generic)) || (name && (subWord || generic))
	return ev, ok
}

// poolHit is a credit's participant.
type poolHit struct {
	SubID    uuid.UUID
	MemberID uuid.UUID
	Evidence int
}

// matchPools decides which credits are whose payment: each eligible credit goes to the participant
// with the best evidence; a tie between two participants leaves it to a person. taken credits are
// settled elsewhere (a receivable, a person's decision, the other member's run).
func matchPools(pools []poolCtx, credits []finport.Booking, taken map[uuid.UUID]bool) map[uuid.UUID]poolHit {
	out := map[uuid.UUID]poolHit{}
	for _, b := range credits {
		if taken[b.ID] || !b.Amount.IsPositive() || b.IsTransfer {
			continue
		}
		var best []poolHit
		for _, p := range pools {
			if p.Rejected[b.ID] || (b.Currency != "" && b.Currency != p.Currency) {
				continue
			}
			for _, s := range p.Members {
				ev, ok := poolEvidence(p, s, b)
				if !ok {
					continue
				}
				h := poolHit{SubID: p.Sub.ID, MemberID: s.Member.ID, Evidence: ev}
				switch {
				case len(best) == 0 || ev > best[0].Evidence:
					best = []poolHit{h}
				case ev == best[0].Evidence:
					best = append(best, h)
				}
			}
		}
		if len(best) == 1 {
			out[b.ID] = best[0]
		}
	}
	return out
}

// PoolCandidate is a credit a person may assign to a participant of a pool.
type PoolCandidate struct {
	Booking finport.Booking
	// MemberID is the participant it fits best (nil: none stands out).
	MemberID *uuid.UUID
	Evidence int
	// Ambiguous: two participants (here or in another pool) fit it equally well, so the run left it.
	Ambiguous bool
	// Rejected: a person said it is not for this pool.
	Rejected bool
}

// poolCandidates lists the credits for pool p a person may assign: those with any evidence for
// one of its participants first (all credits in its window when all), best evidence first, then
// newest. assigned credits (any pool, any member) are left out.
func poolCandidates(p poolCtx, others []poolCtx, credits []finport.Booking, assigned map[uuid.UUID]bool, all bool) []PoolCandidate {
	start, ok := poolStart(membersOf(p))
	if !ok {
		return nil
	}
	from := start.AddDate(0, 0, -poolLookBefore)
	var out []PoolCandidate
	for _, b := range credits {
		if assigned[b.ID] || !b.Amount.IsPositive() || b.IsTransfer || b.BookingDate.Before(from) ||
			(b.Currency != "" && b.Currency != p.Currency) {
			continue
		}
		c := PoolCandidate{Booking: b, Rejected: p.Rejected[b.ID]}
		var best []uuid.UUID
		eligible := false
		for _, s := range p.Members {
			ev, ok := poolEvidence(p, s, b)
			if ev == 0 {
				continue
			}
			eligible = eligible || ok
			switch {
			case ev > c.Evidence:
				c.Evidence, best = ev, []uuid.UUID{s.Member.ID}
			case ev == c.Evidence:
				best = append(best, s.Member.ID)
			}
		}
		if len(best) == 1 {
			id := best[0]
			c.MemberID = &id
		}
		if eligible {
			// The run would have taken it but for a tie (here or with another pool).
			c.Ambiguous = len(best) > 1 || rivalFor(others, p.Sub.ID, b, c.Evidence)
		}
		if c.Evidence == 0 && !all {
			continue
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b PoolCandidate) int {
		return cmp.Or(cmp.Compare(b.Evidence, a.Evidence), b.Booking.BookingDate.Compare(a.Booking.BookingDate))
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// rivalFor reports whether a participant of another pool fits b with at least evidence ev.
func rivalFor(others []poolCtx, self uuid.UUID, b finport.Booking, ev int) bool {
	for _, o := range others {
		if o.Sub.ID == self || o.Rejected[b.ID] {
			continue
		}
		for _, s := range o.Members {
			if e, ok := poolEvidence(o, s, b); ok && e >= ev {
				return true
			}
		}
	}
	return false
}

func membersOf(p poolCtx) []PoolMember {
	out := make([]PoolMember, len(p.Members))
	for i, s := range p.Members {
		out[i] = s.Member
	}
	return out
}

// poolLookback is the first booking day the pools need: the earliest join less the look-before.
func poolLookback(pools []poolCtx, fallback time.Time) time.Time {
	out := fallback
	for _, p := range pools {
		if s, ok := poolStart(membersOf(p)); ok && s.AddDate(0, 0, -poolLookBefore).Before(out) {
			out = s.AddDate(0, 0, -poolLookBefore)
		}
	}
	return out
}
