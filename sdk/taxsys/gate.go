package taxsys

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The register gate (ADR 0004 §6, ADR 0006 §6): the tax registers (purchases, insurances, trips,
// donations, notices) are core, but each serves only the households whose tax system lists it in
// its catalogue. For any other household the register's RPCs answer tax.not_applicable and its
// jobs skip.

// ReasonNotApplicable is the error reason a register answers with for a household whose tax system
// does not list it: tax.not_applicable (the tax core's reason, whichever register's unit answers).
var ReasonNotApplicable = apperr.Reason{Unit: "tax", Code: "not_applicable", RPC: connect.CodeFailedPrecondition}

// NotApplicable is the answer of register for jurisdiction ("" = the household has no tax system)
// and year (0 = no year named): ReasonNotApplicable with the register, the jurisdiction and the year
// as its params, matching ErrNotApplicable too.
func NotApplicable(register, jurisdiction string, year int) error {
	params := map[string]string{"register": register}
	if jurisdiction != "" {
		params["jurisdiction"] = jurisdiction
	}
	if year != 0 {
		params["year"] = fmt.Sprint(year)
	}
	msg := "the " + register + " register does not apply to this household's tax system"
	return apperr.Extension(ReasonNotApplicable, msg).WithParams(params).WithCause(ErrNotApplicable)
}

// RegisterGate answers whether a register applies to the caller's household: nil, or the
// NotApplicable error. year is the tax year a call names (0 = none: the register applies when the
// household's system lists it for any of its years).
type RegisterGate interface {
	CheckRegister(ctx context.Context, sc scope.Scope, register string, year int) error
}

// Applies is the gate's rule for a household whose tax system is sys (nil = none): no system serves
// no register; a system without a catalogue serves none (Cataloguer); otherwise the catalogue of
// year decides, and for a year the system does not support (or none named) the newest catalogue it
// has, so a call for an unsupported year reaches the register, which answers it as before.
func Applies(sys System, register string, year int) error {
	if sys == nil {
		return NotApplicable(register, "", year)
	}
	cat, ok := sys.(Cataloguer)
	if !ok {
		return NotApplicable(register, sys.Jurisdiction(), year)
	}
	c, ok := Catalogue{}, false
	if year != 0 {
		c, ok = cat.Catalogue(year, i18n.Reference)
	}
	if !ok {
		years := sys.Years()
		for i := len(years) - 1; i >= 0 && !ok; i-- {
			c, ok = cat.Catalogue(years[i].Year, i18n.Reference)
		}
	}
	if !ok || !c.Serves(register) {
		return NotApplicable(register, sys.Jurisdiction(), year)
	}
	return nil
}

// IsNotApplicable reports whether err is a register's NotApplicable answer.
func IsNotApplicable(err error) bool { return errors.Is(err, ErrNotApplicable) }

// RequestYear is the tax year an RPC request names: its int32 or int64 field "year", 0 when it has
// none (or it is unset).
func RequestYear(m proto.Message) int {
	if m == nil {
		return 0
	}
	r := m.ProtoReflect()
	f := r.Descriptor().Fields().ByName("year")
	if f == nil || f.IsList() || f.IsMap() {
		return 0
	}
	switch f.Kind() {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return int(r.Get(f).Int())
	}
	return 0
}

// CheckRequest runs g for the caller of ctx and the year req names. A nil gate lets every call
// through (a register built without one: today's behaviour); so does a call without a scope, which
// the RPC chain's authentication refuses anyway.
func CheckRequest(ctx context.Context, g RegisterGate, register string, req proto.Message) error {
	if g == nil {
		return nil
	}
	sc, ok := scope.From(ctx)
	if !ok {
		return nil
	}
	return g.CheckRegister(ctx, sc, register, RequestYear(req))
}
