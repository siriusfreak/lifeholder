package tax

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestRPCErrorCodes: every problem a tax view answers REST with has a catalogue code, and the RPC
// error carries it (with REST's detail as its message); an unexpected error stays internal.
func TestRPCErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{scope.ErrMissing, "unauthenticated"},
		{ErrNotFound, "not_found"},
		{ErrUnsupported, "tax_year_unsupported"},
		{ErrForbidden, "not_owner"},
		{ErrNotAMember, "not_a_member"},
		{&DuplicateError{ItemID: uuid.New()}, "already_in_return"},
		{ErrDetectedInsurance, "detected_insurance"},
		{ErrLineNotDeductible, "line_not_deductible"},
		{ErrLineNeedsEUR, "line_needs_eur"},
		{ErrLineUnpaid, "line_unpaid"},
		{ErrLineRefunded, "line_refunded"},
		{ErrLineConfirmWorkUse, "line_confirm_work_use"},
		{fmt.Errorf("%w: work share", ErrInvalid), "bad_request"},
		{ErrUnterhaltNotReady, "unterhalt_not_ready"},
		{errUnterhaltUnavailable, "not_implemented"},
		{fmt.Errorf("wrapped: %w", errNKUnavailable), ""},
	} {
		got := rpcError(tc.err)
		ae, ok := errors.AsType[*apperr.Error](got)
		if tc.code == "" {
			if ok {
				t.Errorf("%v: %v, want the error itself", tc.err, ae)
			}
			continue
		}
		spec, _ := apperr.Lookup(ae.Code)
		if !ok || spec.Reason != tc.code || !errors.Is(got, tc.err) {
			t.Errorf("%v: %v (%s), want %s", tc.err, got, spec.Reason, tc.code)
		}
	}
	// The problems a view returns itself.
	for _, tc := range []struct {
		op   func() error
		code string
	}{
		{func() error {
			_, err := (views{uc: fakeUC()}).GetTaxChecks(context.Background(), api.GetTaxChecksRequestObject{Year: 2025})
			return err
		}, "not_implemented"},
	} {
		got := rpcError(tc.op())
		ae, ok := errors.AsType[*apperr.Error](got)
		if !ok {
			t.Fatalf("%v: not a catalogue error", got)
		}
		if spec, _ := apperr.Lookup(ae.Code); spec.Reason != tc.code {
			t.Errorf("%v: %s, want %s", got, spec.Reason, tc.code)
		}
	}
}
