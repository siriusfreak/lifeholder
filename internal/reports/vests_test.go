package reports

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeEquity struct {
	vests    []payport.EquityVest
	from, to time.Time
}

func (f *fakeEquity) EquityVests(_ context.Context, _ scope.Scope, from, to time.Time) ([]payport.EquityVest, error) {
	f.from, f.to = from, to
	return f.vests, nil
}

type fakeBasis struct {
	b   investport.EquityBasis
	err error
}

func (f fakeBasis) EquityBasis(context.Context, scope.Scope, int) (investport.EquityBasis, error) {
	return f.b, f.err
}

// The year's vests and the plan's tranches are read only with wages; a failing plan read leaves the
// payslips' figures.
func TestLoadVests(t *testing.T) {
	sc := scope.Scope{UserID: userA}
	v := payport.EquityVest{PersonID: userA, PayslipID: uuid.New(), Period: day("2025-05-01"), Amount: d("100")}
	eq := &fakeEquity{vests: []payport.EquityVest{v}}
	tr := investport.VestTranche{PayslipID: v.PayslipID}
	svc := &Service{src: Sources{Equity: eq, EquityBasis: fakeBasis{b: investport.EquityBasis{Tranches: []investport.VestTranche{tr}}}},
		logger: discard}
	var in Input
	if err := svc.loadVests(context.Background(), sc, 2025, &in); err != nil || in.Vests != nil {
		t.Fatalf("without wages: %v %+v", err, in.Vests)
	}
	in.Wages = []payport.WageSummary{{PersonID: userA, Year: 2025}}
	if err := svc.loadVests(context.Background(), sc, 2025, &in); err != nil || len(in.Vests) != 1 || len(in.Tranches) != 1 ||
		!eq.from.Equal(day("2025-01-01")) || !eq.to.Equal(day("2025-12-31")) {
		t.Fatalf("vests %v %+v %+v %s %s", err, in.Vests, in.Tranches, eq.from, eq.to)
	}
	svc.src.EquityBasis = fakeBasis{err: errors.New("boom")}
	in.Tranches = nil
	if err := svc.loadVests(context.Background(), sc, 2025, &in); err != nil || len(in.Vests) != 1 || in.Tranches != nil {
		t.Fatalf("failing plan read: %v %+v", err, in.Tranches)
	}
	svc.src.EquityBasis = fakeBasis{err: context.Canceled}
	if err := svc.loadVests(context.Background(), sc, 2025, &in); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
