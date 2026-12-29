package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Registrar receives what a pack contributes while it is enabled (Pack.Contribute). The host fills
// it; a pack never builds one. Later work adds the typed points of ADR 0004 §1 (TaxSystem,
// Payroll, CapitalTax, Regime, Recognizer, Prompts, Module) as thin wrappers over Provide.
type Registrar struct {
	m             Manifest
	regions       map[string]region.Region
	catalogs      []fs.FS
	contributions map[reflect.Type]any
	errs          []error
	closed        bool
}

func newRegistrar(m Manifest) *Registrar {
	return &Registrar{m: m, regions: map[string]region.Region{}, contributions: map[reflect.Type]any{}}
}

// Manifest is the manifest of the pack being enabled.
func (r *Registrar) Manifest() Manifest { return r.m }

func (r *Registrar) fail(format string, args ...any) {
	r.errs = append(r.errs, fmt.Errorf(format, args...))
}

func (r *Registrar) open(op string) bool {
	if r.closed {
		r.fail("%s after Contribute returned", op)
		return false
	}
	return true
}

// Region contributes the legal calendar and deadline rules of one of the manifest's regions (ADR
// 0005). Every region of the manifest needs one; the calendar's code must be the region's.
func (r *Registrar) Region(code string, c region.Calendar, d region.DeadlineRules) {
	if !r.open("Region") {
		return
	}
	i := -1
	for j, mr := range r.m.Regions {
		if mr.Code == code {
			i = j
		}
	}
	switch {
	case i < 0:
		r.fail("region %s is not in the manifest", code)
	case c == nil || d == nil:
		r.fail("region %s: no calendar or no rules", code)
	case r.regions[code].Code != "":
		r.fail("region %s contributed twice", code)
	default:
		r.regions[code] = region.Region{Code: code, Country: r.m.Country, Name: r.m.Regions[i].Name, Calendar: c, Rules: d}
	}
}

// Catalogs contributes a folder of data catalogues (packs/<id>/data): every *.yaml file in it, at
// any depth, is loaded with the kind its catalog field names and validated before the pack is
// enabled.
func (r *Registrar) Catalogs(fsys fs.FS) {
	if !r.open("Catalogs") {
		return
	}
	if fsys == nil {
		r.fail("Catalogs: nil folder")
		return
	}
	r.catalogs = append(r.catalogs, fsys)
}

// Provide contributes v as the pack's implementation of T, a contribution point a core module
// declares (an interface it reads with Get[T]). One value per type; a nil value is refused.
func Provide[T any](r *Registrar, v T) {
	t := reflect.TypeFor[T]()
	if !r.open("Provide[" + t.String() + "]") {
		return
	}
	if rv := reflect.ValueOf(&v).Elem(); isNil(rv) {
		r.fail("Provide[%s]: nil value", t)
		return
	}
	if _, dup := r.contributions[t]; dup {
		r.fail("Provide[%s]: contributed twice", t)
		return
	}
	r.contributions[t] = v
}

// isNil reports whether v is nil or holds a nil pointer, map, slice, func or channel.
func isNil(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return true
		}
		return isNil(v.Elem())
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

// country is the region port's view of the pack's contributed regions, in the manifest's order;
// an error when a manifest region has none.
func (r *Registrar) country() (region.Country, error) {
	c := region.Country{Code: r.m.Country, Default: r.m.Defaults.Region}
	var errs []error
	for _, mr := range r.m.Regions {
		reg, ok := r.regions[mr.Code]
		if !ok {
			errs = append(errs, fmt.Errorf("region %s has no calendar (Registrar.Region)", mr.Code))
			continue
		}
		c.Regions = append(c.Regions, reg)
	}
	return c, errors.Join(errs...)
}
