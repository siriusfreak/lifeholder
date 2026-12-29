package taxtrips

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxtrips/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the trips register (port.Store).
type Store struct{}

var _ port.Store = Store{}

// Storage of the trips register (migration 20261220050000_tax_trips.sql). Every table is private:
// RLS shows each member their own rows only, so every query here is the caller's own data.

const tripColumns = `id, owner_id, year, kind, source, coalesce(source_key, ''), start_on, end_on, title, destination,
	rate_key, car_km, breakfasts, lunches, dinners, hotel_breakfast, reimbursed_travel, reimbursed_meals,
	reimbursement_known, status, note, created_at, updated_at`

func scanTrip(row pgx.Row) (port.Trip, error) {
	var t port.Trip
	var kind, status string
	err := row.Scan(&t.ID, &t.OwnerID, &t.Year, &kind, &t.Source, &t.SourceKey, &t.StartOn, &t.EndOn, &t.Title,
		&t.Destination, &t.RateKey, &t.CarKm, &t.Breakfasts, &t.Lunches, &t.Dinners, &t.HotelBreakfast,
		&t.ReimbursedTravel, &t.ReimbursedMeals, &t.ReimbursementKnown, &status, &t.Note, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.Trip{}, taxport.ErrNotFound
	}
	t.Kind, t.Status = port.TripKind(kind), port.TripStatus(status)
	return t, err
}

const costColumns = `id, trip_id, claim_id, kind, source_kind, source_id, label, on_day, amount, breakfast, status`

func scanCost(row pgx.Row) (port.TripCost, error) {
	var c port.TripCost
	var kind, status string
	err := row.Scan(&c.ID, &c.TripID, &c.ClaimID, &kind, &c.SourceKind, &c.SourceID, &c.Label, &c.On, &c.Amount,
		&c.Breakfast, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.TripCost{}, taxport.ErrNotFound
	}
	c.Kind, c.Status = port.CostKind(kind), port.CostStatus(status)
	return c, err
}

const claimColumns = `id, owner_id, year, kind, key, status, share, count, rate, persons, move_on, extra, note`

func scanClaim(row pgx.Row) (port.WorkClaim, error) {
	var c port.WorkClaim
	var kind, status string
	err := row.Scan(&c.ID, &c.OwnerID, &c.Year, &kind, &c.Key, &status, &c.Share, &c.Count, &c.Rate, &c.Persons,
		&c.MoveOn, &c.Extra, &c.Note)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.WorkClaim{}, taxport.ErrNotFound
	}
	c.Kind, c.Status = port.ClaimKind(kind), port.ClaimStatus(status)
	return c, err
}

// Facts reads the caller's register of a year: the trips that count in it (the year's own,
// and other years' trips with a day or a paid cost in it: §11 Abs. 2 EStG) with their costs, the
// year before's other trips as the three-month context, the claims with their costs, application
// mails.
func (Store) Facts(ctx context.Context, tx pgx.Tx, year int) (port.TripFacts, error) {
	var f port.TripFacts
	from := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)
	rows, err := tx.Query(ctx, `SELECT `+tripColumns+` FROM tax_trips t WHERE owner_id = lh_user_id()
		AND (year = $1 OR (start_on <= $3 AND end_on >= $2)
		  OR EXISTS (SELECT 1 FROM tax_trip_costs c WHERE c.trip_id = t.id AND c.on_day BETWEEN $2 AND $3))
		ORDER BY start_on, id LIMIT 1000`, year, from, to)
	if err != nil {
		return f, err
	}
	if f.Trips, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.Trip, error) { return scanTrip(r) }); err != nil {
		return f, err
	}
	ids := make([]uuid.UUID, 0, len(f.Trips))
	for _, t := range f.Trips {
		ids = append(ids, t.ID)
	}
	rows, err = tx.Query(ctx, `SELECT `+tripColumns+` FROM tax_trips WHERE owner_id = lh_user_id()
		AND start_on >= $1 AND start_on < $2 AND status <> 'excluded' AND destination <> '' AND NOT (id = ANY($3))
		ORDER BY start_on, id LIMIT 1000`, from.AddDate(-1, 0, 0), from, ids)
	if err != nil {
		return f, err
	}
	if f.Context, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.Trip, error) { return scanTrip(r) }); err != nil {
		return f, err
	}
	rows, err = tx.Query(ctx, `SELECT `+claimColumns+` FROM tax_work_claims WHERE owner_id = lh_user_id() AND year = $1
		ORDER BY kind, key`, year)
	if err != nil {
		return f, err
	}
	if f.Claims, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.WorkClaim, error) { return scanClaim(r) }); err != nil {
		return f, err
	}
	rows, err = tx.Query(ctx, `SELECT c.id, c.trip_id, c.claim_id, c.kind, c.source_kind, c.source_id, c.label, c.on_day,
		c.amount, c.breakfast, c.status FROM tax_trip_costs c
		LEFT JOIN tax_work_claims w ON w.id = c.claim_id
		WHERE c.owner_id = lh_user_id() AND (c.trip_id = ANY($2) OR w.year = $1) ORDER BY c.on_day, c.id LIMIT 5000`, year, ids)
	if err != nil {
		return f, err
	}
	costs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.TripCost, error) { return scanCost(r) })
	if err != nil {
		return f, err
	}
	tripIdx := map[uuid.UUID]int{}
	for i, t := range f.Trips {
		tripIdx[t.ID] = i
	}
	claimIdx := map[uuid.UUID]int{}
	for i, c := range f.Claims {
		claimIdx[c.ID] = i
	}
	for _, c := range costs {
		switch {
		case c.TripID != nil:
			if i, ok := tripIdx[*c.TripID]; ok {
				f.Trips[i].Costs = append(f.Trips[i].Costs, c)
			}
		case c.ClaimID != nil:
			if i, ok := claimIdx[*c.ClaimID]; ok {
				f.Claims[i].Costs = append(f.Claims[i].Costs, c)
			}
		}
	}
	rows, err = tx.Query(ctx, `SELECT id, year, email_id, received_on, kind, portal, excluded FROM tax_applications
		WHERE owner_id = lh_user_id() AND year = $1 ORDER BY received_on, id LIMIT 2000`, year)
	if err != nil {
		return f, err
	}
	f.Applications, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.Application, error) {
		var a port.Application
		err := r.Scan(&a.ID, &a.Year, &a.EmailID, &a.ReceivedOn, &a.Kind, &a.Portal, &a.Excluded)
		return a, err
	})
	return f, err
}

// Lock serialises the trips refresh and the owner's edits per owner.
func (Store) Lock(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tax.trips:' || $1::text, 0))`, owner)
	return err
}

// UpsertCalendarTrip stores a calendar trip: a new one with the guessed place; an existing one gets
// its end day and title from the calendar (the place stays the owner's). It returns the trip id.
func (Store) UpsertCalendarTrip(ctx context.Context, tx pgx.Tx, sc scope.Scope, t port.Trip) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_trips (owner_id, household_id, year, kind, source, source_key, start_on, end_on,
			title, destination, rate_key)
		VALUES ($1, $2, $3, 'business', 'calendar', $4, $5, $6, $7, $8, $9)
		ON CONFLICT (owner_id, source_key) WHERE source_key IS NOT NULL DO UPDATE SET
			end_on = EXCLUDED.end_on, title = EXCLUDED.title,
			destination = CASE WHEN tax_trips.destination = '' THEN EXCLUDED.destination ELSE tax_trips.destination END
		RETURNING id`,
		sc.UserID, sc.HouseholdID, t.Year, t.SourceKey, t.StartOn, t.EndOn, truncate(t.Title, 200), truncate(t.Destination, 200),
		t.RateKey).Scan(&id)
	return id, err
}

// PruneCalendarTrips deletes the caller's suggested calendar trips of year the calendar no longer
// has (keep are the current source keys); decided trips stay.
func (Store) PruneCalendarTrips(ctx context.Context, tx pgx.Tx, year int, keep []string) (int, error) {
	if keep == nil {
		keep = []string{}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM tax_trips WHERE owner_id = lh_user_id() AND year = $1 AND source = 'calendar'
		AND status = 'suggested' AND NOT (source_key = ANY($2))`, year, keep)
	return int(tag.RowsAffected()), err
}

// InsertCost links a cost unless the same source is linked to that trip or claim already.
func (Store) InsertCost(ctx context.Context, tx pgx.Tx, sc scope.Scope, c port.TripCost) (bool, error) {
	status := c.Status
	if status == "" {
		status = port.CostSuggested
	}
	tag, err := tx.Exec(ctx, `INSERT INTO tax_trip_costs (owner_id, household_id, trip_id, claim_id, kind, source_kind, source_id,
			label, on_day, amount, breakfast, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT DO NOTHING`,
		sc.UserID, sc.HouseholdID, c.TripID, c.ClaimID, string(c.Kind), c.SourceKind, c.SourceID, truncate(c.Label, 200),
		c.On, c.Amount, c.Breakfast, string(status))
	return tag.RowsAffected() == 1, err
}

// PruneSuggestedCosts removes the caller's suggested, detected costs of year that the refresh no
// longer matches to the same trip or claim (keep: cost ids still matched); linked and excluded
// costs and costs typed by hand stay.
func (Store) PruneSuggestedCosts(ctx context.Context, tx pgx.Tx, year int, keep []uuid.UUID) (int, error) {
	if keep == nil {
		keep = []uuid.UUID{}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM tax_trip_costs c WHERE c.owner_id = lh_user_id() AND c.status = 'suggested'
		AND c.source_kind <> 'manual' AND NOT (c.id = ANY($2))
		AND (EXISTS (SELECT 1 FROM tax_trips t WHERE t.id = c.trip_id AND t.year = $1)
		  OR EXISTS (SELECT 1 FROM tax_work_claims w WHERE w.id = c.claim_id AND w.year = $1))`, year, keep)
	return int(tag.RowsAffected()), err
}

// CostIDBySource finds the caller's cost of a source on a trip or claim.
func (Store) CostIDBySource(ctx context.Context, tx pgx.Tx, trip, claim *uuid.UUID, kind string, source uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM tax_trip_costs WHERE owner_id = lh_user_id() AND source_kind = $3 AND source_id = $4
		AND (trip_id = $1 OR claim_id = $2)`, trip, claim, kind, source).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, taxport.ErrNotFound
	}
	return id, err
}

// DecidedCostSources lists the sources (kind:id) the caller linked or excluded on a trip or claim:
// the refresh never offers them to another one.
func (Store) DecidedCostSources(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT source_kind || ':' || source_id::text FROM tax_trip_costs
		WHERE owner_id = lh_user_id() AND source_id IS NOT NULL AND status <> 'suggested'`)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out, err
}

func (Store) GetTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.Trip, error) {
	return scanTrip(tx.QueryRow(ctx, `SELECT `+tripColumns+` FROM tax_trips WHERE id = $1 AND owner_id = lh_user_id()`, id))
}

func (Store) InsertTrip(ctx context.Context, tx pgx.Tx, sc scope.Scope, t port.Trip) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_trips (owner_id, household_id, year, kind, source, start_on, end_on, title,
			destination, rate_key, car_km, breakfasts, lunches, dinners, hotel_breakfast, reimbursed_travel,
			reimbursed_meals, reimbursement_known, status, note)
		VALUES ($1, $2, $3, $4, 'manual', $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19) RETURNING id`,
		sc.UserID, sc.HouseholdID, t.Year, string(t.Kind), t.StartOn, t.EndOn, t.Title, t.Destination, t.RateKey, t.CarKm,
		t.Breakfasts, t.Lunches, t.Dinners, t.HotelBreakfast, t.ReimbursedTravel, t.ReimbursedMeals, t.ReimbursementKnown,
		string(t.Status), t.Note).Scan(&id)
	return id, err
}

func (Store) UpdateTrip(ctx context.Context, tx pgx.Tx, t port.Trip) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_trips SET kind = $2, start_on = $3, end_on = $4, title = $5, destination = $6,
			rate_key = $7, car_km = $8, breakfasts = $9, lunches = $10, dinners = $11, hotel_breakfast = $12,
			reimbursed_travel = $13, reimbursed_meals = $14, reimbursement_known = $15, status = $16, note = $17, year = $18
		WHERE id = $1 AND owner_id = lh_user_id()`,
		t.ID, string(t.Kind), t.StartOn, t.EndOn, t.Title, t.Destination, t.RateKey, t.CarKm, t.Breakfasts, t.Lunches,
		t.Dinners, t.HotelBreakfast, t.ReimbursedTravel, t.ReimbursedMeals, t.ReimbursementKnown, string(t.Status), t.Note,
		t.Year)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

func (Store) DeleteManualTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_trips WHERE id = $1 AND owner_id = lh_user_id() AND source = 'manual'`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

func (Store) GetCost(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.TripCost, error) {
	return scanCost(tx.QueryRow(ctx, `SELECT `+costColumns+` FROM tax_trip_costs WHERE id = $1 AND owner_id = lh_user_id()`, id))
}

func (Store) UpdateCost(ctx context.Context, tx pgx.Tx, c port.TripCost) error {
	_, err := tx.Exec(ctx, `UPDATE tax_trip_costs SET kind = $2, amount = $3, label = $4, breakfast = $5, status = $6
		WHERE id = $1 AND owner_id = lh_user_id()`, c.ID, string(c.Kind), c.Amount, c.Label, c.Breakfast, string(c.Status))
	return err
}

// InsertManualCost stores a cost typed by hand on a trip of the caller and returns its id (the MCP
// plan action records it for its revert, §9.81).
func (Store) InsertManualCost(ctx context.Context, tx pgx.Tx, sc scope.Scope, trip uuid.UUID, c port.TripCost) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_trip_costs (owner_id, household_id, trip_id, kind, source_kind, label, on_day,
			amount, breakfast, status)
		SELECT $1, $2, t.id, $4, 'manual', $5, $6, $7, $8, 'linked' FROM tax_trips t WHERE t.id = $3 AND t.owner_id = lh_user_id()
		RETURNING id`,
		sc.UserID, sc.HouseholdID, trip, string(c.Kind), truncate(c.Label, 200), c.On, c.Amount, c.Breakfast).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, taxport.ErrNotFound
	}
	return id, err
}

// DeleteClaim removes a claim of the caller (the revert of a plan that created it).
func (Store) DeleteClaim(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_work_claims WHERE id = $1 AND owner_id = lh_user_id()
		AND NOT EXISTS (SELECT 1 FROM tax_trip_costs c WHERE c.claim_id = $1)`, id)
	return err
}

func (Store) DeleteManualCost(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_trip_costs WHERE id = $1 AND owner_id = lh_user_id() AND source_kind = 'manual'`, id)
	return err
}

// EnsureClaim creates the caller's claim (suggested) unless it exists; it returns the row.
func (Store) EnsureClaim(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, kind port.ClaimKind, key string, moveOn *time.Time,
	persons *int) (port.WorkClaim, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO tax_work_claims (owner_id, household_id, year, kind, key, move_on, persons)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (owner_id, year, kind, key) DO NOTHING`,
		sc.UserID, sc.HouseholdID, year, string(kind), key, moveOn, persons); err != nil {
		return port.WorkClaim{}, err
	}
	return scanClaim(tx.QueryRow(ctx, `SELECT `+claimColumns+` FROM tax_work_claims WHERE owner_id = lh_user_id()
		AND year = $1 AND kind = $2 AND key = $3`, year, string(kind), key))
}

func (Store) UpdateClaim(ctx context.Context, tx pgx.Tx, c port.WorkClaim) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_work_claims SET status = $2, share = $3, count = $4, rate = $5, persons = $6,
			move_on = $7, extra = $8, note = $9
		WHERE id = $1 AND owner_id = lh_user_id()`,
		c.ID, string(c.Status), c.Share, c.Count, c.Rate, c.Persons, c.MoveOn, c.Extra, c.Note)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// PruneSuggestedMoves deletes the caller's suggested moves of year that the refresh no longer
// detects (decided ones and moves added by hand, which are accepted, stay).
func (Store) PruneSuggestedMoves(ctx context.Context, tx pgx.Tx, year int, keep []string) error {
	if keep == nil {
		keep = []string{}
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_work_claims WHERE owner_id = lh_user_id() AND year = $1 AND kind = 'move'
		AND status = 'suggested' AND NOT (key = ANY($2))`, year, keep)
	return err
}

// InsertApplication stores an application mail once.
func (Store) InsertApplication(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, a port.ApplicationSignal) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO tax_applications (owner_id, household_id, year, email_id, received_on, kind, portal)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (owner_id, email_id) DO NOTHING`,
		sc.UserID, sc.HouseholdID, year, a.EmailID, a.ReceivedOn, a.Kind, truncate(a.Portal, 120))
	return tag.RowsAffected() == 1, err
}

// PruneDetectedApplications drops the year's application rows the mail scan no longer finds (the
// detector got stricter: a tenancy application, a thread reply), keeping every row the person
// decided on by hand (user_set).
func (Store) PruneDetectedApplications(ctx context.Context, tx pgx.Tx, year int, keep []uuid.UUID) (int, error) {
	if keep == nil {
		keep = []uuid.UUID{}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM tax_applications WHERE owner_id = lh_user_id() AND year = $1 AND NOT user_set
		AND NOT (email_id = ANY($2))`, year, keep)
	return int(tag.RowsAffected()), err
}

func (Store) SetApplicationExcluded(ctx context.Context, tx pgx.Tx, id uuid.UUID, excluded bool) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_applications SET excluded = $2, user_set = true WHERE id = $1 AND owner_id = lh_user_id()`, id, excluded)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// GetClaim reads the caller's claim of a year by kind and key.
func (Store) GetClaim(ctx context.Context, tx pgx.Tx, year int, kind port.ClaimKind, key string) (port.WorkClaim, error) {
	return scanClaim(tx.QueryRow(ctx, `SELECT `+claimColumns+` FROM tax_work_claims WHERE owner_id = lh_user_id()
		AND year = $1 AND kind = $2 AND key = $3`, year, string(kind), key))
}

// GetApplication reads one of the caller's application mails (pgx.ErrNoRows when none).
func (Store) GetApplication(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.Application, error) {
	var a port.Application
	err := tx.QueryRow(ctx, `SELECT id, year, email_id, received_on, kind, portal, excluded FROM tax_applications
		WHERE id = $1 AND owner_id = lh_user_id()`, id).Scan(&a.ID, &a.Year, &a.EmailID, &a.ReceivedOn, &a.Kind, &a.Portal, &a.Excluded)
	return a, err
}

// ClaimYear is the year of one of the caller's claims (pgx.ErrNoRows when none).
func (Store) ClaimYear(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	var year int
	err := tx.QueryRow(ctx, `SELECT year FROM tax_work_claims WHERE id = $1 AND owner_id = lh_user_id()`, id).Scan(&year)
	return year, err
}

// CostYear is the year of the trip or claim one of the caller's costs belongs to (pgx.ErrNoRows when none).
func (Store) CostYear(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	var year int
	err := tx.QueryRow(ctx, `SELECT coalesce(t.year, w.year) FROM tax_trip_costs c LEFT JOIN tax_trips t ON t.id = c.trip_id
			LEFT JOIN tax_work_claims w ON w.id = c.claim_id WHERE c.id = $1 AND c.owner_id = lh_user_id()`, id).Scan(&year)
	return year, err
}

// ApplicationYear is the year of one of the caller's application mails (pgx.ErrNoRows when none).
func (Store) ApplicationYear(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	var year int
	err := tx.QueryRow(ctx, `SELECT year FROM tax_applications WHERE id = $1 AND owner_id = lh_user_id()`, id).Scan(&year)
	return year, err
}

// AcceptSuggestedTrips accepts the caller's business trips still to decide that count in year
// (the year's own, and a trip across the year end).
func (Store) AcceptSuggestedTrips(ctx context.Context, tx pgx.Tx, year int) error {
	_, err := tx.Exec(ctx, `UPDATE tax_trips SET status = 'accepted' WHERE owner_id = lh_user_id()
				AND (year = $1 OR (start_on <= make_date($1, 12, 31) AND end_on >= make_date($1, 1, 1)))
				AND status = 'suggested' AND kind = 'business'`, year)
	return err
}

// SuggestedTripIDs are the business trips AcceptSuggestedTrips would accept, except one.
func (Store) SuggestedTripIDs(ctx context.Context, tx pgx.Tx, year int, except uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM tax_trips WHERE owner_id = lh_user_id()
			AND (year = $1 OR (start_on <= make_date($1, 12, 31) AND end_on >= make_date($1, 1, 1)))
			AND status = 'suggested' AND kind = 'business' AND id <> $2 ORDER BY start_on, id`, year, except)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// UnacceptTrips sets trips the caller's plan accepted back to suggested.
func (Store) UnacceptTrips(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE tax_trips SET status = 'suggested' WHERE owner_id = lh_user_id()
					AND id = ANY($1) AND status = 'accepted'`, ids)
	return err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
