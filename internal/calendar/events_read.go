package calendar

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Events lists the caller's own stored events overlapping [from, to) (Berlin days), ordered by start
// day. Calendars are private (§9.11 applies to them as well), so this is always the caller's own
// calendar. The health module reads it (through server) to propose bonus-programme entries.
func (s *Service) Events(ctx context.Context, sc scope.Scope, from, to time.Time) ([]Event, error) {
	if !to.After(from) || to.Sub(from) > 3*366*24*time.Hour {
		return nil, fmt.Errorf("%w: event range", ErrInvalid)
	}
	var out []Event
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = eventsBetween(ctx, tx, civil(from), civil(to))
		return err
	})
	return out, err
}
