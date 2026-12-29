package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	drive "github.com/siriusfreak/lifeholder/sdk/ports/drive"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

// fakeDrive is an httptest Drive v3 that records the queries and answers from a fixed folder.
type fakeDrive struct {
	mu      sync.Mutex
	queries []string
	auth    []string
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var scan = map[string]any{"id": "f1", "name": "scan.pdf", "mimeType": "application/pdf", "md5Checksum": "ABCDEF",
	"size": "4", "modifiedTime": t0.Format(time.RFC3339), "parents": []string{"folder1"}}

func (f *fakeDrive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.queries = append(f.queries, r.URL.Query().Get("q"))
	f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/")
	q := r.URL.Query()
	switch {
	case path == "changes/startPageToken":
		writeJSON(w, http.StatusOK, map[string]any{"startPageToken": "7"})
	case path == "changes" && q.Get("pageToken") == "stale":
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": 400, "message": "Invalid Value"}})
	case path == "changes":
		writeJSON(w, http.StatusOK, map[string]any{"newStartPageToken": "8", "changes": []any{
			map[string]any{"changeType": "file", "file": scan},
			map[string]any{"changeType": "file", "removed": true},
			map[string]any{"changeType": "drive"},
		}})
	case path == "files" && strings.Contains(q.Get("q"), "mimeType = '"+drive.FolderMIME+"'"):
		if !strings.Contains(q.Get("q"), `name = 'Max\'s scans'`) {
			writeJSON(w, http.StatusOK, map[string]any{"files": []any{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"files": []any{map[string]any{"id": "folder1"}}})
	case path == "files":
		writeJSON(w, http.StatusOK, map[string]any{"files": []any{scan}})
	case path == "files/f1" && q.Get("alt") == "media":
		_, _ = io.WriteString(w, "%PDF")
	case path == "files/limited":
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{"code": 429, "message": "slow down"}})
	default:
		http.NotFound(w, r)
	}
}

func TestClient(t *testing.T) {
	fake := &fakeDrive{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	c, err := Factory{HTTPClient: srv.Client(), BaseURL: srv.URL}.Client(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"}))
	if err != nil {
		t.Fatal(err)
	}
	if id, err := c.FindFolder(ctx, "Max's scans"); err != nil || id != "folder1" {
		t.Fatalf("find folder: %q %v (queries %v)", id, err, fake.queries)
	}
	if _, err := c.FindFolder(ctx, "Elsewhere"); !errors.Is(err, drive.ErrFolderNotFound) {
		t.Fatalf("missing folder: %v", err)
	}
	if tok, err := c.StartPageToken(ctx); err != nil || tok != "7" {
		t.Fatalf("start token %q %v", tok, err)
	}
	files, next, start, err := c.Changes(ctx, "7")
	if err != nil || len(files) != 1 || next != "" || start != "8" || files[0].MD5 != "abcdef" || files[0].Size != 4 ||
		!files[0].ModifiedTime.Equal(t0) || files[0].Parents[0] != "folder1" {
		t.Fatalf("changes %+v %q %q %v", files, next, start, err)
	}
	if _, _, _, err := c.Changes(ctx, "stale"); !errors.Is(err, drive.ErrInvalidPageToken) {
		t.Fatalf("stale token: %v", err)
	}
	if files, _, err := c.ListFolder(ctx, "folder1", t0.Add(-time.Hour), ""); err != nil || len(files) != 1 {
		t.Fatalf("list %+v %v", files, err)
	}
	if q := fake.queries[len(fake.queries)-1]; !strings.Contains(q, "'folder1' in parents") ||
		!strings.Contains(q, "modifiedTime > '"+t0.Add(-time.Hour).Format(time.RFC3339)+"'") {
		t.Fatalf("list query %q", q)
	}
	if data, err := c.Download(ctx, "f1", 10); err != nil || string(data) != "%PDF" {
		t.Fatalf("download %q %v", data, err)
	}
	if _, err := c.Download(ctx, "f1", 2); !errors.Is(err, drive.ErrDownloadTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
	var rl *jobs.RateLimitError
	if _, err := c.Download(ctx, "limited", 10); !errors.As(err, &rl) {
		t.Fatalf("429: %v", err)
	}
	for _, a := range fake.auth {
		if a != "Bearer tok" {
			t.Fatalf("authorization %q", a)
		}
	}
}

func TestMapError(t *testing.T) {
	for name, tc := range map[string]struct {
		in   error
		want error
	}{
		"401":           {&googleapi.Error{Code: 401}, drive.ErrNeedsReauth},
		"403":           {&googleapi.Error{Code: 403}, drive.ErrNotConnected},
		"invalid_grant": {&oauth2.RetrieveError{ErrorCode: "invalid_grant"}, drive.ErrNeedsReauth},
		"token":         {errors.Join(drive.ErrNeedsReauth, errors.New("revoked")), drive.ErrNeedsReauth},
	} {
		if got := mapError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
	var rl *jobs.RateLimitError
	if !errors.As(mapError(&googleapi.Error{Code: 403, Errors: []googleapi.ErrorItem{{Reason: "userRateLimitExceeded"}}}), &rl) {
		t.Error("403 rate limit is not a rate limit")
	}
	if err := mapError(&googleapi.Error{Code: 500, Message: "file: secret.pdf"}); strings.Contains(err.Error(), "secret") {
		t.Errorf("api error text leaks: %v", err)
	}
}

// api answers every request with a start page token and records where it went.
type api struct {
	mu    sync.Mutex
	calls []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, r.URL.Host+r.URL.Path)
	a.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"startPageToken":"` + strconv.Itoa(42) + `"}`)), Request: r}, nil
}

// TestPlugin: the plugin contributes the storage API, which reaches Drive through the host's client
// on Google's API host only.
func TestPlugin(t *testing.T) {
	a := &api{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: a})
	var ls []drive.FolderLink
	for _, c := range host.Contributions[drive.FolderLink](b.Graph) {
		ls = append(ls, c.Value)
	}
	if len(ls) != 1 || ls[0].Provider != "gdrive" || ls[0].Clients == nil {
		t.Fatalf("contributions = %+v", ls)
	}
	c, err := ls[0].Clients.Client(context.Background(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "at"}))
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := c.StartPageToken(context.Background()); err != nil || tok != "42" {
		t.Fatalf("start token %q %v", tok, err)
	}
	if len(a.calls) != 1 || a.calls[0] != "www.googleapis.com/drive/v3/changes/startPageToken" {
		t.Fatalf("calls = %v", a.calls)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}
