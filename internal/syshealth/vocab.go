package syshealth

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// The "vocabulary orphans" check (ADR 0002 §3): stored values of the open value sets that no
// enabled unit registers. They stay readable (the UI shows the value as unavailable); the report
// names them so an operator sees what a removed plugin or pack left behind, and a write path's bug
// of the right shape shows up too.

var _ vocab.Consumer = (*Module)(nil)

// UseVocabulary implements vocab.Consumer: the composition's registry, which the check compares
// the stored values with. Without it the check reports nothing (it cannot know the sets).
func (m *Module) UseVocabulary(r *vocab.Registry) {
	if r != nil {
		m.svc.vocab.Store(r)
	}
}

// StatusOrphan is one stored value nobody registers, in the caller's view.
type StatusOrphan struct {
	Set    string `json:"set" jsonschema:"the vocabulary, named after its column, e.g. shipments.carrier"`
	Column string `json:"column" jsonschema:"the table column that stores it"`
	Key    string `json:"key"`
	Rows   int64  `json:"rows" jsonschema:"rows the caller sees with this key"`
}

// orphanNote explains the orphans to the reader of system_status.
const orphanNote = "values no enabled unit registers (a removed plugin or pack, or a write bug): the rows stay readable; " +
	"enable the unit again to edit them"

// VocabularyOrphans lists the stored values of every open set that the composition's registry does
// not know, as the caller sees the tables (their household's rows and their own private ones).
// checked is false when no registry was handed to the module: the check has not run.
func (s *Service) VocabularyOrphans(ctx context.Context, sc scope.Scope) (orphans []vocab.Orphan, checked bool, err error) {
	reg := s.vocab.Load()
	if reg == nil {
		return nil, false, nil
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		orphans, err = reg.Orphans(ctx, tx)
		return err
	})
	return orphans, err == nil, err
}

// statusOrphans is VocabularyOrphans for system_status: a failing scan is logged and leaves the
// report out rather than failing the whole status.
func (s *Service) statusOrphans(ctx context.Context, sc scope.Scope) ([]StatusOrphan, string) {
	orphans, checked, err := s.VocabularyOrphans(ctx, sc)
	if err != nil {
		s.logger.WarnContext(ctx, "syshealth: vocabulary orphans", "err", err)
		return nil, ""
	}
	if !checked || len(orphans) == 0 {
		return nil, ""
	}
	out := make([]StatusOrphan, len(orphans))
	for i, o := range orphans {
		out[i] = StatusOrphan{Set: o.Set, Column: o.Column.String(), Key: o.Key, Rows: o.Rows}
	}
	return out, orphanNote
}
