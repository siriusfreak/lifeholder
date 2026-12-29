package cases

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Regression: the Einspruch step used Go's AddDate (31 Jan + 1 month = 3 March) and counted from
// the case's opening day. It now uses the region's deadline rules on the Bescheid's date.
func TestStepDeadlinesMonthEnds(t *testing.T) {
	if got := einspruchEnd(deBE.Rules, *dayp("2025-01-27")).Format(time.DateOnly); got != "2025-02-28" {
		t.Errorf("einspruch = %s, want 2025-02-28", got)
	}
	want, _ := deBE.Rules.Appeal(de.Einspruch, *dayp("2026-06-01"), region.ChannelPost)
	if got := einspruchEnd(deBE.Rules, *dayp("2026-06-01")); !got.Equal(want.Due) {
		t.Errorf("einspruch = %v, want %v", got, want.Due)
	}
	if got := months(6)(deBE.Rules, *dayp("2025-08-31")).Format(time.DateOnly); got != "2026-02-28" {
		t.Errorf("six months = %s, want 2026-02-28", got)
	}
	// Without a Bescheid the step has no due day (never the opening day + 1 month).
	st := steps(deBE.Rules, KindTax, *dayp("2026-11-21"), nil, "ru")
	if len(st) != 1 || st[0].Due != nil || !strings.Contains(st[0].Notes, "Bescheid") {
		t.Errorf("no bescheid = %+v", st)
	}
	st = steps(deBE.Rules, KindTax, *dayp("2026-11-21"), dayp("2025-01-27"), "en")
	if st[0].Due == nil || st[0].Due.Format(time.DateOnly) != "2025-02-28" {
		t.Errorf("with bescheid = %+v", st)
	}
	items := []Item{
		{Kind: ItemDocument, Title: "Einkommensteuerbescheid 2024", OccurredOn: dayp("2025-01-27")},
		{Kind: ItemDocument, Title: "Gutachten", OccurredOn: dayp("2025-03-01")},
		{Kind: ItemDocument, Title: "Änderungsbescheid", OccurredOn: dayp("2025-04-01"), Unavailable: true},
		{Kind: ItemNote, Title: "Bescheid", OccurredOn: dayp("2025-05-01")},
	}
	if got := latestBescheid(items); got == nil || got.Format(time.DateOnly) != "2025-01-27" {
		t.Errorf("latest bescheid = %v", got)
	}
}

func TestTaxStepsFromCaseBescheid(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a := f.hh.A
	kind := KindTax
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Steuer 2024"), Kind: &kind})
	if err != nil {
		t.Fatal(err)
	}
	st, err := f.svc.Steps(ctx, a, c.ID)
	if err != nil || len(st) != 1 || st[0].Due != nil {
		t.Fatalf("steps without bescheid = %+v %v", st, err)
	}
	doc := f.refs.put(ItemDocument, a.UserID, scope.Private, "Einkommensteuerbescheid 2024")
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: ItemDocument, SubjectID: &doc, OccurredOn: dayp("2025-01-27")}); err != nil {
		t.Fatal(err)
	}
	st, err = f.svc.Steps(ctx, a, c.ID)
	if err != nil || st[0].Due == nil || st[0].Due.Format(time.DateOnly) != "2025-02-28" {
		t.Errorf("steps with bescheid = %+v %v", st, err)
	}
}

// Regression: the to-do key was cut at byte 200 and split a Cyrillic letter (Postgres 22021).
func TestTaskKeyValidUTF8(t *testing.T) {
	id := uuid.New()
	for _, title := range []string{"a" + strings.Repeat("Ж", 120), strings.Repeat("Ж", 300), "kurz"} {
		k := taskKey(id, title)
		if !utf8.ValidString(k) || len(k) > 200 || !strings.HasPrefix(k, "case."+id.String()+".") {
			t.Errorf("key %q (len %d)", k, len(k))
		}
	}
}

func TestAddTaskLongCyrillicTitle(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	c, err := f.svc.Create(ctx, f.hh.A, Input{Title: strp("Дело")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddTask(ctx, f.hh.A, c.ID, NewTask{Title: "a" + strings.Repeat("Ж", 120)}); err != nil {
		t.Fatal(err)
	}
	if k := f.tasks.got[0].DedupeKey; !utf8.ValidString(k) {
		t.Errorf("dedupe key not UTF-8: %q", k)
	}
}

// Regression: the list counted case_items directly, so the spouse saw an entry (and its date) for a
// record the owner had since made private, while the case view hid it.
func TestListCountsOnlyVisibleItems(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	hh := scope.Household
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Kfz-Unfall 2026"), Visibility: &hh})
	if err != nil {
		t.Fatal(err)
	}
	task := f.refs.put(ItemTask, a.UserID, scope.Household, "Gutachter anrufen")
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: ItemTask, SubjectID: &task, OccurredOn: dayp("2027-05-01")}); err != nil {
		t.Fatal(err)
	}
	f.refs.set(ItemTask, task, scope.Private)
	d, err := f.svc.Get(ctx, b, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.List(ctx, b, "")
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v %v", list, err)
	}
	if list[0].Items != len(d.Items) || list[0].Items != 0 {
		t.Errorf("spouse list items = %d, view items = %d", list[0].Items, len(d.Items))
	}
	if list[0].LastActivity.Year() == 2027 {
		t.Errorf("spouse sees the hidden entry's date: %v", list[0].LastActivity)
	}
	own, err := f.svc.List(ctx, a, "")
	if err != nil || len(own) != 1 || own[0].Items != 1 || own[0].LastActivity.Year() != 2027 {
		t.Errorf("owner list = %+v %v", own, err)
	}
}
