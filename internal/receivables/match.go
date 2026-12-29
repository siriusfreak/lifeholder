package receivables

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
)

// Evidence that a credit comes from the counterparty.
const (
	evStrong = 3 // the counterparty's IBAN, the receivable's reference in the purpose, or the story of the outgoing booking
	evName   = 2 // a distinctive word of the counterparty's name in the payer's name
	evKind   = 1 // wording typical for the kind (Fahrgastrechte, EU 261, Bonus, …)
	// evNeeded is what a credit needs to settle a receivable automatically.
	evNeeded = 2
)

// kindWords is the wording payers of a kind use.
var kindWords = map[string]*regexp.Regexp{
	port.KindRailComp:        regexp.MustCompile(`(?i)fahrgastrecht|db fernverkehr|deutsche bahn|db vertrieb|db regio|verspaetung|verspätung`),
	port.KindFlightComp:      regexp.MustCompile(`(?i)eu\s?261|261/2004|fluggastrecht|ausgleichszahlung|entsch(ae|ä)digung|compensation`),
	port.KindInsurancePayout: regexp.MustCompile(`(?i)schaden|leistung|erstattung|versicherung|claim`),
	port.KindBonus:           regexp.MustCompile(`(?i)bonus|pr(ae|ä)mie|cashback|gutschrift`),
	port.KindReimbursement:   regexp.MustCompile(`(?i)auslage|erstattung|reisekosten|spesen|reimburs`),
	port.KindRefund:          regexp.MustCompile(`(?i)guthaben|erstattung|r(ue|ü)ckzahlung|schlussrechnung|endabrechnung`),
	port.KindDeposit:         depositWords,
}

// claimWords is the wording only a compensation payment carries (kindWords also name the payer).
var claimWords = map[string]*regexp.Regexp{
	port.KindRailComp:   regexp.MustCompile(`(?i)fahrgastrecht|versp(ae|ä)tung`),
	port.KindFlightComp: regexp.MustCompile(`(?i)eu\s?261|261/2004|fluggastrecht|ausgleichszahlung`),
}

// ticketRefund is a ticket's or booking's refund (a cancelled trip): never a compensation.
var ticketRefund = regexp.MustCompile(`(?i)storn|annull|cancel|fahrkartenerstattung|ticketerstattung|ticket refund`)

// kindWording reports whether credit b carries the wording typical for r's kind.
func kindWording(r Receivable, b finport.Booking) bool {
	re, ok := claimWords[r.Kind]
	if !ok {
		re, ok = kindWords[r.Kind]
	}
	return ok && re.MatchString(b.Name+" "+b.Purpose)
}

// eligible reports whether credit b may settle r automatically at all:
//   - a credit in a finance story other than the one of r's outgoing booking is already explained
//     there (a share of a dinner, a refund) and never counts again;
//   - a ticket's refund is not a compensation;
//   - with the amount unknown there is no size check, so the payer alone (its IBAN or name: the
//     employer pays the salary too) is not enough: the credit must be in the story, name r's
//     reference, carry the kind's wording on top of the payer's IBAN or name, or — a compensation —
//     carry the claim's own wording (Fahrgastrechte, EU 261), which nobody else pays with.
func eligible(r Receivable, b finport.Booking, story, inStory map[uuid.UUID]bool, ev int) bool {
	if inStory[b.ID] && !story[b.ID] {
		return false
	}
	if (r.Kind == port.KindRailComp || r.Kind == port.KindFlightComp) && ticketRefund.MatchString(b.Name+" "+b.Purpose) &&
		!claimWords[r.Kind].MatchString(b.Purpose) {
		return false
	}
	if r.Amount != nil {
		return true
	}
	if story[b.ID] {
		return true
	}
	if ref := alnum(r.Reference); len(ref) >= 5 && strings.Contains(alnum(b.Purpose), ref) {
		return true
	}
	if re, ok := claimWords[r.Kind]; ok && re.MatchString(b.Name+" "+b.Purpose) {
		return true
	}
	return ev >= evStrong && kindWording(r, b)
}

// partialKinds may be paid back in parts (a loan in instalments, a Kaution with a reserve for the
// Nebenkosten held back, an employer's reimbursement in two payroll runs).
var partialKinds = map[string]bool{port.KindLoanToPerson: true, port.KindDeposit: true, port.KindReimbursement: true}

// depositInterest: a Kaution comes back with its interest (§551 Abs. 3 BGB).
var depositInterest = decimal.RequireFromString("1.10")

// since is the first day a credit may settle r: the day after the money went out, else two months
// before the receivable was recorded (the money may have come before the person noted it).
func (r Receivable) since() time.Time {
	if r.OriginOn != nil {
		return r.OriginOn.AddDate(0, 0, 1)
	}
	return civil(r.CreatedAt).AddDate(0, -2, 0)
}

// evidence scores how surely credit b comes from r's counterparty.
func evidence(r Receivable, b finport.Booking, story map[uuid.UUID]bool) int {
	ev := 0
	if story[b.ID] {
		ev = evStrong
	}
	if iban := normIBAN(r.CounterpartyIBAN); iban != "" && normIBAN(b.CounterpartyIBAN) == iban {
		ev = evStrong
	}
	if ref := alnum(r.Reference); len(ref) >= 5 && strings.Contains(alnum(b.Purpose), ref) {
		ev = evStrong
	}
	if ev < evName && sharesWord(r.Counterparty, b.Name+" "+b.MerchantName) {
		ev = evName
	}
	if re, ok := kindWords[r.Kind]; ok && re.MatchString(b.Name+" "+b.Purpose) {
		ev++
		if r.Kind == port.KindRailComp || r.Kind == port.KindFlightComp {
			// «Fahrgastrechte», «EU 261»: nobody else pays with these words.
			ev = max(ev, evName)
		}
	}
	return ev
}

// tolerance is how far a payment may be off the amount and still pay it in full.
func tolerance(amount decimal.Decimal) decimal.Decimal {
	return decimal.Min(decimal.NewFromInt(1), amount.Mul(decimal.RequireFromString("0.02")))
}

// fits reports whether credit c may go towards an outstanding amount o of r (nil: unknown amount),
// with evidence ev.
func fits(r Receivable, o *decimal.Decimal, c decimal.Decimal, ev int) bool {
	if o == nil {
		return true
	}
	if !o.IsPositive() {
		return false
	}
	tol := tolerance(*o)
	switch {
	case c.Sub(*o).Abs().LessThanOrEqual(tol):
		return true
	case c.LessThan(*o):
		return partialKinds[r.Kind] && ev >= evStrong
	case r.Kind == port.KindDeposit:
		return ev >= evStrong && c.LessThanOrEqual(o.Mul(depositInterest))
	}
	return false
}

// matchInput is what one run matches.
type matchInput struct {
	// Receivables are the caller's own expected receivables the run decides (not settled by hand).
	Receivables []Receivable
	// Credits are the visible EUR (or other currency) credits, not transfers between own accounts.
	Credits []finport.Booking
	// Taken credits settle something the run does not decide (a manual link, another member's
	// receivable): never used again.
	Taken map[uuid.UUID]bool
	// Story lists, per receivable, the credits in the story of its outgoing booking.
	Story map[uuid.UUID][]uuid.UUID
	// InStory are the credits in any finance story (§9.17) of the caller: only the story of the
	// receivable's own outgoing booking may settle it.
	InStory map[uuid.UUID]bool
}

// settlement is the run's verdict for one receivable.
type settlement struct {
	Credits  []uuid.UUID
	Received decimal.Decimal
	Paid     bool
	PaidOn   *time.Time
}

// matchAll decides which credits settle which receivable: each credit goes to the receivable with
// the best evidence for it (a tie between two receivables leaves it to the owner), then each
// receivable takes its credits in date order as long as they fit the amount still outstanding.
// Paid: the amount arrived (within a cent tolerance), or — the amount unknown — a credit did.
func matchAll(in matchInput) map[uuid.UUID]settlement {
	type cand struct {
		r  int
		ev int
	}
	recs := slices.Clone(in.Receivables)
	slices.SortFunc(recs, func(a, b Receivable) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID.String(), b.ID.String()))
	})
	storySets := make([]map[uuid.UUID]bool, len(recs))
	for i, r := range recs {
		storySets[i] = map[uuid.UUID]bool{}
		for _, id := range in.Story[r.ID] {
			storySets[i][id] = true
		}
	}
	credits := slices.Clone(in.Credits)
	slices.SortFunc(credits, func(a, b finport.Booking) int {
		return cmp.Or(a.BookingDate.Compare(b.BookingDate), cmp.Compare(a.ID.String(), b.ID.String()))
	})
	assigned := map[int][]finport.Booking{}
	for _, c := range credits {
		if in.Taken[c.ID] || !c.Amount.IsPositive() || c.IsTransfer {
			continue
		}
		var best []cand
		for i, r := range recs {
			if c.Currency != r.Currency || c.BookingDate.Before(r.since()) {
				continue
			}
			ev := evidence(r, c, storySets[i])
			if ev < evNeeded || !fits(r, r.Amount, c.Amount, ev) || !eligible(r, c, storySets[i], in.InStory, ev) {
				continue
			}
			switch {
			case len(best) == 0 || ev > best[0].ev:
				best = []cand{{i, ev}}
			case ev == best[0].ev:
				best = append(best, cand{i, ev})
			}
		}
		if len(best) == 1 {
			assigned[best[0].r] = append(assigned[best[0].r], c)
		}
	}
	out := map[uuid.UUID]settlement{}
	for i, r := range recs {
		var s settlement
		for _, c := range assigned[i] {
			if r.Amount != nil {
				o := r.Amount.Sub(s.Received)
				if s.Paid || !fits(r, &o, c.Amount, evidence(r, c, storySets[i])) {
					continue
				}
			} else if s.Paid {
				continue
			}
			s.Credits = append(s.Credits, c.ID)
			s.Received = s.Received.Add(c.Amount)
			d := civil(c.BookingDate)
			s.PaidOn = &d
			s.Paid = r.Amount == nil || s.Received.GreaterThanOrEqual(r.Amount.Sub(tolerance(*r.Amount)))
		}
		if !s.Paid {
			s.PaidOn = nil
		}
		out[r.ID] = s
	}
	return out
}

// Candidate is a credit the owner may pick to settle a receivable.
type Candidate struct {
	Booking  finport.Booking
	Evidence int
	// Fits: the amount fits what is still outstanding.
	Fits bool
}

// candidates lists the credits that may settle r: evidence first, then exact amounts, newest first.
func candidates(r Receivable, credits []finport.Booking, taken map[uuid.UUID]bool, story []uuid.UUID) []Candidate {
	ss := map[uuid.UUID]bool{}
	for _, id := range story {
		ss[id] = true
	}
	o := r.Outstanding()
	var out []Candidate
	for _, c := range credits {
		if taken[c.ID] || !c.Amount.IsPositive() || c.IsTransfer || c.Currency != r.Currency || c.BookingDate.Before(r.since()) {
			continue
		}
		ev := evidence(r, c, ss)
		ok := o != nil && c.Amount.Sub(*o).Abs().LessThanOrEqual(tolerance(*o))
		if ev == 0 && !ok {
			continue
		}
		out = append(out, Candidate{Booking: c, Evidence: ev, Fits: ok || fits(r, o, c.Amount, ev)})
	}
	slices.SortFunc(out, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(b.Evidence, a.Evidence), boolCmp(b.Fits, a.Fits), b.Booking.BookingDate.Compare(a.Booking.BookingDate))
	})
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
