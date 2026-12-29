package tax

import (
	"context"

	"github.com/jackc/pgx/v5"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-only view for the pension module (ARCHITECTURE.md §9.43): server adapts it to
// pension.RegisterSource. It reads in the caller's scope; nothing is written.

// PensionPolicy is a bAV / Riester / Rürup policy of the insurance register (taxinsurance/port).
type PensionPolicy = insport.PensionPolicy

// PensionPolicies lists the caller's own pension policies: those whose Versicherungsnehmer is the
// caller, or (without one) that the caller owns. Dismissed policies aside; ended ones stay (a paused
// or past bAV still pays out).
func (s *Service) PensionPolicies(ctx context.Context, sc scope.Scope, currentYear int) ([]PensionPolicy, error) {
	var out []PensionPolicy
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if s.insurance == nil {
			return nil
		}
		var err error
		out, err = s.insurance.OwnPensionPolicies(ctx, tx, currentYear, InsBAV, InsRiester, InsRuerup)
		return err
	})
	return out, err
}
