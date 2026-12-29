package invest

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/shopspring/decimal"
)

// FlexError is an error document from the Flex Web Service.
type FlexError struct {
	// Op is the call that answered with the error: SendRequest or GetStatement.
	Op      string
	Code    string
	Message string
}

func (e *FlexError) Error() string { return "ibkr flex: " + e.Op + " error " + e.Code }

// Class names the error without anything secret: the call and IBKR's numeric code (the token and the
// reference code are never part of it), for logs, river_job.errors and the import's details.
func (e *FlexError) Class() string {
	if e.Op == "" {
		return e.Code
	}
	return e.Op + " " + e.Code
}

// Pending reports whether the statement is still being generated or the service asks to retry
// (1001 could not generate now, 1004 incomplete, 1005-1008 settlement/FIFO/MTM data not ready,
// 1009 heavy load, 1018 too many requests, 1019 generation in progress, 1021 could not retrieve).
func (e *FlexError) Pending() bool {
	switch e.Code {
	case "1001", "1004", "1005", "1006", "1007", "1008", "1009", "1018", "1019", "1021":
		return true
	}
	return false
}

// TokenProblem reports an expired, invalid or IP-restricted token or an inactive account: the
// user has to create a new token, retrying cannot help.
func (e *FlexError) TokenProblem() bool {
	switch e.Code {
	case "1011", "1012", "1013", "1015":
		return true
	}
	return false
}

// NotAvailable reports 1003 "Statement is not available": for an explicit range this means the
// account did not exist yet (or IBKR has nothing for those days).
func (e *FlexError) NotAvailable() bool { return e.Code == "1003" }

// QueryProblem reports a query id the token does not own or that is invalid.
func (e *FlexError) QueryProblem() bool {
	return e.Code == "1014" || e.Code == "1016" || e.Code == "1020"
}

// ErrFlexPending is returned when the statement was still not ready after the polls of one run.
var ErrFlexPending = errors.New("ibkr flex: statement still being generated")

// MaxFlexRangeDays is the longest range one SendRequest may ask for (both ends included).
const MaxFlexRangeDays = 365

// FlexRange is an explicit statement range (dates, both included); the zero value means the
// period saved with the query.
type FlexRange struct {
	From, To time.Time
}

// IsZero reports whether r leaves the period to the query.
func (r FlexRange) IsZero() bool { return r.From.IsZero() && r.To.IsZero() }

// Days is the number of days covered, both ends included.
func (r FlexRange) Days() int { return int(r.To.Sub(r.From).Hours()/24) + 1 }

// FlexFetcher fetches one Flex statement: the ibkr plugin's client (plugins/ibkr) is the one in the
// official build. Its errors are *FlexError for IBKR's error documents and ErrFlexPending (wrapped)
// when the statement is still being generated; a range longer than MaxFlexRangeDays is ErrInvalid.
// The token and the reference code never appear in an error.
type FlexFetcher interface {
	Fetch(ctx context.Context, token, queryID string, r FlexRange) ([]byte, error)
}

// ErrBaseCurrency is returned for an IBKR account whose base currency is not EUR: Flex rates are
// "to base", and German tax needs EUR.
var ErrBaseCurrency = errors.New("ibkr flex: account base currency is not EUR")

// ErrMissingFX is returned for a statement with foreign-currency rows but no fxRateToBase: the
// Flex query lacks that field, and taking the amounts as EUR would skew FIFO and the tax lines.
var ErrMissingFX = errors.New("ibkr flex: foreign-currency rows without fxRateToBase")

// SectionCount counts the rows of one statement section: read into events, or skipped (not an
// investment event, or unreadable).
type SectionCount struct {
	Read    int `json:"read"`
	Skipped int `json:"skipped"`
}

// FlexStats describes what one Flex response held (diagnostics; counts and dates only).
type FlexStats struct {
	Statements int
	From, To   time.Time // range the statements cover; zero when unknown
	Trades     SectionCount
	Cash       SectionCount
	Corporate  SectionCount
	Positions  int // SUMMARY open-position rows read (LOT rows added up when there is no SUMMARY)
	// UnreadablePositions counts statements whose open positions had a row without ISIN or
	// quantity: their holdings are not used to reconcile.
	UnreadablePositions int
	Prices              int // distinct price marks (one per ISIN and day, shared by the accounts)
	// Accounts breaks the counts down per IBKR account (a query may cover several).
	Accounts map[string]FlexAccountStats
}

// FlexAccountStats is one account's part of a Flex response.
type FlexAccountStats struct {
	Statements int
	From, To   time.Time
	Trades     SectionCount
	Cash       SectionCount
	Corporate  SectionCount
	Positions  int
	Prices     int // price marks this account's statements carried (one per ISIN and day)
}

// Add adds o's counts to s.
func (s *FlexStats) Add(o FlexStats) {
	s.Trades.Read += o.Trades.Read
	s.Trades.Skipped += o.Trades.Skipped
	s.Cash.Read += o.Cash.Read
	s.Cash.Skipped += o.Cash.Skipped
	s.Corporate.Read += o.Corporate.Read
	s.Corporate.Skipped += o.Corporate.Skipped
	s.Positions += o.Positions
	s.UnreadablePositions += o.UnreadablePositions
}

// HeldPosition is one open position as IBKR reports it (the SUMMARY row, or the LOT rows added up
// when the query has no SUMMARY), with the rate that converts its currency to EUR.
type HeldPosition struct {
	ISIN        string
	Quantity    decimal.Decimal
	Currency    string
	FX          decimal.Decimal // EUR per unit of Currency
	MarkPrice   decimal.Decimal // in Currency
	CostMoney   decimal.Decimal // cost basis of the whole position in Currency; zero = unknown
	CostPrice   decimal.Decimal
	OpenDate    time.Time // zero when IBKR leaves openDateTime empty
	Description string
}

// HoldingSnapshot is an account's open positions on one day (from a statement that had the
// OpenPositions section).
type HoldingSnapshot struct {
	Day       time.Time
	Positions map[string]HeldPosition // by ISIN
	// Unreadable marks a list with rows that could not be read: it must not drive reconciliation.
	Unreadable bool
}

// FlexReport is a Flex response as the sync uses it (MergeFlexStatements): one batch per account
// with every statement merged (events deduplicated by IBKR transaction id, one price per ISIN and
// day), the daily holdings for the reconciliation, and what the response held.
type FlexReport struct {
	Batches  []Batch
	Holdings map[string][]HoldingSnapshot // by account ref, oldest first
	Stats    FlexStats
}

// FeedReader reads what a broker's Feed fetched (IBKR's Flex XML, read by the ibkr plugin) into
// its statements, one per account and period, in the response's order. A response that is not a
// statement is ErrBadFile; a statement of an account whose base currency is not EUR is
// ErrBaseCurrency, one with foreign-currency rows but no rate to base ErrMissingFX. A response
// without statements is no statement and no error.
type FeedReader func(data []byte) ([]FlexStatement, error)

// FlexStatement is one statement of a Flex response as the ibkr plugin reads it: one account's
// securities, events, price marks and open positions over From..To (a response for an explicit
// range from a query saved with a daily period holds one per business day, fromDate = toDate).
type FlexStatement struct {
	// AccountRef is IBKR's account id (at most 64 characters).
	AccountRef string
	// From and To are the statement's period; zero when it names none.
	From, To time.Time
	// Instruments are the securities the statement names, by ISIN (Batch.AddInstrument's merge).
	Instruments map[string]InstrumentInfo
	// Events are the trades, cash transactions and corporate actions read, in the statement's
	// order, each with the time of day it sorts by within its day.
	Events []FlexEvent
	// Prices are the day's marks of the open positions, in EUR.
	Prices []NewPrice
	// Holdings are the open positions at the end of the statement's day; nil when the statement
	// has no OpenPositions section (holdings are then not reconciled) or no day.
	Holdings *HoldingSnapshot
	// Trades, Cash and Corporate count the rows read into events or skipped; Positions the open
	// positions read; UnreadablePositions is 1 when a position row in scope could not be read.
	Trades, Cash, Corporate SectionCount
	Positions               int
	UnreadablePositions     int
}

// FlexEvent is one event of a statement with the timestamp it sorts by within its trade day (IBKR's
// dateTime, "" when the row has none).
type FlexEvent struct {
	Event NewEvent
	At    string
}

// MergeFlexStatements merges the statements of one Flex response into a report: per account one
// batch (an event repeated by an overlapping statement once, by its source id; one price per ISIN
// and day, the later statement's), the holdings by day (oldest first) and the counts.
func MergeFlexStatements(sts []FlexStatement) FlexReport {
	out := FlexReport{Holdings: map[string][]HoldingSnapshot{}}
	out.Stats.Statements = len(sts)
	out.Stats.Accounts = map[string]FlexAccountStats{}
	type acc struct {
		b      Batch
		evs    []orderedEvent
		seen   map[string]bool
		prices map[string]int // ISIN|day -> index in b.Prices
		snaps  map[time.Time]HoldingSnapshot
	}
	byAccount := map[string]*acc{}
	var order []string
	for _, st := range sts {
		ref := st.AccountRef
		a := byAccount[ref]
		if a == nil {
			a = &acc{b: Batch{Broker: BrokerIBKR, AccountRef: ref, BaseCurrency: "EUR"}, seen: map[string]bool{},
				prices: map[string]int{}, snaps: map[time.Time]HoldingSnapshot{}}
			byAccount[ref] = a
			order = append(order, ref)
		}
		for _, info := range st.Instruments {
			a.b.instrument(info)
		}
		for _, fe := range st.Events {
			if a.seen[fe.Event.SourceID] {
				continue // the same transaction in an overlapping statement
			}
			a.seen[fe.Event.SourceID] = true
			a.evs = append(a.evs, orderedEvent{e: fe.Event, at: fe.At, pos: len(a.evs)})
		}
		for _, p := range st.Prices {
			key := p.ISIN + "|" + p.AsOf.Format(time.DateOnly)
			if i, ok := a.prices[key]; ok {
				a.b.Prices[i] = p // the later statement's mark of that day wins
				continue
			}
			a.prices[key] = len(a.b.Prices)
			a.b.Prices = append(a.b.Prices, p)
		}
		if st.Holdings != nil {
			a.snaps[st.Holdings.Day] = *st.Holdings
		}
		a.b.Skipped += st.Trades.Skipped + st.Cash.Skipped + st.Corporate.Skipped
		one := FlexStats{Trades: st.Trades, Cash: st.Cash, Corporate: st.Corporate, Positions: st.Positions,
			UnreadablePositions: st.UnreadablePositions}
		out.Stats.Add(one)
		as := out.Stats.Accounts[ref]
		as.Statements++
		as.Trades.Read += one.Trades.Read
		as.Trades.Skipped += one.Trades.Skipped
		as.Cash.Read += one.Cash.Read
		as.Cash.Skipped += one.Cash.Skipped
		as.Corporate.Read += one.Corporate.Read
		as.Corporate.Skipped += one.Corporate.Skipped
		as.Positions += one.Positions
		if from := st.From; !from.IsZero() && (out.Stats.From.IsZero() || from.Before(out.Stats.From)) {
			out.Stats.From = from
		}
		if to := st.To; !to.IsZero() && to.After(out.Stats.To) {
			out.Stats.To = to
		}
		if from := st.From; !from.IsZero() && (as.From.IsZero() || from.Before(as.From)) {
			as.From = from
		}
		if to := st.To; !to.IsZero() && to.After(as.To) {
			as.To = to
		}
		out.Stats.Accounts[ref] = as
	}
	prices := map[string]bool{} // ISIN|day: one mark per security and day, whichever account reported it
	for _, ref := range order {
		a := byAccount[ref]
		sortEvents(a.evs)
		for _, oe := range a.evs {
			a.b.Events = append(a.b.Events, oe.e)
		}
		for _, p := range a.b.Prices {
			prices[p.ISIN+"|"+p.AsOf.Format(time.DateOnly)] = true
		}
		as := out.Stats.Accounts[ref]
		as.Prices = len(a.b.Prices)
		out.Stats.Accounts[ref] = as
		out.Batches = append(out.Batches, a.b)
		snaps := make([]HoldingSnapshot, 0, len(a.snaps))
		for _, sn := range a.snaps {
			snaps = append(snaps, sn)
		}
		sort.Slice(snaps, func(i, j int) bool { return snaps[i].Day.Before(snaps[j].Day) })
		if len(snaps) > 0 {
			out.Holdings[ref] = snaps
		}
	}
	out.Stats.Prices = len(prices)
	return out
}

type orderedEvent struct {
	e   NewEvent
	at  string // sortable timestamp within the day
	pos int
}

func sortEvents(evs []orderedEvent) {
	sort.SliceStable(evs, func(i, j int) bool {
		a, c := evs[i], evs[j]
		if !a.e.TradeDate.Equal(c.e.TradeDate) {
			return a.e.TradeDate.Before(c.e.TradeDate)
		}
		if a.at != c.at {
			return a.at < c.at
		}
		return a.pos < c.pos
	})
}
