package hibob

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

// The time-off log reader against synthetic cycles-log pages (made-up ids and dates), and its
// mapping of requests to the export's rows. Moved from the private overlay's session sync in R2
// wave 6 (X8); the overlay keeps only the parsing of a pasted browser request.

func TestHiBobPeriod(t *testing.T) {
	cases := []struct {
		in       string
		from, to time.Time
		sh, eh   bool
		ok       bool
	}{
		{"28/12/2026–30/12/2026", calendar.Date(2026, 12, 28), calendar.Date(2026, 12, 30), false, false, true},
		{"22/12/2025-23/12/2025", calendar.Date(2025, 12, 22), calendar.Date(2025, 12, 23), false, false, true},
		{"22/12/2025 - 23/12/2025", calendar.Date(2025, 12, 22), calendar.Date(2025, 12, 23), false, false, true},
		{"15/05/2026", calendar.Date(2026, 5, 15), calendar.Date(2026, 5, 15), false, false, true},
		{"15/05/2026 (afternoon)", calendar.Date(2026, 5, 15), calendar.Date(2026, 5, 15), true, false, true},
		{"15/05/2026 (morning)", calendar.Date(2026, 5, 15), calendar.Date(2026, 5, 15), true, false, true},
		{"02/03/2026 (afternoon)–06/03/2026", calendar.Date(2026, 3, 2), calendar.Date(2026, 3, 6), true, false, true},
		{"02/03/2026–06/03/2026 (morning)", calendar.Date(2026, 3, 2), calendar.Date(2026, 3, 6), false, true, true},
		{"2026-03-02–2026-03-04", calendar.Date(2026, 3, 2), calendar.Date(2026, 3, 4), false, false, true},
		{"31/02/2026", time.Time{}, time.Time{}, false, false, false},
		{"06/03/2026–02/03/2026", time.Time{}, time.Time{}, false, false, false},
		{"soon", time.Time{}, time.Time{}, false, false, false},
	}
	for _, c := range cases {
		f, to, sh, eh, ok := hibobPeriod(c.in)
		if ok != c.ok || ok && (!f.Equal(c.from) || !to.Equal(c.to) || sh != c.sh || eh != c.eh) {
			t.Errorf("%q = %v %v %v %v %v", c.in, f, to, sh, eh, ok)
		}
	}
}

func TestHiBobLeaves(t *testing.T) {
	rq := func(id, status, period, dur string) hibobRequest {
		return hibobRequest{RequestID: json.RawMessage(id), Status: status, RequestPeriod: period, Duration: dur}
	}
	hl := hibobLeaves([]hibobPolicyRequests{
		{Name: "Holiday", DisplayName: "Vacation", Unit: "days", Requests: []hibobRequest{
			rq("1", "approved", "28/09/2026–01/10/2026", "4 days"),
			rq("2", "canceled", "08/10/2026–09/10/2026", "2 days"),
			rq("3", "approved", "15/05/2026", "0.5 days"),
			rq("4", "approved", "02/03/2026 (afternoon)–06/03/2026", "4.5 days"),
			rq("5", "pending", "12/11/2026", "1 day"),
			rq("6", "approved", "25/12/2026", "0 days"),
			// Cancelled and filed again unchanged: the approved one stays.
			rq("7", "canceled", "07/12/2026–08/12/2026", "2 days"),
			rq("8", "approved", "07/12/2026–08/12/2026", "2 days"),
			rq("9", "declined", "14/12/2026", "1 day"),
		}},
		{Name: "Sick", DisplayName: "Sick", Unit: "days", Requests: []hibobRequest{rq("20", "approved", "24/08/2026", "1 day")}},
		{Name: "Parental Leave", Requests: []hibobRequest{rq("30", "approved", "10/06/2026", "1 day")}},
		{Name: "Public Holiday", Requests: []hibobRequest{rq("40", "approved", "01/05/2026", "1 day")}},
		{Name: "Work From Home", Requests: []hibobRequest{rq("50", "approved", "11/06/2026", "1 day")}},
	})
	// Gone: the cancelled and the declined Holiday request, each under the display-name key and the
	// name alias.
	if hl.Requests != 13 || hl.Skipped != 6 || len(hl.Gone) != 4 {
		t.Fatalf("leaves = %+v", hl)
	}
	by := map[time.Time]calendar.Leave{}
	for _, l := range hl.Leaves {
		by[l.From] = l
	}
	if l := by[calendar.Date(2026, 9, 28)]; l.Kind != calendar.KindVacation || !l.To.Equal(calendar.Date(2026, 10, 1)) || l.HalfDay || l.Label != "Vacation" {
		t.Errorf("vacation = %+v", l)
	}
	if l := by[calendar.Date(2026, 5, 15)]; !l.HalfDay {
		t.Errorf("0.5 days = %+v", l)
	}
	if l := by[calendar.Date(2026, 3, 2)]; !l.HalfDay || !l.To.Equal(calendar.Date(2026, 3, 2)) {
		t.Errorf("half first day = %+v", l)
	}
	if l := by[calendar.Date(2026, 3, 3)]; l.HalfDay || !l.To.Equal(calendar.Date(2026, 3, 6)) {
		t.Errorf("rest of the request = %+v", l)
	}
	if l := by[calendar.Date(2026, 8, 24)]; l.Kind != calendar.KindSick {
		t.Errorf("sick = %+v", l)
	}
	if l := by[calendar.Date(2026, 6, 10)]; l.Kind != calendar.KindOff {
		t.Errorf("parental leave = %+v", l)
	}
	if l := by[calendar.Date(2026, 6, 11)]; l.Kind != calendar.KindHomeOffice {
		t.Errorf("work from home = %+v", l)
	}
	if _, ok := by[calendar.Date(2026, 5, 1)]; ok {
		t.Error("public holiday imported")
	}
	if _, ok := by[calendar.Date(2026, 12, 25)]; ok {
		t.Error("zero-day request imported")
	}
	if l := by[calendar.Date(2026, 12, 7)]; slices.Contains(hl.Gone, l.Ref) || l.Ref == "" {
		t.Errorf("refiled request removed: %+v", l)
	}
	// The export's ref scheme: an export row of the same request has the same ref, keyed by the
	// display name (any case), or by the name, which is the alias.
	vac := by[calendar.Date(2026, 9, 28)]
	for policy, want := range map[string]string{"VACATION": vac.Ref, "Holiday": hl.Alias[vac.Ref].Ref} {
		fi, err := calendar.ParseExport("t.csv", []byte("Policy type;Start date;Start date portion;End date;Duration;Status\n"+policy+";28/09/2026;All day;01/10/2026;4 days;Approved\n"))
		if err != nil || len(fi.Leaves) != 1 || fi.Leaves[0].Ref != want || fi.Leaves[0].Kind != calendar.KindVacation {
			t.Errorf("export ref %+v differs from the sync's (%s)", fi, policy)
		}
	}
}

// HiBob shows dates in the account's date format: an mm/dd/yyyy account is read month first (one
// request only readable that way decides), and every reading is checked against the cycle and the
// duration.
func TestHiBobLeavesDateFormat(t *testing.T) {
	rq := func(period, dur, from, to string) hibobRequest {
		return hibobRequest{RequestID: json.RawMessage(`"x` + period + `"`), Status: "approved", RequestPeriod: period, Duration: dur,
			CycleFrom: from, CycleTo: to}
	}
	year := func(period, dur string) hibobRequest { return rq(period, dur, "2026-01-01", "2026-12-31") }
	days := func(hl HiBobLeaves) map[time.Time]time.Time {
		out := map[time.Time]time.Time{}
		for _, l := range hl.Leaves {
			out[l.From] = l.To
		}
		return out
	}
	us := hibobLeaves([]hibobPolicyRequests{{Name: "Holiday", Unit: "days", Requests: []hibobRequest{
		year("09/28/2026–10/01/2026", "4 days"),
		year("03/04/2026–03/06/2026", "3 days"),
		year("05/06/2026", "1 day"),
	}}})
	got := days(us)
	if us.Skipped != 0 || !got[calendar.Date(2026, 9, 28)].Equal(calendar.Date(2026, 10, 1)) || !got[calendar.Date(2026, 3, 4)].Equal(calendar.Date(2026, 3, 6)) ||
		!got[calendar.Date(2026, 5, 6)].Equal(calendar.Date(2026, 5, 6)) {
		t.Errorf("month-first account = %+v", us)
	}
	eu := hibobLeaves([]hibobPolicyRequests{{Name: "Holiday", Unit: "days", Requests: []hibobRequest{
		year("28/09/2026–01/10/2026", "4 days"),
		year("05/06/2026", "1 day"),
		// Read day first it is 3–5 April (fits 2 days); month first 4 March – 4 May would not.
		year("03/04/2026–05/04/2026", "2 days"),
		// Outside the cycle it was listed in either way: skipped, not guessed.
		rq("03/04/2026", "1 day", "2027-01-01", "2027-12-31"),
	}}})
	got = days(eu)
	if eu.Skipped != 1 || len(eu.Leaves) != 3 || !got[calendar.Date(2026, 6, 5)].Equal(calendar.Date(2026, 6, 5)) || !got[calendar.Date(2026, 4, 3)].Equal(calendar.Date(2026, 4, 5)) {
		t.Errorf("day-first account = %+v", eu)
	}
	// No unambiguous date: day first (4–6 March) fits 3 days; month first (3 April – 3 June) would not.
	amb := hibobLeaves([]hibobPolicyRequests{{Name: "Holiday", Unit: "days", Requests: []hibobRequest{year("04/03/2026–06/03/2026", "3 days")}}})
	if got := days(amb); len(amb.Leaves) != 1 || !got[calendar.Date(2026, 3, 4)].Equal(calendar.Date(2026, 3, 6)) {
		t.Errorf("ambiguous = %+v", amb)
	}
}

// An export splits a half first / last day like the sync: the same refs, half days apart.
func TestSyncMatchesExport(t *testing.T) {
	hdr := "Policy type;Start date;Start date portion;End date;End date portion;Duration;Status\n"
	fi, err := calendar.ParseExport("t.csv", []byte(hdr+"Holiday;02/03/2026;Afternoon;06/03/2026;Morning;4 days;Approved\n"))
	if err != nil || len(fi.Leaves) != 3 {
		t.Fatalf("export = %+v %v", fi, err)
	}
	hl := hibobLeaves([]hibobPolicyRequests{{Name: "Holiday", Unit: "days", Requests: []hibobRequest{{RequestID: json.RawMessage("1"),
		Status: "approved", RequestPeriod: "02/03/2026 (afternoon)–06/03/2026 (morning)", Duration: "4 days"}}}})
	if len(hl.Leaves) != 3 {
		t.Fatalf("sync = %+v", hl)
	}
	for i, l := range fi.Leaves {
		if s := hl.Leaves[i]; s.Ref != l.Ref || !s.From.Equal(l.From) || !s.To.Equal(l.To) || s.HalfDay != l.HalfDay || s.Kind != l.Kind {
			t.Errorf("export row %+v, sync row %+v", l, s)
		}
	}
	// Every policy maps to the export's kind.
	for _, p := range []string{"Parental leave", "Sonderurlaub", "Urlaub", "Unpaid leave", "Sick"} {
		hl := hibobLeaves([]hibobPolicyRequests{{Name: p, Unit: "days", Requests: []hibobRequest{{RequestID: json.RawMessage("2"),
			Status: "approved", RequestPeriod: "01/06/2026", Duration: "1 day"}}}})
		want, _ := calendar.HiBobKind(p)
		if len(hl.Leaves) != 1 || hl.Leaves[0].Kind != want {
			t.Errorf("%s: %+v, want %s", p, hl.Leaves, want)
		}
	}
}

// fakeLog serves one cycles-log page per policy type and records the headers it got.
type fakeLog struct {
	srv    *httptest.Server
	pages  map[string]string
	status int
	got    http.Header
	asked  []string
}

const testEmployee = "1000000000000000001"

func newFakeLog(t *testing.T) *fakeLog {
	f := &fakeLog{pages: map[string]string{}}
	prefix := "/api/timeoff/employees/" + testEmployee + "/cycles-log/policy-types/"
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.got = r.Header.Clone()
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		typ, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
		f.asked = append(f.asked, typ+"|"+r.URL.Query().Get("forDate"))
		body, found := f.pages[typ]
		if !ok || !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLog) reader() *Reader {
	return NewReader(Config{APIHosts: []string{"127.0.0.1"}, AllowHTTP: true, HTTP: f.srv.Client()})
}

func (f *fakeLog) cred(scope string) calendar.TimeOffCredentials {
	h := http.Header{}
	h.Set("Cookie", "session=synthetic")
	h.Set("User-Agent", "Synthetic/1.0")
	h.Set("Accept-Language", "en")
	return calendar.TimeOffCredentials{Provider: ID, Base: f.srv.URL, Account: testEmployee, Scope: scope, Header: h}
}

func page(name, display string, rows ...string) string {
	var rs []map[string]any
	for i, r := range rows {
		status, period, _ := strings.Cut(r, "|")
		rs = append(rs, map[string]any{"requestId": i + 1, "status": status, "requestPeriod": period, "duration": "1 day"})
	}
	b, _ := json.Marshal(map[string]any{"typeData": map[string]any{"name": name, "displayName": display, "unit": "days"},
		"cycles": []any{map[string]any{"range": map[string]string{"from": "2026-01-01", "to": "2026-12-31"},
			"metricsContent": []any{map[string]any{"metricType": "daysRequested", "metricRows": rs}}}}})
	return string(b)
}

// TestReaderReadsTheLog: the session's policy type, Holiday and Sick (a missing type is skipped),
// the session's headers plus the fixed ones, the rows with the export's refs.
func TestReaderReadsTheLog(t *testing.T) {
	f := newFakeLog(t)
	f.pages["Holiday"] = page("Holiday", "Vacation", "approved|28/09/2026", "canceled|08/10/2026")
	f.pages["Sick"] = page("Sick", "Sick", "approved|24/08/2026")
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	got, err := f.reader().Read(context.Background(), f.cred("Special Leave"), now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Pages != 2 || got.Requests != 3 || len(got.Leaves) != 2 || len(got.Gone) != 2 ||
		!slices.Equal(got.Policies, []string{"Holiday", "Sick"}) {
		t.Fatalf("read = %+v", got)
	}
	if !slices.Equal(f.asked, []string{"Special%20Leave|", "Holiday|", "Sick|"}) {
		t.Errorf("asked %v", f.asked)
	}
	if f.got.Get("Cookie") != "session=synthetic" || f.got.Get("User-Agent") != "Synthetic/1.0" || f.got.Get("Accept-Language") != "en" ||
		f.got.Get("X-Requested-With") != "XMLHttpRequest" || !strings.HasSuffix(f.got.Get("Referer"), "/time-off/my-time-off") {
		t.Errorf("headers %v", f.got)
	}
	want := calendar.HiBobRef("Vacation", calendar.Date(2026, 9, 28), calendar.Date(2026, 9, 28), false, "28/09/2026")
	if got.Leaves[0].Ref != want || got.Leaves[0].Kind != calendar.KindVacation {
		t.Errorf("row %+v, want ref %s", got.Leaves[0], want)
	}
}

// TestReaderRefuses: another provider's session, a host off the list, a non-https base, an expired
// session and a server error answer fixed codes.
func TestReaderRefuses(t *testing.T) {
	f := newFakeLog(t)
	ctx, now := context.Background(), time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	code := func(err error) string {
		var he *calendar.HiBobError
		if errors.As(err, &he) {
			return he.Code
		}
		return ""
	}
	other := f.cred("")
	other.Provider = "elsewhere"
	if _, err := f.reader().Read(ctx, other, now); code(err) != calendar.HiBobBlocked {
		t.Errorf("another provider = %v", err)
	}
	strict := NewReader(Config{})
	for _, base := range []string{"https://hr.example.org", "http://app.hibob.com", "https://app.hibob.com/x", "https://app.hibob.com:8443"} {
		c := f.cred("")
		c.Base = base
		if _, err := strict.Read(ctx, c, now); code(err) != calendar.HiBobBlocked {
			t.Errorf("%s = %v", base, err)
		}
	}
	f.status = http.StatusUnauthorized
	if _, err := f.reader().Read(ctx, f.cred(""), now); code(err) != calendar.HiBobSessionExpired {
		t.Errorf("401 = %v", err)
	}
	f.status = http.StatusBadGateway
	if _, err := f.reader().Read(ctx, f.cred(""), now); code(err) != calendar.HiBobUnreachable {
		t.Errorf("502 = %v", err)
	}
	f.status = 0
	if _, err := f.reader().Read(ctx, f.cred(""), now); code(err) != calendar.HiBobNoPolicies {
		t.Errorf("no policy types = %v", err)
	}
}

// The credentials print as a placeholder.
func TestCredentialsRedacted(t *testing.T) {
	f := newFakeLog(t)
	c := f.cred("Holiday")
	for _, s := range []string{c.String(), c.GoString()} {
		if strings.Contains(s, "synthetic") || strings.Contains(s, testEmployee) {
			t.Errorf("printed %q", s)
		}
	}
}
