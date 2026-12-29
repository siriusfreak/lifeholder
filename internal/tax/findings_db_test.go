package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Regression: Boris's evaluation wrote a shared R016 about Anna (only what he can see), Anna's own
// wrote a private R016 about herself with her private purchases, and Anna was shown both with
// different numbers. The caller sees only their private finding for that key; the spouse still
// sees the shared one, and once the private one is resolved the shared one shows again.
func TestPrivateFindingSupersedesSharedOne(t *testing.T) {
	d := dbtest.New(t)
	hh := seedCouple(t, d)
	a, b := hh.A, hh.B
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	key := a.UserID.String()
	write := func(s scope.Scope, private bool, gap string) {
		t.Helper()
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			y, _, err := ensureYear(ctx, tx, s, 2025)
			if err != nil {
				return err
			}
			_, _, err = upsertFinding(ctx, tx, s, y.ID, Draft{RuleID: "R016", Key: key, Variant: "below",
				Severity: SevInfo, Form: FormN, Person: &a.UserID, Private: private,
				Params: map[string]string{"gap": gap}}, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	list := func(s scope.Scope) []Finding {
		t.Helper()
		var out []Finding
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			y, err := findYear(ctx, tx, 2025, false)
			if err != nil {
				return err
			}
			out, err = listFindings(ctx, tx, y.ID, []FindingStatus{FindingOpen})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	write(b, false, "580.50")
	write(a, true, "81.99")
	if fs := list(a); len(fs) != 1 || fs[0].Visibility != scope.Private || fs[0].Params["gap"] != "81.99" {
		t.Fatalf("anna sees %+v", fs)
	}
	if fs := list(b); len(fs) != 1 || fs[0].Visibility != scope.Household {
		t.Fatalf("boris sees %+v", fs)
	}
	d.MustExec(t, a, `UPDATE tax_findings SET status = 'resolved' WHERE visibility = 'private'`)
	if fs := list(a); len(fs) != 1 || fs[0].Visibility != scope.Household {
		t.Fatalf("after resolve anna sees %+v", fs)
	}
}

// Regression: after a rules update the spouse's shared findings (their narrower view, written by
// the old rules) stayed open next to the caller's current private ones until the spouse's next
// evaluation, which the deploy's run-on-start had swallowed. The caller's evaluation resolves the
// spouse's open shared findings of an older rules version it did not reproduce; the spouse's
// current ones and a dismissal stay, and the spouse's next evaluation re-opens what it still sees.
func TestResolveStaleOldRulesSharedFindings(t *testing.T) {
	d := dbtest.New(t)
	hh := seedCouple(t, d)
	a, b := hh.A, hh.B
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	write := func(s scope.Scope, rule, key string, private bool) Finding {
		t.Helper()
		var f Finding
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			y, _, err := ensureYear(ctx, tx, s, 2026)
			if err != nil {
				return err
			}
			f, _, err = upsertFinding(ctx, tx, s, y.ID, Draft{RuleID: rule, Key: key, Severity: SevHint, Form: FormVorsorge,
				Private: private, Params: map[string]string{"basis_eur": "0.00"}}, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return f
	}
	old := write(b, "R036", "policy-1", false)     // B's shared view, old rules
	current := write(b, "R036", "policy-2", false) // B's shared view, current rules
	dismissed := write(b, "R037", "household", false)
	mine := write(a, "R036", "policy-1", true) // A's own, current
	d.MustExec(t, b, `UPDATE tax_findings SET rule_version = '2000.01.1' WHERE id = ANY($1)`,
		[]uuid.UUID{old.ID, dismissed.ID})
	d.MustExec(t, b, `UPDATE tax_findings SET status = 'dismissed' WHERE id = $1`, dismissed.ID)
	status := func(id uuid.UUID) string {
		t.Helper()
		var st string
		if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT status FROM tax_findings WHERE id = $1`, id).Scan(&st)
		}); err != nil {
			t.Fatal(err)
		}
		return st
	}
	var n int
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, 2026, false)
		if err != nil {
			return err
		}
		n, err = resolveStale(ctx, tx, y.ID, []uuid.UUID{mine.ID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 || status(old.ID) != "resolved" || status(current.ID) != "open" ||
		status(dismissed.ID) != "dismissed" || status(mine.ID) != "open" {
		t.Fatalf("resolved %d: old %s current %s dismissed %s mine %s", n, status(old.ID), status(current.ID),
			status(dismissed.ID), status(mine.ID))
	}
	// B's next evaluation still produces it: the same row comes back open with its first sighting.
	again := write(b, "R036", "policy-1", false)
	if again.ID != old.ID || again.Status != FindingOpen || !again.FirstSeenAt.Equal(old.FirstSeenAt) {
		t.Errorf("reopened %+v", again)
	}
}
