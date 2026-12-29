package tasks

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestPlanSteuerbescheid(t *testing.T) {
	today := *day("2026-11-20")
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, Source: "upload", DocType: "tax_notice",
		Title: "Bescheid für 2025 über Einkommensteuer", Issuer: "Finanzamt Berlin-Mitte", Date: day("2026-11-19"),
		Text: "Rechtsbehelfsbelehrung: Der Bescheid kann mit dem Einspruch angefochten werden.", CreatedAt: t0}
	got := planDocument(d, today, "ru", defaultLaw)
	if len(got) != 1 || !strings.HasPrefix(got[0].Key, keyDocAppeal) {
		t.Fatalf("plan = %+v", got)
	}
	// Posted Thu 19.11.2026 → Bekanntgabe Mon 23.11. → Einspruch until 23.12.2026.
	if got[0].Due.Format(time.DateOnly) != "2026-12-23" || !strings.Contains(got[0].Title, "Einspruch до 23.12.2026") ||
		!strings.Contains(got[0].Notes, "23.11.2026") || got[0].Priority != PriorityNormal {
		t.Errorf("appeal = %+v", got[0])
	}
	// A week before the end it is escalated; after the end nothing is planned.
	if p := planDocument(d, *day("2026-12-18"), "en", defaultLaw); len(p) != 1 || p[0].Priority != PriorityHigh || !strings.Contains(p[0].Title, "Einspruch by 23.12.2026") {
		t.Errorf("late plan = %+v", p)
	}
	if p := planDocument(d, *day("2026-12-24"), "en", defaultLaw); len(p) != 0 {
		t.Errorf("after the period: %+v", p)
	}
}

func TestPlanWiderspruchHolidayShift(t *testing.T) {
	// Rundfunkbeitrag-like Bescheid posted Tue 22.12.2026: +4 = Sat 26.12. (holiday, weekend) → Mon 28.12.;
	// + 1 month = Thu 28.01.2027.
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, DocType: "other", Title: "Festsetzungsbescheid",
		Date: day("2026-12-22"), Text: "Gegen diesen Bescheid kann innerhalb eines Monats Widerspruch erhoben werden."}
	got := planDocument(d, *day("2026-12-23"), "en", defaultLaw)
	if len(got) != 1 || got[0].Due.Format(time.DateOnly) != "2027-01-28" || !strings.Contains(got[0].Title, "Widerspruch") ||
		!strings.Contains(got[0].Notes, "28.12.2026") {
		t.Fatalf("plan = %+v", got)
	}
}

func TestPlanDeadlineActionRecurrence(t *testing.T) {
	today := *day("2026-11-20")
	base := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Source: "drive", DocType: "insurance",
		Title: "Kfz-Versicherung", Date: day("2026-11-01"), CreatedAt: t0}

	d := base
	d.Deadline, d.ActionRequired = day("2026-12-31"), "Nachweis jährlich bis 31.12. einreichen"
	got := planDocument(d, today, "ru", defaultLaw)
	if len(got) != 1 || got[0].Key != keyDocDeadline+d.ID.String() || got[0].Title != d.ActionRequired ||
		got[0].Recurrence != RecurYearly || got[0].Due.Format(time.DateOnly) != "2026-12-31" {
		t.Errorf("deadline = %+v", got)
	}

	d = base
	d.Deadline, d.ActionRequired = day("2026-09-01"), "Zahlen" // 80 days overdue: dropped
	if p := planDocument(d, today, "ru", defaultLaw); len(p) != 0 {
		t.Errorf("old deadline planned: %+v", p)
	}

	d = base
	d.ActionRequired = "Подписать и вернуть договор"
	if p := planDocument(d, today, "ru", defaultLaw); len(p) != 1 || p[0].Key != keyDocAction+d.ID.String() || p[0].Due != nil {
		t.Errorf("action = %+v", p)
	}
	d.Date = day("2026-08-01") // older than 45 days
	if p := planDocument(d, today, "ru", defaultLaw); len(p) != 0 {
		t.Errorf("old action planned: %+v", p)
	}
	d.Date, d.ActionRequired = day("2026-11-10"), "Keine Aktion erforderlich"
	if p := planDocument(d, today, "ru", defaultLaw); len(p) != 0 {
		t.Errorf("no-action planned: %+v", p)
	}

	// An invoice that came by mail: finance's «pay by» to-do covers it.
	d = base
	d.Source, d.DocType, d.Deadline, d.ActionRequired = "gmail", "invoice", day("2026-12-05"), "Bezahlen"
	if p := planDocument(d, today, "ru", defaultLaw); len(p) != 0 {
		t.Errorf("mail invoice planned: %+v", p)
	}
	d.Source = "upload"
	if p := planDocument(d, today, "en", defaultLaw); len(p) != 1 {
		t.Errorf("uploaded invoice not planned: %+v", p)
	}
}

func TestPlanPrepayment(t *testing.T) {
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, DocType: "tax_notice",
		Title: "Bescheid über Einkommensteuer-Vorauszahlungen", Date: day("2026-02-02"),
		Text: "Finanzamt. Die Vorauszahlungen für 2026 und folgende Jahre (2027) werden festgesetzt. Einspruch ..."}
	got := planDocument(d, *day("2026-11-20"), "en", defaultLaw)
	var prepay *docTask
	for i := range got {
		if strings.HasPrefix(got[i].Key, keyDocPrepay) {
			prepay = &got[i]
		}
	}
	if prepay == nil || prepay.Due.Format(time.DateOnly) != "2026-12-10" || prepay.Recurrence != RecurQuarterly {
		t.Fatalf("prepayment = %+v in %+v", prepay, got)
	}
	// A shared notice is announced by tax, not here.
	d.Visibility = scope.Household
	for _, p := range planDocument(d, *day("2026-11-20"), "en", defaultLaw) {
		if strings.HasPrefix(p.Key, keyDocPrepay) {
			t.Errorf("shared notice planned here: %+v", p)
		}
	}
	if ys, ok := PrepaymentYears(d); !ok || len(ys) != 2 || ys[0] != 2026 {
		t.Errorf("years = %v %v", ys, ok)
	}
	// 10.06.2029 is a Sunday.
	if due, nominal := nextPrepayment(defaultLaw.cal, *day("2029-04-01"), []int{2029}); due == nil || due.Format(time.DateOnly) != "2029-06-11" ||
		nominal.Format(time.DateOnly) != "2029-06-10" {
		t.Errorf("next = %v %v", due, nominal)
	}
}

func TestNotABescheid(t *testing.T) {
	d := DeadlineDocument{ID: uuid.New(), DocType: "other", Title: "Lohnsteuerbescheinigung 2025", Date: day("2026-02-01"),
		Text: "Ausdruck der elektronischen Lohnsteuerbescheinigung"}
	if appealOf(d) != appealNone {
		t.Error("a Bescheinigung is no Bescheid")
	}
}
