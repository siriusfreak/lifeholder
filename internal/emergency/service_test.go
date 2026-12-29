package emergency

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func titles(items []Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}

func overview(t *testing.T, f *fixture, s scope.Scope) Overview {
	t.Helper()
	o, err := f.svc.Overview(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func binderText(t *testing.T, f *fixture, s scope.Scope, whose string) string {
	t.Helper()
	b, err := f.svc.Binder(context.Background(), s, "ru", whose)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteBinderHTML(&buf, b); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// The core promise: the spouse sees an item only when its owner marked it; unmarked private rows,
// another member's private rows and mail never reach anyone's binder.
func TestOptInPerItem(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Annas Girokonto", false), account(a.UserID, "a2", "Annas Geheimkonto", false),
		account(a.UserID, "h1", "Gemeinschaftskonto", true),
		// A source misbehaving (another member's private row): the service drops it.
		account(b.UserID, "b9", "Boris privat", false))
	f.accounts.set(b.UserID, account(b.UserID, "b1", "Boris Konto", false), account(a.UserID, "h1", "Gemeinschaftskonto", true))

	cs, err := f.svc.Candidates(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("candidates %+v", cs)
	}
	for _, c := range cs {
		if c.Title == "Boris privat" {
			t.Error("another member's private row offered")
		}
	}
	if _, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:b9"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("marking another member's private row: %v", err)
	}
	it, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:a1", Location: "Ordner blau, Flur"})
	if err != nil {
		t.Fatal(err)
	}
	if it.Visibility != scope.Household || it.Title != "Annas Girokonto" || len(it.Fields) != 3 {
		t.Fatalf("item %+v", it)
	}
	again, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:a1"})
	if err != nil || again.ID != it.ID {
		t.Errorf("second mark %v %v", again.ID, err)
	}
	// B marks the joint account too (household row: either member may).
	if _, err := f.svc.AddItem(ctx, b, ItemInput{SourceKey: "account:h1"}); err != nil {
		t.Fatal(err)
	}

	ob := overview(t, f, b)
	if got := titles(ob.Items); len(got) != 2 {
		t.Fatalf("B sees %v", got)
	}
	html := binderText(t, f, b, WhoseAll)
	if !strings.Contains(html, "Annas Girokonto") || strings.Contains(html, "Annas Geheimkonto") {
		t.Error("B's binder: marked item missing or an unmarked one shown")
	}
	if strings.Contains(binderText(t, f, b, WhoseMine), "Annas Girokonto") {
		t.Error("mine shows the partner's item")
	}
	if !strings.Contains(binderText(t, f, b, WhosePartner), "Annas Girokonto") {
		t.Error("partner misses the partner's item")
	}

	// B can neither edit nor remove A's item.
	note := "x"
	if _, err := f.svc.UpdateItem(ctx, b, it.ID, ItemPatch{Note: &note}); !errors.Is(err, ErrForbidden) {
		t.Errorf("B edits: %v", err)
	}
	if err := f.svc.DeleteItem(ctx, b, it.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("B deletes: %v", err)
	}

	// Mail can never be a source.
	for _, k := range []string{"email:" + uuid.NewString(), "mail_extraction:" + uuid.NewString(), "manual:x"} {
		if _, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: k}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", k, err)
		}
	}
	// Credentials are refused.
	if _, err := f.svc.AddItem(ctx, a, ItemInput{Manual: &ManualInput{Section: SectionContacts, Title: "Bank",
		Fields: []Field{{Key: "reference", Value: "PIN: 1234"}}}}); !errors.Is(err, ErrSecret) {
		t.Errorf("secret field: %v", err)
	}
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Note: ptr("Passwort: geheim123")}); !errors.Is(err, ErrSecret) {
		t.Errorf("secret note: %v", err)
	}
	if _, err := f.svc.AddItem(ctx, a, ItemInput{Manual: &ManualInput{Section: SectionContacts, Title: "Hausarzt",
		Fields: []Field{{Key: "password", Value: "x"}}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown manual field: %v", err)
	}
	m, err := f.svc.AddItem(ctx, a, ItemInput{Manual: &ManualInput{Section: SectionContacts, Title: "Hausarzt Dr. Weiß",
		Fields: []Field{{Key: "phone", Value: "030 123456"}}}, Note: "Kennt die Vorgeschichte"})
	if err != nil || !m.Manual || m.Fields[0].Value != "030 123456" {
		t.Fatalf("manual %+v %v", m, err)
	}
	// Only a manual entry's title is editable.
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Title: ptr("x")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("register title edit: %v", err)
	}
	if err := f.svc.DeleteItem(ctx, a, m.ID); err != nil {
		t.Fatal(err)
	}
	if len(overview(t, f, b).Items) != 2 {
		t.Error("deleted manual item still there")
	}
}

func ptr[T any](v T) *T { return &v }

// The dead-man switch: armed, the marked items are private; a warning to-do first; after N days the
// items open to the spouse with a release and a to-do for them; the owner's return locks them again.
func TestDeadmanSwitch(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2026-03-01"))
	a, b := f.hh.A, f.hh.B
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Annas Girokonto", false), account(a.UserID, "a2", "Unmarkiert", false))
	if _, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:a1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveSettings(ctx, a, ptr(0)); !errors.Is(err, ErrInvalid) {
		t.Errorf("0 days: %v", err)
	}
	st, err := f.svc.SaveSettings(ctx, a, ptr(14))
	if err != nil || !st.Armed() {
		t.Fatalf("arm %+v %v", st, err)
	}
	if len(overview(t, f, b).Items) != 0 {
		t.Fatal("armed: B sees A's items")
	}
	// A new mark while armed stays private too.
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Annas Girokonto", false), account(a.UserID, "a3", "Tagesgeld", false))
	if it, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:a3"}); err != nil || it.Visibility != scope.Private {
		t.Fatalf("armed mark %+v %v", it, err)
	}

	f.clock.Advance(6 * 24 * time.Hour)
	if res, err := f.svc.Check(ctx, a); err != nil || res.Warned || res.Released {
		t.Fatalf("day 6 %+v %v", res, err)
	}
	f.clock.Advance(2 * 24 * time.Hour) // day 8: warn at 14 − 7
	res, err := f.svc.Check(ctx, a)
	if err != nil || !res.Warned {
		t.Fatalf("day 8 %+v %v", res, err)
	}
	if w := f.tasks.open(a, "emergency.deadman_warn:"); len(w) != 1 || w[0].Due == nil {
		t.Fatalf("warning %+v", w)
	}
	if res, _ := f.svc.Check(ctx, a); res.Warned {
		t.Error("warned twice")
	}
	if len(f.tasks.open(b, "")) != 0 {
		t.Error("B learnt something before the release")
	}

	f.clock.Advance(6*24*time.Hour + time.Hour) // day 14 + 1h
	res, err = f.svc.Check(ctx, a)
	if err != nil || !res.Released {
		t.Fatalf("day 14 %+v %v", res, err)
	}
	ob := overview(t, f, b)
	if len(ob.Items) != 2 || len(ob.Releases) != 1 || ob.Releases[0].Days != 14 {
		t.Fatalf("released: %v %+v", titles(ob.Items), ob.Releases)
	}
	if strings.Contains(binderText(t, f, b, WhoseAll), "Unmarkiert") {
		t.Error("unmarked item in the released binder")
	}
	ns := f.jobs.notices()
	if len(ns) != 1 || ns[0].UserID != b.UserID || ns[0].Event != noticeReleased {
		t.Fatalf("notices %+v", ns)
	}
	if err := f.svc.Notice(ctx, ns[0].Scope(), ns[0].Owner, ns[0].Event, ns[0].ReleasedAt); err != nil {
		t.Fatal(err)
	}
	if got := f.tasks.open(b, "emergency.released:"); len(got) != 1 || !strings.Contains(got[0].Title, "A") {
		t.Fatalf("B's to-do %+v", got)
	}

	// A comes back: locked again, B's to-do closes, A is told, the warning closes.
	if err := f.svc.Presence(ctx, a); err != nil {
		t.Fatal(err)
	}
	ob = overview(t, f, b)
	if len(ob.Items) != 0 || len(ob.Releases) != 0 {
		t.Fatalf("relocked: %v %+v", titles(ob.Items), ob.Releases)
	}
	ns = f.jobs.notices()
	if len(ns) != 2 || ns[1].Event != noticeRelocked || !ns[1].ReleasedAt.Equal(ns[0].ReleasedAt) {
		t.Fatalf("notices %+v", ns)
	}
	if err := f.svc.Notice(ctx, ns[1].Scope(), ns[1].Owner, ns[1].Event, ns[1].ReleasedAt); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(b, "emergency.released:")) != 0 {
		t.Error("B's to-do still open")
	}
	if len(f.tasks.open(a, "emergency.returned:")) != 1 || len(f.tasks.open(a, "emergency.deadman_warn:")) != 0 {
		t.Error("A's return to-do / warning")
	}
	// A late release notice (the owner came back first) says nothing.
	if err := f.svc.Notice(ctx, b, a.UserID, noticeReleased, ns[0].ReleasedAt.Add(time.Second)); err != nil ||
		len(f.tasks.open(b, "emergency.released:")) != 0 {
		t.Errorf("late notice %v", err)
	}

	// Switching off shares the marked items at once.
	if _, err := f.svc.SaveSettings(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	if len(overview(t, f, b).Items) != 2 {
		t.Error("switch off: B does not see A's marked items")
	}
}

// Without marked items the switch never fires (nothing to open; the spouse need not learn that the
// member was away).
func TestDeadmanNeedsItems(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2026-03-01"))
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, ptr(7)); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(30 * 24 * time.Hour)
	if res, err := f.svc.Check(ctx, f.hh.A); err != nil || res.Released || res.Warned {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.jobs.notices()) != 0 {
		t.Error("notice without items")
	}
}

func TestRefreshAndReview(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2026-01-10"))
	a := f.hh.A
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Girokonto", false), account(a.UserID, "a2", "Sparkonto", false))
	for _, k := range []string{"account:a1", "account:a2"} {
		if _, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: k}); err != nil {
			t.Fatal(err)
		}
	}
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Girokonto (neu)", false))
	// A failing source keeps the snapshots.
	f.accounts.fail = true
	if r, err := f.svc.Refresh(ctx, a, "user"); err != nil || r.Updated+r.Gone != 0 {
		t.Fatalf("failed source %+v %v", r, err)
	}
	f.accounts.fail = false
	r, err := f.svc.Refresh(ctx, a, "user")
	if err != nil || r.Updated != 1 || r.Gone != 1 {
		t.Fatalf("refresh %+v %v", r, err)
	}
	o := overview(t, f, a)
	got := map[string]bool{}
	for _, it := range o.Items {
		got[it.Title] = it.Gone
	}
	if g, ok := got["Girokonto (neu)"]; !ok || g || !got["Sparkonto"] {
		t.Fatalf("after refresh %v", got)
	}
	if o.ReviewDue == nil || !o.ReviewDue.Equal(time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("review due %v", o.ReviewDue)
	}
	f.clock.Set(at("2026-12-20"))
	if res, _ := f.svc.Check(ctx, a); res.Review {
		t.Error("review too early")
	}
	f.clock.Set(at("2026-12-28"))
	if res, err := f.svc.Check(ctx, a); err != nil || !res.Review {
		t.Fatalf("review %+v %v", res, err)
	}
	if len(f.tasks.open(a, "emergency.review:2027-01-10")) != 1 {
		t.Fatal("review to-do")
	}
	st, err := f.svc.Review(ctx, a)
	if err != nil || st.ReviewedOn == nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(a, "emergency.review:")) != 0 {
		t.Error("review to-do still open")
	}
	if o := overview(t, f, a); !o.ReviewDue.Equal(time.Date(2027, 12, 28, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("next review %v", o.ReviewDue)
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(s scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	a, b := f.hh.A, f.hh.B
	rec := do(a, "POST", "/api/emergency/items", `{"manual":{"section":"contacts","title":"Notar Schmidt",
		"fields":[{"key":"phone","value":"030 999"}]},"location":"Tresor"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"visibility":"household"`) {
		t.Fatalf("add %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "POST", "/api/emergency/items", `{"manual":{"section":"contacts","title":"Bank"},"note":"PIN: 4711"}`); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "secret_like") {
		t.Errorf("secret %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "PUT", "/api/emergency/settings", `{"deadman_days":3}`); rec.Code != http.StatusBadRequest {
		t.Errorf("3 days %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/emergency/presence", ``); rec.Code != http.StatusNoContent {
		t.Errorf("presence %d", rec.Code)
	}
	rec = do(b, "GET", "/api/emergency/binder.html?lang=de&download=true", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Notar Schmidt") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("binder %d %v", rec.Code, rec.Header())
	}
	if rec := do(b, "GET", "/api/emergency/binder.html?lang=fr", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("lang fr %d", rec.Code)
	}
	if rec := do(a, "PUT", "/api/emergency/settings", `{"deadman_days":30}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"armed":true`) {
		t.Fatalf("arm %d %s", rec.Code, rec.Body)
	}
	if rec := do(b, "GET", "/api/emergency/binder.html?lang=ru", ""); strings.Contains(rec.Body.String(), "Notar Schmidt") {
		t.Error("armed: B's binder shows A's item")
	}
	if rec := do(b, "GET", "/api/emergency/overview", ""); rec.Code != http.StatusOK ||
		strings.Contains(rec.Body.String(), "Notar") || strings.Contains(rec.Body.String(), `"deadman_days":30`) {
		t.Errorf("B overview %s", rec.Body)
	}
	if rec := do(a, "GET", "/api/emergency/candidates", ""); rec.Code != http.StatusOK {
		t.Errorf("candidates %d", rec.Code)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}
	}
	t.Run("items", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO emergency_items (owner_id, household_id, visibility, source_key, section, title)
				VALUES ($1, $2, $3, $4, 'accounts', 'x') RETURNING id`, s.UserID, s.HouseholdID, string(v),
				"account:"+uuid.NewString()).Scan(&id)
			return id, err
		}, read("emergency_items"))
	})
	t.Run("settings", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO emergency_settings (owner_id, household_id, visibility)
				VALUES ($1, $2, $3) RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}, read("emergency_settings"), dbtest.PrivateOnly())
	})
	// Mail can never be stored, not even by a direct insert.
	h := d.SeedHousehold(t)
	err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO emergency_items (owner_id, household_id, source_key, section, title)
			VALUES ($1, $2, 'email:1', 'other', 'x')`, h.A.UserID, h.A.HouseholdID)
		return err
	})
	if err == nil {
		t.Error("a mail source key was stored")
	}
}

// Strict opt-in across members: B marks A's household row; once A makes it private again (or deletes
// it), B's item is deleted on the next refresh instead of keeping A's last-shared fields as "gone".
// B's own deleted source keeps its snapshot.
func TestForeignSourceLeavesWithSharing(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	joint := account(a.UserID, "h1", "Annas Mietkonto", true)
	f.accounts.set(b.UserID, joint, account(b.UserID, "b1", "Boris Konto", false))
	f.accounts.set(a.UserID, joint)
	jt, err := f.svc.AddItem(ctx, b, ItemInput{SourceKey: "account:h1", Location: "Flur"})
	if err != nil || !jt.Foreign {
		t.Fatalf("foreign mark %+v %v", jt, err)
	}
	own, err := f.svc.AddItem(ctx, b, ItemInput{SourceKey: "account:b1"})
	if err != nil || own.Foreign {
		t.Fatalf("own mark %+v %v", own, err)
	}
	// A turns the row private: B no longer sees it; B's own account is closed too.
	f.accounts.set(b.UserID)
	r, err := f.svc.Refresh(ctx, b, "system")
	if err != nil || r.Gone != 2 {
		t.Fatalf("refresh %+v %v", r, err)
	}
	items := overview(t, f, b).Items
	if len(items) != 1 || items[0].Title != "Boris Konto" || !items[0].Gone {
		t.Fatalf("B's items after unsharing %+v", items)
	}
	for _, s := range []scope.Scope{a, b} {
		if html := binderText(t, f, s, WhoseAll); strings.Contains(html, "Annas Mietkonto") {
			t.Errorf("unshared row still in a binder (%v)", s.UserID)
		}
	}
}
