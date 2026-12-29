package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func (f *fixture) taskEvent(t *testing.T, s scope.Scope, sub Subject, corr uuid.UUID) (uuid.UUID, uuid.UUID) {
	t.Helper()
	task := uuid.New()
	f.subs[task] = sub
	ev := f.publish(t, s, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: task,
		Visibility: scope.Private, Origin: "action:rule", CorrelationID: corr})
	return task, ev
}

func (f *fixture) route(t *testing.T, s scope.Scope, ev uuid.UUID) int {
	t.Helper()
	n, err := f.svc.Route(context.Background(), s, ev)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPushesAboutOneCauseMerge(t *testing.T) {
	f := newFixture(t)
	f.channel(t, f.hh.A, nil)
	// One failed debit: the feed guard's to-do is the root, the forecast's and dunning's to-dos are
	// caused by it (same correlation).
	_, root := f.taskEvent(t, f.hh.A, Subject{Label: "Lastschrift geplatzt", Open: true, Topic: "task.finance.debit_alert"}, uuid.Nil)
	fc, e2 := f.taskEvent(t, f.hh.A, Subject{Label: "Мало денег на счёте", Open: true, Topic: "task.forecast.low"}, root)
	_, e3 := f.taskEvent(t, f.hh.A, Subject{Label: "Mahnung prüfen", Open: true, Topic: "task.dunning.letter"}, root)
	if n := f.route(t, f.hh.A, root) + f.route(t, f.hh.A, e2) + f.route(t, f.hh.A, e3); n != 1 {
		t.Fatalf("planned %d sends, want 1 for the whole cause", n)
	}
	// The leader waits for the rest of its chain.
	sends := take[SendArgs](f.jobs)
	ds := f.deliveries(t, f.hh.A)
	var leader Delivery
	merged := 0
	for _, d := range ds {
		switch {
		case d.MergedInto == uuid.Nil:
			leader = d
		case d.Status == StatusSkipped && d.StatusCode == "merged":
			merged++
		}
	}
	if merged != 2 || leader.EventID != root || !leader.SendAfter.After(f.clock.Now()) || len(leader.CauseKeys) == 0 {
		t.Fatalf("deliveries %+v", ds)
	}
	for _, a := range sends {
		if err := f.svc.Send(context.Background(), a.Scope(), a.DeliveryID, false); err != nil {
			t.Fatal(err)
		}
	}
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].Title != "Новая задача: Lastschrift geplatzt" || !strings.Contains(msgs[0].Body, "+ ещё 2") ||
		msgs[0].Topic != "task.finance.debit_alert" || !strings.Contains(msgs[0].MuteLink, "/settings?mute=task.finance.debit_alert") {
		t.Fatalf("merged push %+v", msgs)
	}

	// Within the window a late member of the chain joins the push already sent (no second push).
	_, e4 := f.taskEvent(t, f.hh.A, Subject{Label: "Kontoauszug prüfen", Open: true}, root)
	if n := f.route(t, f.hh.A, e4); n != 0 {
		t.Errorf("late member pushed on its own: %d", n)
	}
	// Outside the window it is news again.
	if err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE notify_deliveries SET created_at = created_at - interval '1 hour'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, e5 := f.taskEvent(t, f.hh.A, Subject{Label: "Noch eine", Open: true}, root)
	if n := f.route(t, f.hh.A, e5); n != 1 {
		t.Errorf("after the window: %d", n)
	}
	take[SendArgs](f.jobs)
	_ = fc
}

func TestMergedLeaderClosedPromotesNextAndSameRecordMerges(t *testing.T) {
	f := newFixture(t)
	f.channel(t, f.hh.A, nil)
	rec := uuid.New()
	// Two to-dos about one booking from separate chains merge through the record they are about.
	t1, e1 := f.taskEvent(t, f.hh.A, Subject{Label: "Erstattung prüfen", Open: true, SourceKind: "transaction", SourceID: rec}, uuid.Nil)
	_, e2 := f.taskEvent(t, f.hh.A, Subject{Label: "Krankheitskosten zuordnen", Open: true, SourceKind: "transaction", SourceID: rec}, uuid.Nil)
	if n := f.route(t, f.hh.A, e1) + f.route(t, f.hh.A, e2); n != 1 {
		t.Fatalf("planned %d", n)
	}
	// The first one was done before the push went out: the second heads it, alone.
	s := f.subs[t1]
	s.Open = false
	f.subs[t1] = s
	f.sendAll(t)
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].Title != "Новая задача: Krankheitskosten zuordnen" || strings.Contains(msgs[0].Body, "ещё") {
		t.Fatalf("promoted %+v", msgs)
	}
}

func TestMuteStopsPushesAndOnlyThem(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := f.channel(t, f.hh.A, nil)
	f.channel(t, f.hh.B, nil)
	topic := "task.subscriptions.trial"
	if _, err := f.svc.SetMute(ctx, f.hh.A, topic, MuteMuted); err != nil {
		t.Fatal(err)
	}
	_, ev := f.taskEvent(t, f.hh.A, Subject{Label: "Probeabo endet", Open: true, Topic: topic}, uuid.Nil)
	if n := f.route(t, f.hh.A, ev); n != 0 {
		t.Errorf("muted topic planned %d", n)
	}
	// Muted after planning: skipped at send.
	_, ev2 := f.taskEvent(t, f.hh.A, Subject{Label: "Rundfunkbeitrag", Open: true, Topic: "task.rundfunk"}, uuid.Nil)
	if n := f.route(t, f.hh.A, ev2); n != 1 {
		t.Fatalf("planned %d", n)
	}
	if _, err := f.svc.SetMute(ctx, f.hh.A, "task.rundfunk", MuteMuted); err != nil {
		t.Fatal(err)
	}
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 0 {
		t.Errorf("muted push sent: %+v", msgs)
	}
	var skipped Delivery
	for _, d := range f.deliveries(t, f.hh.A) {
		if d.EventID == ev2 {
			skipped = d
		}
	}
	if skipped.Status != StatusSkipped || skipped.StatusCode != "muted" {
		t.Errorf("delivery %+v", skipped)
	}
	// A minimal channel gets no mute link (the kind stays off the push server).
	if _, err := f.svc.UpdateChannel(ctx, f.hh.A, c.ID, ChannelPatch{Label: "phone", Enabled: true, Detail: DetailMinimal}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ClearMute(ctx, f.hh.A, topic); err != nil {
		t.Fatal(err)
	}
	_, ev3 := f.taskEvent(t, f.hh.A, Subject{Label: "Probeabo endet", Open: true, Topic: topic}, uuid.Nil)
	if n := f.route(t, f.hh.A, ev3); n != 1 {
		t.Fatalf("unmuted planned %d", n)
	}
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 1 || msgs[0].MuteLink != "" || msgs[0].Title != "Lifeholder" {
		t.Errorf("minimal %+v", msgs)
	}
	// The spouse's mutes are their own: B sees none of A's.
	calm, err := f.svc.CalmSettings(ctx, f.hh.B)
	if err != nil || len(calm.Mutes) != 0 {
		t.Errorf("B sees %+v %v", calm, err)
	}
	if err := f.svc.ClearMute(ctx, f.hh.B, "task.rundfunk"); !errors.Is(err, ErrNotFound) {
		t.Errorf("B cleared A's mute: %v", err)
	}
	for _, bad := range []string{"", "Task", "a b", strings.Repeat("a", 81)} {
		if _, err := f.svc.SetMute(ctx, f.hh.A, bad, MuteMuted); !errors.Is(err, ErrInvalid) {
			t.Errorf("topic %q: %v", bad, err)
		}
	}
	if _, err := f.svc.SetMute(ctx, f.hh.A, topic, "maybe"); !errors.Is(err, ErrInvalid) {
		t.Errorf("state: %v", err)
	}
}

func TestMuteSuggestionForAlwaysDismissed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	push := func(label, topic string) uuid.UUID {
		task, ev := f.taskEvent(t, f.hh.A, Subject{Label: label, Open: true, Topic: topic}, uuid.Nil)
		if n := f.route(t, f.hh.A, ev); n != 1 {
			t.Fatalf("planned %d", n)
		}
		f.sendAll(t)
		f.messages()
		return task
	}
	closeTask := func(task uuid.UUID, dismissed bool) {
		s := f.subs[task]
		s.Open, s.Dismissed = false, dismissed
		if dismissed {
			s.ClosedBy = f.hh.A.UserID
		}
		f.subs[task] = s
	}
	var noisy, mixed []uuid.UUID
	for i := range 3 {
		noisy = append(noisy, push("Kategorie prüfen "+string(rune('A'+i)), "task.finance.category_check"))
		mixed = append(mixed, push("Beleg fehlt "+string(rune('A'+i)), "task.finance.receipt"))
	}
	open := push("Kategorie prüfen offen", "task.finance.category_check")
	for _, x := range noisy {
		closeTask(x, true)
	}
	closeTask(mixed[0], true)
	closeTask(mixed[1], true)
	closeTask(mixed[2], false) // one was done: not «always»
	n, err := f.svc.ResolveOutcomes(ctx, f.hh.A)
	if err != nil || n != 6 {
		t.Fatalf("resolved %d %v", n, err)
	}
	calm, err := f.svc.CalmSettings(ctx, f.hh.A)
	if err != nil {
		t.Fatal(err)
	}
	if len(calm.Suggestions) != 1 || calm.Suggestions[0].Topic != "task.finance.category_check" ||
		calm.Suggestions[0].Dismissed != 3 || calm.Suggestions[0].Example != "Kategorie prüfen offen" {
		t.Fatalf("suggestions %+v", calm.Suggestions)
	}
	// The still-open one is read again next time; nothing else is.
	if n, err := f.svc.ResolveOutcomes(ctx, f.hh.A); err != nil || n != 0 {
		t.Errorf("second pass %d %v", n, err)
	}
	_ = open
	// Declining is remembered: no suggestion again.
	if _, err := f.svc.SetMute(ctx, f.hh.A, "task.finance.category_check", MuteDeclined); err != nil {
		t.Fatal(err)
	}
	calm, _ = f.svc.CalmSettings(ctx, f.hh.A)
	if len(calm.Suggestions) != 0 || len(calm.Mutes) != 1 || calm.Mutes[0].State != MuteDeclined {
		t.Errorf("after decline %+v", calm)
	}
	// A declined topic still pushes.
	_, ev := f.taskEvent(t, f.hh.A, Subject{Label: "Kategorie prüfen neu", Open: true, Topic: "task.finance.category_check"}, uuid.Nil)
	if n := f.route(t, f.hh.A, ev); n != 1 {
		t.Errorf("declined topic planned %d", n)
	}
	// Muting it shows the latest example.
	if _, err := f.svc.SetMute(ctx, f.hh.A, "task.finance.category_check", MuteMuted); err != nil {
		t.Fatal(err)
	}
	calm, _ = f.svc.CalmSettings(ctx, f.hh.A)
	if len(calm.Mutes) != 1 || calm.Mutes[0].State != MuteMuted || calm.Mutes[0].Example != "Kategorie prüfen neu" {
		t.Errorf("muted %+v", calm.Mutes)
	}
}

func TestCalmIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, _ scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO notify_mutes (owner_id, household_id, visibility, topic, state)
			VALUES (lh_user_id(), lh_household_id(), $1, $2, 'muted') RETURNING id`, string(v), "task.x"+strings.ReplaceAll(uuid.NewString()[:8], "-", "")).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notify_mutes WHERE id = $1)`, id).Scan(&ok)
		return ok, err
	}, dbtest.PrivateOnly())
}

func TestMuteHTTP(t *testing.T) {
	f := newFixture(t)
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), f.hh.A)))
		})
	}
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope}, f.svc, discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	if rec := do("PUT", "/api/notify/mutes/task.finance.receipt", `{"state":"muted"}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"state":"muted"`) {
		t.Fatalf("put %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/notify/mutes/Bad%20Topic", `{"state":"muted"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad topic %d", rec.Code)
	}
	rec := do("GET", "/api/notify/settings", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mutes":[{`) || !strings.Contains(rec.Body.String(), `"mute_suggestions":[]`) {
		t.Errorf("settings %d %s", rec.Code, rec.Body)
	}
	if rec := do("DELETE", "/api/notify/mutes/task.finance.receipt", ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete %d", rec.Code)
	}
	if rec := do("DELETE", "/api/notify/mutes/task.finance.receipt", ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete again %d", rec.Code)
	}
}

// Review fix: the routes of one chain run as parallel jobs; they must still merge into one push.
func TestConcurrentRoutesOfOneCauseMerge(t *testing.T) {
	f := newFixture(t)
	f.channel(t, f.hh.A, nil)
	_, root := f.taskEvent(t, f.hh.A, Subject{Label: "Lastschrift geplatzt", Open: true, Topic: "task.finance.debit_alert"}, uuid.Nil)
	evs := []uuid.UUID{root}
	for i := range 4 {
		_, e := f.taskEvent(t, f.hh.A, Subject{Label: "Folge " + string(rune('A'+i)), Open: true, Topic: "task.forecast.low"}, root)
		evs = append(evs, e)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for _, e := range evs {
		wg.Go(func() {
			n, err := f.svc.Route(context.Background(), f.hh.A, e)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += n
			mu.Unlock()
		})
	}
	wg.Wait()
	if total != 1 {
		t.Fatalf("parallel routes planned %d sends, want 1", total)
	}
	take[SendArgs](f.jobs)
}

// Review fix: an escalated to-do about a cause that already pushed is still pushed, at once.
func TestEscalatedTodoNeverMerges(t *testing.T) {
	f := newFixture(t)
	f.channel(t, f.hh.A, nil)
	rec := uuid.New()
	_, e1 := f.taskEvent(t, f.hh.A, Subject{Label: "Erstattung prüfen", Open: true, SourceKind: "transaction", SourceID: rec}, uuid.Nil)
	if n := f.route(t, f.hh.A, e1); n != 1 {
		t.Fatalf("planned %d", n)
	}
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 1 {
		t.Fatalf("first %+v", msgs)
	}
	_, e2 := f.taskEvent(t, f.hh.A, Subject{Label: "Lastschrift zurückholen", Open: true, High: true,
		Topic: "task.finance.debit_alert", SourceKind: "transaction", SourceID: rec}, uuid.Nil)
	if n := f.route(t, f.hh.A, e2); n != 1 {
		t.Fatalf("escalated follower planned %d, want its own push", n)
	}
	f.sendAll(t)
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].Title != "Новая задача: Lastschrift zurückholen" || msgs[0].MuteLink != "" || msgs[0].Topic != "" {
		t.Fatalf("escalated %+v", msgs)
	}
}

// Review fix: escalated to-dos are never offered for muting nor silenced by a mute, and only the
// member's own dismissals count (not a sync's or the spouse's).
func TestMuteSparesEscalatedAndForeignDismissals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	push := func(sub Subject) uuid.UUID {
		task, ev := f.taskEvent(t, f.hh.A, sub, uuid.Nil)
		if n := f.route(t, f.hh.A, ev); n != 1 {
			t.Fatalf("planned %d for %+v", n, sub)
		}
		f.sendAll(t)
		f.messages()
		return task
	}
	dismiss := func(task, by uuid.UUID) {
		s := f.subs[task]
		s.Open, s.Dismissed, s.ClosedBy = false, true, by
		f.subs[task] = s
	}
	for i := range 3 {
		dismiss(push(Subject{Label: "Debit " + string(rune('A'+i)), Open: true, High: true, Topic: "task.finance.debit_alert"}), f.hh.A.UserID)
		dismiss(push(Subject{Label: "Frist " + string(rune('A'+i)), Open: true, Topic: "task.doc.deadline"}), uuid.Nil)
		dismiss(push(Subject{Label: "Putzen " + string(rune('A'+i)), Open: true, Topic: "task.chore"}), f.hh.B.UserID)
	}
	if _, err := f.svc.ResolveOutcomes(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	calm, err := f.svc.CalmSettings(ctx, f.hh.A)
	if err != nil || len(calm.Suggestions) != 0 {
		t.Fatalf("suggestions %+v %v", calm.Suggestions, err)
	}
	if _, err := f.svc.SetMute(ctx, f.hh.A, "task.finance.debit_alert", MuteMuted); err != nil {
		t.Fatal(err)
	}
	push(Subject{Label: "Debit neu", Open: true, High: true, Topic: "task.finance.debit_alert"})
}
