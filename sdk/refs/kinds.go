package refs

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Record kinds (ADR 0002 §4, list 8). A core kind is a value of lifeholder.common.v1.RecordKind and
// travels as that value; a pack or plugin declares its own kinds (KindSpec, through
// RecordKindsProvider), which travel as RECORD_KIND_EXTENSION with Ref.kind_name. Either way the
// Go side speaks the subject kind string, as citations (kind:<uuid>), evidence links, case items
// and comments store it.

// kindNameRE is the shape of a subject kind: the shape the polymorphic subject_kind columns check
// in the database (evidence_links, chunks), at most 63 characters like a tool name.
var kindNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// unitRE is the unit id rule (module names, ADR 0001 §1).
var unitRE = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// reservedKinds are short names of RecordKind values that are not kinds.
var reservedKinds = []string{"unspecified", "extension"}

// ValidKindName reports whether name has the shape of a subject kind and is not one of the
// RecordKind values that name no kind (unspecified, extension).
func ValidKindName(name string) bool {
	return kindNameRE.MatchString(name) && !slices.Contains(reservedKinds, name)
}

// IsCoreKind reports whether kind has a RecordKind value of its own.
func IsCoreKind(kind string) bool {
	_, ok := KindToProto(kind)
	return ok
}

// CoreKinds lists the subject kinds of the RecordKind values, in value order.
func CoreKinds() []string {
	values := commonv1.RecordKind(0).Descriptor().Values()
	var out []string
	for i := range values.Len() {
		if k := KindFromProto(commonv1.RecordKind(values.Get(i).Number())); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// KindSpec declares a record kind a unit owns.
type KindSpec struct {
	// Name is the subject kind ("nltoeslagen_letter"), ValidKindName. A unit names a core kind only
	// to say more about it (PrivateOnly); its value stays the RecordKind one.
	Name string
	// Unit is the unit that owns the kind; NewKindSet fills it from the declaring unit, and refuses
	// a spec that names another.
	Unit string
	// PrivateOnly: a record of this kind never becomes household-visible, wherever it is linked or
	// indexed (mail, dunning letters; ADR 0002 §5a). The shared writers of chunks, case items,
	// comments and evidence links enforce it; the database checks stay the backstop for the core
	// kinds.
	PrivateOnly bool
}

// RecordKindsProvider is the optional part of a unit that declares record kinds (ADR 0002 §1, list
// 8): every kind its resolvers serve that has no RecordKind value of its own, and any kind it wants
// to mark PrivateOnly. Collect it with module.Capabilities.
type RecordKindsProvider interface {
	RecordKinds() []KindSpec
}

// Declared is what one unit declares: its RecordKindsProvider's specs under its unit id.
type Declared struct {
	Unit  string
	Kinds []KindSpec
}

// KindSet is the record kinds of one composition: the core's and those the units declared. It
// validates the kinds a write stores (Check) and answers what a kind's rules are (PrivateOnly).
type KindSet struct {
	byName map[string]KindSpec
}

// ErrInvalidKinds is the error of NewKindSet and CheckResolved: a wiring bug that stops startup.
var ErrInvalidKinds = errors.New("refs: invalid record kinds")

// NewKindSet builds the set from the units' declarations. It refuses a malformed unit id or kind
// name, a spec naming another unit, and a kind two units declare (both named, ADR 0002 §6).
func NewKindSet(declared ...Declared) (*KindSet, error) {
	s := &KindSet{byName: map[string]KindSpec{}}
	for _, k := range CoreKinds() {
		s.byName[k] = KindSpec{Name: k}
	}
	owner := map[string]string{}
	var errs []error
	for _, d := range declared {
		if !unitRE.MatchString(d.Unit) {
			errs = append(errs, fmt.Errorf("unit %q: not a unit id", d.Unit))
			continue
		}
		for _, k := range d.Kinds {
			switch {
			case !ValidKindName(k.Name):
				errs = append(errs, fmt.Errorf("unit %s: record kind %q is not a subject kind (%s, not %s)",
					d.Unit, k.Name, kindNameRE, strings.Join(reservedKinds, " or ")))
				continue
			case k.Unit != "" && k.Unit != d.Unit:
				errs = append(errs, fmt.Errorf("unit %s: record kind %q is declared for unit %s", d.Unit, k.Name, k.Unit))
				continue
			}
			if prev, dup := owner[k.Name]; dup {
				errs = append(errs, fmt.Errorf("record kind %q is declared by %s and %s", k.Name, prev, d.Unit))
				continue
			}
			owner[k.Name] = d.Unit
			k.Unit = d.Unit
			s.byName[k.Name] = k
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidKinds, err)
	}
	return s, nil
}

// CheckResolved compares the set with the kinds the units resolve (subject kind -> the unit whose
// resolver serves it): a kind without a RecordKind value must be declared by the unit that
// resolves it, a kind a unit declared must be resolved by that unit, so every Ref the app writes
// can be rendered and every declared kind is one a link can open.
func (s *KindSet) CheckResolved(resolvedBy map[string]string) error {
	var errs []error
	for _, kind := range slices.Sorted(maps.Keys(resolvedBy)) {
		unit := resolvedBy[kind]
		spec, known := s.byName[kind]
		switch {
		case !known:
			errs = append(errs, fmt.Errorf("unit %s resolves %q, which has no RecordKind value and is not in its "+
				"RecordKinds", unit, kind))
		case spec.Unit != "" && spec.Unit != unit:
			errs = append(errs, fmt.Errorf("record kind %q is declared by %s but resolved by %s", kind, spec.Unit, unit))
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(s.byName)) {
		spec := s.byName[kind]
		if _, ok := resolvedBy[kind]; !ok && spec.Unit != "" {
			errs = append(errs, fmt.Errorf("unit %s declares record kind %q but resolves no such record", spec.Unit, kind))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidKinds, err)
	}
	return nil
}

// Lookup returns the spec of kind: a core kind's (Unit empty unless a unit declared it) or a
// unit's.
func (s *KindSet) Lookup(kind string) (KindSpec, bool) {
	spec, ok := s.byName[kind]
	return spec, ok
}

// Names lists every kind of the set, sorted.
func (s *KindSet) Names() []string { return slices.Sorted(maps.Keys(s.byName)) }

// Check reports a kind a write may not store: one no unit of this composition declares, with
// ErrUnknownKind. Reading a stored kind never needs it (a removed plugin's rows stay readable).
func (s *KindSet) Check(kind string) error {
	if _, ok := s.byName[kind]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknownKind, kind)
	}
	return nil
}

// PrivateOnly reports whether records of kind must stay private (KindSpec.PrivateOnly).
func (s *KindSet) PrivateOnly(kind string) bool { return s.byName[kind].PrivateOnly }
