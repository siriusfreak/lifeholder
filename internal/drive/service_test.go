package drive

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func pdfBytes(s string) []byte { return []byte("%PDF-1.4\n" + s + "\n%%EOF\n") }

func TestSettings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	st, err := f.svc.Settings(ctx, f.hh.A)
	if err != nil || st.Configured || st.FolderName != DefaultFolderName || st.Connection != ConnectionConnected {
		t.Fatalf("defaults = %+v %v", st, err)
	}
	st, err = f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, FolderName: "  ", DefaultVisibility: scope.Household})
	if err != nil || !st.Configured || st.FolderName != DefaultFolderName || st.DefaultVisibility != scope.Household {
		t.Fatalf("saved = %+v %v", st, err)
	}
	if jobs := f.jobs.syncJobs(); len(jobs) != 1 || jobs[0].UserID != f.hh.A.UserID {
		t.Errorf("sync jobs = %+v", jobs)
	}
	if got := f.eventKinds(t, f.hh.A); !slices.Equal(got, []string{KindWatchUpdated}) {
		t.Errorf("events = %v", got)
	}
	// The spouse sees neither the settings nor the event.
	if st, err := f.svc.Settings(ctx, f.hh.B); err != nil || st.Configured {
		t.Errorf("spouse settings = %+v %v", st, err)
	}
	if got := f.eventKinds(t, f.hh.B); len(got) != 0 {
		t.Errorf("spouse events = %v", got)
	}

	tests := []struct {
		name string
		in   SettingsInput
	}{
		{"bad visibility", SettingsInput{FolderName: "x", DefaultVisibility: "public"}},
		{"newline in name", SettingsInput{FolderName: "a\nb"}},
		{"name too long", SettingsInput{FolderName: string(make([]rune, 201))}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.svc.SaveSettings(ctx, f.hh.A, tc.in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v", err)
			}
		})
	}

	// Not connected: no sync is queued, the card says so.
	f.tokens.err = ErrNotConnected
	before := len(f.jobs.syncJobs())
	st, err = f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, FolderName: "Scans"})
	if err != nil || st.Connection != ConnectionNotConnected || len(f.jobs.syncJobs()) != before {
		t.Fatalf("not connected: %+v %v jobs=%d", st, err, len(f.jobs.syncJobs()))
	}
	f.tokens.err = errors.Join(ErrNeedsReauth, errors.New("invalid_grant"))
	if st, err := f.svc.Settings(ctx, f.hh.A); err != nil || st.Connection != ConnectionNeedsReauth {
		t.Fatalf("needs reauth: %+v %v", st, err)
	}

	if err := f.svc.RequestSync(ctx, f.hh.B); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("spouse sync = %v", err)
	}
}

func TestSyncImportsAndResumes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, DefaultVisibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	d := f.drive
	d.put("scanA", "scan_001.pdf", "application/pdf", pdfBytes("a"), t0.Add(-3*time.Hour))
	d.put("scanB", "scan_002.jpg", "image/jpeg", []byte("\xff\xd8\xff\xe0jpeg"), t0.Add(-2*time.Hour))
	d.put("note", "notes.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", []byte("PK"), t0.Add(-time.Hour))
	d.put("elsewhere", "other.pdf", "application/pdf", pdfBytes("x"), t0.Add(-time.Hour), "otherFolder")

	// First run: no page token, so the folder is listed.
	res, err := f.svc.Sync(ctx, f.hh.A)
	if err != nil || res.Imported != 2 || res.Skipped != 1 || res.More {
		t.Fatalf("first sync = %+v %v", res, err)
	}
	if d.downloadCount("elsewhere") != 0 || d.downloadCount("note") != 0 {
		t.Error("downloaded a file outside the folder or of an unsupported type")
	}
	if f.sink.count() != 2 || f.sink.uploads[0].Visibility != scope.Household || f.sink.uploads[0].SourceRef != "scanA:"+d.files["scanA"].MD5 {
		t.Errorf("uploads = %+v", f.sink.uploads)
	}
	st, err := f.svc.Settings(ctx, f.hh.A)
	if err != nil || st.Status != StatusOK || st.FolderID != "folder1" || st.ImportedCount != 2 || st.LastSyncAt == nil {
		t.Fatalf("after first sync = %+v %v", st, err)
	}
	if got := f.eventKinds(t, f.hh.A); slices.Index(got, KindFileImported) < 0 || countOf(got, KindFileImported) != 2 {
		t.Errorf("events = %v", got)
	}
	// Imports are private bookkeeping even though the documents are shared.
	imports, err := f.svc.Imports(ctx, f.hh.B, 10)
	if err != nil || len(imports) != 0 {
		t.Errorf("spouse imports = %v %v", imports, err)
	}

	// Second run resumes from the stored page token: only new changes in the folder count.
	token := d.startToken()
	d.put("scanC", "scan_003.pdf", "application/pdf", pdfBytes("c"), t0.Add(time.Minute))
	d.put("elsewhere2", "other2.pdf", "application/pdf", pdfBytes("y"), t0.Add(time.Minute), "otherFolder")
	d.put("scanA", "scan_001.pdf", "application/pdf", pdfBytes("a"), t0.Add(2*time.Minute)) // touched, same content
	listsBefore := d.listCalls
	res, err = f.svc.Sync(ctx, f.hh.A)
	if err != nil || res.Imported != 1 {
		t.Fatalf("second sync = %+v %v", res, err)
	}
	if d.tokensSeen[0] != token || d.listCalls != listsBefore {
		t.Errorf("did not resume from the page token: seen %v, lists %d -> %d", d.tokensSeen, listsBefore, d.listCalls)
	}
	if d.downloadCount("scanA") != 1 || d.downloadCount("scanC") != 1 {
		t.Errorf("downloads = %v", d.downloads)
	}

	// Nothing new: no download, no import.
	res, err = f.svc.Sync(ctx, f.hh.A)
	if err != nil || res.Imported != 0 || f.sink.count() != 3 {
		t.Fatalf("idle sync = %+v %v uploads=%d", res, err, f.sink.count())
	}

	// A new revision of a file is a new import.
	d.put("scanC", "scan_003.pdf", "application/pdf", pdfBytes("c2"), t0.Add(3*time.Minute))
	if res, err = f.svc.Sync(ctx, f.hh.A); err != nil || res.Imported != 1 || d.downloadCount("scanC") != 2 {
		t.Fatalf("new revision = %+v %v", res, err)
	}
	imports, err = f.svc.Imports(ctx, f.hh.A, 50)
	if err != nil || len(imports) != 5 || imports[0].DocumentID == nil {
		t.Fatalf("imports = %+v %v", imports, err)
	}
}

func TestSyncFallsBackWhenPageTokenRejected(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	d := f.drive
	d.put("old", "old.pdf", "application/pdf", pdfBytes("old"), t0.Add(-48*time.Hour))
	if _, err := f.svc.Sync(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	// The stored token expires; a file arrives meanwhile.
	d.staleToken = d.startToken()
	d.put("new", "new.pdf", "application/pdf", pdfBytes("new"), t0)
	res, err := f.svc.Sync(ctx, f.hh.A)
	if err != nil || res.Imported != 1 || d.downloadCount("old") != 1 || d.downloadCount("new") != 1 {
		t.Fatalf("fallback sync = %+v %v downloads=%v tokens=%v lists=%d", res, err, d.downloads, d.tokensSeen, d.listCalls)
	}
	// The listing asked only for files newer than the cursor, and a fresh token was stored.
	var token string
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT page_token FROM drive_watches`).Scan(&token)
	}); err != nil || token != d.startToken() {
		t.Errorf("token = %q (%v), want %q", token, err, d.startToken())
	}
}

func TestSyncStatuses(t *testing.T) {
	tests := []struct {
		name       string
		tokenErr   error
		folderName string
		sinkErr    error
		want       Status
		wantErr    bool
	}{
		{"not connected", ErrNotConnected, "", nil, StatusNotConnected, false},
		{"revoked", ErrNeedsReauth, "", nil, StatusNeedsReauth, false},
		{"folder missing", nil, "Nope", nil, StatusFolderNotFound, false},
		{"documents down", nil, "", errors.New("db down"), StatusError, true},
		{"rejected file", nil, "", ErrRejectedFile, StatusOK, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, FolderName: tc.folderName}); err != nil {
				t.Fatal(err)
			}
			f.drive.put("scan", "scan.pdf", "application/pdf", pdfBytes("s"), t0)
			f.tokens.err, f.sink.err = tc.tokenErr, tc.sinkErr
			res, err := f.svc.Sync(ctx, f.hh.A)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			f.tokens.err = nil
			st, err := f.svc.Settings(ctx, f.hh.A)
			if err != nil || st.Status != tc.want || res.Status != tc.want {
				t.Fatalf("status = %s/%s %v", st.Status, res.Status, err)
			}
			if tc.want == StatusError && st.LastError == "" {
				t.Error("no error message stored")
			}
		})
	}
}

func TestSyncSwitchedOffDoesNothing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	f.drive.put("scan", "scan.pdf", "application/pdf", pdfBytes("s"), t0)
	if res, err := f.svc.Sync(ctx, f.hh.A); err != nil || res.Imported != 0 || f.drive.downloadCount("scan") != 0 {
		t.Fatalf("switched off: %+v %v", res, err)
	}
	if err := f.svc.RequestSync(ctx, f.hh.A); !errors.Is(err, ErrInvalid) {
		t.Errorf("request sync while off = %v", err)
	}
	if _, err := f.svc.Sync(ctx, f.hh.B); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("unconfigured = %v", err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	insertWatch := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO drive_watches (owner_id, household_id, visibility, folder_name)
			VALUES ($1, $2, $3, 'f') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	readWatch := func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM drive_watches WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	}
	dbtest.AssertIsolation(t, d, insertWatch, readWatch, dbtest.PrivateOnly())

	insertFile := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var watch uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO drive_watches (owner_id, household_id, folder_name) VALUES ($1, $2, 'f')
			ON CONFLICT (owner_id) DO UPDATE SET enabled = true RETURNING id`, s.UserID, s.HouseholdID).Scan(&watch)
		if err != nil {
			return uuid.Nil, err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `INSERT INTO drive_files (owner_id, household_id, visibility, watch_id, drive_file_id, name, mime_type, status)
			VALUES ($1, $2, $3, $4, $5, 'n', 'application/pdf', 'skipped') RETURNING id`,
			s.UserID, s.HouseholdID, string(v), watch, uuid.NewString()).Scan(&id)
		return id, err
	}
	readFile := func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM drive_files WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	}
	dbtest.AssertIsolation(t, d, insertFile, readFile, dbtest.PrivateOnly())
}

func countOf(s []string, v string) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}
