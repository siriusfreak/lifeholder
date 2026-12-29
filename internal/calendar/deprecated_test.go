package calendar

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// The deprecated export upload paths say so and log each use; nothing else does.
func TestDeprecatedUploadPaths(t *testing.T) {
	var logs bytes.Buffer
	h := deprecatedPaths(slog.New(slog.NewTextHandler(&logs, nil)))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for path, deprecated := range map[string]bool{
		"/api/calendar/sources/hibob-file":         true,
		"/api/calendar/sources/hibob-file/uploads": true,
		"/api/calendar/sources/hibob-curl":         false,
		"/api/uploads":                             false,
	} {
		logs.Reset()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		got := rec.Header().Get("Deprecation") == deprecatedSince &&
			rec.Header().Get("Link") == `</api/uploads>; rel="successor-version"` && strings.Contains(logs.String(), path)
		if got != deprecated || rec.Code != http.StatusNoContent || !deprecated && (rec.Header().Get("Deprecation") != "" || logs.Len() > 0) {
			t.Errorf("%s: deprecated %v, headers %v, log %q", path, got, rec.Header(), logs.String())
		}
	}
}

// Mount puts both deprecated paths behind the marker (the answer itself does not matter here: no
// caller, no service).
func TestMountMarksDeprecatedPaths(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(nil), slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, path := range []string{"/api/calendar/sources/hibob-file", UploadPath} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("x")))
		if rec.Header().Get("Deprecation") != deprecatedSince {
			t.Errorf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/calendar/sources/hibob-curl", strings.NewReader("{}")))
	if rec.Header().Get("Deprecation") != "" {
		t.Errorf("hibob-curl marked deprecated: %v", rec.Header())
	}
}
