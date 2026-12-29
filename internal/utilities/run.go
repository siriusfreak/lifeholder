package utilities

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- the run ----

// RunResult counts what a run did.
type RunResult struct {
	Contracts, Payments, Ambiguous, Tasks int
}

// matchers are the lower-cased texts a contract's debits carry (a name of at least three letters).
func matchers(c Contract) (names []string, number string) {
	p := strings.ToLower(strings.TrimSpace(c.Payee))
	if p == "" {
		p = strings.ToLower(strings.TrimSpace(c.Provider))
	}
	if len([]rune(p)) >= 3 {
		names = append(names, p)
	}
	if n := normNumber(c.CustomerNumber); len([]rune(n)) >= 5 {
		number = n
	}
	return names, number
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// containsWord reports name in text as whole words: "ewe" is no match in "gewerbeamt", nor "eon" in "leon".
func containsWord(text, name string) bool {
	for off := 0; ; {
		i := strings.Index(text[off:], name)
		if i < 0 {
			return false
		}
		i += off
		end := i + len(name)
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (i == 0 || !wordRune(before)) && (end == len(text) || !wordRune(after)) {
			return true
		}
		_, w := utf8.DecodeRuneInString(text[i:])
		off = i + w
	}
}

// matchBooking returns the contracts a payment fits: a customer number in the purpose wins over a name.
func matchBooking(b finport.Booking, cs []Contract) []int {
	text := strings.ToLower(strings.Join([]string{b.Name, b.MerchantName, b.Purpose, b.CreditorID, b.MandateRef}, " "))
	flat := normNumber(b.Purpose + " " + b.MandateRef)
	var byNumber, byName []int
	for i, c := range cs {
		names, number := matchers(c)
		if number != "" && strings.Contains(flat, number) {
			byNumber = append(byNumber, i)
			continue
		}
		for _, n := range names {
			if containsWord(text, n) {
				byName = append(byName, i)
				break
			}
		}
	}
	if len(byNumber) > 0 {
		return byNumber
	}
	return byName
}

// abschlagCap is the largest debit still taken for an Abschlag: 3 × the contract's Abschlag, or without
// one 3 × the median of the debits found (at least three), else no cap.
func abschlagCap(c Contract, amts []decimal.Decimal) *decimal.Decimal {
	three := decimal.NewFromInt(3)
	if c.Abschlag != nil && c.Abschlag.IsPositive() {
		v := c.Abschlag.Mul(three)
		return &v
	}
	if len(amts) < 3 {
		return nil
	}
	xs := slices.Clone(amts)
	slices.SortFunc(xs, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	v := xs[len(xs)/2].Mul(three)
	return &v
}

// Run is a member's run: it sums the member's own debits to each visible contract per month (a payment
// that fits several contracts by name only is left out), and for the member's own contracts keeps the
// Preisgarantie deadline, the Abschlag gap to-do and the monthly reading reminder.
func (s *Service) Run(ctx context.Context, sc scope.Scope) (RunResult, error) {
	var res RunResult
	today := s.today()
	cs, err := s.contracts(ctx, sc)
	if err != nil || len(cs) == 0 {
		return res, err
	}
	res.Contracts = len(cs)
	sums := make([]map[time.Time]*MonthPaid, len(cs))
	for i := range sums {
		sums[i] = map[time.Time]*MonthPaid{}
	}
	found := make([][]finport.Booking, len(cs))
	credits := make([][]finport.Booking, len(cs))
	if s.bookings != nil {
		bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: monthOf(today).AddDate(-24, 0, 0), OwnOnly: true})
		if err != nil {
			return res, err
		}
		for _, b := range bs {
			if b.OwnerID != sc.UserID || b.IsTransfer || (b.Currency != "" && b.Currency != "EUR") {
				continue
			}
			if b.Amount.IsPositive() {
				// A credit from the supplier: a reversed debit (Rücklastschrift) or a refund.
				if hits := matchBooking(b, cs); len(hits) == 1 {
					credits[hits[0]] = append(credits[hits[0]], b)
				}
				continue
			}
			if !b.Amount.IsNegative() {
				continue
			}
			hits := matchBooking(b, cs)
			// Several contracts fit (the old supplier and the basic supplier of one name, a new contract of the
			// same company): the one whose supply window (+45 days for the last Abschlag) holds the day.
			if len(hits) > 1 {
				hits = inSupplyWindow(hits, cs, b.BookingDate)
			}
			if len(hits) != 1 {
				if len(hits) > 1 {
					res.Ambiguous++
				}
				continue
			}
			found[hits[0]] = append(found[hits[0]], b)
		}
	}
	late := make([][]LateDebit, len(cs))
	for i, bs := range found {
		amts := make([]decimal.Decimal, len(bs))
		for j, b := range bs {
			amts[j] = b.Amount.Neg()
		}
		limit := abschlagCap(cs[i], amts)
		back := reversals(bs, amts, credits[i])
		for j, b := range bs {
			// A debit given back (Rücklastschrift) was not paid: no late-debit alert and not in the month's sum, so the
			// estimate does not count it.
			if back[j] {
				continue
			}
			if lateDebit(cs[i], b.BookingDate, amts[j], limit) {
				late[i] = append(late[i], LateDebit{Payer: sc.UserID, Booking: b.ID, On: dayOf(b.BookingDate), Amount: amts[j]})
			}
			// A Nachzahlung or a one-off is no Abschlag.
			if limit != nil && amts[j].GreaterThan(*limit) {
				continue
			}
			m := monthOf(b.BookingDate)
			x, ok := sums[i][m]
			if !ok {
				x = &MonthPaid{Month: m}
				sums[i][m] = x
			}
			x.Amount = x.Amount.Add(amts[j])
			x.Count++
		}
	}
	changed := false
	var household bool
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for i, c := range cs {
			if c.Visibility == scope.Private && c.OwnerID != sc.UserID {
				continue
			}
			before := map[time.Time]string{}
			rows, err := tx.Query(ctx, `DELETE FROM utility_payments WHERE contract_id = $1 AND payer_id = lh_user_id()
				RETURNING month, amount, count`, c.ID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var m time.Time
				var a decimal.Decimal
				var k int
				if err := rows.Scan(&m, &a, &k); err != nil {
					rows.Close()
					return err
				}
				before[monthOf(m)] = a.StringFixed(2) + "/" + fmt.Sprint(k)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if err := writeLateDebits(ctx, tx, c, sc.UserID, late[i]); err != nil {
				return err
			}
			same := len(before) == len(sums[i])
			for _, m := range sums[i] {
				if _, err := tx.Exec(ctx, `INSERT INTO utility_payments (owner_id, household_id, visibility, contract_id, payer_id,
						month, amount, count) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
					c.OwnerID, sc.HouseholdID, string(c.Visibility), c.ID, sc.UserID, m.Month, m.Amount.Round(2), m.Count); err != nil {
					return err
				}
				res.Payments++
				same = same && before[m.Month] == m.Amount.Round(2).StringFixed(2)+"/"+fmt.Sprint(m.Count)
			}
			if !same {
				changed = true
				household = household || c.Visibility == scope.Household
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	n, err := s.syncTasks(ctx, sc, today)
	if err != nil {
		return res, err
	}
	res.Tasks = n
	if changed {
		vis := scope.Private
		if household {
			vis = scope.Household
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectContract, SubjectID: sc.UserID,
				OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: "system"})
		}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// inSupplyWindow keeps the contracts whose supply window, extended by settleGraceDays, holds day.
func inSupplyWindow(hits []int, cs []Contract, day time.Time) []int {
	day = dayOf(day)
	var out []int
	for _, i := range hits {
		c := cs[i]
		if c.WithdrawnOn != nil {
			continue
		}
		if c.SupplyFrom != nil && day.Before(dayOf(*c.SupplyFrom)) {
			continue
		}
		if c.SupplyTo != nil && day.After(dayOf(*c.SupplyTo).AddDate(0, 0, settleGraceDays)) {
			continue
		}
		out = append(out, i)
	}
	return out
}

// lateAfterDays is how long after the supply end a debit is still the last Abschlag (bank days).
const lateAfterDays = 5

// lateDebit reports a debit of an ended contract booked more than five days after its last supply day that is
// neither the stated Nachzahlung (± 1 €) nor a one-off above the Abschlag cap after the final bill.
func lateDebit(c Contract, on time.Time, amount decimal.Decimal, limit *decimal.Decimal) bool {
	if c.SupplyTo == nil || !dayOf(on).After(dayOf(*c.SupplyTo).AddDate(0, 0, lateAfterDays)) {
		return false
	}
	if b := c.FinalBill.Balance; b != nil && b.IsNegative() && amount.Sub(b.Abs()).Abs().LessThanOrEqual(decimal.NewFromInt(1)) {
		return false
	}
	if limit != nil && amount.GreaterThan(*limit) && c.FinalBill.On != nil && !dayOf(on).Before(dayOf(*c.FinalBill.On)) {
		return false
	}
	return true
}

// writeLateDebits replaces the payer's entries in the contract's late debits.
func writeLateDebits(ctx context.Context, tx pgx.Tx, c Contract, payer uuid.UUID, mine []LateDebit) error {
	keep := slices.DeleteFunc(slices.Clone(c.LateDebits), func(d LateDebit) bool { return d.Payer == payer })
	if len(keep) == len(c.LateDebits) && len(mine) == 0 {
		return nil
	}
	all := append(keep, mine...)
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE utility_contracts SET late_debits = $2 WHERE id = $1`, c.ID, raw)
	return err
}

// reversals marks the debits a credit gave back (the bank or the supplier): each credit takes the latest debit of
// the same amount booked within 70 days before it that no other credit took.
func reversals(debits []finport.Booking, amounts []decimal.Decimal, credits []finport.Booking) map[int]bool {
	out := map[int]bool{}
	for _, c := range credits {
		best := -1
		for j, b := range debits {
			d := dayOf(c.BookingDate).Sub(dayOf(b.BookingDate)).Hours() / 24
			if out[j] || d < 0 || d > 70 || !c.Amount.Equal(amounts[j]) {
				continue
			}
			if best < 0 || b.BookingDate.After(debits[best].BookingDate) {
				best = j
			}
		}
		if best >= 0 {
			out[best] = true
		}
	}
	return out
}
