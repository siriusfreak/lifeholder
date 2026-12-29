// Package fx is fx's published port: exchange rate tables.
//
// What other modules read from the fx module (ARCHITECTURE.md §9.53): the ECB euro
// reference rates by day, loaded once per computation into a Table that converts amounts to EUR.
// The rates are public data (no household data is stored or sent); a Table is pure and safe to
// share between goroutines.
//
// Its declarations moved here from internal/fx/port (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package fx

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Quote is one ECB reference rate: PerEUR units of the currency buy one euro on Day.
type Quote struct {
	Day    time.Time
	PerEUR decimal.Decimal
}

// MaxLookback is how far a day without its own fixing (a weekend, a TARGET holiday, a day after
// the last sync) falls back to the last earlier fixing. A currency the ECB stopped quoting (RUB
// since March 2022) has no rate after that.
const MaxLookback = 31 * 24 * time.Hour

// Table holds the quotes of some currencies, ascending by day.
type Table struct {
	quotes map[string][]Quote
}

// NewTable builds a table; quotes are copied, sorted and keyed by upper-case currency code.
func NewTable(quotes map[string][]Quote) Table {
	t := Table{quotes: make(map[string][]Quote, len(quotes))}
	for ccy, qs := range quotes {
		ccy = Normalize(ccy)
		var keep []Quote
		for _, q := range qs {
			if q.PerEUR.IsPositive() {
				keep = append(keep, Quote{Day: civil(q.Day), PerEUR: q.PerEUR})
			}
		}
		keep = append(keep, t.quotes[ccy]...)
		slices.SortFunc(keep, func(a, b Quote) int { return a.Day.Compare(b.Day) })
		keep = slices.CompactFunc(keep, func(a, b Quote) bool { return a.Day.Equal(b.Day) })
		if len(keep) > 0 {
			t.quotes[ccy] = keep
		}
	}
	return t
}

// Normalize is the currency code as stored: trimmed and upper case ("" stays "").
func Normalize(ccy string) string { return strings.ToUpper(strings.TrimSpace(ccy)) }

// IsEUR reports whether an amount in ccy needs no conversion (finance stores "" only for EUR).
func IsEUR(ccy string) bool {
	c := Normalize(ccy)
	return c == "" || c == "EUR"
}

// Empty reports a table without any quote (fx not wired, or nothing synced yet).
func (t Table) Empty() bool { return len(t.quotes) == 0 }

// Currencies are the table's currencies, sorted.
func (t Table) Currencies() []string {
	out := make([]string, 0, len(t.quotes))
	for c := range t.quotes {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// Rate is the fixing that holds on day: the day's own, else the last earlier one within
// MaxLookback.
func (t Table) Rate(ccy string, day time.Time) (Quote, bool) {
	qs := t.quotes[Normalize(ccy)]
	if len(qs) == 0 {
		return Quote{}, false
	}
	d := civil(day)
	i, found := slices.BinarySearchFunc(qs, d, func(q Quote, d time.Time) int { return q.Day.Compare(d) })
	if found {
		return qs[i], true
	}
	if i == 0 {
		return Quote{}, false
	}
	q := qs[i-1]
	if d.Sub(q.Day) > MaxLookback {
		return Quote{}, false
	}
	return q, true
}

// ToEUR converts amount in ccy on day to euros (rounded to the cent) and returns the fixing used.
// EUR (or "") converts to itself with a zero Quote; a currency or day without a rate is not ok.
func (t Table) ToEUR(amount decimal.Decimal, ccy string, day time.Time) (decimal.Decimal, Quote, bool) {
	if IsEUR(ccy) {
		return amount, Quote{}, true
	}
	q, ok := t.Rate(ccy, day)
	if !ok {
		return decimal.Zero, Quote{}, false
	}
	return amount.Div(q.PerEUR).Round(2), q, true
}

// FromEUR converts euros to ccy on day (rounded to the cent).
func (t Table) FromEUR(eur decimal.Decimal, ccy string, day time.Time) (decimal.Decimal, bool) {
	if IsEUR(ccy) {
		return eur, true
	}
	q, ok := t.Rate(ccy, day)
	if !ok {
		return decimal.Zero, false
	}
	return eur.Mul(q.PerEUR).Round(2), true
}

// Reader loads the quotes of the given currencies for days from..to (with MaxLookback before
// from, so the first days can fall back) in the caller's scope (the rates are readable by any
// signed-in member; no system connection, §9.1). EUR and "" are ignored; an unknown currency is
// simply missing from the table.
type Reader interface {
	Table(ctx context.Context, sc scope.Scope, currencies []string, from, to time.Time) (Table, error)
}

// TxReader is Reader inside a scoped transaction the caller already holds (finance's pairing run),
// so the read takes no second connection.
type TxReader interface {
	TableTx(ctx context.Context, tx pgx.Tx, currencies []string, from, to time.Time) (Table, error)
}

// Load is Reader.Table for the foreign currencies among ccys; a nil reader or no foreign
// currency gives an empty table without a call.
func Load(ctx context.Context, r Reader, sc scope.Scope, ccys []string, from, to time.Time) (Table, error) {
	if r == nil {
		return Table{}, nil
	}
	return load(ccys, from, to, func(want []string, from, to time.Time) (Table, error) {
		return r.Table(ctx, sc, want, from, to)
	})
}

// LoadTx is Load inside the caller's scoped transaction.
func LoadTx(ctx context.Context, r TxReader, tx pgx.Tx, ccys []string, from, to time.Time) (Table, error) {
	if r == nil {
		return Table{}, nil
	}
	return load(ccys, from, to, func(want []string, from, to time.Time) (Table, error) {
		return r.TableTx(ctx, tx, want, from, to)
	})
}

func load(ccys []string, from, to time.Time, read func(want []string, from, to time.Time) (Table, error)) (Table, error) {
	var want []string
	for _, c := range ccys {
		if !IsEUR(c) {
			want = append(want, Normalize(c))
		}
	}
	slices.Sort(want)
	want = slices.Compact(want)
	if len(want) == 0 {
		return Table{}, nil
	}
	if to.Before(from) {
		from, to = to, from
	}
	return read(want, from, to)
}

// Stamp is how a converted amount is labelled: the original amount and currency and the fixing
// used («≈ € (ECB d.m.)»).
type Stamp struct {
	Amount   decimal.Decimal
	Currency string
	Rate     decimal.Decimal
	RateDay  time.Time
}

// StampOf builds the label of a conversion (nil for EUR).
func StampOf(amount decimal.Decimal, ccy string, q Quote) *Stamp {
	if IsEUR(ccy) || q.Day.IsZero() {
		return nil
	}
	return &Stamp{Amount: amount, Currency: Normalize(ccy), Rate: q.PerEUR, RateDay: q.Day}
}

// Latest is the newest quote of a currency in the table.
func (t Table) Latest(ccy string) (Quote, bool) {
	qs := t.quotes[Normalize(ccy)]
	if len(qs) == 0 {
		return Quote{}, false
	}
	return qs[len(qs)-1], true
}

// Compare orders currency codes with EUR first, then by code.
func Compare(a, b string) int {
	ea, eb := IsEUR(a), IsEUR(b)
	switch {
	case ea && !eb:
		return -1
	case eb && !ea:
		return 1
	}
	return cmp.Compare(Normalize(a), Normalize(b))
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// SplitToEUR converts a total and its parts (a split booking's lines) on day so that the converted
// parts add up exactly to the converted total: each part is rounded, the largest part takes the
// remaining cents.
func (t Table) SplitToEUR(total decimal.Decimal, parts []decimal.Decimal, ccy string, day time.Time) (decimal.Decimal, []decimal.Decimal, Quote, bool) {
	eur, q, ok := t.ToEUR(total, ccy, day)
	if !ok {
		return decimal.Zero, nil, Quote{}, false
	}
	out := make([]decimal.Decimal, len(parts))
	if len(parts) == 0 {
		return eur, out, q, true
	}
	sum, big := decimal.Zero, 0
	for i, p := range parts {
		out[i], _, _ = t.ToEUR(p, ccy, day)
		sum = sum.Add(out[i])
		if p.Abs().GreaterThan(parts[big].Abs()) {
			big = i
		}
	}
	partsTotal := decimal.Zero
	for _, p := range parts {
		partsTotal = partsTotal.Add(p)
	}
	if partsTotal.Equal(total) {
		out[big] = out[big].Add(eur.Sub(sum))
	}
	return eur, out, q, true
}
