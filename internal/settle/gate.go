package settle

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The settle gate (ADR 0008 §5). Since the N-way settle-up (H7) the page's RPC API serves every
// household of two or more adults: per-member balances, a plan of at most N−1 transfers, a fixed split
// of any number of shares. A household of one has nothing to settle and gets ErrNeedsTwoAdults, not
// an empty page that looks settled. The REST API (/api/settle, which stays until it is retired) and
// the settle_balance tool keep the two-member shape (one balance between "me" and "partner"), so they
// stay for a household of exactly two adults; the tool's N-way answer is a change of its description,
// which the tools golden pins. The members counted are the household's users: each has a login and
// bookings of their own (children have no login in R2, ADR 0008 §1). The runs are not gated: in a
// household of one they open no to-do.
//
// Removing a gate is the gate(...) call in module.go and its case in http.go's problem.

// ErrNeedsTwoAdults is the gate's answer (catalogue settle_needs_two_adults, params: adults). The RPC
// adapters pass it on as it is; REST answers it as a 409 problem.
var ErrNeedsTwoAdults = apperr.New(commonv1.AppError_APP_ERROR_SETTLE_NEEDS_TWO_ADULTS,
	"settling up needs a household of exactly two adults")

// errNeedsAdults is the same answer of the N-way gate (errors.Is matches either by the code).
var errNeedsAdults = apperr.New(commonv1.AppError_APP_ERROR_SETTLE_NEEDS_TWO_ADULTS,
	"settling up needs a household of at least two adults")

// Gate sizes: exactly two adults (REST, settle_balance) or at least two (the RPC API, N-way).
const (
	exactlyTwo = false
	atLeastTwo = true
)

// gate wraps uc so that every use case first checks the size of the caller's household.
func gate(uc UseCases, db DB, nway bool) UseCases { return gated{uc: uc, db: db, nway: nway} }

type gated struct {
	uc   UseCases
	db   DB
	nway bool
}

var _ UseCases = gated{}

// check is the gate's one condition.
func (g gated) check(ctx context.Context, sc scope.Scope) error {
	var n int
	err := g.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE household_id = lh_household_id()`).Scan(&n)
	})
	if err != nil {
		return err
	}
	params := map[string]string{"adults": strconv.Itoa(n)}
	if g.nway {
		if n < 2 {
			return errNeedsAdults.WithParams(params)
		}
		return nil
	}
	if n != 2 {
		return ErrNeedsTwoAdults.WithParams(params)
	}
	return nil
}

func (g gated) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	if err := g.check(ctx, sc); err != nil {
		return Overview{}, err
	}
	return g.uc.Overview(ctx, sc)
}

func (g gated) UpdateSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error) {
	if err := g.check(ctx, sc); err != nil {
		return Settings{}, err
	}
	return g.uc.UpdateSettings(ctx, sc, in)
}

func (g gated) SetAccountMode(ctx context.Context, sc scope.Scope, id uuid.UUID, mode string) error {
	if err := g.check(ctx, sc); err != nil {
		return err
	}
	return g.uc.SetAccountMode(ctx, sc, id, mode)
}

func (g gated) AddEntry(ctx context.Context, sc scope.Scope, in EntryInput) (Entry, error) {
	if err := g.check(ctx, sc); err != nil {
		return Entry{}, err
	}
	return g.uc.AddEntry(ctx, sc, in)
}

func (g gated) DeleteEntry(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	if err := g.check(ctx, sc); err != nil {
		return err
	}
	return g.uc.DeleteEntry(ctx, sc, id)
}

func (g gated) Bookings(ctx context.Context, sc scope.Scope, month time.Time) ([]OwnBooking, error) {
	if err := g.check(ctx, sc); err != nil {
		return nil, err
	}
	return g.uc.Bookings(ctx, sc, month)
}

func (g gated) SetOverride(ctx context.Context, sc scope.Scope, txID uuid.UUID, mode string) error {
	if err := g.check(ctx, sc); err != nil {
		return err
	}
	return g.uc.SetOverride(ctx, sc, txID, mode)
}

func (g gated) RequestRun(ctx context.Context, sc scope.Scope) error {
	if err := g.check(ctx, sc); err != nil {
		return err
	}
	return g.uc.RequestRun(ctx, sc)
}
