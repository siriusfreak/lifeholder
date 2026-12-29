package server

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

// TestEndToEndReextractAfterCompletion: a document whose extraction job already completed is read
// again on request — the stored password for a locked PDF, and a page deletion afterwards. With
// real River (completed jobs kept for 24 hours, uniqueness by args) a re-request must not be
// skipped as a duplicate, or the document stays "uploaded" forever.
func TestEndToEndReextractAfterCompletion(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}

	locked := pdftest.Encrypt(t, pdftest.Scan(t, pdftest.Letter(1, 12), pdftest.Letter(2, 12), pdftest.Letter(3, 12)), "Geheim-2026")
	var doc struct {
		ID string `json:"id"`
	}
	alice.upload("/api/documents", "kontoauszug.pdf", locked, nil, 201, &doc)

	type docView struct {
		Status    string `json:"status"`
		SHA256    string `json:"sha256"`
		PageCount *int   `json:"page_count"`
	}
	var got docView
	waitFor(t, "locked pdf waits for its password", func() bool {
		alice.json("GET", "/api/documents/"+doc.ID, nil, "", 200, &got)
		return got.Status == "needs_password"
	})

	var added struct {
		Retried int `json:"retried"`
	}
	alice.json("POST", "/api/documents/pdf-passwords",
		strings.NewReader(`{"label":"Bank","password":"Geheim-2026"}`), "application/json", 201, &added)
	if added.Retried != 1 {
		t.Fatalf("retried = %d, want 1", added.Retried)
	}
	waitFor(t, "locked pdf read after the password was added", func() bool {
		alice.json("GET", "/api/documents/"+doc.ID, nil, "", 200, &got)
		return got.Status == "extracted"
	})

	alice.json("POST", "/api/documents/"+doc.ID+"/pages/delete",
		strings.NewReader(`{"pages":[2],"sha256":"`+got.SHA256+`"}`), "application/json", 200, nil)
	waitFor(t, "document read again after a page was deleted", func() bool {
		alice.json("GET", "/api/documents/"+doc.ID, nil, "", 200, &got)
		return got.Status == "extracted"
	})
	if got.PageCount == nil || *got.PageCount != 2 {
		t.Fatalf("page_count = %v, want 2", got.PageCount)
	}
}
