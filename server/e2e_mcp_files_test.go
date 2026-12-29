package server

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestEndToEndMCPDocumentFile: get_document_file over /mcp in the composed binary. Alice asks for
// her September payslip (payslip:<id>, as list_payslips cites it), Bob's shared document and Bob's
// private document and payslip: she gets links to her file and the shared one only. The links
// open in her own signed-in session (the app reads the row under RLS again); Bob's session cannot
// open her private file, alone or inside a combined PDF.
func TestEndToEndMCPDocumentFile(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	scopeOf := func(c client) scope.Scope {
		var me struct {
			ID        string `json:"id"`
			Household struct {
				ID string `json:"id"`
			} `json:"household"`
		}
		c.json("GET", "/api/identity/me", nil, "", 200, &me)
		return scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}
	}
	as, bs := scopeOf(alice), scopeOf(bob)

	type doc struct {
		ID string `json:"id"`
	}
	var slipDoc, bobShared, bobPrivate doc
	alice.upload("/api/documents", "Brutto-Netto 09-2026.pdf", pdftest.Scan(t, pdftest.Letter(1, 12), pdftest.Letter(2, 5)),
		nil, 201, &slipDoc)
	bob.upload("/api/documents", "Pass.jpg", pdftest.JPEG(t, pdftest.Letter(3, 6)), map[string]string{"visibility": "household"},
		201, &bobShared)
	bob.upload("/api/documents", "Privat.pdf", pdftest.Scan(t, pdftest.Letter(4, 7)), nil, 201, &bobPrivate)

	// The current parser version: the start-up payroll.reparse would otherwise read these rows
	// again, find no payslip in the scans and remove them (a race the test lost under load).
	insertSlip := func(s scope.Scope, docID string) uuid.UUID {
		var id uuid.UUID
		if err := e.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO payslips (owner_id, household_id, visibility, document_id, period, gross, net, parser,
					parser_version)
				VALUES ($1, $2, 'private', $3, '2026-09-01', 1, 1, 'datev', $4)
				ON CONFLICT (owner_id, document_id) DO UPDATE SET period = EXCLUDED.period RETURNING id`,
				s.UserID, s.HouseholdID, docID, payroll.ParserVersion).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	aliceSlip, bobSlip := insertSlip(as, slipDoc.ID), insertSlip(bs, bobPrivate.ID)

	var tok struct {
		Secret string `json:"secret"`
	}
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Code"}`), "application/json", 201, &tok)
	sess, err := mcpSession(t, ctx, e.srv.URL, tok.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(tools.Tools, func(tl *sdk.Tool) bool {
		return tl.Name == documents.ToolGetFile && tl.Annotations != nil && tl.Annotations.ReadOnlyHint
	}) {
		t.Fatal("get_document_file is not served read-only to a token without allow_write")
	}

	text, isErr := callText(t, ctx, sess, documents.ToolGetFile, map[string]any{
		"refs": []string{"payslip:" + aliceSlip.String(), "document:" + bobShared.ID, "document:" + bobPrivate.ID,
			"payslip:" + bobSlip.String()},
		"combine": true, "combined_filename": "Nachweise", "max_mb": 5})
	if isErr {
		t.Fatalf("get_document_file: %s", text)
	}
	var out documents.GetFileOutput
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	if len(out.Files) != 2 || out.Files[0].DocumentRef != "document:"+slipDoc.ID || out.Files[1].DocumentRef != "document:"+bobShared.ID ||
		!out.Files[0].Mine || !out.Files[1].Shared {
		t.Fatalf("files = %+v", out.Files)
	}
	if !slices.Equal(out.NotFound, []string{"document:" + bobPrivate.ID, "payslip:" + bobSlip.String()}) {
		t.Fatalf("not_found = %v", out.NotFound)
	}
	if strings.Contains(text, "Privat.pdf") || strings.Contains(text, bobPrivate.ID+"/content") {
		t.Fatalf("bob's private document leaked: %s", text)
	}
	if out.Combined == nil || out.Combined.OverLimit {
		t.Fatalf("combined = %+v", out.Combined)
	}

	pathOf := func(link string) string {
		u, err := url.Parse(link)
		if err != nil || !strings.HasPrefix(link, e2eOrigin+"/api/documents/") {
			t.Fatalf("link %q", link)
		}
		return u.RequestURI()
	}
	slipPath, combinedPath := pathOf(out.Files[0].DownloadURL), pathOf(out.Combined.DownloadURL)
	if resp, body := alice.do("GET", slipPath, nil, ""); resp.StatusCode != 200 || !strings.HasPrefix(string(body), "%PDF") {
		t.Fatalf("alice download: %d", resp.StatusCode)
	}
	resp, body := alice.do("GET", combinedPath, nil, "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(string(body), "%PDF") ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "Nachweise.pdf") {
		t.Fatalf("alice combined: %d %v", resp.StatusCode, resp.Header)
	}
	// The links are no credential: Bob's session opens neither Alice's private file nor a
	// combined PDF that contains it.
	if resp, _ := bob.do("GET", slipPath, nil, ""); resp.StatusCode != 404 {
		t.Errorf("bob opened alice's payslip: %d", resp.StatusCode)
	}
	if resp, _ := bob.do("GET", combinedPath, nil, ""); resp.StatusCode != 404 {
		t.Errorf("bob opened alice's combined PDF: %d", resp.StatusCode)
	}
	// Nor can Alice combine Bob's private document into hers.
	if resp, _ := alice.do("GET", "/api/documents/combined?ids="+slipDoc.ID+","+bobPrivate.ID, nil, ""); resp.StatusCode != 404 {
		t.Errorf("alice combined bob's private document: %d", resp.StatusCode)
	}
}

// TestEndToEndMCPDocumentFilePages: get_document_file keeps only a payslip's own month's pages and
// compresses a large scan, over /mcp in the composed binary. Alice's September DATEV print carries
// the Rückrechnungen of April..August (8 pages); her insurance card scan holds an ID card on
// page 2. The links serve exactly what the tool measured, to her session only, and the
// stored files stay as uploaded.
func TestEndToEndMCPDocumentFilePages(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	var me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)
	as := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}

	print := pdftest.Text(t, true, pdftest.DATEVPage("September 2026", 1, false), pdftest.DATEVPage("September 2026", 2, false),
		pdftest.DATEVPage("April 2026", 1, true), pdftest.DATEVPage("Mai 2026", 1, true), pdftest.DATEVPage("Juni 2026", 1, true),
		pdftest.DATEVPage("Juli 2026", 1, true), pdftest.DATEVPage("August 2026", 1, true), pdftest.DATEVPage("August 2026", 2, true))
	scan := pdftest.Text(t, false, pdftest.TextPage{Scan: pdftest.Photo(1, 2480, 3508), Lines: []string{"Beispiel BKK Gesundheitskarte"}},
		pdftest.TextPage{Scan: pdftest.Photo(2, 2480, 3508), Lines: []string{"Personalausweis"}})
	type doc struct {
		ID string `json:"id"`
	}
	var slipDoc, cardDoc doc
	alice.upload("/api/documents", "Brutto-Netto 09-2026.pdf", print, nil, 201, &slipDoc)
	alice.upload("/api/documents", "Versichertenkarte und Ausweis.pdf", scan, nil, 201, &cardDoc)
	var slip uuid.UUID
	if err := e.db.InScope(ctx, as, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO payslips (owner_id, household_id, visibility, document_id, period, gross, net, parser,
				parser_version)
			VALUES ($1, $2, 'private', $3, '2026-09-01', 1, 1, 'datev', $4)
			ON CONFLICT (owner_id, document_id) DO UPDATE SET period = EXCLUDED.period RETURNING id`,
			as.UserID, as.HouseholdID, slipDoc.ID, payroll.ParserVersion).Scan(&slip)
	}); err != nil {
		t.Fatal(err)
	}

	var tok struct {
		Secret string `json:"secret"`
	}
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Code"}`), "application/json", 201, &tok)
	sess, err := mcpSession(t, ctx, e.srv.URL, tok.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	limitMB := float64(len(scan)) / 8 / (1 << 20)
	slipRef, cardRef := "payslip:"+slip.String(), "document:"+cardDoc.ID
	text, isErr := callText(t, ctx, sess, documents.ToolGetFile, map[string]any{
		"refs": []string{slipRef, cardRef}, "own_month_only": true, "pages": map[string]string{cardRef: "1"},
		"combine": true, "combined_filename": "Nachweise", "max_mb": limitMB})
	if isErr {
		t.Fatalf("get_document_file: %s", text)
	}
	var out documents.GetFileOutput
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	s, c := out.Files[0], out.Files[1]
	if s.Pages != "1-2" || s.OwnMonth != "2026-09" || len(s.PageMonths) != 8 || s.PageMonths[2].Month != "2026-04" || s.Compressed {
		t.Fatalf("payslip = %+v", s)
	}
	if c.Pages != "1" || !c.Compressed || c.OverLimit || c.ResultBytes >= c.SizeBytes/4 {
		t.Fatalf("card = %+v", c)
	}
	if out.Combined == nil || !out.Combined.Compressed || out.Combined.OverLimit {
		t.Fatalf("combined = %+v", out.Combined)
	}
	if strings.Contains(text, "%PDF") || strings.Contains(text, "Gesundheitskarte") {
		t.Fatalf("file content reached the agent: %s", text)
	}

	get := func(c client, link string) (int, []byte) {
		u, err := url.Parse(link)
		if err != nil || !strings.HasPrefix(link, e2eOrigin+"/api/documents/") {
			t.Fatalf("link %q", link)
		}
		resp, body := c.do("GET", u.RequestURI(), nil, "")
		if resp.StatusCode == 200 && (resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), "sandbox") || resp.Header.Get("Cache-Control") != "private, no-store") {
			t.Errorf("%s: headers %v", link, resp.Header)
		}
		return resp.StatusCode, body
	}
	pagesOf := func(pdf []byte) []string {
		texts, err := pdfops.PageTexts(ctx, pdf)
		if err != nil {
			t.Fatal(err)
		}
		return texts
	}
	code, body := get(alice, s.DownloadURL)
	if texts := pagesOf(body); code != 200 || len(texts) != 2 || !strings.Contains(texts[0], "September 2026") ||
		strings.Contains(strings.Join(texts, ""), "Rückrechnung") {
		t.Fatalf("own pages: %d %q", code, texts)
	}
	// The link rebuilds what the tool measured (a PDF's ID and dates may differ by a few bytes).
	near := func(n int, want int64) bool {
		return float64(n) > float64(want)*0.99 && float64(n) < float64(want)*1.01
	}
	code, body = get(alice, c.DownloadURL)
	if texts := pagesOf(body); code != 200 || !near(len(body), c.ResultBytes) || len(texts) != 1 || !strings.Contains(texts[0], "Gesundheitskarte") {
		t.Fatalf("card: %d %d bytes (tool said %d) %q", code, len(body), c.ResultBytes, texts)
	}
	code, body = get(alice, out.Combined.DownloadURL)
	if texts := pagesOf(body); code != 200 || !near(len(body), out.Combined.EstimatedBytes) || len(texts) != 3 ||
		strings.Contains(strings.Join(texts, ""), "Personalausweis") {
		t.Fatalf("combined: %d %d bytes (tool said %d) %q", code, len(body), out.Combined.EstimatedBytes, texts)
	}
	// Bob's session opens none of them.
	for _, link := range []string{s.DownloadURL, c.DownloadURL, out.Combined.DownloadURL} {
		if code, _ := get(bob, link); code != 404 {
			t.Errorf("bob opened %s: %d", link, code)
		}
	}
	// The stored files are as uploaded.
	if resp, body := alice.do("GET", "/api/documents/"+slipDoc.ID+"/content", nil, ""); resp.StatusCode != 200 || string(body) != string(print) {
		t.Errorf("stored payslip changed: %d", resp.StatusCode)
	}
	if resp, body := alice.do("GET", "/api/documents/"+cardDoc.ID+"/content", nil, ""); resp.StatusCode != 200 || len(body) != len(scan) {
		t.Errorf("stored scan changed: %d", resp.StatusCode)
	}
}
