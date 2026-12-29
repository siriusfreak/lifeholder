package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestDeadlinesShiftOffHolidays(t *testing.T) {
	// 31.12.2028 is a Sunday and 01.01.2029 a holiday: the 2024 voluntary horizon ends 02.01.2029.
	for _, d := range Deadlines(2024) {
		if d.Kind == DeadlineVoluntary && date(d.Due) != "2029-01-02" {
			t.Errorf("2024 voluntary = %s", date(d.Due))
		}
	}
	// VZ 2022 → 31.12.2026 (Thursday): the urgent one.
	for _, d := range Deadlines(2022) {
		if d.Kind == DeadlineVoluntary && date(d.Due) != "2026-12-31" {
			t.Errorf("2022 voluntary = %s", date(d.Due))
		}
	}
	want := map[DeadlineKind]string{DeadlineLStErm: "2026-11-30", DeadlinePrepayQ1: "2026-03-10", DeadlinePrepayQ2: "2026-06-10",
		DeadlinePrepayQ3: "2026-09-10", DeadlinePrepayQ4: "2026-12-10", DeadlineBasisrente: "2026-12-31"}
	for _, d := range MoreDeadlines(2026) {
		if date(d.Due) != want[d.Kind] || d.Source.URL == "" {
			t.Errorf("2026 %s = %s, want %s", d.Kind, date(d.Due), want[d.Kind])
		}
	}
	// 10.06.2029 is a Sunday; 30.11.2025 a Sunday.
	for _, d := range slices.Concat(MoreDeadlines(2029), MoreDeadlines(2025)) {
		if (d.Kind == DeadlinePrepayQ2 && d.Due.Year() == 2029 && date(d.Due) != "2029-06-11") ||
			(d.Kind == DeadlineLStErm && d.Due.Year() == 2025 && date(d.Due) != "2025-12-01") {
			t.Errorf("%s = %s not moved off the weekend", d.Kind, date(d.Due))
		}
	}
}

// docSource is a DocumentSource with Vorauszahlungsbescheide (PrepaymentSource), visible like RLS.
type docSource struct{ notices []PrepaymentNotice }

func (docSource) TaxDocuments(context.Context, scope.Scope, int) ([]TaxDocument, error) {
	return nil, nil
}

func (d docSource) PrepaymentNotices(_ context.Context, s scope.Scope) ([]PrepaymentNotice, error) {
	return d.notices, nil
}

type announcement struct {
	Kind string `json:"deadline_kind"`
	Due  string `json:"due"`
	Year int    `json:"year"`
	vis  string
}

func announcements(t *testing.T, f *fixture, s scope.Scope) []announcement {
	t.Helper()
	var out []announcement
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT visibility, payload::text FROM events WHERE kind = $1 ORDER BY id`, KindDeadlineUpcoming)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (announcement, error) {
			var a announcement
			var raw string
			if err := r.Scan(&a.vis, &raw); err != nil {
				return a, err
			}
			return a, json.Unmarshal([]byte(raw), &a)
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func find(as []announcement, kind string, year int) *announcement {
	for i := range as {
		if as[i].Kind == kind && as[i].Year == year {
			return &as[i]
		}
	}
	return nil
}

func TestAnnounceVoluntaryLStErmAndPrepayments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	src := &docSource{notices: []PrepaymentNotice{
		{DocumentID: uuid.New(), Visibility: scope.Household, Years: []int{2026, 2027}},
	}}
	f.svc = withModules(NewService(f.db, f.pub, Sources{Wages: f.src, Capital: f.src, Documents: src}, f.clock, discard))

	// 20.11.2026: VZ 2022's voluntary return (31.12.2026), §39a (30.11.2026) and the December prepayment (10.12.2026).
	for range 2 {
		for _, y := range []int{2026, 2025} {
			if _, err := f.svc.Evaluate(ctx, a, y, "system"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := f.svc.Evaluate(ctx, b, 2026, "system"); err != nil {
		t.Fatal(err)
	}
	got := announcements(t, f, b)
	vol := find(got, string(DeadlineVoluntary), 2022)
	if vol == nil || vol.Due != "2026-12-31" || vol.vis != "household" {
		t.Errorf("voluntary 2022 = %+v in %+v", vol, got)
	}
	if lst := find(got, string(DeadlineLStErm), 2026); lst == nil || lst.Due != "2026-11-30" {
		t.Errorf("§39a = %+v", lst)
	}
	if vz := find(got, string(DeadlinePrepayQ4), 2026); vz == nil || vz.Due != "2026-12-10" {
		t.Errorf("prepayment = %+v", vz)
	}
	if find(got, string(DeadlineLStErm), 2025) != nil || find(got, string(DeadlinePrepayQ1), 2026) != nil {
		t.Errorf("past or other-year deadlines announced: %+v", got)
	}
	// Idempotent: each once, though two years and both members evaluated twice.
	seen := map[string]int{}
	for _, x := range got {
		seen[fmt.Sprint(x.Kind, x.Year)]++
	}
	for k, n := range seen {
		if n != 1 {
			t.Errorf("%s announced %d times", k, n)
		}
	}
}

func TestPrivatePrepaymentNoticeNotAnnounced(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	src := &docSource{notices: []PrepaymentNotice{{DocumentID: uuid.New(), Visibility: scope.Private, Years: []int{2026}}}}
	f.svc = withModules(NewService(f.db, f.pub, Sources{Wages: f.src, Capital: f.src, Documents: src}, f.clock, discard))
	if _, err := f.svc.Evaluate(ctx, f.hh.A, 2026, "system"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scope.Scope{f.hh.A, f.hh.B} {
		for _, x := range announcements(t, f, s) {
			if isPrepayment(DeadlineKind(x.Kind)) {
				t.Errorf("private notice announced to the household: %+v", x)
			}
		}
	}
	years, err := f.svc.ListYears(ctx, f.hh.B)
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range years {
		if slices.ContainsFunc(y.Announced, func(k string) bool { return isPrepayment(DeadlineKind(k)) }) {
			t.Errorf("year %d lists a prepayment: %v", y.Year, y.Announced)
		}
	}
}
