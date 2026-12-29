package tasks

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestHTTPDeadlinesAndPatch(t *testing.T) {
	task := Task{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Title: "Einspruch", Status: StatusOpen,
		Due: day("2026-12-23"), SourceKind: "document", SourceID: uuid.New(), Origin: OriginModule, Priority: PriorityHigh,
		Recurrence: RecurNone, SnoozedUntil: day("2026-11-25")}
	other := uuid.New()
	uc := &fakeUseCases{task: task, items: []DeadlineItem{
		{Key: "task:" + task.ID.String(), Category: CatDocument, Kind: "task", Label: task.Title, Due: task.Due, Task: &task},
		{Key: "tax:voluntary:2022:2026-12-31", Category: CatTax, Kind: "voluntary", Due: day("2026-12-31"), Year: 2022,
			Upcoming: &Upcoming{Category: CatTax, Kind: "voluntary", OwnerID: other, Visibility: scope.Household}},
	}}
	h := newHTTP(uc, me)
	rec := do(t, h, "GET", "/api/tasks/deadlines?horizon_days=90", "")
	body := rec.Body.String()
	if rec.Code != 200 || uc.hz != 90 || !strings.Contains(body, `"today":"2026-11-20"`) ||
		!strings.Contains(body, `"category":"document"`) || !strings.Contains(body, `"priority":"high"`) ||
		!strings.Contains(body, `"snoozed_until":"2026-11-25"`) || !strings.Contains(body, `"recurrence":"none"`) ||
		!strings.Contains(body, `"year":2022`) || !strings.Contains(body, `"is_mine":false`) {
		t.Fatalf("deadlines %d: %s", rec.Code, body)
	}
	if rec := do(t, h, "GET", "/api/tasks/deadlines?horizon_days=0", ""); rec.Code != 400 {
		t.Errorf("horizon 0: %d", rec.Code)
	}
	rec = do(t, h, "PATCH", "/api/tasks/"+task.ID.String(), `{"snoozed_until":"2026-12-01","priority":"high","recurrence":"none"}`)
	if rec.Code != 200 || uc.patch.SnoozedUntil == nil || *uc.patch.Priority != PriorityHigh || *uc.patch.Recurrence != RecurNone {
		t.Errorf("patch %d %+v", rec.Code, uc.patch)
	}
	rec = do(t, h, "PATCH", "/api/tasks/"+task.ID.String(), `{"clear_snooze":true,"recurrence":"yearly"}`)
	if rec.Code != 200 || !uc.patch.ClearSnooze || *uc.patch.Recurrence != RecurYearly {
		t.Errorf("patch %d %+v", rec.Code, uc.patch)
	}
	bad := Priority("urgent")
	if err := (Patch{Priority: &bad}).validate(); err == nil {
		t.Error("bad priority accepted")
	}
}
