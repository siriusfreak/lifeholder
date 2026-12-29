package reports

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeBookings answers what RLS would: the caller's own bookings and the shared ones.
type fakeBookings struct {
	books   []finport.Outflow
	filters []finport.OutflowFilter
}

func (f *fakeBookings) Outflows(_ context.Context, s scope.Scope, flt finport.OutflowFilter) ([]finport.Outflow, error) {
	f.filters = append(f.filters, flt)
	var out []finport.Outflow
	for _, b := range f.books {
		if !b.Shared && b.OwnerID != s.UserID {
			continue
		}
		if flt.IDs != nil && flt.From.IsZero() {
			for _, id := range flt.IDs {
				if id == b.ID {
					out = append(out, b)
				}
			}
			continue
		}
		if b.BookingDate.Before(flt.From) || b.BookingDate.After(flt.To) || (flt.OwnOnly && b.OwnerID != s.UserID) {
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

type fakeTasks struct {
	mu      sync.Mutex
	created []tasksport.NewTask
	keys    map[string]bool
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys == nil {
		f.keys = map[string]bool{}
	}
	if f.keys[t.DedupeKey] {
		return uuid.New(), false, nil
	}
	f.keys[t.DedupeKey] = true
	f.created = append(f.created, t)
	return uuid.New(), true, nil
}

func TestReportPrefsIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO report_prefs (owner_id, household_id, visibility, monthly_task)
			VALUES ($1, $2, $3, false) RETURNING id`, s.UserID, s.HouseholdID, v).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM report_prefs WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	}, dbtest.PrivateOnly())
}

// The to-do opens in the first week of a month for last month (and in January for the year), once,
// in the owner's locale, not when switched off or when there is nothing to review.
func TestOpenReviewTasks(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	A, B := hh.A, hh.B
	books := &fakeBookings{books: []finport.Outflow{
		bk(A.UserID, false, "2026-12-03", "2000.00", "income.salary"),
		bk(A.UserID, false, "2026-12-04", "-80.00", "dining"),
	}}
	tasks := &fakeTasks{}
	clk := clock.NewFake(time.Date(2027, 1, 2, 8, 15, 0, 0, time.UTC))
	svc := NewService(d, Sources{Bookings: books}, tasks, clk, time.UTC, discard)

	run, err := svc.OpenReviewTasks(ctx, A)
	if err != nil || len(run.Created) != 2 || run.Created[0] != "reports.review:2026-12" || run.Created[1] != "reports.review:2026" {
		t.Fatalf("A's run %+v %v", run, err)
	}
	m, y := tasks.created[0], tasks.created[1]
	if m.Title != "Обзор месяца: декабрь 2026" || m.Visibility != scope.Private || m.Due == nil ||
		!m.Due.Equal(day("2027-01-07")) || !strings.Contains(m.Notes, "/review?period=2026-12") {
		t.Fatalf("month to-do %+v", m)
	}
	if y.Title != "Обзор 2026 года" || y.Due == nil || !y.Due.Equal(day("2027-01-31")) {
		t.Fatalf("year to-do %+v", y)
	}
	for _, x := range tasks.created {
		if strings.ContainsAny(x.Title+x.Notes, "0123456789") && strings.Contains(x.Notes, "80") {
			t.Fatalf("an amount in the to-do: %+v", x)
		}
	}
	// Again: nothing new.
	if run, err := svc.OpenReviewTasks(ctx, A); err != nil || len(run.Created) != 0 {
		t.Fatalf("second run %+v %v", run, err)
	}
	// B sees none of A's private bookings: nothing to review, no to-do.
	if run, err := svc.OpenReviewTasks(ctx, B); err != nil || len(run.Created) != 0 {
		t.Fatalf("B's run %+v %v", run, err)
	}
	// Switched off.
	tasks.keys, tasks.created = nil, nil
	if _, err := svc.SetPrefs(ctx, A, Prefs{MonthlyTask: false}); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.Prefs(ctx, A); err != nil || p.MonthlyTask {
		t.Fatalf("prefs %+v %v", p, err)
	}
	if p, err := svc.Prefs(ctx, B); err != nil || !p.MonthlyTask {
		t.Fatalf("B's prefs follow A's: %+v %v", p, err)
	}
	if run, err := svc.OpenReviewTasks(ctx, A); err != nil || len(run.Created) != 0 {
		t.Fatalf("switched off %+v %v", run, err)
	}
	// After the first week nothing opens.
	if _, err := svc.SetPrefs(ctx, A, Prefs{MonthlyTask: true}); err != nil {
		t.Fatal(err)
	}
	clk.Set(time.Date(2027, 1, 9, 8, 15, 0, 0, time.UTC))
	if run, err := svc.OpenReviewTasks(ctx, A); err != nil || len(run.Created) != 0 {
		t.Fatalf("late %+v %v", run, err)
	}
	// English.
	d.MustExec(t, A, `UPDATE users SET locale = 'en' WHERE id = $1`, A.UserID)
	clk.Set(time.Date(2027, 2, 1, 8, 15, 0, 0, time.UTC))
	books.books = append(books.books, bk(A.UserID, false, "2027-01-10", "-5.00", "dining"))
	if run, err := svc.OpenReviewTasks(ctx, A); err != nil || len(run.Created) != 1 || tasks.created[0].Title != "Month in review: January 2027" {
		t.Fatalf("en %+v %v %+v", run, err, tasks.created)
	}
}

// Review reads the window and the purchases refunds net against; a future period is refused.
func TestServiceReview(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	A := hh.A
	purchase := bk(A.UserID, false, "2024-12-01", "-60.00", "shopping")
	refund := bk(A.UserID, false, "2026-10-02", "60.00", "income.refunds")
	refund.StoryNet, refund.StoryAnchor = finport.StoryNetPurchase, purchase.ID
	books := &fakeBookings{books: []finport.Outflow{purchase, refund, bk(A.UserID, false, "2026-10-01", "100.00", "income.salary")}}
	svc := NewService(d, Sources{Bookings: books}, nil, clock.NewFake(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)), time.UTC, discard)
	r, err := svc.Review(ctx, A, ListMine, MonthPeriod(2026, 10))
	if err != nil || r.Totals.Income.StringFixed(2) != "100.00" || len(r.Spending) != 1 || r.Spending[0].Amount.StringFixed(2) != "-60.00" {
		t.Fatalf("review %+v %v", r, err)
	}
	if len(books.filters) != 2 || !books.filters[0].OwnOnly || !books.filters[0].WithInflows ||
		!books.filters[0].From.Equal(day("2025-10-01")) || len(books.filters[1].IDs) != 1 {
		t.Fatalf("reads %+v", books.filters)
	}
	if _, err := svc.Review(ctx, A, ListAll, MonthPeriod(2026, 12)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("future period: %v", err)
	}
	if _, err := svc.Review(ctx, A, "nobody", MonthPeriod(2026, 10)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad scope: %v", err)
	}
}

func TestHTTP(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	books := &fakeBookings{books: []finport.Outflow{
		bk(hh.A.UserID, true, "2026-10-01", "1000.00", "income.salary"),
		bk(hh.A.UserID, true, "2026-10-02", "-250.00", "groceries"),
	}}
	svc := NewService(d, Sources{Bookings: books}, nil, clock.NewFake(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)), time.UTC, discard)
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(svc), discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), hh.B))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodGet, "/api/reports/review?period=2026-10&scope=household", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	var r struct {
		Kind   string `json:"kind"`
		Totals struct {
			Income string   `json:"income"`
			Saved  string   `json:"saved"`
			Rate   *float64 `json:"rate"`
		} `json:"totals"`
		Sankey struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"sankey"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || r.Kind != "month" || r.Totals.Income != "1000.00" ||
		r.Totals.Saved != "750.00" || r.Totals.Rate == nil || *r.Totals.Rate != 75 || len(r.Sankey.Nodes) != 4 {
		t.Fatalf("review %s %v", rec.Body, err)
	}
	if rec := do(http.MethodGet, "/api/reports/review?period=2026-13", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad period %d", rec.Code)
	}
	if rec := do(http.MethodPut, "/api/reports/prefs", `{"monthly_task":false}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"monthly_task":false`) {
		t.Fatalf("put prefs %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodGet, "/api/reports/prefs", ""); !strings.Contains(rec.Body.String(), `"monthly_task":false`) {
		t.Fatalf("get prefs %s", rec.Body)
	}
}
