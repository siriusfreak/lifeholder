package pipelines

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// feedGuardSeed reports whether a built-in rule is the feed guard's (its kinds are not in the
// shared test catalog; TestFeedGuardSeeds compiles them).
func feedGuardSeed(key string) bool {
	for _, r := range feedGuardRules {
		if r.Key == key {
			return true
		}
	}
	return false
}

// mapFacts serves one subject kind's facts from a map.
type mapFacts struct {
	kind   string
	fields Fields
	byID   map[uuid.UUID]map[string]any
}

func (f *mapFacts) SubjectKind() string { return f.kind }
func (f *mapFacts) Fields() Fields      { return f.fields }
func (f *mapFacts) Facts(_ context.Context, _ scope.Scope, id uuid.UUID) (map[string]any, error) {
	v, ok := f.byID[id]
	if !ok {
		return nil, ErrNotFound
	}
	return v, nil
}

var feedSpecs = []events.KindSpec{
	{Kind: "finance.balance_drift", SubjectKind: "account", Description: "drift"},
	{Kind: "finance.sync_stale", SubjectKind: "account", Description: "stale"},
	{Kind: "finance.sync_gap", SubjectKind: "account", Description: "gap"},
	{Kind: "finance.debit_alert", SubjectKind: "transaction", Description: "debit"},
}

// newFeedFixture is newFixture with finance's feed guard kinds and facts wired.
func newFeedFixture(t *testing.T) (*fixture, *mapFacts, *mapFacts) {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, clock: clock.NewFake(t0),
		facts: &fakeFacts{byID: map[uuid.UUID]map[string]any{}}}
	accounts := &mapFacts{kind: "account", fields: Fields{"name": FieldString, "bank": FieldString}, byID: map[uuid.UUID]map[string]any{}}
	txs := &mapFacts{kind: "transaction", fields: Fields{"name": FieldString, "account": FieldString}, byID: map[uuid.UUID]map[string]any{}}
	cat, err := events.NewCatalog(append(append([]events.KindSpec(nil), testSpecs...), feedSpecs...)...)
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(cat, f.jobs, f.clock)
	f.mod, err = New(Deps{DB: d, Publisher: f.outbox, Jobs: f.jobs, Facts: []SubjectFacts{f.facts, accounts, txs},
		Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.mod.Bind(cat, testRegistry(t)); err != nil {
		t.Fatal(err)
	}
	f.svc = f.mod.Service()
	return f, accounts, txs
}

// ruleTasks are the task.create params the caller's rules proposed.
func (f *fixture) ruleTasks(t *testing.T, s scope.Scope) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT params FROM proposed_actions
			WHERE origin = 'rule' AND action_kind = 'task.create' AND owner_id = lh_user_id() ORDER BY created_at`)
		if err != nil {
			return err
		}
		raws, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		for _, r := range raws {
			var m map[string]any
			if err := json.Unmarshal(r, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestFeedGuardSeeds: finance's alerts become to-dos for whoever may see the account.
func TestFeedGuardSeeds(t *testing.T) {
	f, accounts, txs := newFeedFixture(t)
	a, b := f.hh.A, f.hh.B
	// Both members have their built-in rules (the engine seeds an event's owner; the spouse was
	// seeded long ago in a running app).
	for _, s := range []scope.Scope{a, b} {
		if err := f.mod.en.seeds.ensure(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}

	// A's private account drifts: only A gets a to-do; the spouse's rule never runs.
	private := uuid.New()
	accounts.byID[private] = map[string]any{"name": "Giro …3000", "bank": "Beispielbank"}
	e := f.publish(t, a, "finance.balance_drift", "account", private, scope.Private,
		`{"drift":"-20.50","currency":"EUR","since":"2026-11-20T08:00:00Z"}`, 0)
	f.dispatch(t, e)
	got := f.ruleTasks(t, a)
	if len(got) != 1 || got[0]["title"] != "Банк: баланс «Giro …3000» расходится с проводками на -20.50 EUR" ||
		got[0]["dedupe_key"] != "feed.drift:"+private.String()+":2026-11-20" || got[0]["due"] != "2026-11-23" ||
		got[0]["source_kind"] != "account" || got[0]["visibility"] != "private" {
		t.Fatalf("A's to-dos = %+v", got)
	}
	if got := f.ruleTasks(t, b); len(got) != 0 {
		t.Fatalf("the spouse got a to-do for A's private account: %+v", got)
	}

	// A joint account goes stale: one household to-do both members see (made by the owner's rule,
	// the account owner publishes the account's alerts).
	joint := uuid.New()
	accounts.byID[joint] = map[string]any{"name": "Gemeinschaftskonto", "bank": "Sparkasse"}
	e = f.publish(t, a, "finance.sync_stale", "account", joint, scope.Household, `{"since":"2026-11-16T06:15:00Z"}`, 0)
	f.dispatch(t, e)
	got = f.ruleTasks(t, a)
	last := got[len(got)-1]
	if len(got) != 2 || !strings.Contains(last["title"].(string), "«Gemeinschaftskonto» не обновляется с 2026-11-16") ||
		last["dedupe_key"] != "feed.stale:"+joint.String()+":2026-11-16" || last["visibility"] != "household" {
		t.Errorf("stale to-do = %+v", last)
	}
	if got := f.ruleTasks(t, b); len(got) != 0 {
		t.Errorf("the spouse's rule made a second to-do: %+v", got)
	}

	// Gap and debit (English owner).
	if err := f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE users SET locale = 'en' WHERE id = lh_user_id()`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.mod.en.seeds.done = map[uuid.UUID]bool{}
	if err := f.mod.en.seeds.ensure(context.Background(), a); err != nil { // re-seed in the new locale
		t.Fatal(err)
	}
	e = f.publish(t, a, "finance.sync_gap", "account", private, scope.Private, `{"since":"2026-11-05","days":15}`, 0)
	f.dispatch(t, e)
	tx := uuid.New()
	txs.byID[tx] = map[string]any{"name": "Taxfix Plus", "account": "Giro"}
	e = f.publish(t, a, "finance.debit_alert", "transaction", tx, scope.Private,
		`{"reason":"new_creditor","return_by":"2027-01-14","amount":"-49.00","currency":"EUR","with_mandate":true}`, 0)
	f.dispatch(t, e)
	got = f.ruleTasks(t, a)
	byKey := map[string]map[string]any{}
	for _, p := range got {
		byKey[p["dedupe_key"].(string)] = p
	}
	gap := byKey["feed.gap:"+private.String()+":2026-11-05"]
	if gap == nil || gap["title"] != "Bank: no bookings on «Giro …3000» since 2026-11-05 (15 days)" {
		t.Errorf("gap to-do = %+v", gap)
	}
	debit := byKey["feed.debit:"+tx.String()]
	if debit == nil || debit["title"] != "Check the debit: Taxfix Plus -49.00 EUR — new creditor, refund possible until 2027-01-14" ||
		!strings.HasPrefix(debit["notes"].(string), "SEPA direct debit under a mandate: ") ||
		strings.Contains(debit["notes"].(string), "payload.") || debit["source_kind"] != "transaction" {
		t.Errorf("debit to-do = %+v", debit)
	}
	if got := f.ruleTasks(t, b); len(got) != 0 {
		t.Errorf("the spouse's rules ran on A's private alerts: %+v", got)
	}
}
