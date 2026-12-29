package share

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A ZIP that holds a file which cannot carry a stamp is logged unstamped, not watermarked=true.
func TestZipWatermarkFlag(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	pdf := f.addDoc(t, a, scope.Private, "upload", "Gehaltsabrechnung", "application/pdf", pdfFixture(t))
	txt := f.addDoc(t, a, scope.Private, "upload", "Notiz", "text/plain", []byte("hallo"))
	mixed, err := f.svc.Create(ctx, a, Input{Recipient: "Vermieter", Purpose: PurposeFlat, Watermark: true,
		Documents: []uuid.UUID{pdf, txt}})
	if err != nil {
		t.Fatal(err)
	}
	stamped, err := f.svc.Create(ctx, a, Input{Recipient: "Vermieter", Purpose: PurposeFlat, Watermark: true,
		Documents: []uuid.UUID{pdf}})
	if err != nil {
		t.Fatal(err)
	}
	cl := f.client()
	zipFlag := func(c Created) *bool {
		t.Helper()
		if r := f.post(t, cl, PublicPrefix+tokenOfURL(t, c.URL)+"/all.zip", ""); readAll(t, r) == "" || r.StatusCode != http.StatusOK {
			t.Fatalf("zip %d", r.StatusCode)
		}
		d, err := f.svc.Get(ctx, a, c.Detail.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range d.Log {
			if l.Action == ActionDownloadAll {
				return l.Watermarked
			}
		}
		t.Fatal("no download_all row")
		return nil
	}
	if wm := zipFlag(mixed); wm == nil || *wm {
		t.Fatalf("mixed zip logged watermarked=%v", wm)
	}
	if wm := zipFlag(stamped); wm == nil || !*wm {
		t.Fatalf("stamped zip logged watermarked=%v", wm)
	}
}

// HEAD on the link (mail scanners, link previews) is not an opening.
func TestHeadIsNotAView(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	doc := f.addDoc(t, a, scope.Private, "upload", "Schufa", "application/pdf", pdfFixture(t))
	c, err := f.svc.Create(ctx, a, Input{Recipient: "Vermieter", Purpose: PurposeFlat, Documents: []uuid.UUID{doc}})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodHead, f.srv.URL+PublicPrefix+tokenOfURL(t, c.URL), nil)
	r, err := f.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, r)
	if r.StatusCode != http.StatusOK || r.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("head %d %v", r.StatusCode, r.Header)
	}
	d, err := f.svc.Get(ctx, a, c.Detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Views != 0 || len(d.Log) != 0 || d.LastAccessAt != nil {
		t.Fatalf("HEAD counted: views %d, log %+v", d.Views, d.Log)
	}
}

// With every build slot taken, a download waits and then answers 503 instead of piling up in memory.
func TestDownloadConcurrencyCap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	doc := f.addDoc(t, a, scope.Private, "upload", "Schufa", "application/pdf", pdfFixture(t))
	c, err := f.svc.Create(ctx, a, Input{Recipient: "Vermieter", Purpose: PurposeFlat, Documents: []uuid.UUID{doc}})
	if err != nil {
		t.Fatal(err)
	}
	prev := buildWait
	buildWait = 50 * time.Millisecond
	t.Cleanup(func() { buildWait = prev })

	h := &publicHandler{svc: f.svc, logger: discard, builds: make(chan struct{}, maxBuilds)}
	for range maxBuilds {
		h.builds <- struct{}{}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /share/{token}/files/{item}", h.file)
	mux.HandleFunc("POST /share/{token}/all.zip", h.zip)
	f.srv = httptest.NewServer(httpx.ClientAddr(httpx.MustTrustedProxies(httpx.DefaultTrustedProxies), nil)(RedactPath(mux)))
	t.Cleanup(f.srv.Close)

	base := PublicPrefix + tokenOfURL(t, c.URL)
	cl := f.client()
	for _, p := range []string{base + "/files/" + c.Detail.Entries[0].ID.String(), base + "/all.zip"} {
		r := f.post(t, cl, p, "")
		if body := readAll(t, r); r.StatusCode != http.StatusServiceUnavailable || r.Header.Get("Retry-After") == "" || body == "" {
			t.Fatalf("%s: %d", p, r.StatusCode)
		}
	}
	d, _ := f.svc.Get(ctx, a, c.Detail.ID)
	if d.Downloads != 0 {
		t.Fatalf("busy answer counted %d downloads", d.Downloads)
	}
	// A freed slot serves the next request.
	<-h.builds
	if r := f.post(t, cl, base+"/all.zip", ""); readAll(t, r) == "" || r.StatusCode != http.StatusOK {
		t.Fatalf("after release %d", r.StatusCode)
	}
	if len(h.builds) != maxBuilds-1 {
		t.Fatalf("slot leaked: %d", len(h.builds))
	}
}

// A to-do that fails after the link was revoked is caught up by the next run and found by the fan-out.
func TestExpiryTodoCatchUp(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	doc := f.addDoc(t, a, scope.Private, "upload", "Lohnsteuerbescheinigung", "application/pdf", pdfFixture(t))
	for _, r := range []string{"Steuerberater", "Versicherung"} {
		if _, err := f.svc.Create(ctx, a, Input{Recipient: r, Purpose: PurposeTax, Days: 1, Documents: []uuid.UUID{doc}}); err != nil {
			t.Fatal(err)
		}
	}
	f.clock.Advance(25 * time.Hour)
	f.tasks.mu.Lock()
	f.tasks.fail = 1
	f.tasks.mu.Unlock()
	if _, err := f.svc.Expire(ctx, a); err == nil {
		t.Fatal("expire with failing tasks succeeded")
	}
	if n := len(f.tasks.byPrefix(a, "share.expired:")); n != 0 {
		t.Fatalf("to-dos after failed run: %d", n)
	}
	// The hourly fan-out still picks the creator although no link is due any more.
	pw := &PeriodicWorker{db: f.db, ins: f.jobs}
	if err := pw.Work(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if args := f.jobs.expireArgs(); len(args) != 1 || args[0].Scope() != a {
		t.Fatalf("fan-out %+v", args)
	}
	res, err := f.svc.Expire(ctx, a)
	if err != nil || res.Expired != 0 {
		t.Fatalf("retry %+v %v", res, err)
	}
	if n := len(f.tasks.byPrefix(a, "share.expired:")); n != 2 {
		t.Fatalf("to-dos after retry: %d", n)
	}
	// Nothing left to catch up: the fan-out is quiet again.
	f.jobs.args = nil
	if err := pw.Work(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if args := f.jobs.expireArgs(); len(args) != 0 {
		t.Fatalf("fan-out after catch-up %+v", args)
	}
}
