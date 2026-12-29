package taxsys

import (
	"context"
	"errors"
	"flag"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/apperr/apperrtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var updateErrors = flag.Bool("update", false, "rewrite testdata/errors.golden")

// TestErrorReasons pins the tax core's extension reasons (apperrtest.Golden): tax.not_applicable.
func TestErrorReasons(t *testing.T) {
	if err := apperr.CheckReasons("tax", []apperr.Reason{ReasonNotApplicable}); err != nil {
		t.Fatal(err)
	}
	apperrtest.Golden(t, "testdata/errors.golden", "tax", []apperr.Reason{ReasonNotApplicable}, *updateErrors)
}

func TestApplies(t *testing.T) {
	for _, c := range []struct {
		name     string
		sys      System
		register string
		year     int
		want     bool
	}{
		{"no system", nil, RegisterTrips, 2025, false},
		{"no catalogue", fake{}, RegisterTrips, 2025, false},
		{"listed", catalogued{}, RegisterTrips, 2025, true},
		{"not listed", catalogued{}, RegisterPurchases, 2025, false},
		{"no year: the newest catalogue", catalogued{}, RegisterTrips, 0, true},
		{"unsupported year: the newest catalogue", catalogued{}, RegisterTrips, 2019, true},
		{"unsupported year, not listed", catalogued{}, RegisterNotices, 2019, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := Applies(c.sys, c.register, c.year)
			if c.want {
				if err != nil {
					t.Fatalf("Applies = %v, want nil", err)
				}
				return
			}
			if !IsNotApplicable(err) || !errors.Is(err, ErrNotApplicable) {
				t.Fatalf("Applies = %v, want not applicable", err)
			}
			ae, ok := errors.AsType[*apperr.Error](err)
			r, ext := apperr.Reason{}, false
			if ok {
				r, ext = ae.Extension()
			}
			if !ext || r.String() != "tax.not_applicable" || ae.Params["register"] != c.register {
				t.Fatalf("Applies = %#v, want tax.not_applicable naming %s", err, c.register)
			}
			if c.sys != nil && ae.Params["jurisdiction"] != "XX" {
				t.Errorf("params %v: want jurisdiction XX", ae.Params)
			}
			if spec, _ := ae.Spec(); spec.RPC != connect.CodeFailedPrecondition {
				t.Errorf("RPC code %v, want failed_precondition", spec.RPC)
			}
		})
	}
}

func TestRequestYear(t *testing.T) {
	if got := RequestYear(nil); got != 0 {
		t.Errorf("nil: %d", got)
	}
	// A message without a field "year" names none.
	if got := RequestYear(wrapperspb.Int32(2025)); got != 0 {
		t.Errorf("Int32Value: %d", got)
	}
	if got := RequestYear(&structpb.Struct{}); got != 0 {
		t.Errorf("Struct: %d", got)
	}
}

type fakeGate struct {
	calls []int
	err   error
}

func (g *fakeGate) CheckRegister(_ context.Context, _ scope.Scope, _ string, year int) error {
	g.calls = append(g.calls, year)
	return g.err
}

func TestCheckRequest(t *testing.T) {
	ctx := context.Background()
	if err := CheckRequest(ctx, nil, RegisterTrips, nil); err != nil {
		t.Errorf("nil gate: %v", err)
	}
	g := &fakeGate{err: NotApplicable(RegisterTrips, "", 0)}
	if err := CheckRequest(ctx, g, RegisterTrips, nil); err != nil || len(g.calls) != 0 {
		t.Errorf("no scope: %v, calls %v", err, g.calls)
	}
	sctx := scope.With(ctx, scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	if err := CheckRequest(sctx, g, RegisterTrips, nil); !IsNotApplicable(err) || len(g.calls) != 1 {
		t.Errorf("scoped: %v, calls %v", err, g.calls)
	}
}
