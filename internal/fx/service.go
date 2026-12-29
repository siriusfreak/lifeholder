package fx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB: fx_rates holds public data without an owner. The sync job writes it on the system path;
// every read runs in the caller's scope (any signed-in member may SELECT), so a money view takes
// an app connection and no RLS-bypass audit line (§9.1).
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Errors.
var (
	// ErrNotSynced: no fixing of the last week is stored (the first sync has not run, or the ECB
	// has been unreachable for days). Callers that keep earlier results (fees) keep them.
	ErrNotSynced = errors.New("fx: rates not synced")
	ErrInvalid   = errors.New("fx: invalid input")
)

// Service holds the use cases.
type Service struct {
	db      DB
	fetch   Fetcher // nil: syncing is off (FX_ECB_URL=off); stored rates still convert
	clock   clock.Clock
	loc     *time.Location
	logger  *slog.Logger
	fullAge time.Duration
	// onHistory runs after a sync stored the rate history (the first load, or a reload after a long
	// outage): net worth recomputes its stored months (OnHistoryLoaded).
	onHistory func(ctx context.Context) error
}

// OnHistoryLoaded registers what runs once a sync loaded the rate history. Called once while
// wiring, before the jobs start.
func (s *Service) OnHistoryLoaded(fn func(ctx context.Context) error) { s.onHistory = fn }

var (
	_ fxport.Reader   = (*Service)(nil)
	_ fxport.TxReader = (*Service)(nil)
)

func (s *Service) now() time.Time { return s.clock.Now().In(s.loc) }

// SyncResult is what one sync did.
type SyncResult struct {
	Skipped bool
	Full    bool
	Days    int
	Changed int
	Latest  *time.Time
}

// publishedBy is when the ECB's fixing of a working day is normally out (about 16:00 CET).
const publishedHour, publishedMin = 16, 30

// expectedLatest is the newest fixing that should exist at now (local time): today after
// 16:30 on a weekday, else the previous weekday. TARGET holidays only cost one extra fetch.
func expectedLatest(now time.Time) time.Time {
	d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if now.Hour()*60+now.Minute() < publishedHour*60+publishedMin {
		d = d.AddDate(0, 0, -1)
	}
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// Sync fetches new fixings unless the stored ones are current (force: always). It is bounded: one
// HTTP request (the full history only when nothing recent is stored), one upsert.
func (s *Service) Sync(ctx context.Context, force bool) (SyncResult, error) {
	var res SyncResult
	if s.fetch == nil {
		res.Skipped = true
		return res, nil
	}
	var latest *time.Time
	if err := s.db.AsSystem(ctx, "fx: latest stored rate", func(tx pgx.Tx) error {
		var err error
		latest, err = latestDay(ctx, tx)
		return err
	}); err != nil {
		return res, err
	}
	now := s.now()
	if !force && latest != nil && !latest.Before(expectedLatest(now)) {
		res.Skipped, res.Latest = true, latest
		return res, nil
	}
	res.Full = latest == nil || now.Sub(*latest) > s.fullAge
	quotes, err := s.fetch.Fetch(ctx, res.Full)
	if err != nil {
		return res, err
	}
	days := map[time.Time]bool{}
	for _, qs := range quotes {
		for _, q := range qs {
			days[q.Day] = true
		}
	}
	res.Days = len(days)
	err = s.db.AsSystem(ctx, "fx: store ECB reference rates", func(tx pgx.Tx) error {
		var err error
		if res.Changed, err = storeQuotes(ctx, tx, quotes); err != nil {
			return err
		}
		res.Latest, err = latestDay(ctx, tx)
		return err
	})
	if err != nil {
		return res, err
	}
	if res.Full && res.Changed > 0 && s.onHistory != nil {
		// The rates are stored either way; a failed hook only means the old months wait for the next
		// settings change, so it does not fail (and re-download) the sync.
		if err := s.onHistory(ctx); err != nil {
			s.logger.WarnContext(ctx, "fx: history hook", "err", err)
		}
	}
	return res, nil
}

func foreign(currencies []string) []string {
	var want []string
	for _, c := range currencies {
		if !fxport.IsEUR(c) {
			want = append(want, fxport.Normalize(c))
		}
	}
	return want
}

// Table implements fx/port.Reader.
func (s *Service) Table(ctx context.Context, sc scope.Scope, currencies []string, from, to time.Time) (fxport.Table, error) {
	if len(foreign(currencies)) == 0 {
		return fxport.Table{}, nil
	}
	var t fxport.Table
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		t, err = s.TableTx(ctx, tx, currencies, from, to)
		return err
	})
	return t, err
}

// TableTx implements fx/port.TxReader: tx is the caller's scoped transaction.
func (s *Service) TableTx(ctx context.Context, tx pgx.Tx, currencies []string, from, to time.Time) (fxport.Table, error) {
	want := foreign(currencies)
	if len(want) == 0 {
		return fxport.Table{}, nil
	}
	q, err := readQuotes(ctx, tx, want, from.Add(-fxport.MaxLookback), to)
	if err != nil {
		return fxport.Table{}, err
	}
	return fxport.NewTable(q), nil
}

// staleAfter: a store whose newest fixing is older than this (before the asked day) is not synced.
const staleAfter = 7 * 24 * time.Hour

// Rates returns the fixings of one currency between from and to by day ("2006-01-02" → units per
// euro), the shape fees reads (fees.Rates). It fails with ErrNotSynced while the store lacks the
// last week's fixings, so the fee audit keeps its stored markups instead of dropping them; a
// currency the ECB does not quote returns an empty map.
func (s *Service) Rates(ctx context.Context, sc scope.Scope, currency string, from, to time.Time) (map[string]decimal.Decimal, error) {
	c := fxport.Normalize(currency)
	if len(c) != 3 || fxport.IsEUR(c) {
		return nil, fmt.Errorf("%w: currency", ErrInvalid)
	}
	var latest *time.Time
	var q map[string][]fxport.Quote
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if latest, err = latestDay(ctx, tx); err != nil {
			return err
		}
		q, err = readQuotes(ctx, tx, []string{c}, from, to)
		return err
	})
	if err != nil {
		return nil, err
	}
	need := to
	if today := s.now(); today.Before(need) {
		need = today
	}
	if latest == nil || need.Sub(*latest) > staleAfter {
		return nil, ErrNotSynced
	}
	out := make(map[string]decimal.Decimal, len(q[c]))
	for _, x := range q[c] {
		out[x.Day.Format(time.DateOnly)] = x.PerEUR
	}
	return out, nil
}

// Status is the newest fixing and the currencies quoted on it.
type Status struct {
	Enabled    bool
	Latest     *time.Time
	Currencies []string
}

// Status reports what is stored.
func (s *Service) Status(ctx context.Context, sc scope.Scope) (Status, error) {
	out := Status{Enabled: s.fetch != nil}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := readStatus(ctx, tx)
		out.Latest, out.Currencies = st.Latest, st.Currencies
		return err
	})
	return out, err
}

// maxRangeDays bounds the rates endpoint.
const maxRangeDays = 400

// Series is one currency's fixings for the rates endpoint.
func (s *Service) Series(ctx context.Context, sc scope.Scope, currency string, from, to time.Time) ([]fxport.Quote, error) {
	c := fxport.Normalize(currency)
	if len(c) != 3 || fxport.IsEUR(c) {
		return nil, fmt.Errorf("%w: currency", ErrInvalid)
	}
	if to.Before(from) || to.Sub(from) > maxRangeDays*24*time.Hour {
		return nil, fmt.Errorf("%w: range", ErrInvalid)
	}
	var q map[string][]fxport.Quote
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		q, err = readQuotes(ctx, tx, []string{c}, from, to)
		return err
	})
	return q[c], err
}
