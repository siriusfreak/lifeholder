package calendar

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// The open value sets of the workday log (ADR 0002 §3): where an imported piece of evidence came
// from (a time-off source and the way it arrived) and what decided a logged day. The values below
// are the module's; a time-off plugin (X8) adds its own. The database checks only the shape.
const (
	SetEvidenceOrigin = "workday_evidence.origin"
)

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{
		{Name: SetEvidenceSource, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: "workday_evidence", Column: "source"}},
			Doc: "who reported a day off or a booking: the person's mail, or a time-off source's unit id"},
		{Name: SetEvidenceOrigin, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: "workday_evidence", Column: "origin"}},
			Doc: "how the evidence arrived: mail, a calendar feed (ics), an uploaded export (file)"},
		{Name: SetDaySource, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: "workday_log", Column: "source"}},
			Doc: "what decided a logged day: the person, the calendar, a rule, the default weekdays, or evidence of a source"},
	}
}

func vocabulary() []vocab.Entry {
	out := vocab.Values(SetEvidenceSource, string(SourceMail), string(SourceHiBob))
	out = append(out, vocab.Values(SetEvidenceOrigin, OriginMail, OriginICS, OriginFile)...)
	return append(out, vocab.Values(SetDaySource, string(SourceUser), string(SourceCalendar), string(SourceRule),
		string(SourceDefault), string(SourceMail), string(SourceHiBob))...)
}

func newVocab() *vocab.Holder { return vocab.NewHolder("calendar", vocabularySets(), vocabulary()) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: today's sources and origins.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// checkEvidence refuses evidence of an origin or source no unit registers.
func (s *Service) checkEvidence(origin string, rows []Evidence) error {
	if err := s.vocab.Check(SetEvidenceOrigin, origin); err != nil {
		return fmt.Errorf("%w: origin: %w", ErrInvalid, err)
	}
	for _, e := range rows {
		if err := s.vocab.Check(SetEvidenceSource, string(e.Source)); err != nil {
			return fmt.Errorf("%w: source: %w", ErrInvalid, err)
		}
	}
	return nil
}

// checkDays refuses logged days whose source no unit registers. A source that stored evidence
// carries passes (stored, nil = none): its rows were checked when they were written, and a time-off
// plugin left out later (LIFEHOLDER_DISABLE=timeoff) keeps its data, so the days it decided are
// still logged instead of the whole log refusing to fill.
func (s *Service) checkDays(days []Day, stored func(Source) (bool, error)) error {
	known := map[Source]bool{}
	for _, d := range days {
		if d.Source == "" || known[d.Source] {
			continue // a weekend the log skips, or a source already seen
		}
		if err := s.vocab.Check(SetDaySource, string(d.Source)); err != nil {
			if stored == nil {
				return fmt.Errorf("%w: day source: %w", ErrInvalid, err)
			}
			ok, serr := stored(d.Source)
			if serr != nil {
				return serr
			}
			if !ok {
				return fmt.Errorf("%w: day source: %w", ErrInvalid, err)
			}
		}
		known[d.Source] = true
	}
	return nil
}

// storedEvidenceSource reports whether the caller has stored evidence of source (checkDays).
func storedEvidenceSource(ctx context.Context, tx pgx.Tx) func(Source) (bool, error) {
	return func(src Source) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workday_evidence WHERE owner_id = lh_user_id() AND source = $1)`,
			string(src)).Scan(&ok)
		return ok, err
	}
}
