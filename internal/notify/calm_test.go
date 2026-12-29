package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
)

func TestTaskTopic(t *testing.T) {
	for _, tc := range []struct{ dedupe, source, origin, want string }{
		{"finance.debit_alert:4f1c2d3e-0000-4000-8000-000000000001", "transaction", "module", "task.finance.debit_alert"},
		{"tax.deadline:2025:return", "", "module", "task.tax.deadline"},
		{"utilities.readings:2026-11", "utility_contract", "module", "task.utilities.readings"},
		{"follow.doc.0a1b2c3d4e5f.tax", "document", "module", "task.follow.doc.tax"},
		{"transaction:4f1c2d3e-0000-4000-8000-000000000001", "transaction", "module", "task.transaction"},
		{"", "subscription", "module", "task.subscription"},
		{"", "", "user", "task.user"},
		{"", "", "action", "task.action"},
		{"", "", "", "task"},
		{"Weird-Key With Spaces:1", "", "module", "task"},
		{"emergency.returned:20261122T101010", "", "module", "task.emergency.returned"},
	} {
		got := TaskTopic(tc.dedupe, tc.source, tc.origin)
		if got != tc.want || !ValidTopic(got) {
			t.Errorf("TaskTopic(%q, %q, %q) = %q, want %q", tc.dedupe, tc.source, tc.origin, got, tc.want)
		}
	}
	if got := TaskTopic(strings.Repeat("abcdefghij.", 12), "", ""); len(got) > 80 || !ValidTopic(got) {
		t.Errorf("long topic %q", got)
	}
}

func TestCauseKeysAndEventTopic(t *testing.T) {
	root, sub := uuid.New(), uuid.New()
	ev := events.Event{ID: uuid.New(), Kind: "subscription.price_changed", SubjectKind: "subscription", SubjectID: sub, CorrelationID: root}
	keys := causeKeys(ev, Subject{})
	if len(keys) != 2 || keys[0] != "corr:"+root.String() || keys[1] != "src:subscription:"+sub.String() {
		t.Errorf("keys %v", keys)
	}
	if eventTopic(ev, Subject{}) != "subscription.price_changed" {
		t.Error("event topic")
	}
	task := events.Event{ID: uuid.New(), Kind: "task.created", SubjectKind: "task", SubjectID: uuid.New()}
	if keys := causeKeys(task, Subject{}); len(keys) != 1 || keys[0] != "corr:"+task.ID.String() {
		t.Errorf("task keys %v", keys)
	}
	if keys := causeKeys(task, Subject{SourceKind: "subscription", SourceID: sub}); len(keys) != 2 || keys[1] != "src:subscription:"+sub.String() {
		t.Errorf("task source keys %v", keys)
	}
	if eventTopic(task, Subject{Topic: "task.x"}) != "task.x" || eventTopic(task, Subject{Topic: "Bad Topic"}) != "task" {
		t.Error("task topic")
	}
	if DeadlineCause("", sub) != "" || DeadlineCause("subscription", uuid.Nil) != "" || DeadlineCause("subscription", sub) != "src:subscription:"+sub.String() {
		t.Error("deadline cause")
	}
}

func TestDigestFoldsOneCauseIntoOneLine(t *testing.T) {
	d := func(days int, label, cause string) Deadline {
		x := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
		return Deadline{Key: label, Label: label, Due: &x, Category: "other", Kind: "task", CauseKey: cause}
	}
	week := []Deadline{d(1, "Lastschrift prüfen", "src:transaction:1"), d(2, "Rundfunk", ""),
		d(3, "Mahnung beantworten", "src:transaction:1"), d(4, "Erstattung anfordern", "src:transaction:1")}
	title, body := digestText("ru", week, nil, false)
	if title != "Неделя: сроков 4, просрочено 0" {
		t.Errorf("title %q", title)
	}
	if body != "• 24.11 Lastschrift prüfen (+2)\n• 25.11 Rundfunk" {
		t.Errorf("body %q", body)
	}
}
