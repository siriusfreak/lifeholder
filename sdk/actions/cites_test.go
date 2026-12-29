package actions_test

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
)

// A plan's cites name tax rules with their namespace (ADR 0006 §3 step 2): a bare rule id is
// stored as "de:R010", and one a plan of the previous release stored bare reads qualified in the
// proposal and in the decision queue. Instruction cites and other namespaces' ids stay as they are.
func TestCitesReadQualified(t *testing.T) {
	d, h, svc, _, _ := setup(t)
	ctx := context.Background()
	p, err := svc.Propose(ctx, h.A, actions.NewProposal{Kind: "test.link", Origin: actions.OriginAgent,
		Cites: []string{"R010", "de:R021", "nl:ALLOC01", "core:PARAMS_FINAL", "tax_purchase_class.v1@3"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"de:R010", "de:R021", "nl:ALLOC01", "core:PARAMS_FINAL", "tax_purchase_class.v1@3"}
	if !slices.Equal(p.Cites, want) {
		t.Errorf("proposed with cites %v", p.Cites)
	}
	stored := func() []string {
		t.Helper()
		var cites []string
		if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT cites FROM proposed_actions WHERE id = $1`, p.ID).Scan(&cites)
		}); err != nil {
			t.Fatal(err)
		}
		return cites
	}
	if got := stored(); !slices.Equal(got, want) {
		t.Errorf("stored cites %v, want %v", got, want)
	}

	// As the previous release stores them.
	d.MustExec(t, h.A, `UPDATE proposed_actions SET cites = '{R010,R130,tax_purchase_class.v1@3}' WHERE id = $1`, p.ID)
	want = []string{"de:R010", "de:R130", "tax_purchase_class.v1@3"}
	got, err := svc.Get(ctx, h.A, p.ID)
	if err != nil || !slices.Equal(got.Cites, want) {
		t.Errorf("Get: cites %v, %v", got.Cites, err)
	}
	dec, err := svc.GetDecision(ctx, h.A, p.ID)
	if err != nil || !slices.Equal(dec.Cites, want) {
		t.Errorf("GetDecision: cites %v, %v", dec.Cites, err)
	}

	// A plan without cites reads an empty list, not nil.
	empty, err := svc.Propose(ctx, h.A, actions.NewProposal{Kind: "test.link", Origin: actions.OriginAgent})
	if err != nil || empty.Cites == nil || len(empty.Cites) != 0 {
		t.Errorf("no cites: %#v, %v", empty.Cites, err)
	}
}
