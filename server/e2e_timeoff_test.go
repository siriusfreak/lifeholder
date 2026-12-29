package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// TestEndToEndTimeOffUpload (roadmap X8): the web's path for a time-off export. The file goes to
// the generic upload endpoint, ImportHiBobFile imports it by token through the hibob plugin's
// reader (source hibob) or the timeoff plugin's (source timeoff), and a token works once.
func TestEndToEndTimeOffUpload(t *testing.T) {
	e := newE2E(t)
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	upload := func(csv string) string {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", "time-off.csv")
		_, _ = fw.Write([]byte(csv))
		_ = mw.Close()
		var up plugin.UploadAnswer
		anna.json(http.MethodPost, plugin.UploadsPath, &body, mw.FormDataContentType(), http.StatusCreated, &up)
		return up.Token
	}
	rpc := func(procedure, body string, want int, out any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/lifeholder.calendar.v1.CalendarService/"+procedure, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+anna.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set(httpx.CSRFHeader, "1")
		req.Header.Set("Origin", e2eOrigin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d: %s", procedure, body, resp.StatusCode, want, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	importFile := func(body string, want int) map[string]any {
		var out map[string]any
		rpc("ImportHiBobFile", body, want, &out)
		return out
	}
	tok := upload("Policy type;Start date;End date;Duration;Status\nHoliday;02/03/2026;04/03/2026;3 days;Approved\n")
	if out := importFile(`{"uploadToken":"`+tok+`"}`, http.StatusOK); out["imported"] != float64(1) {
		t.Fatalf("hibob export: %v", out)
	}
	importFile(`{"uploadToken":"`+tok+`"}`, http.StatusNotFound)
	tok = upload("Type,Start date,End date,Status\nSick,2026-04-01,2026-04-01,Approved\n")
	if out := importFile(`{"uploadToken":"`+tok+`","source":"timeoff"}`, http.StatusOK); out["imported"] != float64(1) {
		t.Fatalf("generic export: %v", out)
	}
	var src struct {
		Sources struct {
			Evidence []struct {
				SourceKey string `json:"source_key"`
			} `json:"evidence"`
		} `json:"sources"`
	}
	rpc("GetWorkdaySources", `{}`, http.StatusOK, &src)
	keys := map[string]int{}
	for _, ev := range src.Sources.Evidence {
		keys[ev.SourceKey]++
	}
	if keys["hibob"] != 1 || keys["timeoff"] != 1 {
		t.Fatalf("evidence by source: %v", keys)
	}
	importFile(`{"uploadToken":"x","source":"nosuch"}`, http.StatusServiceUnavailable)
}
