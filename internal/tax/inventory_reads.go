package tax

import (
	"context"

	"github.com/jackc/pgx/v5"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-only views for the home inventory (ARCHITECTURE.md §9.33): server adapts them to the
// inventory module's consumer ports. Both read in the caller's scope; nothing is written.

// InventoryPurchases lists the purchases the caller sees whose payment year is fromYear or later,
// with their members and lines (newest payment first).
func (s *Service) InventoryPurchases(ctx context.Context, sc scope.Scope, fromYear int) ([]Purchase, error) {
	var out []Purchase
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.purchases.ListPurchases(ctx, tx, PurchaseQuery{FromYear: fromYear, WithDetail: true})
		return err
	})
	return out, err
}

// HausratInsurance is a Hausrat policy of the insurance register (taxinsurance/port).
type HausratInsurance = insport.HausratInsurance

// HausratInsurances lists the register's Hausrat policies the caller sees (dismissed and ended
// ones aside).
func (s *Service) HausratInsurances(ctx context.Context, sc scope.Scope) ([]HausratInsurance, error) {
	var out []HausratInsurance
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if s.insurance == nil {
			return nil
		}
		var err error
		out, err = s.insurance.PoliciesOfType(ctx, tx, InsHausrat)
		return err
	})
	return out, err
}
