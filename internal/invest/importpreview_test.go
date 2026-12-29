package invest

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestPreviewTRCSV(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	data := readFixture(t, "tr_export.batch.json")
	p, err := f.svc.PreviewTRCSV(ctx, a, ImportFile{Filename: "export.csv", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if p.AccountID != nil || p.New != 4 || p.Duplicate != 0 || p.Skipped != 2 {
		t.Fatalf("fresh preview = %+v", p)
	}
	div := -1
	for _, e := range p.Events {
		if e.Kind == KindDividend {
			div = e.Index
		}
	}
	if div < 0 {
		t.Fatalf("no dividend in %+v", p.Events)
	}
	if n := countAccounts(t, f, a); n != 0 {
		t.Fatalf("preview created %d accounts", n)
	}
	// Commit without the dividend, as the person chose.
	im, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "export.csv", Data: data, SkipRows: []int{div}})
	if err != nil || im.Added != 3 {
		t.Fatalf("import = %+v %v", im, err)
	}
	// The dividend arrives from the Abrechnung PDF meanwhile: the CSV row would book it twice.
	var divEvent PreviewEvent
	for _, e := range p.Events {
		if e.Index == div {
			divEvent = e
		}
	}
	err = f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		acct, err := getAccount(context.Background(), tx, *im.AccountID, false)
		if err != nil {
			return err
		}
		var inst uuid.UUID
		if err := tx.QueryRow(context.Background(), `SELECT id FROM instruments WHERE isin = $1`, divEvent.ISIN).Scan(&inst); err != nil {
			return err
		}
		_, _, err = insertEvent(context.Background(), tx, insertEventArgs{sc: a, account: acct, instrument: &inst, importID: im.ID,
			source: SourcePDF, e: NewEvent{ISIN: divEvent.ISIN, Kind: KindDividend, TradeDate: divEvent.TradeDate, Currency: "EUR",
				Amount: divEvent.AmountEUR, AmountEUR: divEvent.AmountEUR, SourceID: "pdf-1"}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err = f.svc.PreviewTRCSV(ctx, a, ImportFile{Filename: "export.csv", Data: data})
	if err != nil || p.AccountID == nil || p.Duplicate != 3 || p.New != 1 || p.Possible != 1 {
		t.Fatalf("second preview = %+v %v", p, err)
	}
	for _, e := range p.Events {
		if e.Index == div && (e.MatchID == nil || e.MatchSource != SourcePDF) {
			t.Fatalf("dividend = %+v", e)
		}
	}
	// The spouse cannot preview into A's account.
	if _, err := f.svc.PreviewTRCSV(ctx, f.hh.B, ImportFile{Data: data, AccountID: im.AccountID}); err == nil {
		t.Fatal("spouse previewed into A's account")
	}
	if _, err := skipEvents(Batch{Events: make([]NewEvent, 2)}, []int{2}); err == nil {
		t.Fatal("out of range skip accepted")
	}
}

func countAccounts(t *testing.T, f *fixture, s scope.Scope) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM broker_accounts`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPreviewTRCSVHTTP(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(f.hh.A)}, NewServer(f.svc, func() time.Time { return t0 }, "06:05"), discard)
	post := func(path string, fields map[string]string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("file", "export.csv")
		_, _ = fw.Write(readFixture(t, "tr_export.batch.json"))
		_ = mw.Close()
		req := httptest.NewRequest("POST", path, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := post("/api/invest/imports/tr-csv/preview", nil)
	var p struct {
		New    int `json:"new"`
		Events []struct {
			Index  int    `json:"index"`
			Status string `json:"status"`
			Amount string `json:"amount_eur"`
		} `json:"events"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.New != 4 || len(p.Events) != 4 {
		t.Fatalf("preview %d %s", rec.Code, rec.Body)
	}
	rec = post("/api/invest/imports/tr-csv", map[string]string{"skip_rows": "0"})
	var im struct {
		Added int `json:"added"`
	}
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &im) != nil || im.Added != 3 {
		t.Fatalf("import %d %s", rec.Code, rec.Body)
	}
	if rec = post("/api/invest/imports/tr-csv", map[string]string{"skip_rows": "-1"}); rec.Code != 400 {
		t.Fatalf("bad skip %d %s", rec.Code, rec.Body)
	}
}
