package calendar

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	calendarv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/calendar/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/calendar/v1/calendarv1connect"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// vocabKeys are the RPC's vocabulary keys next to the source and origin enums (ADR 0002 §4), which
// the REST twin does not have; vocab_test.go checks them.
var vocabKeys = []string{"source_key", "origin_key"}

// The contract between /api/calendar and lifeholder.calendar.v1.CalendarService (ARCH-V2 §7.2):
// Anna's saved settings (office Tuesday and Thursday, 12.5 km, an office address), mail evidence
// (an office desk day in Berlin, one in Copenhagen), a HiBob export (vacation, a sick day, a half day)
// and two corrections; Boris's own settings and a correction. Every read through both APIs as Anna
// and as Boris, the answers in the REST shape and refusals by their code. Everything here is
// private to its person: neither API gives Boris Anna's days, counts, evidence, export or office.
// The HiBob export goes up over plain HTTP and the RPC imports it by id (ARCH-V2 §2.5); an upload
// is its uploader's alone and used up by the import.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// postFile sends a HiBob export as the web app's multipart form.
func postFile(t *testing.T, h http.Handler, target, filename, content string) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(content))
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", rpctest.Origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func upload(t *testing.T, h http.Handler, filename, content string) *commonv1.UploadResult {
	t.Helper()
	code, body := postFile(t, h, UploadPath, filename, content)
	if code != http.StatusCreated {
		t.Fatalf("upload: %d %s", code, body)
	}
	var up commonv1.UploadResult
	if err := protojson.Unmarshal(body, &up); err != nil {
		t.Fatalf("upload: %v %s", err, body)
	}
	return &up
}

func TestContractCalendar(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mail := &fakeMailDays{sigs: map[uuid.UUID][]mailport.WorkdaySignal{}}
	sealer := testSealer(t)
	f.svc.UseEvidence(EvidenceDeps{Mail: mail, Sealer: sealer})
	if _, err := f.svc.SaveSettings(ctx, a, SettingsInput{OfficeDays: []time.Weekday{time.Tuesday, time.Thursday}, CommuteKm: decimal.RequireFromString("12.5"),
		OfficeAddress: "Musterstraße 1, 10117 Berlin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveSettings(ctx, b, SettingsInput{OfficeDays: []time.Weekday{time.Monday}, CommuteKm: decimal.RequireFromString("3"),
		NoOtherWorkplace: true}); err != nil {
		t.Fatal(err)
	}
	mail.sigs[a.UserID] = []mailport.WorkdaySignal{
		{EmailID: uuid.New(), Kind: mailport.WorkdayOffice, From: Date(2026, 3, 3), To: Date(2026, 3, 3), Place: "Berlin", Provider: "desk.example.com"},
		{EmailID: uuid.New(), Kind: mailport.WorkdayOffice, From: Date(2026, 3, 10), To: Date(2026, 3, 10), Place: "Copenhagen", Provider: "desk.example.com"},
	}
	if _, err := f.svc.RefreshEvidence(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ImportHiBobFile(ctx, a, "anna-time-off.csv", []byte(sampleCSV)); err != nil {
		t.Fatal(err)
	}
	home, off := KindHomeOffice, KindOff
	if _, err := f.svc.SetDay(ctx, a, Date(2026, 3, 5), &home); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetDay(ctx, a, Date(2025, 6, 2), &off); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetDay(ctx, b, Date(2026, 3, 4), &off); err != nil {
		t.Fatal(err)
	}

	who := a
	// The REST routes get the multipart exception for the HiBob file, as server gives it
	// (rpctest's chain is the caller, then the CSRF check).
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) {
		Mount(mux, httpx.Chain{chain[0], httpx.CSRF(rpctest.Origin, "/api/calendar/sources/hibob-file")}, NewServer(f.svc), discard)
	}, func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	settings := op("GET", "/api/calendar/settings", "", calendarv1connect.CalendarServiceGetCalendarSettingsProcedure,
		&calendarv1.GetCalendarSettingsRequest{}, &calendarv1.GetCalendarSettingsResponse{})
	workdays := func(year int32, q string) rpctest.Op {
		return op("GET", "/api/calendar/workdays?year="+q, "", calendarv1connect.CalendarServiceGetWorkdaysProcedure,
			&calendarv1.GetWorkdaysRequest{Year: year}, &calendarv1.GetWorkdaysResponse{})
	}
	days := func(month string) rpctest.Op {
		return op("GET", "/api/calendar/days?month="+month, "", calendarv1connect.CalendarServiceListDaysProcedure,
			&calendarv1.ListDaysRequest{Month: month}, &calendarv1.ListDaysResponse{})
	}
	sources := op("GET", "/api/calendar/sources", "", calendarv1connect.CalendarServiceGetWorkdaySourcesProcedure,
		&calendarv1.GetWorkdaySourcesRequest{}, &calendarv1.GetWorkdaySourcesResponse{})
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		rpctest.Same(t, h, n("GetCalendarSettings"), settings, rpctest.Shape{Wrap: "settings", Ignore: vocabKeys})
		rpctest.Same(t, h, n("GetWorkdays 2025"), workdays(2025, "2025"), rpctest.Shape{Wrap: "summary", Ignore: vocabKeys})
		rpctest.Same(t, h, n("GetWorkdays 2026"), workdays(2026, "2026"), rpctest.Shape{Wrap: "summary", Ignore: vocabKeys})
		for _, m := range []string{"2025-03", "2025-06", "2026-03", "2026-11"} {
			rpctest.Same(t, h, n("ListDays "+m), days(m), rpctest.Shape{Wrap: "items", Ignore: vocabKeys})
		}
		rpctest.Same(t, h, n("GetWorkdaySources"), sources, rpctest.Shape{Wrap: "sources", Ignore: vocabKeys})
	}

	// Private: nothing of Anna's reaches Boris through either API, not even a count.
	who = b
	for _, o := range []rpctest.Op{settings, workdays(2025, "2025"), days("2025-03"), days("2026-03"), sources} {
		code, body := rpctest.Do(t, h, o.Method, o.Target, "")
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("%s: REST %d, RPC %d %q", o.Target, code, rc, reason)
		}
		rpcBody := asJSON(t, o.Resp)
		for _, secret := range []string{"Musterstraße", "12.5", "desk.example", "Copenhagen", "anna-time-off"} {
			if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
				t.Errorf("%s: Boris sees Anna's %s", o.Target, secret)
			}
		}
	}
	resp := &calendarv1.GetWorkdaysResponse{}
	if rpctest.Call(t, h, calendarv1connect.CalendarServiceGetWorkdaysProcedure, &calendarv1.GetWorkdaysRequest{Year: 2025}, resp); resp.GetSummary().GetVacationDays() != 0 ||
		resp.GetSummary().GetSickDays() != 0 || resp.GetSummary().GetOffDays() != 0 {
		t.Errorf("Boris's 2025 counts carry Anna's days: %v", resp.GetSummary())
	}
	for _, month := range []string{"2025-03", "2026-03"} {
		got := &calendarv1.ListDaysResponse{}
		rpctest.Call(t, h, calendarv1connect.CalendarServiceListDaysProcedure, &calendarv1.ListDaysRequest{Month: month}, got)
		for _, d := range got.GetItems() {
			if src := d.GetSource(); src == calendarv1.DaySource_DAY_SOURCE_HIBOB || src == calendarv1.DaySource_DAY_SOURCE_MAIL ||
				(src == calendarv1.DaySource_DAY_SOURCE_USER && d.GetDate() != "2026-03-04") {
				t.Errorf("Boris's %s carries Anna's day: %v", month, d)
			}
		}
	}
	// Anna's upload is hers: Boris cannot import it.
	who = a
	annaUp := upload(t, h, "anna-2.csv", sampleCSV)
	who = b
	if code, reason := rpctest.Call(t, h, calendarv1connect.CalendarServiceImportHiBobFileProcedure,
		&calendarv1.ImportHiBobFileRequest{UploadId: annaUp.GetId()}, &calendarv1.ImportHiBobFileResponse{}); code != http.StatusNotFound ||
		reason != "not_found" {
		t.Errorf("Boris imports Anna's upload: %d %q", code, reason)
	}

	// Changes through both APIs, as Anna.
	who = a
	rpctest.Same(t, h, "SaveCalendarSettings", op("PUT", "/api/calendar/settings",
		`{"enabled":false,"office_days":[1,3,7],"commute_km":"14,25","office_address":"Musterweg 2","no_other_workplace":true}`,
		calendarv1connect.CalendarServiceSaveCalendarSettingsProcedure, &calendarv1.SaveCalendarSettingsRequest{OfficeDays: []int32{1, 3, 7},
			CommuteKm: "14,25", OfficeAddress: "Musterweg 2", NoOtherWorkplace: true}, &calendarv1.SaveCalendarSettingsResponse{}),
		rpctest.Shape{Wrap: "settings", Ignore: vocabKeys})
	rpctest.Fails(t, h, "SyncCalendar off", "bad_request", op("POST", "/api/calendar/sync", "",
		calendarv1connect.CalendarServiceSyncCalendarProcedure, &calendarv1.SyncCalendarRequest{}, &calendarv1.SyncCalendarResponse{}))
	rpctest.Same(t, h, "SetDay", op("PUT", "/api/calendar/days/2026-03-12", `{"kind":"business_trip"}`,
		calendarv1connect.CalendarServiceSetDayProcedure, &calendarv1.SetDayRequest{Date: "2026-03-12",
			Kind: calendarv1.DayKind_DAY_KIND_BUSINESS_TRIP}, &calendarv1.SetDayResponse{}), rpctest.Shape{Wrap: "day", Ignore: vocabKeys})
	rpctest.Same(t, h, "ResetDay", op("DELETE", "/api/calendar/days/2026-03-05", "", calendarv1connect.CalendarServiceResetDayProcedure,
		&calendarv1.ResetDayRequest{Date: "2026-03-05"}, &calendarv1.ResetDayResponse{}), rpctest.Shape{Wrap: "day", Ignore: vocabKeys})
	rpctest.Same(t, h, "ListDays after the changes", days("2026-03"), rpctest.Shape{Wrap: "items", Ignore: vocabKeys})
	rpctest.Same(t, h, "RefreshWorkdaySources", op("POST", "/api/calendar/sources/refresh", "",
		calendarv1connect.CalendarServiceRefreshWorkdaySourcesProcedure, &calendarv1.RefreshWorkdaySourcesRequest{},
		&calendarv1.RefreshWorkdaySourcesResponse{}), rpctest.Shape{Ignore: vocabKeys})
	rpctest.Fails(t, h, "SetHiBobFeed foreign host", "bad_request", op("PUT", "/api/calendar/sources/hibob-feed",
		`{"url":"https://evil.example/feed.ics"}`, calendarv1connect.CalendarServiceSetHiBobFeedProcedure,
		&calendarv1.SetHiBobFeedRequest{Url: "https://evil.example/feed.ics"}, &calendarv1.SetHiBobFeedResponse{}))
	rpctest.Same(t, h, "RemoveHiBobFeed", op("DELETE", "/api/calendar/sources/hibob-feed", "",
		calendarv1connect.CalendarServiceRemoveHiBobFeedProcedure, &calendarv1.RemoveHiBobFeedRequest{}, &calendarv1.RemoveHiBobFeedResponse{}),
		rpctest.Shape{Wrap: "sources", Ignore: vocabKeys})
	// The time-off session import: not_configured without an adapter (the public build), a pasted
	// text the adapter refuses is bad_request.
	curlOp := op("POST", "/api/calendar/sources/hibob-curl", `{"curl":"hello"}`, calendarv1connect.CalendarServiceImportHiBobCurlProcedure,
		&calendarv1.ImportHiBobCurlRequest{Curl: "hello"}, &calendarv1.ImportHiBobCurlResponse{})
	rpctest.Fails(t, h, "ImportHiBobCurl without a session import", "not_configured", curlOp)
	f.svc.UseEvidence(EvidenceDeps{Mail: mail, Sealer: sealer, Session: &fakeSession{}})
	rpctest.Fails(t, h, "ImportHiBobCurl not a session", "bad_request", curlOp)
	// The export through each API: REST posts the file, the RPC imports the upload; both answer the
	// same (a re-import of the same rows), and the upload is used up.
	cancelled := strings.Replace(sampleCSV, "A;Sick;12.03.2025;12.03.2025;1 day;Approved", "A;Sick;12.03.2025;12.03.2025;1 day;Cancelled", 1)
	code, body := postFile(t, h, "/api/calendar/sources/hibob-file", "anna-3.csv", cancelled)
	if code != http.StatusOK {
		t.Fatalf("REST import: %d %s", code, body)
	}
	up := upload(t, h, "anna-3.csv", cancelled)
	if up.GetFilename() != "anna-3.csv" || up.GetSize() != int64(len(cancelled)) || len(up.GetSha256()) != 64 {
		t.Errorf("upload: %v", up)
	}
	imported := &calendarv1.ImportHiBobFileResponse{}
	if code, reason := rpctest.Call(t, h, calendarv1connect.CalendarServiceImportHiBobFileProcedure,
		&calendarv1.ImportHiBobFileRequest{UploadId: up.GetId()}, imported); code != http.StatusOK {
		t.Fatalf("RPC import: %d %q", code, reason)
	}
	rest := rpctest.REST(t, body).(map[string]any)
	rest["removed"] = float64(0) // REST went first and removed the cancelled day
	rpctest.Equal(t, "ImportHiBobFile", rpctest.Normalize(rest, vocabKeys), rpctest.Normalize(rpctest.RESTShape(t, imported), vocabKeys))
	if code, reason := rpctest.Call(t, h, calendarv1connect.CalendarServiceImportHiBobFileProcedure,
		&calendarv1.ImportHiBobFileRequest{UploadId: up.GetId()}, &calendarv1.ImportHiBobFileResponse{}); code != http.StatusNotFound ||
		reason != "not_found" {
		t.Errorf("a used upload imported again: %d %q", code, reason)
	}
	// A file that is no export is refused, and its upload stays for another try.
	bad := upload(t, h, "notes.txt", "hello")
	if code, reason := rpctest.Call(t, h, calendarv1connect.CalendarServiceImportHiBobFileProcedure,
		&calendarv1.ImportHiBobFileRequest{UploadId: bad.GetId()}, &calendarv1.ImportHiBobFileResponse{}); code != http.StatusBadRequest ||
		reason != "bad_request" {
		t.Errorf("a bad export: %d %q", code, reason)
	}
	if code, reason := rpctest.Call(t, h, calendarv1connect.CalendarServiceImportHiBobFileProcedure,
		&calendarv1.ImportHiBobFileRequest{UploadId: bad.GetId()}, &calendarv1.ImportHiBobFileResponse{}); reason != "bad_request" {
		t.Errorf("a bad export's upload went: %d %q", code, reason)
	}
	rpctest.Same(t, h, "GetWorkdaySources after the imports", sources, rpctest.Shape{Wrap: "sources", Ignore: vocabKeys})
	rpctest.Same(t, h, "GetWorkdays 2025 after the imports", workdays(2025, "2025"), rpctest.Shape{Wrap: "summary", Ignore: vocabKeys})
	// Boris's own correction is untouched.
	who = b
	got := rpctest.Same(t, h, "ListDays as Boris at the end", days("2026-03"), rpctest.Shape{Wrap: "items", Ignore: vocabKeys}).([]any)
	if d := got[3].(map[string]any); d["date"] != "2026-03-04" || d["kind"] != "off" || d["source"] != "user" {
		t.Errorf("Boris's correction: %v", d)
	}
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
