package tasks

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestHTTPRecurringFields(t *testing.T) {
	partner := uuid.New()
	uc := &fakeUseCases{task: Task{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Household, Title: "Bad putzen",
		Status: StatusOpen, Due: day("2026-12-01"), Origin: OriginUser, Recurrence: RecurCustom, RecurEvery: 2,
		RecurUnit: UnitWeek, RecurFrom: FromCompletion, AssigneeID: partner, Rotation: RotationRoundRobin}}
	h := newHTTP(uc, me)

	rec := do(t, h, "POST", "/api/tasks", `{"title":"Bad putzen","due":"2026-12-01","visibility":"household",
		"recur_every":2,"recur_unit":"week","recur_from":"completion","assignee":"partner","rotation":"alternate"}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	in := uc.in
	if in.RecurEvery != 2 || in.RecurUnit != UnitWeek || in.RecurFrom != FromCompletion || in.Assign != AssignMember ||
		in.Rotation != RotationRoundRobin {
		t.Errorf("in = %+v", in)
	}
	body := rec.Body.String()
	for _, want := range []string{`"recurrence":"custom"`, `"recur_every":2`, `"recur_unit":"week"`, `"recur_from":"completion"`,
		`"assignee":"partner"`, `"rotation":"alternate"`} {
		if !strings.Contains(body, want) {
			t.Errorf("response lacks %s: %s", want, body)
		}
	}

	// The old body still works and reads the presets as before.
	uc.task = Task{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Title: "Miete", Status: StatusOpen,
		Due: day("2026-12-01"), Origin: OriginUser, Recurrence: RecurMonthly}
	rec = do(t, h, "POST", "/api/tasks", `{"title":"Miete","due":"2026-12-01","recurrence":"monthly"}`)
	if rec.Code != 201 || uc.in.Recurrence != RecurMonthly || uc.in.RecurEvery != 0 || uc.in.Assign != "" {
		t.Fatalf("legacy create: %d %+v", rec.Code, uc.in)
	}
	if b := rec.Body.String(); !strings.Contains(b, `"recurrence":"monthly"`) || !strings.Contains(b, `"recur_from":"due"`) ||
		!strings.Contains(b, `"rotation":"none"`) || strings.Contains(b, `"assignee"`) {
		t.Errorf("legacy response: %s", b)
	}

	rec = do(t, h, "PATCH", "/api/tasks/"+uc.task.ID.String(), `{"skip":true}`)
	if rec.Code != 200 || !uc.patch.Skip {
		t.Fatalf("skip: %d %+v", rec.Code, uc.patch)
	}
	rec = do(t, h, "PATCH", "/api/tasks/"+uc.task.ID.String(), `{"swap":true,"recur_every":10,"recur_unit":"day","assignee":"none"}`)
	if rec.Code != 200 || !uc.patch.Swap || *uc.patch.RecurEvery != 10 || *uc.patch.RecurUnit != UnitDay ||
		*uc.patch.Assign != AssignNone {
		t.Fatalf("patch: %d %+v", rec.Code, uc.patch)
	}
}

func TestHTTPActivityAndTemplates(t *testing.T) {
	partner := uuid.New()
	done := time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC)
	cert := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	uc := &fakeUseCases{
		act: MonthActivity{Month: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			Members: []MemberActivity{{UserID: me.UserID, Name: "A", Done: 1}, {UserID: partner, Name: "B", Assigned: 2}},
			Items:   []DoneItem{{TaskID: uuid.New(), Title: "Müll", CompletedAt: done, By: me.UserID, Recurring: true}}},
		tpls: []TemplateState{{Template: mustTemplate(t, TplElsterCert), Enabled: true, EnabledByMe: true, CertExpiresOn: &cert},
			{Template: mustTemplate(t, TplDescaling)},
			{Template: mustTemplate(t, TplRundfunkCheck), Enabled: true, Rundfunk: &RundfunkFinding{Since: done, Debits: 2,
				Accounts: 2, Numbers: []string{"123456789"}, Double: true}}},
	}
	h := newHTTP(uc, me)
	rec := do(t, h, "GET", "/api/tasks/activity?month=2026-11", "")
	if rec.Code != 200 || uc.month.Month() != time.November || uc.month.Year() != 2026 {
		t.Fatalf("activity: %d %s %v", rec.Code, rec.Body, uc.month)
	}
	b := rec.Body.String()
	for _, want := range []string{`"month":"2026-11"`, `"is_me":true`, `"assigned":2`, `"by_me":true`, `"recurring":true`} {
		if !strings.Contains(b, want) {
			t.Errorf("activity lacks %s: %s", want, b)
		}
	}
	if rec := do(t, h, "GET", "/api/tasks/activity?month=2026-13", ""); rec.Code != 400 {
		t.Errorf("bad month: %d", rec.Code)
	}

	rec = do(t, h, "GET", "/api/tasks/templates", "")
	b = rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("templates: %d %s", rec.Code, b)
	}
	for _, want := range []string{`"key":"elster_cert"`, `"cert_expires_on":"2027-03-01"`, `"needs_cert_date":true`,
		`"key":"descaling"`, `"recurrence":"quarterly"`, `"recur_from":"completion"`, `"double":true`, `"numbers":["123456789"]`} {
		if !strings.Contains(b, want) {
			t.Errorf("templates lack %s: %s", want, b)
		}
	}
	rec = do(t, h, "PUT", "/api/tasks/templates/elster_cert", `{"enabled":true,"cert_expires_on":"2027-03-01"}`)
	if rec.Code != 200 || uc.tplKey != TplElsterCert || !uc.tplCh.Enabled || uc.tplCh.CertExpiresOn == nil ||
		!uc.tplCh.CertExpiresOn.Equal(cert) {
		t.Fatalf("set: %d %s %+v", rec.Code, rec.Body, uc.tplCh)
	}
	uc.err = ErrNotFound
	if rec := do(t, h, "PUT", "/api/tasks/templates/nope", `{"enabled":true}`); rec.Code != 404 {
		t.Errorf("unknown template: %d", rec.Code)
	}
}

func mustTemplate(t *testing.T, key string) Template {
	t.Helper()
	tpl, ok := TemplateByKey(key)
	if !ok {
		t.Fatalf("no template %s", key)
	}
	return tpl
}
