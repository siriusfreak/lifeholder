package apperr

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Reason is an error a unit adds (ADR 0002 §4). The AppError catalogue only ever holds the core's
// values; a pack or plugin answers with APP_ERROR_EXTENSION and its own reason "<unit>.<code>" in
// ErrorDetail.reason, which the web app translates (error.<unit>.<code>) and agents read as the
// error code. A reason is frozen once released, as a catalogue value is: each unit pins its
// reasons in an error golden of its own (apperrtest.Golden).
//
//	var ErrNoPartner = apperr.Extension(apperr.Reason{Unit: "nltoeslagen", Code: "no_partner",
//		RPC: connect.CodeFailedPrecondition}, "the claim needs the partner's income")
type Reason struct {
	// Unit is the unit id ("nltoeslagen"), the namespace of the reason.
	Unit string
	// Code is the reason within the unit ("no_partner"): lower snake case.
	Code string
	// RPC is the Connect code an answer carries (it decides the HTTP status).
	RPC connect.Code
	// Retryable: trying the same call again later can succeed.
	Retryable bool
}

var (
	reasonUnitRE = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	reasonCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

// String is the wire reason, "<unit>.<code>".
func (r Reason) String() string { return r.Unit + "." + r.Code }

// Validate reports what makes r unusable: a unit that is no unit id, a code that is not lower
// snake case, a Connect code outside 1..16.
func (r Reason) Validate() error {
	var errs []error
	if !reasonUnitRE.MatchString(r.Unit) {
		errs = append(errs, fmt.Errorf("unit %q is not a unit id (%s)", r.Unit, reasonUnitRE))
	}
	if !reasonCodeRE.MatchString(r.Code) {
		errs = append(errs, fmt.Errorf("code %q is not lower snake case (%s)", r.Code, reasonCodeRE))
	}
	if r.RPC < connect.CodeCanceled || r.RPC > connect.CodeUnauthenticated {
		errs = append(errs, fmt.Errorf("RPC code %d is not a Connect code", r.RPC))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("apperr: reason %s: %w", r, err)
	}
	return nil
}

// spec is r as a catalogue entry of the answer (code APP_ERROR_EXTENSION).
func (r Reason) spec() Spec {
	return Spec{Code: commonv1.AppError_APP_ERROR_EXTENSION, Reason: r.String(), RPC: r.RPC, Retryable: r.Retryable}
}

// Extension returns an Error with a unit's reason r (code APP_ERROR_EXTENSION). Like a catalogue
// sentinel it can be returned as it is, copied with the With* methods and matched with errors.Is,
// which compares the reason.
func Extension(r Reason, message string) *Error {
	return &Error{Code: commonv1.AppError_APP_ERROR_EXTENSION, Message: message, ext: r}
}

// ErrorReasonsProvider is the optional part of a unit that adds error reasons (ADR 0002 §1, list
// 9): every Reason its use cases return. Collect it with module.Capabilities and check each with
// CheckReasons at startup.
type ErrorReasonsProvider interface {
	ErrorReasons() []Reason
}

// CheckReasons checks the reasons unit declares: each valid, in unit's namespace (a unit answers
// only with its own reasons, so two units can never share one) and declared once.
func CheckReasons(unit string, reasons []Reason) error {
	var errs []error
	seen := map[string]bool{}
	for _, r := range reasons {
		if err := r.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if r.Unit != unit {
			errs = append(errs, fmt.Errorf("apperr: unit %s declares reason %s of unit %s", unit, r, r.Unit))
			continue
		}
		if seen[r.Code] {
			errs = append(errs, fmt.Errorf("apperr: unit %s declares reason %s twice", unit, r))
		}
		seen[r.Code] = true
	}
	return errors.Join(errs...)
}

// SortReasons returns reasons sorted by their wire reason, as a unit's error golden lists them.
func SortReasons(reasons []Reason) []Reason {
	out := slices.Clone(reasons)
	slices.SortFunc(out, func(a, b Reason) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// ReasonLine is the golden line of r: "<unit>.<code> <connect code> retryable=<bool>", the shape
// of the core catalogue's golden without the number.
func ReasonLine(r Reason) string {
	return fmt.Sprintf("%s %s retryable=%v", r, r.RPC, r.Retryable)
}

// extensionDetail is the ErrorDetail of an extension error.
func extensionDetail(r Reason, params map[string]string, hint string) *commonv1.ErrorDetail {
	return &commonv1.ErrorDetail{Code: commonv1.AppError_APP_ERROR_EXTENSION, Reason: r.String(), Params: maps.Clone(params),
		Retryable: r.Retryable, Hint: hint}
}
