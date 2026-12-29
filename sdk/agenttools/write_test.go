package agenttools

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type planIn struct {
	IDs []string `json:"ids"`
}

type fakePlanner struct{ got []Proposal }

func (f *fakePlanner) Plan(_ context.Context, _ scope.Scope, p Proposal) (PlanResult, error) {
	f.got = append(f.got, p)
	return PlanResult{ID: uuid.New()}, nil
}

func TestRegistriesSeparateOperatorTools(t *testing.T) {
	op, err := NewOp("apply_changes", "Applies.", OpSpec{Destructive: true},
		func(context.Context, scope.Scope, planIn) (planIn, error) { return planIn{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	ro, err := NewOp("list_changes", "Lists.", OpSpec{ReadOnly: true},
		func(context.Context, scope.Scope, planIn) (planIn, error) { return planIn{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	// The chat registry refuses every operator tool, read-only ones included.
	for _, tl := range []Tool{op, ro} {
		if _, err := NewRegistry(tl); !errors.Is(err, ErrDirectMutation) {
			t.Errorf("NewRegistry(%s) = %v", tl.Name(), err)
		}
	}
	ops, err := NewOpsRegistry(op, ro)
	if err != nil || !slices.Equal(ops.Names(), []string{"apply_changes", "list_changes"}) {
		t.Fatalf("ops = %v, %v", ops, err)
	}
	if spec, ok := Op(op); !ok || !spec.Destructive || !op.Mutating() || ro.Mutating() {
		t.Fatalf("spec = %+v %v", spec, ok)
	}
	// The ops registry takes operator tools only.
	read, _ := NewFunc("whoami", "x", func(context.Context, scope.Scope, planIn) (planIn, error) { return planIn{}, nil })
	if _, err := NewOpsRegistry(op, read); err == nil {
		t.Fatal("ops registry took a chat tool")
	}
	if _, err := NewOpsRegistry(op, op); err == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestPlanningToolIsACorrection(t *testing.T) {
	pl := &fakePlanner{}
	tl, err := NewPlanning("plan_x", "Plans.", "test.x", pl,
		func(_ context.Context, _ scope.Scope, in planIn) (any, string, error) {
			if len(in.IDs) == 0 {
				return nil, "", errors.New("no ids")
			}
			return in, "do x", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if !IsCorrection(tl) || !tl.Mutating() {
		t.Fatal("not a correction")
	}
	r, err := NewRegistry(tl)
	if err != nil {
		t.Fatalf("NewRegistry refused a planning tool: %v", err)
	}
	if got := r.NamesWhere(IsCorrection); !slices.Equal(got, []string{"plan_x"}) {
		t.Fatalf("corrections = %v", got)
	}
	if _, err := NewPlanning[planIn]("plan_y", "x", "", pl, nil); err == nil {
		t.Fatal("planning tool without kind")
	}
}

func TestCallerRoundTrip(t *testing.T) {
	ctx := context.Background()
	if _, ok := CallerFrom(ctx); ok || !MailAllowed(ctx) {
		t.Fatal("chat has a caller or no mail")
	}
	ctx = WithCaller(ctx, Caller{Surface: SurfaceMCP, Ref: "tok"})
	if c, ok := CallerFrom(ctx); !ok || c.Ref != "tok" || MailAllowed(ctx) {
		t.Fatalf("caller = %+v %v", c, ok)
	}
	if !MailAllowed(WithCaller(ctx, Caller{Surface: SurfaceMCP, Ref: "tok", Mail: true})) {
		t.Fatal("mail token without mail")
	}
}
