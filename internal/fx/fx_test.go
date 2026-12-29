package fx

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

const histCSV = "Date,USD,JPY,RUB,CYP,\n" +
	"2026-11-20,1.0500,161.20,N/A,N/A,\n" +
	"2026-11-19,1.0400,160.10,N/A,N/A,\n" +
	"2022-03-01,1.1162,128.50,117.30,N/A,\n" +
	"2001-01-02,0.9423,108.20,26.40,0.57,\n"

const daysXML = `<?xml version="1.0" encoding="UTF-8"?>
<gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref">
	<gesmes:subject>Reference rates</gesmes:subject>
	<Cube>
		<Cube time="2026-11-23"><Cube currency="USD" rate="1.0600"/><Cube currency="JPY" rate="162.00"/></Cube>
		<Cube time="2026-11-20"><Cube currency="USD" rate="1.0500"/><Cube currency="XX1" rate="2"/></Cube>
	</Cube>
</gesmes:Envelope>`

func zipped(t *testing.T, name, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseHistory(t *testing.T) {
	q, err := parseHistZip(zipped(t, "eurofxref-hist.csv", histCSV))
	if err != nil {
		t.Fatal(err)
	}
	if len(q["USD"]) != 3 || len(q["JPY"]) != 3 || len(q["RUB"]) != 1 || q["CYP"] != nil {
		t.Fatalf("parsed %v", q)
	}
	if _, ok := q["EUR"]; ok {
		t.Error("EUR quoted")
	}
	if _, err := parseHistCSV(strings.NewReader("Foo,USD\n")); err == nil {
		t.Error("a file without a Date column parsed")
	}
}

func TestParseXML(t *testing.T) {
	q, err := parseXML(strings.NewReader(daysXML))
	if err != nil {
		t.Fatal(err)
	}
	if len(q["USD"]) != 2 || len(q["JPY"]) != 1 || q["XX1"] != nil {
		t.Fatalf("parsed %v", q)
	}
	if _, err := parseXML(strings.NewReader("<x/>")); err == nil {
		t.Error("an empty file parsed")
	}
}

func TestECBFetchesTheRightFile(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/base/eurofxref-hist.zip":
			_, _ = w.Write(zipped(t, "eurofxref-hist.csv", histCSV))
		case "/base/eurofxref-hist-90d.xml":
			_, _ = io.WriteString(w, daysXML)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	e := ECB{Base: srv.URL + "/base/", Client: srv.Client()}
	full, err := e.Fetch(t.Context(), true)
	if err != nil || len(full["USD"]) != 3 {
		t.Fatal(full, err)
	}
	part, err := e.Fetch(t.Context(), false)
	if err != nil || len(part["USD"]) != 2 {
		t.Fatal(part, err)
	}
	if _, err := (ECB{Base: srv.URL + "/nope", Client: srv.Client()}).Fetch(t.Context(), false); err == nil {
		t.Error("a 404 was not an error")
	}
	if len(paths) != 3 || paths[0] != "/base/eurofxref-hist.zip" || paths[1] != "/base/eurofxref-hist-90d.xml" {
		t.Fatalf("paths %v", paths)
	}
}

func TestExpectedLatest(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	for _, tc := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 11, 20, 17, 0, 0, 0, berlin), "2026-11-20"}, // Friday after the fixing
		{time.Date(2026, 11, 20, 10, 0, 0, 0, berlin), "2026-11-19"}, // Friday morning
		{time.Date(2026, 11, 22, 12, 0, 0, 0, berlin), "2026-11-20"}, // Sunday
		{time.Date(2026, 11, 23, 9, 0, 0, 0, berlin), "2026-11-20"},  // Monday morning
	} {
		if got := expectedLatest(tc.now).Format(time.DateOnly); got != tc.want {
			t.Errorf("%v: %s, want %s", tc.now, got, tc.want)
		}
	}
}

type fakeFetcher struct {
	mu    sync.Mutex
	calls []bool
	q     map[string][]fxport.Quote
	err   error
}

func (f *fakeFetcher) Fetch(_ context.Context, full bool) (map[string][]fxport.Quote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, full)
	return f.q, f.err
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

// countingDB counts the system transactions (§9.1: only the sync job may take one).
type countingDB struct {
	*dbtest.DB
	mu     sync.Mutex
	system int
}

func (c *countingDB) AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error {
	c.mu.Lock()
	c.system++
	c.mu.Unlock()
	return c.DB.AsSystem(ctx, reason, fn)
}

func (c *countingDB) systemTxs() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.system
}

func newService(t *testing.T, f Fetcher, now time.Time) (*Service, *countingDB) {
	t.Helper()
	d := &countingDB{DB: dbtest.New(t)}
	m, err := New(Deps{DB: d, Fetcher: f, Clock: fixedClock{now}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	return m.Service(), d
}

func TestSyncStoresAndSkipsWhenCurrent(t *testing.T) {
	q, err := parseHistZip(zipped(t, "h.csv", histCSV))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeFetcher{q: q}
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC) // Saturday: Friday's fixing is current
	svc, d := newService(t, f, now)
	ctx := t.Context()
	hooks := 0
	svc.OnHistoryLoaded(func(context.Context) error { hooks++; return nil })

	res, err := svc.Sync(ctx, false)
	if err != nil || res.Skipped || !res.Full || res.Changed != 7 {
		t.Fatalf("first sync %+v %v", res, err)
	}
	if hooks != 1 {
		t.Fatalf("history hook ran %d times after the first load", hooks)
	}
	res, err = svc.Sync(ctx, false)
	if err != nil || !res.Skipped {
		t.Fatalf("second sync %+v %v", res, err)
	}
	// Forced: the 90-day file; unchanged rows are not rewritten.
	res, err = svc.Sync(ctx, true)
	if err != nil || res.Full || res.Changed != 0 || len(f.calls) != 2 {
		t.Fatalf("forced sync %+v %v %v", res, err, f.calls)
	}
	if hooks != 1 {
		t.Fatalf("history hook ran again on a recent-file sync (%d)", hooks)
	}

	h := d.SeedHousehold(t)
	systemAfterSync := d.systemTxs()
	tb, err := svc.Table(ctx, h.A, []string{"usd", "EUR"}, day("2026-11-21"), day("2026-11-22"))
	if err != nil {
		t.Fatal(err)
	}
	eur, rq, ok := tb.ToEUR(decimal.NewFromInt(105), "USD", day("2026-11-22"))
	if !ok || !eur.Equal(decimal.NewFromInt(100)) || !rq.Day.Equal(day("2026-11-20")) {
		t.Fatalf("converted %s %v %v", eur, rq, ok)
	}

	st, err := svc.Status(ctx, h.A)
	if err != nil || st.Latest == nil || !st.Latest.Equal(day("2026-11-20")) || len(st.Currencies) != 2 || !st.Enabled {
		t.Fatalf("status %+v %v", st, err)
	}

	rates, err := svc.Rates(ctx, h.A, "USD", day("2026-11-01"), day("2026-11-21"))
	if err != nil || len(rates) != 2 || !rates["2026-11-19"].Equal(decimal.RequireFromString("1.04")) {
		t.Fatalf("rates %v %v", rates, err)
	}
	if r, err := svc.Rates(ctx, h.A, "CHF", day("2026-11-01"), day("2026-11-21")); err != nil || len(r) != 0 {
		t.Fatalf("unknown currency %v %v", r, err)
	}

	if qs, err := svc.Series(ctx, h.B, "USD", day("2026-11-01"), day("2026-11-21")); err != nil || len(qs) != 2 {
		t.Fatalf("series %v %v", qs, err)
	}
	// The reads ran in the member's scope: no system transaction (§9.1).
	if n := d.systemTxs(); n != systemAfterSync {
		t.Fatalf("reads took %d system transactions", n-systemAfterSync)
	}
	if _, err := svc.Table(ctx, scope.Scope{}, []string{"USD"}, day("2026-11-21"), day("2026-11-22")); err == nil {
		t.Fatal("an unscoped read was served")
	}

	// A scoped member may read the rates; an unscoped session sees none; the app role cannot write.
	var n int
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM fx_rates`).Scan(&n)
	}); err != nil || n != 7 {
		t.Fatalf("scoped read %d %v", n, err)
	}
	if err := d.Unscoped(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM fx_rates`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("unscoped read %d %v", n, err)
	}
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO fx_rates (currency, day, per_eur) VALUES ('CHF', '2026-11-20', 0.93)`)
		return err
	}); err == nil {
		t.Fatal("the app role wrote a rate")
	}
}

func TestRatesFailWhileNotSynced(t *testing.T) {
	svc, d := newService(t, nil, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC))
	h := d.SeedHousehold(t)
	if _, err := svc.Rates(t.Context(), h.A, "USD", day("2026-11-01"), day("2026-11-21")); !errors.Is(err, ErrNotSynced) {
		t.Fatalf("err %v", err)
	}
	res, err := svc.Sync(t.Context(), true)
	if err != nil || !res.Skipped {
		t.Fatalf("sync without a fetcher %+v %v", res, err)
	}
}

func TestSyncError(t *testing.T) {
	f := &fakeFetcher{err: errors.New("boom")}
	svc, _ := newService(t, f, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC))
	if _, err := svc.Sync(t.Context(), false); err == nil {
		t.Fatal("no error")
	}
}
