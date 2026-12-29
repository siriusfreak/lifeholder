package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectSource is a contribution to notify's extension point (ADR 0001 §4, ADR 0002 list 15): the
// reader of one record kind's subjects, as the recipient sees them. The unit that owns the kind
// contributes it (server: the tasks, subscriptions, tax and finance units and the decision
// engine's proposals); an event whose subject kind no source reads pushes nothing.
type SubjectSource struct {
	// Kind is the events' subject kind (tasks.SubjectKind, "subscription", ...).
	Kind string
	// Reader reads the subjects of Kind; it is asked for no other kind.
	Reader SubjectReader
}

// Subjects is the SubjectReader over the contributed sources: each subject read by its kind's
// source, a kind without one is «cannot see it».
type Subjects struct {
	kinds []string
	by    map[string]SubjectReader
}

// NewSubjects merges the sources, in their order. A source without a kind or reader, or a second
// source of one kind, is an error naming the kind.
func NewSubjects(sources ...SubjectSource) (*Subjects, error) {
	s := &Subjects{by: make(map[string]SubjectReader, len(sources))}
	var errs []error
	for _, src := range sources {
		switch {
		case src.Kind == "":
			errs = append(errs, errors.New("notify: a subject source without a kind"))
		case src.Reader == nil:
			errs = append(errs, fmt.Errorf("notify: the subject source of %q has no reader", src.Kind))
		case s.by[src.Kind] != nil:
			errs = append(errs, fmt.Errorf("notify: two subject sources for %q", src.Kind))
		default:
			s.kinds = append(s.kinds, src.Kind)
			s.by[src.Kind] = src.Reader
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// Kinds lists the subject kinds the sources read, in their order.
func (s *Subjects) Kinds() []string { return slices.Clone(s.kinds) }

// Subject implements SubjectReader.
func (s *Subjects) Subject(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) (Subject, bool, error) {
	r := s.by[kind]
	if r == nil {
		return Subject{}, false, nil
	}
	return r.Subject(ctx, sc, kind, id)
}

var _ SubjectReader = (*Subjects)(nil)

// UseSubjects hands the module the subject sources other units contributed (ADR 0001 §5: the
// graph's Bind, once every unit is built); they replace Deps.Subjects. Call it once, before
// anything runs.
func (m *Module) UseSubjects(sources ...SubjectSource) error {
	subjects, err := NewSubjects(sources...)
	if err != nil {
		return err
	}
	m.svc.subjects = subjects
	return nil
}

// SubjectKinds lists the subject kinds the module reads, in the order of their sources (none while
// Deps.Subjects is a reader of another kind).
func (m *Module) SubjectKinds() []string {
	if s, ok := m.svc.subjects.(*Subjects); ok {
		return s.Kinds()
	}
	return nil
}
