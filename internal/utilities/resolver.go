package utilities

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	prefs "github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver turns contract ids into links for the viewer (the source of a contract's to-do). RLS decides:
// another member's private contract resolves to nothing.
type Resolver struct{}

var _ prefs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectContract }

var kindTitle = map[string]string{KindElectricity: "Strom", KindGas: "Gas", KindWater: "Wasser", KindHeat: "Fernwärme"}

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]prefs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, provider, visibility FROM utility_contracts WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []prefs.Ref
	for rows.Next() {
		var r prefs.Ref
		var kind, provider, vis string
		if err := rows.Scan(&r.ID, &kind, &provider, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.URL = SubjectContract, scope.Visibility(vis), "/utilities#contract-"+r.ID.String()
		r.Title = kindTitle[kind] + " · " + provider
		out = append(out, r)
	}
	return out, rows.Err()
}

// SwitchResolver turns switch ids into links (the source of a switch's to-dos).
type SwitchResolver struct{}

var _ prefs.Resolver = SwitchResolver{}

// SubjectKind implements refs.Resolver.
func (SwitchResolver) SubjectKind() string { return SubjectSwitch }

// Resolve implements refs.Resolver.
func (SwitchResolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]prefs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT s.id, s.visibility, m.kind, COALESCE(t.provider, v.provider, f.provider, '')
		FROM utility_switches s JOIN utility_meters m ON m.id = s.meter_id
		LEFT JOIN utility_contracts t ON t.id = s.to_contract_id LEFT JOIN utility_contracts v ON v.id = s.via_contract_id
		LEFT JOIN utility_contracts f ON f.id = s.from_contract_id WHERE s.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []prefs.Ref
	for rows.Next() {
		var r prefs.Ref
		var vis, kind, provider string
		if err := rows.Scan(&r.ID, &vis, &kind, &provider); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.URL = SubjectSwitch, scope.Visibility(vis), "/utilities#switch-"+r.ID.String()
		r.Title = kindTitle[kind] + " · Wechsel"
		if provider != "" {
			r.Title += " · " + provider
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
