package fx

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// historyFloor: fixings before it are not stored (the household's history starts long after).
var historyFloor = time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)

// upsertBatch is how many rows one statement writes.
const upsertBatch = 5000

// storeQuotes writes the quotes and returns how many rows were new or changed.
func storeQuotes(ctx context.Context, tx pgx.Tx, quotes map[string][]fxport.Quote) (int, error) {
	ccys := make([]string, 0, len(quotes))
	for c := range quotes {
		ccys = append(ccys, c)
	}
	slices.Sort(ccys)
	var days, codes, rates []string
	flush := func() (int, error) {
		if len(days) == 0 {
			return 0, nil
		}
		tag, err := tx.Exec(ctx, `INSERT INTO fx_rates (day, currency, per_eur)
			SELECT d, c, r FROM unnest($1::date[], $2::text[], $3::numeric[]) AS u(d, c, r)
			ON CONFLICT (currency, day) DO UPDATE SET per_eur = EXCLUDED.per_eur, fetched_at = now()
			WHERE fx_rates.per_eur <> EXCLUDED.per_eur`, days, codes, rates)
		days, codes, rates = days[:0], codes[:0], rates[:0]
		return int(tag.RowsAffected()), err
	}
	total := 0
	for _, c := range ccys {
		for _, q := range quotes[c] {
			days = append(days, q.Day.Format(time.DateOnly))
			codes = append(codes, c)
			rates = append(rates, q.PerEUR.String())
			if len(days) >= upsertBatch {
				n, err := flush()
				if err != nil {
					return total, err
				}
				total += n
			}
		}
	}
	n, err := flush()
	return total + n, err
}

// latestDay is the newest stored fixing (nil: nothing stored).
func latestDay(ctx context.Context, tx pgx.Tx) (*time.Time, error) {
	var d *time.Time
	err := tx.QueryRow(ctx, `SELECT max(day) FROM fx_rates`).Scan(&d)
	return d, err
}

// status is what the status endpoint shows.
type status struct {
	Latest     *time.Time
	Currencies []string
}

func readStatus(ctx context.Context, tx pgx.Tx) (status, error) {
	var st status
	var err error
	if st.Latest, err = latestDay(ctx, tx); err != nil || st.Latest == nil {
		return st, err
	}
	rows, err := tx.Query(ctx, `SELECT currency FROM fx_rates WHERE day = $1 ORDER BY currency`, *st.Latest)
	if err != nil {
		return st, err
	}
	st.Currencies, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return st, err
}

// readQuotes reads the quotes of ccys between from and to.
func readQuotes(ctx context.Context, tx pgx.Tx, ccys []string, from, to time.Time) (map[string][]fxport.Quote, error) {
	rows, err := tx.Query(ctx, `SELECT currency, day, per_eur::text FROM fx_rates
		WHERE currency = ANY($1) AND day BETWEEN $2 AND $3 ORDER BY currency, day`,
		ccys, from.Format(time.DateOnly), to.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]fxport.Quote{}
	for rows.Next() {
		var c, raw string
		var d time.Time
		if err := rows.Scan(&c, &d, &raw); err != nil {
			return nil, err
		}
		v, err := decimal.NewFromString(raw)
		if err != nil {
			return nil, err
		}
		out[c] = append(out[c], fxport.Quote{Day: d, PerEUR: v})
	}
	return out, rows.Err()
}
