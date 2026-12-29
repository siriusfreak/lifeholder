package taxpurchases

import (
	"context"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"google.golang.org/protobuf/proto"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// recordingGate answers err and records the registers and years it was asked for.
type recordingGate struct {
	err   error
	asked []string
	years []int
}

func (g *recordingGate) CheckRegister(_ context.Context, _ scope.Scope, register string, year int) error {
	g.asked = append(g.asked, register)
	g.years = append(g.years, year)
	return g.err
}

// gatedHandler is the unimplemented handler carrying gate, as the tax core's handlers carry theirs.
type gatedHandler struct {
	taxpurchasesv1connect.UnimplementedPurchaseServiceHandler
	gate taxsys.RegisterGate
}

func (h gatedHandler) RegisterGate() taxsys.RegisterGate { return h.gate }

// callAll calls every method of the service's handler interface on h with an empty request, and
// returns each one's error by method name.
func callAll(t *testing.T, ctx context.Context, h taxpurchasesv1connect.PurchaseServiceHandler) map[string]error {
	t.Helper()
	out := map[string]error{}
	it := reflect.TypeFor[taxpurchasesv1connect.PurchaseServiceHandler]()
	v := reflect.ValueOf(h)
	for i := range it.NumMethod() {
		m := it.Method(i)
		req := reflect.New(m.Type.In(1).Elem())
		res := v.MethodByName(m.Name).Call([]reflect.Value{reflect.ValueOf(ctx), req})
		err, _ := res[1].Interface().(error)
		out[m.Name] = err
		if _, ok := req.Interface().(proto.Message); !ok {
			t.Fatalf("%s: the request is no proto message", m.Name)
		}
	}
	return out
}

// TestRegisterGate: every procedure of the register answers tax.not_applicable for a household
// whose tax system does not list the register (ADR 0004 §6), before the handler runs; for one that
// does, each call reaches the handler.
func TestRegisterGate(t *testing.T) {
	ctx := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	closed := &recordingGate{err: taxsys.NotApplicable(taxsys.RegisterPurchases, "", 0)}
	errs := callAll(t, ctx, gateHandler(gatedHandler{gate: closed}))
	for name, err := range errs {
		if !taxsys.IsNotApplicable(err) {
			t.Errorf("%s: %v, want tax.not_applicable", name, err)
		}
	}
	for _, r := range closed.asked {
		if r != taxsys.RegisterPurchases {
			t.Errorf("asked for register %s, want %s", r, taxsys.RegisterPurchases)
		}
	}
	if len(closed.asked) != len(errs) {
		t.Errorf("gate asked %d times for %d procedures", len(closed.asked), len(errs))
	}
	open := &recordingGate{}
	for name, err := range callAll(t, ctx, gateHandler(gatedHandler{gate: open})) {
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("%s: %v, want the handler's answer (unimplemented)", name, err)
		}
	}
	// A handler without a gate is served as it is.
	var plain taxpurchasesv1connect.PurchaseServiceHandler = taxpurchasesv1connect.UnimplementedPurchaseServiceHandler{}
	if got := gateHandler(plain); got != plain {
		t.Errorf("gateHandler(no gate) = %T, want the handler itself", got)
	}
	if got := gateHandler(gatedHandler{}); reflect.TypeOf(got) != reflect.TypeFor[gatedHandler]() {
		t.Errorf("gateHandler(nil gate) = %T, want the handler itself", got)
	}
}

// periodicHandler is the unimplemented handler naming n periodic jobs, as the tax core's handler
// names the register's fan-outs.
type periodicHandler struct {
	taxpurchasesv1connect.UnimplementedPurchaseServiceHandler
	n int
}

func (h periodicHandler) PeriodicJobs() []*river.PeriodicJob {
	out := make([]*river.PeriodicJob, h.n)
	for i := range out {
		out[i] = river.NewPeriodicJob(river.PeriodicInterval(time.Hour), nil, nil)
	}
	return out
}

// TestModuleJobs: the unit schedules the periodic jobs its handler names, so a disabled register
// schedules none (ADR 0001 §6); a handler naming none gives none.
func TestModuleJobs(t *testing.T) {
	for _, c := range []struct {
		h    any
		want int
	}{{periodicHandler{n: 2}, 2}, {taxpurchasesv1connect.UnimplementedPurchaseServiceHandler{}, 0}} {
		col := jobs.NewCollector()
		if err := newTestModule(c.h).Jobs(col); err != nil {
			t.Fatal(err)
		}
		if got := len(col.Periodic()); got != c.want {
			t.Errorf("%T: %d periodic jobs, want %d", c.h, got, c.want)
		}
	}
}

func newTestModule(h any) *Module {
	return NewModule(h.(taxpurchasesv1connect.PurchaseServiceHandler), nil, nil)
}
