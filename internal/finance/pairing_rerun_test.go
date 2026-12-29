package finance

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// uniqueInserter collapses an insert into a job of the same encoded args in state, as River does
// for PairArgs (unique by args, «running» in ByState).
type uniqueInserter struct {
	state map[string]rivertype.JobState
	args  []river.JobArgs
}

func (u *uniqueInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	key := args.Kind()
	if p, ok := args.(PairArgs); ok && p.Rerun {
		key += ":rerun"
	}
	if st, ok := u.state[key]; ok {
		return &rivertype.JobInsertResult{Job: &rivertype.JobRow{State: st}, UniqueSkippedAsDuplicate: true}, nil
	}
	u.args = append(u.args, args)
	u.state[key] = rivertype.JobStateAvailable
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{State: rivertype.JobStateAvailable}}, nil
}

// A change made while the member's pairing works (the other member's run touching their side, an
// import of a shared account queuing both runs at once) must not collapse into that run: it may
// have read before the change. The follow-up run is queued instead, once per burst.
func TestQueuePairFollowsARunningRun(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := context.Background()

	idle := &uniqueInserter{state: map[string]rivertype.JobState{}}
	if err := queuePair(ctx, idle, nil, sc, nil); err != nil {
		t.Fatal(err)
	}
	if len(idle.args) != 1 || idle.args[0].(PairArgs).Rerun {
		t.Fatalf("idle: queued %+v, want one plain run", idle.args)
	}
	// A run already queued (not working yet) reads the change: nothing more.
	if err := queuePair(ctx, idle, nil, sc, nil); err != nil || len(idle.args) != 1 {
		t.Fatalf("queued: %+v %v", idle.args, err)
	}

	busy := &uniqueInserter{state: map[string]rivertype.JobState{PairArgs{}.Kind(): rivertype.JobStateRunning}}
	for range 3 {
		if err := queuePair(ctx, busy, nil, sc, pairOpts(time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	if len(busy.args) != 1 || !busy.args[0].(PairArgs).Rerun || busy.args[0].(PairArgs).UserID != sc.UserID {
		t.Fatalf("running: queued %+v, want one follow-up run", busy.args)
	}
}

// Through a real River client: an import of a shared account queues both members' runs; once
// they work, a second change queues one follow-up per member (River reports the duplicate's state,
// and it validates the follow-up's uniqueness options).
func TestPairHandlerFollowsRunningRunsWithRiver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := jobs.NewCollector()
	if err := jobs.AddWorker(c, &PairWorker{svc: f.svc}); err != nil {
		t.Fatal(err)
	}
	client, err := jobs.NewClient(f.db.App(), c, jobs.ClientConfig{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	h := &PairHandler{db: f.db, ins: client, now: f.clock.Now}
	A := f.hh.A
	shared := events.Event{Kind: KindTxImported, OwnerID: A.UserID, HouseholdID: A.HouseholdID,
		Visibility: scope.Household, SubjectID: uuid.New()}
	runs := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT args->>'user_id', coalesce((args->>'rerun')::bool, false)
				FROM river_job WHERE kind = 'finance.pair_transfers'`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var user string
				var rerun bool
				if err := rows.Scan(&user, &rerun); err != nil {
					return err
				}
				if rerun {
					user += " rerun"
				}
				out[user]++
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	a, b := A.UserID.String(), f.hh.B.UserID.String()
	for range 2 {
		if err := h.HandleEvent(ctx, shared); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs(); len(got) != 2 || got[a] != 1 || got[b] != 1 {
		t.Fatalf("queued %v, want one run per member", got)
	}
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now()
			WHERE kind = 'finance.pair_transfers'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.HandleEvent(ctx, shared); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs(); len(got) != 4 || got[a+" rerun"] != 1 || got[b+" rerun"] != 1 {
		t.Fatalf("after a change mid-run %v, want the running runs plus one follow-up each", got)
	}
}
