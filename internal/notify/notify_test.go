package notify

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var berlin = func() *time.Location {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return l
}()

func TestQuietHours(t *testing.T) {
	night := &Quiet{Start: 22 * 60, End: 7 * 60}
	at := func(h, m int) time.Time { return time.Date(2026, 11, 23, h, m, 0, 0, berlin) }
	cases := []struct {
		name string
		now  time.Time
		q    *Quiet
		want time.Time
	}{
		{"no quiet hours", at(23, 30), nil, at(23, 30)},
		{"before midnight waits for the morning", at(23, 30), night, time.Date(2026, 11, 24, 7, 0, 0, 0, berlin)},
		{"after midnight waits until the end", at(3, 15), night, at(7, 0)},
		{"end is exclusive", at(7, 0), night, at(7, 0)},
		{"outside", at(12, 0), night, at(12, 0)},
		{"daytime window", at(13, 0), &Quiet{Start: 12 * 60, End: 14 * 60}, at(14, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sendAfter(c.now, c.q, berlin); !got.Equal(c.want) {
				t.Errorf("sendAfter = %v, want %v", got, c.want)
			}
		})
	}
	if (Quiet{Start: 60, End: 60}).valid() || (Quiet{Start: -1, End: 60}).valid() || !(Quiet{Start: 0, End: 1439}).valid() {
		t.Error("Quiet.valid")
	}
}

func TestDueReason(t *testing.T) {
	today := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		days int
		want Reason
		ok   bool
	}{{-1, "", false}, {0, ReasonDueToday, true}, {1, ReasonDue, true}, {3, ReasonDue, true}, {4, "", false}} {
		r, ok := dueReason(today, today.AddDate(0, 0, c.days), 3)
		if r != c.want || ok != c.ok {
			t.Errorf("dueReason(+%d) = %q %v, want %q %v", c.days, r, ok, c.want, c.ok)
		}
	}
	if k := dueKey(ReasonDue, "task:x", today); k != "due:task:x:2026-11-23" {
		t.Errorf("dueKey = %q", k)
	}
	if k := dueKey(ReasonDueToday, "task:x", today); k != "due0:task:x:2026-11-23" {
		t.Errorf("dueKey = %q", k)
	}
}

func TestPayloadDay(t *testing.T) {
	d := payloadDay(json.RawMessage(`{"due":"2027-05-31"}`), "due", berlin)
	if d == nil || d.Format(time.DateOnly) != "2027-05-31" {
		t.Errorf("date = %v", d)
	}
	// 23:30 UTC is the next day in Berlin.
	d = payloadDay(json.RawMessage(`{"expires_at":"2026-12-01T23:30:00Z"}`), "expires_at", berlin)
	if d == nil || d.Format(time.DateOnly) != "2026-12-02" {
		t.Errorf("rfc3339 = %v", d)
	}
	if payloadDay(json.RawMessage(`{"due":"soon"}`), "due", berlin) != nil || payloadDay(nil, "due", berlin) != nil ||
		payloadDay(json.RawMessage(`{"due":"2027-05-31"}`), "", berlin) != nil {
		t.Error("garbage must give nil")
	}
}

func TestICSRender(t *testing.T) {
	long := strings.Repeat("Steuererklärung; Kündigung, ", 6)
	cal := Calendar{Name: "Lifeholder — мои сроки", Stamp: time.Date(2026, 11, 21, 9, 30, 0, 0, time.UTC),
		Events: []CalEvent{{UID: uidOf("task:1"), Day: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), Summary: long + "\nline",
			URL: "https://lh.test/deadlines"}}}
	out := string(cal.Render())
	if !strings.HasPrefix(out, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n") || !strings.HasSuffix(out, "END:VCALENDAR\r\n") {
		t.Fatalf("frame:\n%s", out)
	}
	for _, want := range []string{"DTSTART;VALUE=DATE:20261231\r\n", "DTEND;VALUE=DATE:20270101\r\n",
		"DTSTAMP:20261121T093000Z\r\n", "UID:" + uidOf("task:1") + "\r\n", "PRODID:-//lifeholder//notify//EN\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\r\n"), "\r\n") {
		if len(line) > 75 {
			t.Errorf("line longer than 75 octets: %q", line)
		}
		if !utf8Valid(line) {
			t.Errorf("fold cut a UTF-8 sequence: %q", line)
		}
		if strings.ContainsAny(line, "\n\r") {
			t.Errorf("bare newline in %q", line)
		}
	}
	// Unfolded, the summary is the escaped text.
	unfolded := strings.ReplaceAll(out, "\r\n ", "")
	if !strings.Contains(unfolded, `SUMMARY:Steuererklärung\; Kündigung\, `) || !strings.Contains(unfolded, `\nline`) {
		t.Errorf("escaping:\n%s", unfolded)
	}
	if strings.Contains(uidOf("task:1"), "task") {
		t.Error("uid must not carry the key")
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "�") == s }

func TestDigestText(t *testing.T) {
	d := func(days int, label string) Deadline {
		x := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
		return Deadline{Key: label, Label: label, Due: &x, Category: "other", Kind: "task"}
	}
	var week []Deadline
	for i := range 9 {
		week = append(week, d(i%7, "W"+string(rune('a'+i))))
	}
	title, body := digestText("en", week, []Deadline{d(-2, "late")}, false)
	if title != "This week: 9 due, 1 overdue" {
		t.Errorf("title %q", title)
	}
	if !strings.HasPrefix(body, "! 21.11 late\n• 23.11 Wa") || !strings.HasSuffix(body, "… and 2 more") {
		t.Errorf("body %q", body)
	}
	if _, body := digestText("ru", week, nil, true); body != "" {
		t.Errorf("minimal digest carries titles: %q", body)
	}
	if _, body := digestText("ru", nil, nil, false); body != "На этой неделе сроков нет." {
		t.Errorf("empty %q", body)
	}
}

func TestLabels(t *testing.T) {
	tax := Deadline{Category: "tax", Kind: "filing", Year: 2025}
	if got := deadlineLabel("en", tax); got != "File the tax return (Abgabefrist) 2025" {
		t.Errorf("tax %q", got)
	}
	if deadlineLink(tax) != "/papers/tax/2025/summary" || deadlineLink(Deadline{Category: "tax"}) != "/papers/tax" ||
		deadlineLink(Deadline{Category: "tax", TaskID: uuid.New()}) != "/deadlines" {
		t.Error("links")
	}
	sub := Deadline{Category: "subscription", Kind: "cancel_by", Label: "Netflix"}
	if got := deadlineLabel("ru", sub); got != "Последний день отмены: Netflix" {
		t.Errorf("sub %q", got)
	}
	inv := Deadline{Category: "invoice", Kind: "pay_by", Label: "Moonshot AI"}
	if got := deadlineLabel("en", inv); got != "Pay the invoice: Moonshot AI" || deadlineLink(inv) != "/inbox" {
		t.Errorf("invoice %q %q", got, deadlineLink(inv))
	}
	if got := deadlineLabel("ru", Deadline{Category: "invoice", Kind: "debit_on"}); got != "Списание по счёту: ?" {
		t.Errorf("debit %q", got)
	}
	if got := deadlineLabel("ru", Deadline{Category: "invoice", Kind: "task", Label: "Оплатить X до 01.01.2027"}); got != "Оплатить X до 01.01.2027" {
		t.Errorf("invoice task %q", got)
	}
	if got := eventTitle("en", "tax.deadline_upcoming", Subject{Year: 2024}, json.RawMessage(`{"deadline_kind":"voluntary"}`)); got != "Antragsveranlagung — last day 2024" {
		t.Errorf("event title %q", got)
	}
	if got := eventTitle("ru", "task.created", Subject{Label: "Einspruch"}, nil); got != "Новая задача: Einspruch" {
		t.Errorf("task %q", got)
	}
	// German throughout for a German member (I4): the kind's label and the day.
	if got := deadlineLabel("de", tax); got != "Steuererklärung abgeben (Abgabefrist) 2025" {
		t.Errorf("de tax %q", got)
	}
	if got := deadlineLabel("ru", Deadline{Category: "tax", Kind: "vz_q1", Year: 2026}); got != "Einkommensteuer-Vorauszahlung I 2026" {
		t.Errorf("ru vz %q", got)
	}
	day := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if got := dueLine("de", &day); got != "Fällig: 07.12.2026" {
		t.Errorf("de due %q", got)
	}
	if got := dueLine("en", &day); got != "Due: Mon 7 Dec 2026" {
		t.Errorf("en due %q", got)
	}
}

func TestICSHandlerRedactsPathAnd404s(t *testing.T) {
	svc := &Service{} // Calendar is not reached for malformed tokens
	h := ICSHandler(svc, discard)
	for _, p := range []string{"/ics/short.ics", "/ics/" + strings.Repeat("a", 43) + ".txt"} {
		mux := http.NewServeMux()
		mux.Handle("GET /ics/{file}", h)
		r := httptest.NewRequest(http.MethodGet, p, nil)
		u := r.URL
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
		if u.Path != redactedPath || bytes.Contains([]byte(u.String()), []byte("short")) {
			t.Errorf("path not redacted: %q", u.Path)
		}
	}
}
