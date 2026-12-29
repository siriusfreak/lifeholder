package server

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/retention"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Retention (§9.52) and utilities (§9.60) are in the set with their routes, jobs and event handler, and
// work end to end over the real documents, pension, receivables, finance and tasks modules: a shared
// Handwerker invoice from 2023 with a paper location is offered for shredding to both members, the
// spouse shreds it and the owner's job clears the location; a contract with readings is shared.
func TestRetentionAndUtilitiesWired(t *testing.T) {
	e := newE2E(t)
	names := e.app.modules.Names()
	for _, n := range []string{"retention", "utilities"} {
		if !slices.Contains(names, n) {
			t.Fatalf("%s not in %v", n, names)
		}
	}
	if !slices.Contains(e.app.handlerNames, "utilities") {
		t.Errorf("no utilities handler in %v", e.app.handlerNames)
	}
	mux := http.NewServeMux()
	for _, m := range e.app.modules.Modules() {
		m.Routes(mux, nil)
	}
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/retention"}, {http.MethodPut, "/api/retention/documents/" + uuid.NewString() + "/shredded"},
		{http.MethodGet, "/api/utilities"}, {http.MethodPost, "/api/utilities/contracts"}, {http.MethodPost, "/api/utilities/scan"},
		{http.MethodPost, "/api/utilities/contracts/" + uuid.NewString() + "/readings"},
	} {
		req, _ := http.NewRequest(r.method, r.path, nil)
		if _, pattern := mux.Handler(req); pattern == "" {
			t.Errorf("%s %s: no route", r.method, r.path)
		}
	}
	c := jobs.NewCollector()
	if err := e.app.modules.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[retention.ClearArgs]) error { return nil })) == nil {
		t.Error("retention.clear_location has no worker")
	}
	if river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[utilities.RunArgs]) error { return nil })) == nil {
		t.Error("utilities.run has no worker")
	}

	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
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
	sa := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("visibility", "household")
	fw, _ := mw.CreateFormFile("file", "Maler.pdf")
	_, _ = fw.Write([]byte("%PDF-1.4\n% Malerbetrieb Rechnung\n%%EOF\n"))
	_ = mw.Close()
	var doc docJSON
	alice.json("POST", "/api/documents", &body, mw.FormDataContentType(), 201, &doc)
	waitFor(t, "extraction", func() bool {
		var d docJSON
		alice.json("GET", "/api/documents/"+doc.ID, nil, "", 200, &d)
		return d.Status == "extracted"
	})
	// The extraction says: a Handwerker invoice of 2023; the paper is in a folder.
	if err := e.db.InScope(e.ctx, sa, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `UPDATE documents SET doc_type = 'invoice', original_location = 'Ordner Haus',
			extracted = jsonb_set(jsonb_set(extracted, '{tax_relevance}', '{"category":"Handwerkerleistung_35a","person":"joint","year":2023}'),
				'{date}', '"2023-06-14"')
			WHERE id = $1`, doc.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	type item struct {
		DocumentID string `json:"document_id"`
		Rule       string `json:"rule"`
		Location   string `json:"location"`
		Shredded   *struct {
			ByMe   bool   `json:"by_me"`
			ByName string `json:"by_name"`
		} `json:"shredded"`
	}
	var ov struct {
		MayShred []item `json:"may_shred"`
		Shredded []item `json:"shredded"`
		Rules    []struct {
			Source string `json:"source"`
		} `json:"rules"`
	}
	for _, who := range []client{alice, bob} {
		who.json("GET", "/api/retention", nil, "", 200, &ov)
		if len(ov.MayShred) != 1 || ov.MayShred[0].DocumentID != doc.ID || ov.MayShred[0].Rule != "handwerker" || len(ov.Rules) == 0 {
			t.Fatalf("retention overview %+v", ov)
		}
	}
	if resp, b := bob.do("PUT", "/api/retention/documents/"+doc.ID+"/shredded", nil, ""); resp.StatusCode != 204 {
		t.Fatalf("spouse shreds: %d %s", resp.StatusCode, b)
	}
	waitFor(t, "the owner's paper location cleared", func() bool {
		var d struct {
			OriginalLocation *string `json:"original_location"`
		}
		alice.json("GET", "/api/documents/"+doc.ID, nil, "", 200, &d)
		return d.OriginalLocation == nil || *d.OriginalLocation == ""
	})
	alice.json("GET", "/api/retention", nil, "", 200, &ov)
	if len(ov.Shredded) != 1 || ov.Shredded[0].Shredded == nil || ov.Shredded[0].Shredded.ByMe {
		t.Errorf("owner's view after the spouse shredded %+v", ov.Shredded)
	}

	// Utilities: a shared contract and a reading the spouse sees.
	var ct struct {
		ID     string `json:"id"`
		Shared bool   `json:"shared"`
	}
	alice.json("POST", "/api/utilities/contracts", strings.NewReader(`{"kind":"electricity","provider":"Vattenfall",
		"unit_price_ct":"32","abschlag":"90","price_guarantee_until":"2027-06-30"}`), "application/json", 201, &ct)
	if !ct.Shared {
		t.Errorf("contract %+v", ct)
	}
	bob.json("POST", "/api/utilities/contracts/"+ct.ID+"/readings", strings.NewReader(`{"read_on":"2026-11-01","value":"12345.6"}`),
		"application/json", 201, nil)
	var uo struct {
		Contracts []struct {
			Readings []struct {
				ByMe bool `json:"by_me"`
			} `json:"readings"`
		} `json:"contracts"`
	}
	alice.json("GET", "/api/utilities", nil, "", 200, &uo)
	if len(uo.Contracts) != 1 || len(uo.Contracts[0].Readings) != 1 || uo.Contracts[0].Readings[0].ByMe {
		t.Errorf("utilities overview %+v", uo)
	}
	// The fake model's answer is no meter reading: the photo is refused as unreadable, nothing stored.
	body.Reset()
	mw = multipart.NewWriter(&body)
	fw, _ = mw.CreateFormFile("photo", "meter.jpg")
	_, _ = fw.Write(append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 64)...))
	_ = mw.Close()
	if resp, b := alice.do("POST", "/api/utilities/scan", &body, mw.FormDataContentType()); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("scan with the fake model: %d %s", resp.StatusCode, b)
	}
}
