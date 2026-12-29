package vocab

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The shapes the database checks (ADR 0002 §3). A Set names one of them, or a stricter pattern of
// its own; the migration's CHECK is the same expression (pinned by the owning module's tests).
const (
	// ShapeName is a provider's, format's or source's name: a unit id or a word of the core.
	ShapeName = `^[a-z][a-z0-9_]{0,39}$`
	// ShapeNamespaced is a name a pack may own: "<pack>:<name>", or unprefixed for the core and the
	// legacy German values.
	ShapeNamespaced = `^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$`
	// ShapeTaxTag is a booking's tax tag: the German tags start with a letter but may hold digits
	// ("haushaltsnah_35a"); a pack's tags are namespaced.
	ShapeTaxTag = `^([a-z]{2}:)?[a-z0-9_]{1,40}$`
	// ShapeKind is a record kind, as evidence_links and chunks check it (refs.ValidKindName is
	// stricter: at most 63 characters, not "unspecified" or "extension").
	ShapeKind = `^[a-z][a-z0-9_]*$`
)

// Set is one open value set: the values one or more columns of the core store.
type Set struct {
	// Name is "<table>.<column>" of the column it is named after ("shipments.carrier"), the
	// key a manifest's vocabulary section uses (ADR 0001 §2).
	Name string
	// Unit is the module that owns the columns; New fills it from the declaring unit and refuses a
	// set declared for another.
	Unit string
	// Shape is the pattern every key matches (one of the Shape constants): what the database's
	// CHECK on each column accepts.
	Shape string
	// Namespaced: packs write "<pack>:<key>"; an unprefixed key is the owner's own.
	Namespaced bool
	// RecordKinds: the keys are the composition's record kinds (refs.KindSet) plus the set's
	// entries (a case item's "note"). Writes check the kind with CheckKind's rules.
	RecordKinds bool
	// Columns are the columns that store the set's values, the named one first. The orphan report
	// reads them (Stored).
	Columns []Column
	// Doc says what the set is and what an unprefixed key means, for the generated reference.
	Doc string
}

// Column is one table column of a set.
type Column struct {
	Table  string
	Column string
	// Array: the column is a text[] of the set's keys (a scan profile's sources).
	Array bool
}

func (c Column) String() string { return c.Table + "." + c.Column }

// Entry is one key of a set.
type Entry struct {
	Set string // "shipments.carrier"
	Key string // "postnl", "nl:zorgkosten"
	// Unit is the unit that registered the key; New fills it.
	Unit string
	// Label is the text key of the value's name in the unit's catalogue ("" while the web keeps
	// its own labels).
	Label string
}

// Provider is the optional part of a unit that adds keys to open sets (ADR 0002 §1,
// VocabularyProvider). Collect it with module.Capabilities.
type Provider interface {
	Vocabulary() []Entry
}

// SetsProvider is the optional part of a module that owns open sets: the columns it stores them
// in and their shapes.
type SetsProvider interface {
	VocabularySets() []Set
}

// Declared is what one unit declares: its sets and its keys.
type Declared struct {
	Unit    string
	Sets    []Set
	Entries []Entry
}

// Errors. ErrInvalid is a wiring bug that stops startup (New); ErrUnknown is a write of a key its
// set does not have (Check), a caller's mistake; ErrPrivateOnly is a household-visible row of a
// private-only record kind (CheckVisibility).
var (
	ErrInvalid     = errors.New("vocab: invalid vocabulary")
	ErrUnknown     = errors.New("vocab: unknown value")
	ErrUnknownSet  = errors.New("vocab: unknown value set")
	ErrPrivateOnly = errors.New("vocab: records of this kind stay private")
)

// RuleUnknown is the rule id of a refused key in a field violation (apperr.Field), named like
// protovalidate's rules ("vocabulary.unknown", ADR 0002 §3).
const RuleUnknown = "vocabulary.unknown"

// UnknownError is a key a set does not have. errors.Is(err, ErrUnknown) holds.
type UnknownError struct {
	Set string
	Key string
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("vocab: %s has no value %q", e.Set, e.Key)
}

// Is makes the error ErrUnknown.
func (e *UnknownError) Is(target error) bool { return target == ErrUnknown }

var (
	setNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)
	identRE   = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	unitRE    = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	nsRE      = regexp.MustCompile(`^([a-z]{2}):`)
)

// set is a set with its compiled shape and keys.
type set struct {
	Set
	shape *regexp.Regexp
	keys  map[string]Entry
}

// Registry is the open value sets of one composition. It is read-only once built.
type Registry struct {
	sets  map[string]*set
	kinds *refs.KindSet
}

// New builds the registry from the units' declarations and the composition's record kinds (nil:
// the core's kinds only). It refuses a malformed unit id, set or key; a set two units declare, or
// one whose columns another set claims; a key of a set nobody declares; a key two units register;
// a namespaced key outside a namespaced set or in another unit's namespace; and an unprefixed key
// of a namespaced set from a unit that does not own the set (ADR 0002 §3, §6).
func New(kinds *refs.KindSet, declared ...Declared) (*Registry, error) {
	if kinds == nil {
		var err error
		if kinds, err = refs.NewKindSet(); err != nil {
			return nil, err
		}
	}
	r := &Registry{sets: map[string]*set{}, kinds: kinds}
	var errs []error
	columns := map[string]string{} // "table.column" -> set
	for _, d := range declared {
		if !unitRE.MatchString(d.Unit) {
			errs = append(errs, fmt.Errorf("unit %q: not a unit id", d.Unit))
			continue
		}
		for _, s := range d.Sets {
			if err := checkSet(d.Unit, s); err != nil {
				errs = append(errs, err)
				continue
			}
			if prev, dup := r.sets[s.Name]; dup {
				errs = append(errs, fmt.Errorf("value set %s is declared by %s and %s", s.Name, prev.Unit, d.Unit))
				continue
			}
			s.Unit = d.Unit
			s.Columns = slices.Clone(s.Columns)
			for _, c := range s.Columns {
				if prev, dup := columns[c.String()]; dup {
					errs = append(errs, fmt.Errorf("column %s belongs to value sets %s and %s", c, prev, s.Name))
				}
				columns[c.String()] = s.Name
			}
			r.sets[s.Name] = &set{Set: s, shape: regexp.MustCompile(s.Shape), keys: map[string]Entry{}}
		}
	}
	for _, d := range declared {
		if !unitRE.MatchString(d.Unit) {
			continue
		}
		for _, e := range d.Entries {
			if err := r.add(d.Unit, e); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return r, nil
}

// checkSet checks a set's declaration by unit.
func checkSet(unit string, s Set) error {
	switch {
	case !setNameRE.MatchString(s.Name):
		return fmt.Errorf("unit %s: value set %q is not <table>.<column>", unit, s.Name)
	case s.Unit != "" && s.Unit != unit:
		return fmt.Errorf("unit %s: value set %s is declared for unit %s", unit, s.Name, s.Unit)
	case len(s.Columns) == 0 || s.Columns[0].String() != s.Name:
		return fmt.Errorf("unit %s: value set %s must list its column %s first", unit, s.Name, s.Name)
	}
	if _, err := regexp.Compile(s.Shape); err != nil || !strings.HasPrefix(s.Shape, "^") || !strings.HasSuffix(s.Shape, "$") {
		return fmt.Errorf("unit %s: value set %s: shape %q is not an anchored pattern", unit, s.Name, s.Shape)
	}
	if s.Namespaced && !strings.Contains(s.Shape, ":") {
		return fmt.Errorf("unit %s: value set %s is namespaced but its shape %s has no namespace", unit, s.Name, s.Shape)
	}
	for _, c := range s.Columns {
		if !identRE.MatchString(c.Table) || !identRE.MatchString(c.Column) {
			return fmt.Errorf("unit %s: value set %s: column %q is not an identifier", unit, s.Name, c)
		}
	}
	return nil
}

// add registers one entry of unit.
func (r *Registry) add(unit string, e Entry) error {
	s, ok := r.sets[e.Set]
	switch {
	case !ok:
		return fmt.Errorf("unit %s: value %q of %s: no such value set", unit, e.Key, e.Set)
	case e.Unit != "" && e.Unit != unit:
		return fmt.Errorf("unit %s: value %q of %s is declared for unit %s", unit, e.Key, e.Set, e.Unit)
	case !s.shape.MatchString(e.Key):
		return fmt.Errorf("unit %s: value %q of %s does not match %s", unit, e.Key, e.Set, s.Shape)
	}
	if m := nsRE.FindStringSubmatch(e.Key); m != nil {
		switch {
		case !s.Namespaced:
			return fmt.Errorf("unit %s: value %q: %s takes no namespaced values", unit, e.Key, e.Set)
		case m[1] != unit:
			return fmt.Errorf("unit %s: value %q of %s is in the namespace of %s", unit, e.Key, e.Set, m[1])
		}
	} else if s.Namespaced && unit != s.Unit {
		return fmt.Errorf("unit %s: value %q of %s needs its namespace (%s:%s): unprefixed values are %s's",
			unit, e.Key, e.Set, unit, e.Key, s.Unit)
	}
	if s.RecordKinds {
		if _, isKind := r.kinds.Lookup(e.Key); isKind {
			return fmt.Errorf("unit %s: value %q of %s is a record kind already", unit, e.Key, e.Set)
		}
	}
	if prev, dup := s.keys[e.Key]; dup {
		return fmt.Errorf("value %q of %s is registered by %s and %s", e.Key, e.Set, prev.Unit, unit)
	}
	e.Unit = unit
	s.keys[e.Key] = e
	return nil
}

// Sets lists the sets, sorted by name.
func (r *Registry) Sets() []Set {
	out := make([]Set, 0, len(r.sets))
	for _, name := range slices.Sorted(maps.Keys(r.sets)) {
		s := r.sets[name].Set
		s.Columns = slices.Clone(s.Columns)
		out = append(out, s)
	}
	return out
}

// Set returns one set's declaration.
func (r *Registry) Set(name string) (Set, bool) {
	s, ok := r.sets[name]
	if !ok {
		return Set{}, false
	}
	out := s.Set
	out.Columns = slices.Clone(out.Columns)
	return out, true
}

// Kinds is the composition's record kinds.
func (r *Registry) Kinds() *refs.KindSet { return r.kinds }

// Keys lists a set's keys, sorted (an unknown set: none). A RecordKinds set lists the record kinds
// too, each under the unit that declared it ("" for a core kind nobody declared).
func (r *Registry) Keys(name string) []Entry {
	s, ok := r.sets[name]
	if !ok {
		return nil
	}
	out := slices.Collect(maps.Values(s.keys))
	if s.RecordKinds {
		for _, k := range r.kinds.Names() {
			spec, _ := r.kinds.Lookup(k)
			out = append(out, Entry{Set: name, Key: k, Unit: spec.Unit})
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return cmp.Compare(a.Key, b.Key) })
	return out
}

// Lookup returns the entry of key in set.
func (r *Registry) Lookup(name, key string) (Entry, bool) {
	s, ok := r.sets[name]
	if !ok {
		return Entry{}, false
	}
	if e, ok := s.keys[key]; ok {
		return e, true
	}
	if s.RecordKinds {
		if spec, ok := r.kinds.Lookup(key); ok {
			return Entry{Set: name, Key: key, Unit: spec.Unit}, true
		}
	}
	return Entry{}, false
}

// Known reports whether set has key.
func (r *Registry) Known(name, key string) bool {
	_, ok := r.Lookup(name, key)
	return ok
}

// Check reports a key a write may not store in set: *UnknownError (errors.Is ErrUnknown). A set
// nobody declared is a wiring bug (ErrUnknownSet). Reading a stored key never needs it.
func (r *Registry) Check(name, key string) error {
	if _, ok := r.sets[name]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownSet, name)
	}
	if !r.Known(name, key) {
		return &UnknownError{Set: name, Key: key}
	}
	return nil
}

// CheckKind reports a record kind a shared writer may not store: one the composition does not
// know (*UnknownError of set "record_kind").
func (r *Registry) CheckKind(kind string) error {
	if err := r.kinds.Check(kind); err != nil {
		return &UnknownError{Set: "record_kind", Key: kind}
	}
	return nil
}

// CheckVisibility refuses a household-visible row of a private-only record kind (ADR 0002 §5a):
// the rule the shared writers of chunks, case items, comments and evidence links enforce for every
// unit's kinds, next to the database's checks for the core ones.
func (r *Registry) CheckVisibility(kind string, v scope.Visibility) error {
	if v == scope.Household && r.kinds.PrivateOnly(kind) {
		return fmt.Errorf("%w: %s", ErrPrivateOnly, kind)
	}
	return nil
}

// PrivateOnly reports whether records of kind never become household-visible.
func (r *Registry) PrivateOnly(kind string) bool { return r.kinds.PrivateOnly(kind) }
