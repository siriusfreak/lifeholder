package server

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// recordSink collects what a source exports, keeping the export module's own rule out of the way: it
// records every row the adapter hands over, so the test sees what the adapter read.
type recordSink struct {
	tables  map[string][]export.Row
	skipped []export.Skipped
}

func (s *recordSink) Skip(x export.Skipped) { s.skipped = append(s.skipped, x) }

type recordRows struct {
	s    *recordSink
	name string
}

func (s *recordSink) Table(spec export.TableSpec) (export.Rows, error) {
	if s.tables == nil {
		s.tables = map[string][]export.Row{}
	}
	s.tables[spec.Name] = []export.Row{}
	return recordRows{s: s, name: spec.Name}, nil
}

func (r recordRows) Add(row export.Row) error {
	r.s.tables[r.name] = append(r.s.tables[r.name], row)
	return nil
}

// §9.11: the mail adapter reads only the caller's own mailbox, and nothing when mail was not ticked.
func TestExportMailAdapterOwnMailboxOnly(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	for i, sc := range []scope.Scope{hh.A, hh.B} {
		if err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
			var acc uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO google_accounts (owner_id, household_id, google_sub, email, refresh_token_sealed)
				VALUES ($1, $2, $3, $4, 'v1:x') RETURNING id`, sc.UserID, sc.HouseholdID, uuid.NewString(),
				[]string{"a@example.test", "b@example.test"}[i]).Scan(&acc); err != nil {
				return err
			}
			for j := 0; j < 3; j++ {
				if _, err := tx.Exec(ctx, `INSERT INTO emails (owner_id, household_id, account_id, gmail_id, thread_id, internal_at,
					subject, body_text, labels) VALUES ($1, $2, $3, $4, 'ab', $5, $6, 'body', '{INBOX}')`, sc.UserID, sc.HouseholdID, acc,
					uuid.NewString()[:8]+string(rune('a'+j)), time.Date(2025, time.Month(1+j), 1, 0, 0, 0, 0, time.UTC),
					[]string{"Anna", "Boris"}[i]+" mail"); err != nil {
					return err
				}
			}
			if i == 0 {
				// the year's edges in Berlin time: 2024-12-31 23:30 UTC is 01.01.2025 00:30 (tax year 2025),
				// 2025-12-31 23:30 UTC is 01.01.2026 00:30 (not 2025)
				for _, e := range []struct {
					at   time.Time
					body string
				}{{time.Date(2024, 12, 31, 23, 30, 0, 0, time.UTC), "edge-in"}, {time.Date(2025, 12, 31, 23, 30, 0, 0, time.UTC), "edge-out"}} {
					if _, err := tx.Exec(ctx, `INSERT INTO emails (owner_id, household_id, account_id, gmail_id, thread_id, internal_at,
						subject, body_text, labels) VALUES ($1, $2, $3, $4, 'ab', $5, 'Anna mail', $6, '{INBOX}')`, sc.UserID, sc.HouseholdID,
						acc, strings.ReplaceAll(uuid.NewString(), "-", "")[:12], e.at, e.body); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	src := exportMail{db: d, loc: berlin}
	var sink recordSink
	if err := src.Export(ctx, hh.A, export.Query{Preset: export.PresetFull, Mail: true, Now: time.Now()}, &sink); err != nil {
		t.Fatal(err)
	}
	rows := sink.tables["mail/emails"]
	if len(rows) != 5 {
		t.Fatalf("rows: %d", len(rows))
	}
	for _, r := range rows {
		if r.OwnerID != hh.A.UserID || r.Values[6] != "Anna mail" || r.Values[2] != "a@example.test" {
			t.Fatalf("row: %+v", r)
		}
	}
	sink = recordSink{}
	if err := src.Export(ctx, hh.A, export.Query{Preset: export.PresetTaxAdvisor, Year: 2025, Mail: true, Now: time.Now()}, &sink); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, r := range sink.tables["mail/emails"] {
		bodies = append(bodies, r.Values[9].(string))
	}
	slices.Sort(bodies)
	if strings.Join(bodies, ",") != "body,body,body,edge-in" {
		t.Fatalf("year 2025 in Berlin time: %v", bodies)
	}
	sink = recordSink{}
	if err := src.Export(ctx, hh.A, export.Query{Preset: export.PresetFull, Now: time.Now()}, &sink); err != nil {
		t.Fatal(err)
	}
	if len(sink.tables["mail/emails"]) != 0 {
		t.Fatal("mail read without the tick")
	}
	ok, err := exportOptions{db: d}.HasMail(ctx, hh.B)
	if err != nil || !ok {
		t.Fatalf("has mail: %v %v", ok, err)
	}
}

// The export is in the set with its route and workers and runs end to end over the real documents,
// finance and tax modules: Anna's archive holds her documents and Boris' shared one, never his private
// one; Boris cannot reach her run.
func TestExportWired(t *testing.T) {
	e := newE2E(t)
	if !slices.Contains(e.app.modules.Names(), "export") {
		t.Fatalf("export not in %v", e.app.modules.Names())
	}
	mux := http.NewServeMux()
	for _, m := range e.app.modules.Modules() {
		m.Routes(mux, nil)
	}
	for _, r := range []struct{ method, path string }{{"GET", "/api/export"}, {"POST", "/api/export/runs"},
		{"GET", "/api/export/runs/" + uuid.NewString() + "/download"}, {"DELETE", "/api/export/runs/" + uuid.NewString()}} {
		req, _ := http.NewRequest(r.method, r.path, nil)
		if _, pattern := mux.Handler(req); pattern == "" {
			t.Errorf("%s %s: no route", r.method, r.path)
		}
	}
	c := jobs.NewCollector()
	if err := e.app.modules.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[export.BuildArgs]) error { return nil })) == nil {
		t.Error("export.build has no worker")
	}
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)
	pdf := func(s string) []byte { return []byte("%PDF-1.4\n% " + s + "\n%%EOF\n") }
	alice.upload("/api/documents", "anna.pdf", pdf("anna private"), map[string]string{"visibility": "private"}, 201, nil)
	bob.upload("/api/documents", "boris-shared.pdf", pdf("boris shared"), map[string]string{"visibility": "household"}, 201, nil)
	bob.upload("/api/documents", "boris-private.pdf", pdf("boris private"), map[string]string{"visibility": "private"}, 201, nil)

	var run struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	alice.json("POST", "/api/export/runs", strings.NewReader(`{"preset":"full","lang":"ru"}`), "application/json", 202, &run)
	waitFor(t, "the archive", func() bool {
		var o struct {
			Runs []struct {
				Status string `json:"status"`
			} `json:"runs"`
		}
		alice.json("GET", "/api/export", nil, "", 200, &o)
		if len(o.Runs) == 1 && o.Runs[0].Status == "failed" {
			t.Fatalf("build failed: %+v", o)
		}
		return len(o.Runs) == 1 && o.Runs[0].Status == "done"
	})
	if resp, _ := bob.do("GET", "/api/export/runs/"+run.ID+"/download", nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("spouse download: %d", resp.StatusCode)
	}
	resp, data := alice.do("GET", "/api/export/runs/"+run.ID+"/download", nil, "")
	if resp.StatusCode != 200 {
		t.Fatalf("download: %d %s", resp.StatusCode, data)
	}
	a, err := export.ReadArchive(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, r := range a.Tables["documents/index"] {
		files = append(files, r["filename"].(string)+"|"+r["owner"].(string))
	}
	slices.Sort(files)
	if strings.Join(files, ",") != "anna.pdf|me,boris-shared.pdf|boris" {
		t.Fatalf("documents: %v", files)
	}
	if strings.Contains(string(data), "boris private") {
		t.Fatal("the spouse's private file is in the archive")
	}
	for _, name := range []string{"finance/accounts", "finance/bookings", "contracts/contracts", "tax/items", "payroll/payslips",
		"invest/positions", "receivables/receivables", "inventory/items", "tasks/tasks"} {
		if _, ok := a.Tables[name]; !ok {
			t.Errorf("table %s missing (skipped: %+v)", name, a.Manifest.Skipped)
		}
	}
	if _, ok := a.Tables["mail/emails"]; ok {
		t.Error("mail without the tick")
	}
	for _, s := range a.Manifest.Skipped {
		if s.Kind == "module" {
			t.Errorf("a module failed: %+v", s)
		}
	}

	// Unticking household data also keeps the spouse's records out of the summaries: the emergency
	// binder holds only Anna's own entry (review finding: it used to hold Boris' shared ones).
	alice.json("POST", "/api/emergency/items", strings.NewReader(`{"manual":{"section":"contacts","title":"Notar Anna"}}`),
		"application/json", 201, nil)
	bob.json("POST", "/api/emergency/items", strings.NewReader(`{"manual":{"section":"contacts","title":"Notar Boris"}}`),
		"application/json", 201, nil)
	binder := func(body string) string {
		t.Helper()
		var r struct {
			ID string `json:"id"`
		}
		alice.json("POST", "/api/export/runs", strings.NewReader(body), "application/json", 202, &r)
		waitFor(t, "the archive", func() bool {
			var o struct {
				Runs []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"runs"`
			}
			alice.json("GET", "/api/export", nil, "", 200, &o)
			for _, x := range o.Runs {
				if x.ID == r.ID {
					if x.Status == "failed" {
						t.Fatalf("build failed: %+v", o)
					}
					return x.Status == "done"
				}
			}
			return false
		})
		resp, data := alice.do("GET", "/api/export/runs/"+r.ID+"/download", nil, "")
		if resp.StatusCode != 200 {
			t.Fatalf("download: %d", resp.StatusCode)
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		f, err := zr.Open("summaries/notfallordner.html")
		if err != nil {
			t.Fatalf("binder: %v", err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if h := binder(`{"preset":"full","lang":"de","include_household":false,"include_files":false}`); !strings.Contains(h, "Notar Anna") ||
		strings.Contains(h, "Notar Boris") {
		t.Fatal("own-data archive: the binder must hold Anna's entry and not Boris' shared one")
	}
	if h := binder(`{"preset":"full","lang":"de","include_files":false}`); !strings.Contains(h, "Notar Boris") {
		t.Fatal("household archive: the binder lacks Boris' shared entry")
	}
}
