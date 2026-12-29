package ibkr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// statement stands for a Flex statement: the client hands the body over as it is (invest parses it).
const statement = `<FlexQueryResponse queryName="test" type="AF"><FlexStatements count="1">
<FlexStatement accountId="U7000001" fromDate="20261119" toDate="20261119" period=""><AccountInformation accountId="U7000001" currency="EUR" />
</FlexStatement></FlexStatements></FlexQueryResponse>`

var ctx = context.Background()

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// flexServer is a fake Flex Web Service: SendRequest hands out a reference code, GetStatement
// answers "generation in progress" pending times, then the statement or a scripted error.
type flexServer struct {
	mu        sync.Mutex
	pending   int
	sendBusy  int    // SendRequest answers 1018 "too many requests" this many times first
	sendErr   string // error code for SendRequest
	getErr    string // error code for GetStatement after pending
	statement []byte
	calls     []string
}

func (f *flexServer) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		f.calls = append(f.calls, r.URL.Path)
		if q.Get("v") != "3" || r.Header.Get("User-Agent") == "" {
			t.Errorf("request without v=3 or User-Agent: %s", r.URL)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/SendRequest"):
			if q.Get("t") != "123456789012345678901234" || q.Get("q") != "987654" {
				t.Errorf("SendRequest token/query = %q/%q", q.Get("t"), q.Get("q"))
			}
			if f.sendBusy > 0 {
				f.sendBusy--
				_, _ = w.Write([]byte(`<FlexStatementResponse timestamp="x"><Status>Fail</Status><ErrorCode>1018</ErrorCode>` +
					`<ErrorMessage>Too many requests have been made from this token.</ErrorMessage></FlexStatementResponse>`))
				return
			}
			if f.sendErr != "" {
				_, _ = w.Write([]byte(`<FlexStatementResponse timestamp="x"><Status>Fail</Status><ErrorCode>` + f.sendErr +
					`</ErrorCode><ErrorMessage>Token has expired.</ErrorMessage></FlexStatementResponse>`))
				return
			}
			_, _ = w.Write([]byte(`<FlexStatementResponse timestamp="x"><Status>Success</Status><ReferenceCode>4242</ReferenceCode>` +
				`<Url>https://example.invalid/GetStatement</Url></FlexStatementResponse>`))
		case strings.HasSuffix(r.URL.Path, "/GetStatement"):
			if q.Get("q") != "4242" {
				t.Errorf("GetStatement reference = %q", q.Get("q"))
			}
			if f.pending > 0 {
				f.pending--
				_, _ = w.Write([]byte(`<FlexStatementResponse timestamp="x"><Status>Warn</Status><ErrorCode>1019</ErrorCode>` +
					`<ErrorMessage>Statement generation in progress. Please try again shortly.</ErrorMessage></FlexStatementResponse>`))
				return
			}
			if f.getErr != "" {
				_, _ = w.Write([]byte(`<FlexStatementResponse><Status>Fail</Status><ErrorCode>` + f.getErr + `</ErrorCode></FlexStatementResponse>`))
				return
			}
			_, _ = w.Write(f.statement)
		default:
			http.NotFound(w, r)
		}
	})
}

func newTestFlexClient(url string) *FlexClient {
	c := NewFlexClient(url, http.DefaultClient, WithFlexPolling(3, func(int) time.Duration { return time.Millisecond }))
	c.limiter.SetLimit(1e6)
	c.limiter.SetBurst(100)
	return c
}

func TestFlexClient(t *testing.T) {
	statement := []byte(statement)
	tests := []struct {
		name      string
		srv       *flexServer
		wantErr   func(error) bool
		wantCalls int
	}{
		{"two steps", &flexServer{statement: statement}, nil, 2},
		{"pending then ready", &flexServer{pending: 2, statement: statement}, nil, 4},
		{"still pending", &flexServer{pending: 5, statement: statement},
			func(err error) bool { return errors.Is(err, invest.ErrFlexPending) }, 4},
		{"token expired", &flexServer{sendErr: "1012"}, func(err error) bool {
			var fe *invest.FlexError
			return errors.As(err, &fe) && fe.TokenProblem() && !fe.Pending()
		}, 1},
		{"query invalid on get", &flexServer{getErr: "1014"}, func(err error) bool {
			var fe *invest.FlexError
			return errors.As(err, &fe) && fe.QueryProblem()
		}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.srv.handler(t))
			defer srv.Close()
			c := newTestFlexClient(srv.URL + "/AccountManagement/FlexWebService")
			body, err := c.Fetch(context.Background(), "123456789012345678901234", "987654", invest.FlexRange{})
			if tc.wantErr == nil {
				if err != nil || string(body) != string(statement) {
					t.Fatalf("Fetch: %v", err)
				}
			} else if err == nil || !tc.wantErr(err) {
				t.Fatalf("err = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "123456789012345678901234") {
				t.Fatal("token leaked into an error")
			}
			if len(tc.srv.calls) != tc.wantCalls {
				t.Errorf("calls = %v", tc.srv.calls)
			}
		})
	}
}

func TestFlexClientHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	_, err := newTestFlexClient(srv.URL).Fetch(context.Background(), "123456789012345678901234", "1", invest.FlexRange{})
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") || strings.Contains(err.Error(), "1234567890") {
		t.Fatalf("err = %v", err)
	}
}

func TestFlexClientRange(t *testing.T) {
	srv := &flexServer{statement: []byte(statement)}
	var fd, td string
	inner := srv.handler(t)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/SendRequest") {
			fd, td = r.URL.Query().Get("fd"), r.URL.Query().Get("td")
		}
		inner.ServeHTTP(w, r)
	}))
	defer hs.Close()
	c := newTestFlexClient(hs.URL)
	if _, err := c.Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{From: day("2025-11-21"), To: day("2026-11-19")}); err != nil {
		t.Fatal(err)
	}
	if fd != "20251121" || td != "20261119" {
		t.Errorf("fd/td = %q/%q", fd, td)
	}
	if _, err := c.Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{From: day("2025-01-01"), To: day("2026-01-01")}); !errors.Is(err, invest.ErrInvalid) {
		t.Errorf("366 days: %v", err)
	}
	// Without a range the query's own period applies.
	if _, err := c.Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{}); err != nil || fd != "" || td != "" {
		t.Errorf("no range: fd/td = %q/%q %v", fd, td, err)
	}
}

func TestFlexClientNotAvailableAndSlowPolling(t *testing.T) {
	srv := httptest.NewServer((&flexServer{sendErr: "1003"}).handler(t))
	defer srv.Close()
	_, err := newTestFlexClient(srv.URL).Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{From: day("2025-01-01"), To: day("2025-12-31")})
	var fe *invest.FlexError
	if !errors.As(err, &fe) || !fe.NotAvailable() || fe.Pending() || strings.Contains(err.Error(), "1234567890123") {
		t.Fatalf("err = %v", err)
	}
	// A year of statements takes IBKR a while: eight "in progress" answers still end in the statement.
	slow := &flexServer{pending: 8, statement: []byte(statement)}
	srv2 := httptest.NewServer(slow.handler(t))
	defer srv2.Close()
	c := NewFlexClient(srv2.URL, http.DefaultClient)
	var waited time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { waited += d; return nil }
	c.limiter.SetLimit(1e6)
	c.limiter.SetBurst(100)
	if _, err := c.Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{From: day("2025-11-21"), To: day("2026-11-19")}); err != nil {
		t.Fatal(err)
	}
	if len(slow.calls) != 10 || waited < 2*time.Minute {
		t.Errorf("calls = %d, waited %s", len(slow.calls), waited)
	}
	var total time.Duration
	for a := 1; a < c.polls; a++ {
		total += c.pollWait(a)
	}
	if total < 150*time.Second || total > 4*time.Minute {
		t.Errorf("default polling waits %s in all", total)
	}
}

func TestFlexClientPacingRetryAndTokenSafety(t *testing.T) {
	c := NewFlexClient("", http.DefaultClient)
	if c.limiter.Burst() != 1 {
		t.Errorf("burst = %d: IBKR allows one request per second", c.limiter.Burst())
	}
	// "Too many requests" on SendRequest is retried within the run.
	busy := &flexServer{sendBusy: 2, statement: []byte(statement)}
	srv := httptest.NewServer(busy.handler(t))
	defer srv.Close()
	if _, err := newTestFlexClient(srv.URL).Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{}); err != nil {
		t.Fatalf("1018 twice then ok: %v", err)
	}
	if len(busy.calls) != 4 {
		t.Errorf("calls = %v", busy.calls)
	}
	// A malformed base URL must not quote the token.
	_, err := newTestFlexClient("http://exa mple.com").Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{})
	if err == nil || strings.Contains(err.Error(), "1234567890") {
		t.Errorf("err = %v", err)
	}
}
