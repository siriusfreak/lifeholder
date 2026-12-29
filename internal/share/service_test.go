package share

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	insertBundleRow := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO share_bundles (owner_id, household_id, visibility, title, recipient, purpose,
				token_hash, token_hint, expires_at)
			VALUES ($1, $2, $3, 't', 'r', 'other', $4, 'abcd', now() + interval '1 day') RETURNING id`,
			s.UserID, s.HouseholdID, string(v), hashToken(uuid.NewString())).Scan(&id)
		return id, err
	}
	t.Run("bundles", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insertBundleRow, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM share_bundles WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}, dbtest.PrivateOnly())
	})
	t.Run("items", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			b, err := insertBundleRow(ctx, tx, s, scope.Private)
			if err != nil {
				return b, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO share_items (owner_id, household_id, visibility, bundle_id, position, kind,
					summary_kind, summary_key, title, filename, mime, snapshot)
				VALUES ($1, $2, $3, $4, 0, 'summary', 'tax_sheet', '2025', 't', 't.html', 'text/html', 'x') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), b).Scan(&id)
			return id, err
		}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM share_items WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}, dbtest.PrivateOnly())
	})
	t.Run("log", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			b, err := insertBundleRow(ctx, tx, s, scope.Private)
			if err != nil {
				return b, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO share_access_log (owner_id, household_id, visibility, bundle_id, action, ip_prefix)
				VALUES ($1, $2, $3, $4, 'view', '203.0.113.0/24') RETURNING id`, s.UserID, s.HouseholdID, string(v), b).Scan(&id)
			return id, err
		}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM share_access_log WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}, dbtest.PrivateOnly())
	})
	t.Run("no full address in the log", func(t *testing.T) {
		h := d.SeedHousehold(t)
		err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
			b, err := insertBundleRow(ctx, tx, h.A, scope.Private)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO share_access_log (owner_id, household_id, bundle_id, action, ip_prefix)
				VALUES ($1, $2, $3, 'view', '203.0.113.77')`, h.A.UserID, h.A.HouseholdID, b)
			return err
		})
		if err == nil {
			t.Fatal("a full address was stored")
		}
	})
}

func pdfFixture(t *testing.T) []byte {
	t.Helper()
	pdf, err := testStamper{}.ImageToPDF(context.Background(), testPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	return pdf
}

func TestCreateRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	own := f.addDoc(t, a, scope.Private, "upload", "Gehaltsabrechnung Oktober", "application/pdf", pdfFixture(t))
	spousePrivate := f.addDoc(t, b, scope.Private, "upload", "Spouse private", "application/pdf", []byte("%PDF-1.4"))
	spouseShared := f.addDoc(t, b, scope.Household, "upload", "Mietvertrag", "application/pdf", []byte("%PDF-1.4 x"))
	ownMail := f.addDoc(t, a, scope.Private, "gmail", "Schufa Auskunft", "application/pdf", []byte("%PDF-1.4 m"))
	spouseMail := f.addDoc(t, b, scope.Household, "gmail", "Spouse mail invoice", "application/pdf", []byte("%PDF-1.4 sm"))

	in := func(docs ...uuid.UUID) Input {
		return Input{Recipient: "Hausverwaltung Müller", Purpose: PurposeFlat, Documents: docs, Watermark: true}
	}
	if _, err := f.svc.Create(ctx, a, in(spousePrivate)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("spouse's private document: %v", err)
	}
	if _, err := f.svc.Create(ctx, a, in(ownMail)); !errors.Is(err, ErrMailConfirm) {
		t.Fatalf("own mail document without confirmation: %v", err)
	}
	if _, err := f.svc.Create(ctx, a, in(spouseMail)); !errors.Is(err, ErrMailForeign) {
		t.Fatalf("spouse's mail document: %v", err)
	}
	bad := in(own)
	bad.Days = 91
	if _, err := f.svc.Create(ctx, a, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("91 days: %v", err)
	}
	bad = in(own)
	bad.PIN = "12"
	if _, err := f.svc.Create(ctx, a, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short pin: %v", err)
	}
	if _, err := f.svc.Create(ctx, a, in()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty bundle: %v", err)
	}

	ok := in(own, spouseShared, ownMail, own)
	ok.ConfirmMail = []uuid.UUID{ownMail}
	ok.Summaries = []SummaryRef{{Kind: SummaryTaxSheet, Key: "2025"}}
	c, err := f.svc.Create(ctx, a, ok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.URL, "https://lh.example/share/") || !tokenPattern.MatchString(tokenOfURL(t, c.URL)) {
		t.Fatalf("url %q", c.URL)
	}
	d := c.Detail
	if d.State != StatusActive || d.Title != "Unterlagen für die Wohnungsbewerbung" || len(d.Entries) != 4 {
		t.Fatalf("detail %+v", d)
	}
	if !d.ExpiresAt.Equal(f.clock.Now().Add(14 * 24 * time.Hour)) {
		t.Fatalf("expires %v", d.ExpiresAt)
	}
	if !d.Entries[2].FromMail || d.Entries[0].FromMail || d.Entries[3].Kind != KindSummary || !d.Entries[3].Available {
		t.Fatalf("entries %+v", d.Entries)
	}
	// The token is never stored in clear.
	var n int
	_ = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM share_bundles WHERE token_hash = $1`, hashToken(tokenOfURL(t, c.URL))).Scan(&n)
	})
	if n != 1 {
		t.Fatal("token hash not stored")
	}

	// The spouse sees nothing of it.
	if bs, err := f.svc.List(ctx, b); err != nil || len(bs) != 0 {
		t.Fatalf("spouse list: %v %v", bs, err)
	}
	if _, err := f.svc.Get(ctx, b, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse get: %v", err)
	}
	if _, err := f.svc.Revoke(ctx, b, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse revoke: %v", err)
	}

	// Candidates: the spouse's mail document is listed as not allowed, the spouse's private one not at all.
	cs, err := f.svc.Candidates(ctx, a, DocFilter{})
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[uuid.UUID]bool{}
	for _, c := range cs {
		allowed[c.ID] = c.Allowed
	}
	if _, seen := allowed[spousePrivate]; seen || allowed[spouseMail] || !allowed[ownMail] || !allowed[spouseShared] {
		t.Fatalf("candidates %v", allowed)
	}
	opts, err := f.svc.SummaryOptions(ctx, a)
	if err != nil || len(opts) != 1 {
		t.Fatalf("summaries %v %v", opts, err)
	}
}

func TestPublicLink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	pdf := pdfFixture(t)
	payslip := f.addDoc(t, a, scope.Private, "upload", "Gehaltsabrechnung Oktober", "application/pdf", pdf)
	scan := f.addDoc(t, a, scope.Private, "upload", "Personalausweis", "image/png", testPNG(t))
	lease := f.addDoc(t, b, scope.Household, "upload", "Mietvertrag", "application/pdf", pdf)
	c, err := f.svc.Create(ctx, a, Input{Recipient: "Иван Петров", Purpose: PurposeFlat, Lang: "de", Watermark: true,
		Note: "Bitte bis Freitag", Documents: []uuid.UUID{payslip, scan, lease},
		Summaries: []SummaryRef{{Kind: SummaryTaxSheet, Key: "2025"}}})
	if err != nil {
		t.Fatal(err)
	}
	token := tokenOfURL(t, c.URL)
	base := PublicPrefix + token
	cl := f.client()

	r := f.get(t, cl, base)
	body := readAll(t, r)
	if r.StatusCode != http.StatusOK || !strings.Contains(body, "Gehaltsabrechnung Oktober") || !strings.Contains(body, "Иван Петров") ||
		!strings.Contains(body, "Personalausweis.pdf") || !strings.Contains(body, "Bitte bis Freitag") {
		t.Fatalf("page %d: %s", r.StatusCode, body)
	}
	if csp := r.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Fatalf("csp %q", csp)
	}
	if r.Header.Get("Cache-Control") != "private, no-store" || r.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers %v", r.Header)
	}

	// The PDF is stamped and still one page.
	r = f.post(t, cl, base+"/files/"+c.Detail.Entries[0].ID.String(), "")
	got := readAll(t, r)
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(got, "%PDF") {
		t.Fatalf("file %d %s", r.StatusCode, r.Header.Get("Content-Type"))
	}
	if got == string(pdf) {
		t.Fatal("pdf not stamped")
	}
	if !strings.Contains(r.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("disposition %q", r.Header.Get("Content-Disposition"))
	}
	if n, err := api.PageCount(ctx, strings.NewReader(got), model.NewStatelessConfiguration()); err != nil || n != 1 {
		t.Fatalf("stamped pages %d %v", n, err)
	}
	// The scan becomes a stamped PDF.
	r = f.post(t, cl, base+"/files/"+c.Detail.Entries[1].ID.String(), "")
	got = readAll(t, r)
	if r.StatusCode != http.StatusOK || !strings.HasPrefix(got, "%PDF") || !strings.Contains(r.Header.Get("Content-Disposition"), "Personalausweis.pdf") {
		t.Fatalf("scan %d %q", r.StatusCode, r.Header.Get("Content-Disposition"))
	}
	// The summary is inline HTML with the band, sandboxed.
	r = f.post(t, cl, base+"/files/"+c.Detail.Entries[3].ID.String(), "")
	got = readAll(t, r)
	if r.StatusCode != http.StatusOK || !strings.Contains(got, `<body class="a"><div`) || !strings.Contains(got, "Nur für Иван Петров, 21.11.2026") ||
		!strings.Contains(r.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("summary %d %s", r.StatusCode, got)
	}

	// The spouse makes the lease private again: it is no longer delivered.
	f.setVisibility(t, b, lease, scope.Private)
	r = f.post(t, cl, base+"/files/"+c.Detail.Entries[2].ID.String(), "")
	if readAll(t, r); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unshared lease: %d", r.StatusCode)
	}
	r = f.get(t, cl, base)
	if body := readAll(t, r); strings.Contains(body, "Mietvertrag") {
		t.Fatal("unshared lease still listed")
	}

	// ZIP of what is left.
	r = f.post(t, cl, base+"/all.zip", "")
	got = readAll(t, r)
	zr, err := zip.NewReader(bytes.NewReader([]byte(got)), int64(len(got)))
	if err != nil || len(zr.File) != 3 {
		t.Fatalf("zip %v %v", zr, err)
	}

	// Unknown and malformed tokens are 404 alike.
	for _, p := range []string{PublicPrefix + strings.Repeat("A", 43), PublicPrefix + "short"} {
		if r := f.get(t, cl, p); readAll(t, r) == "" || r.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %d", p, r.StatusCode)
		}
	}

	d, err := f.svc.Get(ctx, a, c.Detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Views != 2 || d.Downloads != 6 || d.Entries[2].Available {
		t.Fatalf("counters views=%d downloads=%d entries=%+v", d.Views, d.Downloads, d.Entries)
	}
	actions := map[string]int{}
	for _, l := range d.Log {
		actions[l.Action]++
		if l.IPPrefix != "203.0.113.0/24" && l.IPPrefix != "2001:db8:abcd::/48" {
			t.Fatalf("ip prefix %q", l.IPPrefix)
		}
	}
	if actions[ActionView] != 2 || actions[ActionDownload] != 3 || actions[ActionDownloadAll] != 1 {
		t.Fatalf("log %v", actions)
	}

	// Revoked: 410, logged as refused.
	if _, err := f.svc.Revoke(ctx, a, d.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.get(t, cl, base); readAll(t, r) == "" || r.StatusCode != http.StatusGone {
		t.Fatalf("revoked: %d", r.StatusCode)
	}
	if err := f.svc.Delete(ctx, a, d.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPIN(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	doc := f.addDoc(t, a, scope.Private, "upload", "Steuerbescheid", "application/pdf", pdfFixture(t))
	c, err := f.svc.Create(ctx, a, Input{Recipient: "Kanzlei Schmidt", Purpose: PurposeTax, PIN: "4711", Watermark: true,
		Documents: []uuid.UUID{doc}})
	if err != nil {
		t.Fatal(err)
	}
	base := PublicPrefix + tokenOfURL(t, c.URL)
	cl := f.client()
	r := f.get(t, cl, base)
	if body := readAll(t, r); r.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="pin"`) || strings.Contains(body, "Steuerbescheid") {
		t.Fatalf("pin form %d %s", r.StatusCode, body)
	}
	// A file without the PIN cookie is refused too.
	if r := f.post(t, cl, base+"/files/"+c.Detail.Entries[0].ID.String(), ""); readAll(t, r) == "" || r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("file without pin: %d", r.StatusCode)
	}
	r = f.post(t, cl, base+"/unlock", "pin=0000")
	if body := readAll(t, r); r.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "falsch") {
		t.Fatalf("wrong pin %d", r.StatusCode)
	}
	r = f.post(t, cl, base+"/unlock", "pin=4711")
	readAll(t, r)
	if r.StatusCode != http.StatusSeeOther || len(r.Cookies()) != 1 {
		t.Fatalf("right pin %d %v", r.StatusCode, r.Cookies())
	}
	ck := r.Cookies()[0]
	if !ck.HttpOnly || ck.Path != base {
		t.Fatalf("cookie %+v", ck)
	}
	if r := f.get(t, cl, base, ck); readAll(t, r) == "" || r.StatusCode != http.StatusOK {
		t.Fatalf("with cookie %d", r.StatusCode)
	}
	// A forged cookie does not open it; neither does a stale one.
	if r := f.get(t, cl, base, &http.Cookie{Name: unlockCookie, Value: ck.Value[:len(ck.Value)-2] + "AA"}); readAll(t, r) == "" || r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged %d", r.StatusCode)
	}
	f.clock.Advance(13 * time.Hour)
	if r := f.get(t, cl, base, ck); readAll(t, r) == "" || r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale %d", r.StatusCode)
	}
	// Ten wrong PINs in all lock the link and tell the creator.
	for i := 1; i < MaxPINFailures; i++ {
		readAll(t, f.post(t, cl, base+"/unlock", "pin=9999"))
	}
	if r := f.post(t, cl, base+"/unlock", "pin=4711"); readAll(t, r) == "" || r.StatusCode != http.StatusGone {
		t.Fatalf("after lock %d", r.StatusCode)
	}
	d, err := f.svc.Get(ctx, a, c.Detail.ID)
	if err != nil || d.State != StatusLocked {
		t.Fatalf("state %s %v", d.State, err)
	}
	if todos := f.tasks.byPrefix(a, "share.pin_locked:"); len(todos) != 1 || !strings.Contains(todos[0].Title, "Kanzlei Schmidt") {
		t.Fatalf("lock to-do %v", todos)
	}
}

func TestExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	doc := f.addDoc(t, a, scope.Private, "upload", "Lohnsteuerbescheinigung", "application/pdf", pdfFixture(t))
	c, err := f.svc.Create(ctx, a, Input{Recipient: "Steuerberater", Purpose: PurposeTax, Days: 3, Watermark: false,
		Documents: []uuid.UUID{doc}, Summaries: []SummaryRef{{Kind: SummaryTaxSheet, Key: "2025"}}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.svc.Create(ctx, b, Input{Recipient: "Versicherung", Purpose: PurposeInsurer, Days: 30,
		Summaries: []SummaryRef{{Kind: SummaryTaxSheet, Key: "2025"}}})
	if err != nil {
		t.Fatal(err)
	}
	base := PublicPrefix + tokenOfURL(t, c.URL)
	cl := f.client()

	// Without watermark the original goes out.
	r := f.post(t, cl, base+"/files/"+c.Detail.Entries[0].ID.String(), "")
	if got := readAll(t, r); got != string(f.docs.files[doc]) {
		t.Fatal("unstamped bundle changed the file")
	}
	// Extend, then let it run out: the link refuses from the expiry on, before any job ran.
	if _, err := f.svc.Extend(ctx, a, c.Detail.ID, 5); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(5*24*time.Hour + time.Minute)
	if r := f.get(t, cl, base); readAll(t, r) == "" || r.StatusCode != http.StatusGone {
		t.Fatalf("expired %d", r.StatusCode)
	}
	if _, err := f.svc.Extend(ctx, a, c.Detail.ID, 5); !errors.Is(err, ErrEnded) {
		t.Fatalf("extend expired: %v", err)
	}

	res, err := f.svc.Expire(ctx, a)
	if err != nil || res.Expired != 1 {
		t.Fatalf("expire %+v %v", res, err)
	}
	if res, _ := f.svc.Expire(ctx, a); res.Expired != 0 {
		t.Fatal("expired twice")
	}
	if res, _ := f.svc.Expire(ctx, b); res.Expired != 0 {
		t.Fatal("the spouse's link expired early")
	}
	d, err := f.svc.Get(ctx, a, c.Detail.ID)
	if err != nil || d.State != StatusExpired || d.Entries[1].Available {
		t.Fatalf("after expiry %s %+v %v", d.State, d.Entries, err)
	}
	refused := 0
	for _, l := range d.Log {
		if l.Action == ActionRefused {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("refused %d", refused)
	}
	todos := f.tasks.byPrefix(a, "share.expired:")
	if len(todos) != 1 || todos[0].Title != "Ссылка для «Steuerberater» истекла" || !strings.Contains(todos[0].Notes, "скачиваний: 1") {
		t.Fatalf("to-dos %+v", todos)
	}
	if err := f.svc.Delete(ctx, b, other.Detail.ID); !errors.Is(err, ErrActive) {
		t.Fatalf("delete active: %v", err)
	}
	// A year after it ended the bundle is removed.
	f.clock.Advance(366 * 24 * time.Hour)
	if res, err := f.svc.Expire(ctx, a); err != nil || res.Purged != 1 {
		t.Fatalf("purge %+v %v", res, err)
	}
}

func TestFanOut(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	// An expired bundle written directly (the fan-out compares with the database clock).
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO share_bundles (owner_id, household_id, title, recipient, purpose, token_hash, token_hint, expires_at)
			VALUES ($1, $2, 't', 'r', 'other', $3, 'abcd', now() - interval '1 hour')`, a.UserID, a.HouseholdID, hashToken("x"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	pw := &PeriodicWorker{db: f.db, ins: f.jobs}
	if err := pw.Work(ctx, nil); err != nil {
		t.Fatal(err)
	}
	args := f.jobs.expireArgs()
	if len(args) != 1 || args[0].Scope() != a {
		t.Fatalf("fan-out %+v", args)
	}
}
