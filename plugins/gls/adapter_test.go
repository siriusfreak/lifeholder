package gls

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// The adapter against a fake of Track & Trace: a synthetic fixture, made-up numbers, no network.

var berlin = func() *time.Location {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return l
}()

// fakeAPI is a carrier endpoint answering from a script; it records requests. No network.
type fakeAPI struct {
	mu      sync.Mutex
	status  int
	ctype   string
	body    string
	headers map[string]string
	reqs    []recorded
	srv     *httptest.Server
}

type recorded struct {
	method, path, query, body string
	header                    http.Header
}

func newFakeAPI(t *testing.T, status int, ctype, body string) *fakeAPI {
	f := &fakeAPI{status: status, ctype: ctype, body: body}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, string(raw), r.Header.Clone()})
		status, ctype, body, headers := f.status, f.ctype, f.body, f.headers
		f.mu.Unlock()
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		if ctype != "" {
			w.Header().Set("Content-Type", ctype)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) set(status int, ctype, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.ctype, f.body = status, ctype, body
}

func (f *fakeAPI) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeAPI) last() recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGLSTrack(t *testing.T) {
	f := newFakeAPI(t, 200, "application/json", readFixture(t, "gls_tracking.json"))
	g := New(Config{User: "user", Password: "secret", BaseURL: f.srv.URL + "/", MinInterval: time.Millisecond, Location: berlin})
	st, evs, err := g.Track(context.Background(), "99999999990")
	if err != nil {
		t.Fatal(err)
	}
	r := f.last()
	if u, p, ok := (&http.Request{Header: r.header}).BasicAuth(); !ok || u != "user" || p != "secret" || r.path != "/tracking/references/99999999990" {
		t.Errorf("request = %+v", r)
	}
	if len(evs) != 4 || evs[0].Code != shipments.StatusPending || evs[2].Code != shipments.StatusOutForDelivery || evs[2].Location != "Musterstadt" {
		t.Errorf("events = %+v", evs)
	}
	if st.Code != shipments.StatusDelivered || st.At == nil || !st.At.Equal(time.Date(2026, 11, 18, 12, 5, 0, 0, berlin)) {
		t.Errorf("status = %+v", st)
	}
	f.set(404, "application/json", `{}`)
	if _, _, err := g.Track(context.Background(), "99999999990"); !errors.Is(err, shipments.ErrUnknownNumber) {
		t.Errorf("404: %v", err)
	}
	f.set(401, "application/json", `{}`)
	if _, _, err := g.Track(context.Background(), "99999999990"); err == nil || !strings.Contains(err.Error(), "credentials rejected") {
		t.Errorf("401: %v", err)
	}
	var off *shipments.UnavailableError
	if _, _, err := g.Track(context.Background(), "99999999990"); !errors.As(err, &off) || f.calls() != 3 {
		t.Errorf("after 401: %v (%d calls)", err, f.calls())
	}
}
