package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// scriptedEmbedder wraps the fake: hook may fail or block a call (by its 1-based number and
// texts) before the fake answers; every text that reached the embedder is recorded.
type scriptedEmbedder struct {
	*embed.Fake
	mu    sync.Mutex
	calls int
	sent  [][]string
	hook  func(ctx context.Context, call int, texts []string) error
	qhook func(ctx context.Context) error
}

func newScripted() *scriptedEmbedder { return &scriptedEmbedder{Fake: embed.NewFake(EmbeddingDim)} }

func (s *scriptedEmbedder) EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.sent = append(s.sent, slices.Clone(texts))
	hook := s.hook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, call, texts); err != nil {
			return nil, err
		}
	}
	return s.Fake.EmbedDocuments(ctx, texts)
}

func (s *scriptedEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if s.qhook != nil {
		if err := s.qhook(ctx); err != nil {
			return nil, err
		}
	}
	return s.Fake.EmbedQuery(ctx, text)
}

// texts returns the passage of every text sent so far, in order (without the header the index
// puts in front for the embedder).
func (s *scriptedEmbedder) texts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, b := range s.sent {
		for _, t := range b {
			if i := strings.LastIndex(t, "\n"); i >= 0 {
				t = t[i+1:]
			}
			out = append(out, t)
		}
	}
	return out
}

func (s *scriptedEmbedder) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls, s.sent = 0, nil
}

// backlogFixture is a fixture whose index embeds through a scripted embedder with cfg.
func backlogFixture(t *testing.T, cfg EmbedConfig) (*fixture, *scriptedEmbedder) {
	t.Helper()
	f := newFixture(t, false)
	emb := newScripted()
	f.index = NewIndex(f.db, chunkerMap{"note": f.notes, "email": f.mails}, emb, f.jobs, discard, cfg)
	return f, emb
}

// notes indexes n one-passage notes of s, oldest first, and returns their texts newest first (the
// order the backlog takes them in).
func (f *fixture) notesOf(t *testing.T, s scope.Scope, n int, text func(i int) string) []string {
	t.Helper()
	ctx := context.Background()
	out := make([]string, n)
	for i := range n {
		id := uuid.New()
		f.notes.set(id, fakeRecord{owner: s, vis: scope.Private, lang: "de", parts: []string{text(i)}})
		if _, err := f.index.Index(ctx, s, "note", id); err != nil {
			t.Fatal(err)
		}
		// Same occurred_at for all: the backlog orders by id then; spread them instead.
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE chunks SET occurred_at = $2 WHERE subject_id = $1`, id,
				time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i)*time.Hour))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		out[n-1-i] = text(i)
	}
	return out
}

func embeddedCount(t *testing.T, f *fixture, s scope.Scope) (embedded, total int) {
	t.Helper()
	ctx := context.Background()
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(embedding), count(*) FROM chunks WHERE owner_id = lh_user_id()`).Scan(&embedded, &total)
	}); err != nil {
		t.Fatal(err)
	}
	return embedded, total
}

// A run cut short (the job's timeout or a shutdown cancels its context mid-request) keeps every
// batch it finished; the next run starts after them and never sends them again.
func TestEmbedResumesAfterTimeoutWithoutRedoingBatches(t *testing.T) {
	f, emb := backlogFixture(t, EmbedConfig{BatchSize: 3})
	a := f.hh.A
	texts := f.notesOf(t, a, 10, func(i int) string { return fmt.Sprintf("Kontoauszug Nummer %d", i) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	emb.hook = func(ctx context.Context, call int, _ []string) error {
		if call == 3 {
			cancel() // the job's deadline passes while the third batch is in flight
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	done, more, err := f.index.EmbedPending(ctx, a, 100)
	if !errors.Is(err, context.Canceled) || done != 6 || !more {
		t.Fatalf("cut run: done %d more %v err %v", done, more, err)
	}
	if got, _ := embeddedCount(t, f, a); got != 6 {
		t.Fatalf("%d passages kept after the cut, want the 6 of two finished batches", got)
	}
	if first := emb.texts()[:6]; !slices.Equal(first, texts[:6]) {
		t.Fatalf("first batches %v, want the newest passages %v", first, texts[:6])
	}

	emb.reset()
	emb.hook = nil
	done, more, err = f.index.EmbedPending(context.Background(), a, 100)
	if err != nil || done != 4 || more {
		t.Fatalf("resumed run: done %d more %v err %v", done, more, err)
	}
	if sent := emb.texts(); !slices.Equal(sent, texts[6:]) {
		t.Fatalf("resumed run sent %v, want only the rest %v", sent, texts[6:])
	}
	if got, total := embeddedCount(t, f, a); got != 10 || total != 10 {
		t.Fatalf("%d of %d embedded", got, total)
	}
}

// A batch that times out is retried in halves; a passage that times out alone is set aside with a
// delay and the rest of the backlog goes on.
func TestEmbedSplitsSlowBatchesAndSetsAsideAPoisonPassage(t *testing.T) {
	f, emb := backlogFixture(t, EmbedConfig{BatchSize: 4, BatchTimeout: 50 * time.Millisecond})
	a := f.hh.A
	f.notesOf(t, a, 7, func(i int) string {
		if i == 4 {
			return "POISON passage the embedder chokes on"
		}
		return fmt.Sprintf("Rechnung %d", i)
	})
	emb.hook = func(ctx context.Context, _ int, texts []string) error {
		for _, s := range texts {
			if strings.Contains(s, "POISON") {
				<-ctx.Done()
				return ctx.Err()
			}
		}
		return nil
	}
	done, more, err := f.index.EmbedPending(context.Background(), a, 100)
	if err != nil || done != 6 || more {
		t.Fatalf("run: done %d more %v err %v", done, more, err)
	}
	if got, total := embeddedCount(t, f, a); got != 6 || total != 7 {
		t.Fatalf("%d of %d embedded", got, total)
	}
	var attempts int
	var retryAt time.Time
	ctx := context.Background()
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT embed_attempts, embed_retry_at FROM chunks WHERE embedding IS NULL`).Scan(&attempts, &retryAt)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || time.Until(retryAt) < 10*time.Minute {
		t.Fatalf("poison passage: attempts %d, retry at %v", attempts, retryAt)
	}
	// The next run does not try it again before its time.
	emb.reset()
	if done, more, err := f.index.EmbedPending(ctx, a, 100); err != nil || done != 0 || more || len(emb.texts()) != 0 {
		t.Fatalf("next run: done %d more %v err %v sent %v", done, more, err, emb.texts())
	}
	// Changing the passage starts it over.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT subject_id FROM chunks WHERE embedding IS NULL`).Scan(&id); err != nil {
			return err
		}
		f.notes.set(id, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"fixed passage"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for id := range f.notes.recs {
		if _, err := f.index.Index(ctx, a, "note", id); err != nil {
			t.Fatal(err)
		}
	}
	if done, _, err := f.index.EmbedPending(ctx, a, 100); err != nil || done != 1 {
		t.Fatalf("changed passage: done %d err %v", done, err)
	}
}

// The production stall: with the defaults' ratio (a run's budget fits about two requests) a batch
// that keeps timing out was halved only twice per run, never reached one passage, and every run
// started at full size on the same newest passages again. The size a run ends with now carries
// over, so the passage at fault is set aside within a few runs and the rest goes on.
func TestEmbedSlowHeadDoesNotStallTheBacklog(t *testing.T) {
	f, emb := backlogFixture(t, EmbedConfig{BatchSize: 16, BatchTimeout: 50 * time.Millisecond, RunBudget: 100 * time.Millisecond})
	a := f.hh.A
	f.notesOf(t, a, 20, func(i int) string {
		if i == 19 { // the newest: the head of every batch
			return "SLOW passage the embedder never finishes in time"
		}
		return fmt.Sprintf("Arztrechnung %d", i)
	})
	emb.hook = func(ctx context.Context, _ int, texts []string) error {
		for _, s := range texts {
			if strings.Contains(s, "SLOW") {
				<-ctx.Done()
				return ctx.Err()
			}
		}
		return nil
	}
	ctx := context.Background()
	for run := range 10 {
		if _, more, err := f.index.EmbedPending(ctx, a, maxBatchesPerRun); err != nil {
			t.Fatalf("run %d: %v", run, err)
		} else if !more {
			break
		}
	}
	if got, total := embeddedCount(t, f, a); got != 19 || total != 20 {
		t.Fatalf("%d of %d embedded: the slow head still blocks the backlog", got, total)
	}
	// With the slow passage set aside the size grows back to the configured one.
	if n := f.index.batchSize(a.UserID); n != 16 {
		t.Fatalf("batch size after recovery %d", n)
	}
	// Coverage leaves the set-aside passage out of the total, so the palette's note can go away.
	c, err := NewService(f.db, emb, f.refs, discard).Coverage(ctx, a, ScopeAll)
	if err != nil || c.Embedded != 19 || c.Total != 19 {
		t.Fatalf("coverage %d/%d %v", c.Embedded, c.Total, err)
	}
}

// A run whose budget runs out while another run holds the only request slot stops without
// sending anything, so it never outlives budget + one request (the worker's timeout).
func TestEmbedSlotWaitEndsWithTheRunBudget(t *testing.T) {
	f, emb := backlogFixture(t, EmbedConfig{BatchSize: 4, RunBudget: 50 * time.Millisecond})
	a := f.hh.A
	f.notesOf(t, a, 3, func(i int) string { return fmt.Sprintf("Steuerbescheid %d", i) })
	f.index.sem <- struct{}{} // the other member's request, in flight for longer than our budget
	start := time.Now()
	done, more, err := f.index.EmbedPending(context.Background(), a, 100)
	<-f.index.sem
	if err != nil || done != 0 || !more || len(emb.texts()) != 0 {
		t.Fatalf("starved run: done %d more %v err %v sent %v", done, more, err, emb.texts())
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("starved run waited %v", el)
	}
	if done, more, err := f.index.EmbedPending(context.Background(), a, 100); err != nil || done != 3 || more {
		t.Fatalf("next run: done %d more %v err %v", done, more, err)
	}
}

// An unreachable embedder stops the run with an error (River retries it with backoff) without
// setting passages aside; an overloaded one stops it with ErrEmbedderBusy (the worker snoozes).
func TestEmbedOutageAndOverload(t *testing.T) {
	f, emb := backlogFixture(t, EmbedConfig{BatchSize: 2})
	a := f.hh.A
	f.notesOf(t, a, 3, func(i int) string { return fmt.Sprintf("Lohnabrechnung %d", i) })
	ctx := context.Background()

	emb.hook = func(context.Context, int, []string) error { return errors.New("tei: connection refused") }
	if _, _, err := f.index.EmbedPending(ctx, a, 100); err == nil || errors.Is(err, ErrEmbedderBusy) {
		t.Fatalf("outage: %v", err)
	}
	var deferred int
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM chunks WHERE embed_retry_at IS NOT NULL`).Scan(&deferred)
	}); err != nil || deferred != 0 {
		t.Fatalf("an outage set %d passages aside (%v)", deferred, err)
	}

	emb.hook = func(context.Context, int, []string) error { return &embed.StatusError{StatusCode: 429} }
	if _, _, err := f.index.EmbedPending(ctx, a, 100); !errors.Is(err, ErrEmbedderBusy) {
		t.Fatalf("overload: %v", err)
	}
	res, err := jobstest.Run(t, f.db, &EmbedWorker{index: f.index}, EmbedArgs{ScopedArgs: jobs.Scoped(a)}, nil)
	if err != nil || res.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("worker on overload: %v %v", res, err)
	}

	emb.hook = nil
	res, err = jobstest.Run(t, f.db, &EmbedWorker{index: f.index}, EmbedArgs{ScopedArgs: jobs.Scoped(a)}, nil)
	if err != nil || res.EventKind != river.EventKindJobCompleted {
		t.Fatalf("worker after recovery: %v %v", res, err)
	}
	if got, _ := embeddedCount(t, f, a); got != 3 {
		t.Fatalf("%d embedded after recovery", got)
	}
}

// A run that runs out of its time budget stops between batches and says more is pending; the
// worker snoozes it.
//
// Every embed call outlasts the whole budget, so a run does exactly one batch whatever the load:
// the budget only has to cover the first pending read, never a fraction of an embed call (a 30 ms
// budget against 20 ms calls made the run stop before its first batch on a busy machine).
func TestEmbedRunBudget(t *testing.T) {
	const budget = time.Second
	f, emb := backlogFixture(t, EmbedConfig{BatchSize: 1, RunBudget: budget})
	a := f.hh.A
	f.notesOf(t, a, 5, func(i int) string { return fmt.Sprintf("Versicherung %d", i) })
	emb.hook = func(context.Context, int, []string) error { time.Sleep(budget + 100*time.Millisecond); return nil }
	done, more, err := f.index.EmbedPending(context.Background(), a, 100)
	if err != nil || !more || done != 1 {
		t.Fatalf("budgeted run: done %d more %v err %v", done, more, err)
	}
	res, err := jobstest.Run(t, f.db, &EmbedWorker{index: f.index}, EmbedArgs{ScopedArgs: jobs.Scoped(a)}, nil)
	if err != nil || res.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("worker with work left: %v %v", res, err)
	}
	w := &EmbedWorker{index: f.index}
	if !w.claim(a.UserID) || w.claim(a.UserID) {
		t.Fatal("a member's second run must wait for the first")
	}
	w.release(a.UserID)
	if want := budget + DefaultEmbedBatchTimeout + time.Minute; w.Timeout(nil) != want {
		t.Fatalf("timeout %v, want %v", w.Timeout(nil), want)
	}
}

// Coverage counts exactly what the caller may search: the spouse never counts the owner's private
// passages or mail.
func TestCoveragePerScope(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.note(t, a, scope.Private, "de", "Mietvertrag Seite 1", "Mietvertrag Seite 2")
	f.note(t, a, scope.Household, "de", "Hausrat Versicherung")
	mail := uuid.New()
	f.mails.set(mail, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"Ihr Mietvertrag"}})
	if _, err := f.index.Index(ctx, a, "email", mail); err != nil {
		t.Fatal(err)
	}
	f.note(t, b, scope.Private, "ru", "Справка с работы")
	if _, _, err := f.index.EmbedPending(ctx, a, 10); err != nil {
		t.Fatal(err)
	}
	kinds := func(c Coverage) string {
		var s []string
		for _, k := range c.Kinds {
			s = append(s, fmt.Sprintf("%s %d/%d", k.Kind, k.Embedded, k.Total))
		}
		return strings.Join(s, ", ")
	}
	tests := []struct {
		name            string
		as              scope.Scope
		ls              ListScope
		embedded, total int
		kinds           string
	}{
		{"A all", a, ScopeAll, 4, 4, "email 1/1, note 3/3"},
		{"A mine", a, ScopeMine, 4, 4, "email 1/1, note 3/3"},
		{"A household", a, ScopeHousehold, 1, 1, "note 1/1"},
		{"B all: own note and A's shared one, no mail", b, ScopeAll, 1, 2, "note 1/2"},
		{"B mine", b, ScopeMine, 0, 1, "note 0/1"},
		{"B household", b, ScopeHousehold, 1, 1, "note 1/1"},
		{"B default scope", b, "", 1, 2, "note 1/2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := f.svc.Coverage(ctx, tc.as, tc.ls)
			if err != nil {
				t.Fatal(err)
			}
			if !c.Semantic || c.Embedded != tc.embedded || c.Total != tc.total || kinds(c) != tc.kinds {
				t.Fatalf("coverage %d/%d [%s], want %d/%d [%s]", c.Embedded, c.Total, kinds(c), tc.embedded, tc.total, tc.kinds)
			}
		})
	}
	if _, err := f.svc.Coverage(ctx, a, "everyone"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad scope: %v", err)
	}
	if _, err := f.svc.Coverage(ctx, scope.Scope{}, ScopeAll); !errors.Is(err, scope.ErrMissing) {
		t.Fatalf("no scope: %v", err)
	}
	ft := NewService(f.db, nil, f.refs, discard)
	if c, err := ft.Coverage(ctx, a, ScopeAll); err != nil || c.Semantic || c.Embedded != 0 || c.Total != 4 {
		t.Fatalf("full-text only: %+v %v", c, err)
	}
}

// A query embedding that does not answer in time leaves a full-text search flagged as degraded.
func TestQueryEmbeddingTimeoutDegradesToFullText(t *testing.T) {
	f := newFixture(t, false)
	a := f.hh.A
	id := f.note(t, a, scope.Private, "de", "Stromrechnung Stadtwerke März")
	emb := newScripted()
	emb.qhook = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	svc := NewService(f.db, emb, f.refs, discard, WithQueryEmbedTimeout(30*time.Millisecond))
	start := time.Now()
	res, err := svc.Search(context.Background(), a, Query{Text: "Stromrechnung"})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("search waited %v for the embedder", time.Since(start))
	}
	if res.Mode != ModeFullText || !slices.Equal(res.Degraded, []Degradation{DegradedSemantic}) {
		t.Fatalf("mode %s degraded %v", res.Mode, res.Degraded)
	}
	if got := hitIDs(res); len(got) != 1 || got[0] != id {
		t.Fatalf("hits %v", got)
	}
	// Without an embedder at all, full-text is the configuration, not a degradation.
	if res := f.search(t, a, Query{Text: "Stromrechnung"}); len(res.Degraded) != 0 || res.Mode != ModeFullText {
		t.Fatalf("no embedder: %+v", res)
	}
	// A working embedder: hybrid, not degraded.
	emb.qhook = nil
	if res, err := svc.Search(context.Background(), a, Query{Text: "Stromrechnung"}); err != nil || res.Mode != ModeHybrid || len(res.Degraded) != 0 {
		t.Fatalf("working embedder: %+v %v", res, err)
	}
}
