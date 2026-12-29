package invest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RSU / ESPP cost basis from payslips (roadmap T25). Employer shares that vested (RSU) or were
// bought at a discount (ESPP) were taxed as wage: the geldwerter Vorteil on the payslip is the
// market value at vest, and that value is the shares' Anschaffungskosten (§19 EStG with §20 (4)
// EStG; a §19a deferral does not change the basis). When the shares later arrive at a broker by
// depot transfer, the broker knows nothing of it. SuggestTransferLots reads the owner's vests from
// payroll (payroll/port.EquityCompensation: the payslips' generic equity pay, ADR 0007 §4, the same
// for any country's payslips; the German terms above are the German case) and proposes one lot per
// vest; nothing is stored until the owner saves the lots in the transfer drawer, where each lot
// remembers its payslip (broker_transfer_lots.source_payslip_id, evidence link payslip →
// broker_event, role cost_basis).

// SubjectPayslip is payroll's citation kind (refs) for the evidence link.
const SubjectPayslip = "payslip"

// roleCostBasis is the evidence_links role of payslip → transfer_in.
const roleCostBasis = "cost_basis"

// equityLookback is how far before the transfer vests are looked for (months): vested shares often
// sit at the plan's broker for years before they are moved. A vest another transfer's lots already
// took from is still offered (its shares may arrive over several transfers) but marked with the
// shares taken (takenVestShares) and not added by itself.
const equityLookback = 36

// WithEquity wires payroll's vest reader (main.go; payroll is built after invest).
func (s *Service) WithEquity(e payrollport.EquityCompensation) *Service {
	s.equity = e
	return s
}

// LotSuggestion is one proposed acquisition lot from a payslip.
type LotSuggestion struct {
	PayslipID  uuid.UUID
	DocumentID uuid.UUID
	Period     time.Time
	// AcquiredOn is the month's last day (capped at the transfer date): the payslip names the month
	// only; the vest confirmation has the exact day.
	AcquiredOn time.Time
	Employer   string
	Label      string
	CostEUR    decimal.Decimal
	// Quantity is the estimate value ÷ price (whole shares) when a price of the month is known: the
	// shares vested, or the shares delivered when DeliveredEUR is known. With one vest, a delivered
	// value and no price, it is the transferred quantity and PriceEUR the delivered value ÷ it.
	Quantity *decimal.Decimal
	PriceEUR *decimal.Decimal
	// SoldToCover is the payslip's «Sell to Cover» credit; DeliveredEUR = CostEUR − SoldToCover is the
	// value of the shares that reached the broker, their cost (an estimate: fees aside). Nil without
	// a sell-to-cover line (and for a purchase).
	SoldToCover  *decimal.Decimal
	DeliveredEUR *decimal.Decimal
	Inferred     bool
	// TakenElsewhere is the shares the owner's other transfers' lots already took from this vest
	// (nil = none): the vest may be delivered over several transfers, or not belong here at all.
	TakenElsewhere *decimal.Decimal
	// Purchase marks an ESPP / employee share purchase: CostEUR is only the discount, the lot's
	// cost is the market value at purchase (price paid + benefit) the owner enters per share.
	Purchase bool
	// EmployerMatch: the employer's name is in the security's name.
	EmployerMatch bool
	Note          string
}

// LotSuggestions is the answer for one transfer.
type LotSuggestions struct {
	// Available is false when payroll is not wired.
	Available   bool
	Transferred decimal.Decimal
	Lots        []LotSuggestion
	// Estimated sums the quantity estimates; Unestimated counts lots without one (vests taken
	// elsewhere aside).
	Estimated   decimal.Decimal
	Unestimated int
}

// SuggestTransferLots proposes acquisition lots for an incoming transfer of the caller from their
// payslips' RSU/ESPP values (owner only; an internal transfer inherits its lots instead).
func (s *Service) SuggestTransferLots(ctx context.Context, sc scope.Scope, id uuid.UUID) (LotSuggestions, error) {
	var e Event
	var prices PriceBook
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if e, err = transferEvent(ctx, tx, id); err != nil {
			return err
		}
		if e.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if locked, err := lockedInternal(ctx, tx, e); err != nil {
			return err
		} else if locked {
			return ErrInternalTransfer
		}
		prices, err = loadPrices(ctx, tx, []uuid.UUID{e.Instrument.ID})
		return err
	})
	if err != nil {
		return LotSuggestions{}, err
	}
	out := LotSuggestions{Available: s.equity != nil, Transferred: e.Quantity}
	if s.equity == nil {
		return out, nil
	}
	received := dateOnly(e.TradeDate)
	vests, err := s.equity.EquityVests(ctx, sc, received.AddDate(0, -equityLookback, 0), received)
	if err != nil {
		return LotSuggestions{}, err
	}
	var taken map[uuid.UUID]decimal.Decimal
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		taken, err = takenVestShares(ctx, tx, sc.UserID, e.ID)
		return err
	}); err != nil {
		return LotSuggestions{}, err
	}
	out.Lots = suggestLots(*e.Instrument, received, sc.UserID, vests, prices)
	markTaken(out.Lots, vests, taken)
	priceSingleDelivered(out.Lots, e.Quantity)
	for _, l := range out.Lots {
		if l.TakenElsewhere != nil {
			continue
		}
		if l.Quantity != nil {
			out.Estimated = out.Estimated.Add(*l.Quantity)
		} else {
			out.Unestimated++
		}
	}
	return out, nil
}

// suggestLots turns the owner's vests up to the transfer date into lots (pure). When some vests
// name the employer that issued the security, only those are kept.
func suggestLots(inst Instrument, received time.Time, owner uuid.UUID, vests []payrollport.EquityVest, prices PriceBook) []LotSuggestion {
	var out []LotSuggestion
	anyMatch := false
	for _, v := range vests {
		if v.PersonID != owner || !v.Amount.IsPositive() || v.Period.After(received) {
			continue
		}
		day := time.Date(v.Period.Year(), v.Period.Month()+1, 0, 0, 0, 0, 0, time.UTC)
		if day.After(received) {
			day = received
		}
		ls := LotSuggestion{PayslipID: v.PayslipID, DocumentID: v.DocumentID, Period: v.Period, AcquiredOn: day,
			Employer: v.Employer, Label: v.Label, CostEUR: v.Amount.Round(2), Inferred: v.Inferred,
			Purchase: v.Kind == payrollport.EquityPurchase, EmployerMatch: employerMatches(v.Employer, inst)}
		anyMatch = anyMatch || ls.EmployerMatch
		if !ls.Purchase && v.SoldToCover != nil && v.SoldToCover.IsPositive() && v.SoldToCover.LessThan(v.Amount) {
			sold, delivered := v.SoldToCover.Round(2), v.Amount.Sub(*v.SoldToCover).Round(2)
			ls.SoldToCover, ls.DeliveredEUR = &sold, &delivered
		}
		mid := time.Date(v.Period.Year(), v.Period.Month(), 15, 0, 0, 0, 0, time.UTC)
		if m, ok := prices.Near(inst.ID, mid, 20*24*time.Hour, 20*24*time.Hour); ok && m.PriceEUR.IsPositive() {
			p := m.PriceEUR
			ls.PriceEUR = &p
			// Vested shares (sell-to-cover included), or the delivered ones when the sell-to-cover is
			// known; for a purchase the benefit says nothing of the count.
			value := v.Amount
			if ls.DeliveredEUR != nil {
				value = *ls.DeliveredEUR
			}
			if q := value.Div(m.PriceEUR).Round(0); !ls.Purchase && q.IsPositive() {
				ls.Quantity = &q
			}
		}
		ls.Note = lotNote(v)
		out = append(out, ls)
	}
	if anyMatch {
		out = slices.DeleteFunc(out, func(l LotSuggestion) bool { return !l.EmployerMatch })
	}
	slices.SortStableFunc(out, func(a, b LotSuggestion) int { return a.AcquiredOn.Compare(b.AcquiredOn) })
	return out
}

// priceSingleDelivered prices the one vest of a transfer that has no price of its month but a
// delivered value, assuming the transfer holds every share it delivered: the cost per share is the
// delivered value ÷ the transferred quantity (the owner corrects the delivered shares when only part
// of them came, and the price follows). Not when another transfer already took from the vest; with
// several vests the owner splits the quantity.
func priceSingleDelivered(lots []LotSuggestion, transferred decimal.Decimal) {
	if len(lots) != 1 || !transferred.IsPositive() {
		return
	}
	l := &lots[0]
	if l.Purchase || l.DeliveredEUR == nil || l.Quantity != nil || l.TakenElsewhere != nil {
		return
	}
	q, p := transferred, l.DeliveredEUR.Div(transferred).Round(8)
	l.Quantity, l.PriceEUR = &q, &p
}

// takenVestShares sums, per payslip, the shares the owner's other transfers' own lots took from it
// (an inherited lot repeats its source's).
func takenVestShares(ctx context.Context, tx pgx.Tx, owner, eventID uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	rows, err := tx.Query(ctx, `SELECT source_payslip_id, sum(quantity) FROM broker_transfer_lots
		WHERE owner_id = $1 AND event_id <> $2 AND source_payslip_id IS NOT NULL AND inherited_from IS NULL
		GROUP BY source_payslip_id`, owner, eventID)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]decimal.Decimal{}
	var id uuid.UUID
	var q decimal.Decimal
	_, err = pgx.ForEachRow(rows, []any{&id, &q}, func() error {
		out[id] = q
		return nil
	})
	return out, err
}

// markTaken sets each lot's TakenElsewhere from the shares taken from any payslip of its vest's
// month (a lot may name one copy, another transfer's lot another).
func markTaken(lots []LotSuggestion, vests []payrollport.EquityVest, taken map[uuid.UUID]decimal.Decimal) {
	for i := range lots {
		for _, v := range vests {
			if v.PayslipID != lots[i].PayslipID {
				continue
			}
			var ids []uuid.UUID
			for _, id := range append([]uuid.UUID{v.PayslipID}, v.PayslipIDs...) {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			sum, found := decimal.Zero, false
			for _, id := range ids {
				if q, ok := taken[id]; ok {
					sum, found = sum.Add(q), true
				}
			}
			if found {
				lots[i].TakenElsewhere = &sum
			}
			break
		}
	}
}

// lotNote is the lot's note: neutral, without the payslip's wording (a shared depot shows notes to
// the spouse; the payslip itself may be private).
func lotNote(v payrollport.EquityVest) string {
	note := fmt.Sprintf("RSU %s: Kosten = Kurswert bei Vest (geldwerter Vorteil laut Gehaltsabrechnung ÷ Stück)", v.Period.Format("01/2006"))
	if v.Kind == payrollport.EquityPurchase {
		note = fmt.Sprintf("ESPP %s: Kosten = Kurswert beim Kauf (Kaufpreis + geldwerter Vorteil)", v.Period.Format("01/2006"))
	}
	if v.SoldToCover != nil && v.Kind != payrollport.EquityPurchase {
		note = fmt.Sprintf("RSU %s: Kosten = Kurswert bei Vest der gelieferten Stücke (geldwerter Vorteil − Sell to Cover laut Gehaltsabrechnung, geschätzt)", v.Period.Format("01/2006"))
	}
	if v.Inferred {
		note += " (geschätzt)"
	}
	return truncate(note, 200)
}

// genericEmployerWords never identify an employer.
var genericEmployerWords = map[string]bool{"gmbh": true, "ag": true, "se": true, "inc": true, "ltd": true, "llc": true,
	"plc": true, "nv": true, "bv": true, "corp": true, "group": true, "holding": true, "holdings": true, "deutschland": true,
	"germany": true, "europe": true, "services": true, "technologies": true, "abrechnung": true, "brutto": true,
	"netto": true, "bezüge": true, "der": true, "die": true, "und": true, "co": true, "kg": true}

// employerMatches reports whether a distinctive word of the employer's name appears in the
// security's name or symbol («ACME GmbH» ↔ «ACME GROUP INC»).
func employerMatches(employer string, inst Instrument) bool {
	hay := strings.ToLower(inst.Name + " " + inst.Symbol)
	for _, w := range strings.FieldsFunc(strings.ToLower(employer), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) < 3 || genericEmployerWords[w] {
			continue
		}
		if strings.Contains(hay, w) {
			return true
		}
	}
	return false
}

// checkLotPayslips verifies that every payslip a lot newly names is one of the caller's payslips
// of a month with an RSU/ESPP value, read over the same range the suggestions use (a forged id
// would otherwise plant an evidence link). Any stored copy of that month counts (payroll keeps a
// month's DATEV and LLM copies). Ids the transfer's lots already carry (keep) pass unchecked: a
// payslip deleted or re-read later must not lock the lots against editing.
func (s *Service) checkLotPayslips(ctx context.Context, sc scope.Scope, in []LotInput, received time.Time, keep []uuid.UUID) error {
	var want []uuid.UUID
	for _, l := range in {
		if l.PayslipID != nil && !slices.Contains(want, *l.PayslipID) && !slices.Contains(keep, *l.PayslipID) {
			want = append(want, *l.PayslipID)
		}
	}
	if len(want) == 0 {
		return nil
	}
	if s.equity == nil {
		return fmt.Errorf("%w: payslips are not available", ErrInvalid)
	}
	received = dateOnly(received)
	vests, err := s.equity.EquityVests(ctx, sc, received.AddDate(0, -equityLookback, 0), received)
	if err != nil {
		return err
	}
	for _, id := range want {
		if !slices.ContainsFunc(vests, func(v payrollport.EquityVest) bool {
			return v.PersonID == sc.UserID && (v.PayslipID == id || slices.Contains(v.PayslipIDs, id))
		}) {
			return fmt.Errorf("%w: unknown payslip", ErrInvalid)
		}
	}
	return nil
}

// lotPayslips lists the payslips e's lots already refer to.
func lotPayslips(e Event) []uuid.UUID {
	var out []uuid.UUID
	for _, l := range e.Lots {
		if l.SourcePayslipID != nil && !slices.Contains(out, *l.SourcePayslipID) {
			out = append(out, *l.SourcePayslipID)
		}
	}
	return out
}

// deleteCostBasisLinks drops every payslip → event link of deleted events (any owner's: RLS lets
// only the owner's own rows through, and only the owner deletes their events).
func deleteCostBasisLinks(ctx context.Context, tx pgx.Tx, eventIDs []uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE to_kind = $1 AND to_id = ANY($2) AND role = $3`,
		SubjectEvent, eventIDs, roleCostBasis)
	return err
}

// syncCostBasisLinks makes the caller's payslip → transfer links match the lots: one private,
// manual link (role cost_basis) per payslip a lot was taken from.
func syncCostBasisLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, eventID uuid.UUID, lots []TransferLot) error {
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = $1 AND from_kind = $2 AND to_kind = $3
		AND to_id = $4 AND role = $5`, sc.UserID, SubjectPayslip, SubjectEvent, eventID, roleCostBasis); err != nil {
		return err
	}
	var seen []uuid.UUID
	for _, l := range lots {
		if l.SourcePayslipID == nil || slices.Contains(seen, *l.SourcePayslipID) {
			continue
		}
		seen = append(seen, *l.SourcePayslipID)
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
			to_id, role, confidence, manual) VALUES ($1, $2, 'private', $3, $4, $5, $6, $7, 1, true)`,
			sc.UserID, sc.HouseholdID, SubjectPayslip, *l.SourcePayslipID, SubjectEvent, eventID, roleCostBasis); err != nil {
			return err
		}
	}
	return nil
}
