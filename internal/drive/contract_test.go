package drive

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	drivev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/drive/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/drive/v1/drivev1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/drive and lifeholder.drive.v1.DriveService (ARCH-V2 §7.2): Anna's
// watched folder after two syncs (three scans imported, a Word file skipped, a new revision of one
// scan), through both APIs as Anna and as Boris, the answers in the REST shape and refusals by
// their code. The settings and the import log are private to their person even though the scans
// became shared documents: the spouse's answers hold none of Anna's.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractDrive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.SaveSettings(ctx, a, SettingsInput{Enabled: true, DefaultVisibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	d := f.drive
	d.put("scanA", "scan_001.pdf", "application/pdf", pdfBytes("a"), t0.Add(-3*time.Hour))
	d.put("scanB", "scan_002.jpg", "image/jpeg", []byte("\xff\xd8\xff\xe0jpeg"), t0.Add(-2*time.Hour))
	d.put("note", "notes.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", []byte("PK"), t0.Add(-time.Hour))
	if _, err := f.svc.Sync(ctx, a); err != nil {
		t.Fatal(err)
	}
	d.put("scanA", "scan_001.pdf", "application/pdf", pdfBytes("a2"), t0.Add(time.Minute))
	if _, err := f.svc.Sync(ctx, a); err != nil {
		t.Fatal(err)
	}
	mine, err := f.svc.Imports(ctx, a, 50)
	if err != nil || len(mine) != 4 {
		t.Fatalf("Anna's imports = %d %v", len(mine), err)
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	settings := rpctest.Shape{Wrap: "settings"}
	items := rpctest.Shape{Wrap: "items"}
	get := op("GET", "/api/drive/settings", "", drivev1connect.DriveServiceGetDriveSettingsProcedure,
		&drivev1.GetDriveSettingsRequest{}, &drivev1.GetDriveSettingsResponse{})
	imports := func(limit int32) rpctest.Op {
		target, req := "/api/drive/imports", &drivev1.ListDriveImportsRequest{}
		if limit > 0 {
			target += "?limit=" + strconv.Itoa(int(limit))
			req.Limit = &limit
		}
		return op("GET", target, "", drivev1connect.DriveServiceListDriveImportsProcedure, req, &drivev1.ListDriveImportsResponse{})
	}
	sync := op("POST", "/api/drive/sync", "", drivev1connect.DriveServiceSyncDriveProcedure, &drivev1.SyncDriveRequest{},
		&drivev1.SyncDriveResponse{})

	for _, as := range []struct {
		name string
		sc   scope.Scope
		n    int
	}{{"Anna", a, 4}, {"Boris", b, 0}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		got := rpctest.Same(t, h, n("GetDriveSettings"), get, settings).(map[string]any)
		if got["configured"] != (as.n > 0) {
			t.Errorf("%s: settings %v", as.name, got)
		}
		for _, limit := range []int32{0, 1, 3, 500} {
			list := rpctest.Same(t, h, n("ListDriveImports "+strconv.Itoa(int(limit))), imports(limit), items)
			want := as.n
			if limit > 0 {
				want = min(as.n, int(limit))
			}
			if l, _ := list.([]any); len(l) != want {
				t.Errorf("%s: %d imports with limit %d, want %d", as.name, len(l), limit, want)
			}
		}
	}

	// The spouse: nothing of Anna's folder, log or documents in either API's answers, and no sync
	// before saving her own settings.
	who = b
	for _, o := range []rpctest.Op{get, imports(0)} {
		code, body := rpctest.Do(t, h, o.Method, o.Target, "")
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("%s: REST %d, RPC %d %q", o.Target, code, rc, reason)
		}
		rpcBody := string(mustJSON(t, o.Resp))
		for _, it := range mine {
			for _, id := range []string{it.ID.String(), it.Name} {
				if strings.Contains(string(body), id) || strings.Contains(rpcBody, id) {
					t.Errorf("%s: the spouse sees Anna's import %s", o.Target, id)
				}
			}
			if it.DocumentID != nil && (strings.Contains(string(body), it.DocumentID.String()) || strings.Contains(rpcBody, it.DocumentID.String())) {
				t.Errorf("%s: the spouse sees the document of Anna's import", o.Target)
			}
		}
		if strings.Contains(string(body), "folder1") || strings.Contains(rpcBody, "folder1") {
			t.Errorf("%s: the spouse sees Anna's folder", o.Target)
		}
	}
	rpctest.Fails(t, h, "SyncDrive as Boris", "drive_not_configured", sync)

	// Anna: a sync through each API queues one job each.
	who = a
	before := len(f.jobs.syncJobs())
	rpctest.Same(t, h, "SyncDrive as Anna", sync, rpctest.Shape{})
	if jobs := f.jobs.syncJobs(); len(jobs) != before+2 || jobs[len(jobs)-1].UserID != a.UserID {
		t.Errorf("sync jobs %d -> %d", before, len(jobs))
	}

	// Saving: the same settings through each API answer alike; a blank name is the default folder,
	// a bad visibility is refused by both.
	for _, c := range []struct {
		body string
		req  *drivev1.SaveDriveSettingsRequest
	}{
		{`{"enabled":true,"folder_name":"Scans","default_visibility":"private"}`,
			&drivev1.SaveDriveSettingsRequest{Enabled: true, FolderName: "Scans", DefaultVisibility: commonv1.Visibility_VISIBILITY_PRIVATE}},
		{`{"enabled":false,"folder_name":"  ","default_visibility":"household"}`,
			&drivev1.SaveDriveSettingsRequest{FolderName: "  ", DefaultVisibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD}},
	} {
		got := rpctest.Same(t, h, "SaveDriveSettings "+c.body, op("PUT", "/api/drive/settings", c.body,
			drivev1connect.DriveServiceSaveDriveSettingsProcedure, c.req, &drivev1.SaveDriveSettingsResponse{}), settings).(map[string]any)
		if got["configured"] != true {
			t.Errorf("saved: %v", got)
		}
	}
	if st, err := f.svc.Settings(ctx, a); err != nil || st.FolderName != DefaultFolderName || st.Enabled {
		t.Errorf("after the saves: %+v %v", st, err)
	}
	if code, reason := rpctest.Call(t, h, drivev1connect.DriveServiceSaveDriveSettingsProcedure,
		&drivev1.SaveDriveSettingsRequest{FolderName: "Scans"}, &drivev1.SaveDriveSettingsResponse{}); code != http.StatusBadRequest {
		t.Errorf("no visibility: RPC %d %q", code, reason)
	}
	if code, _ := rpctest.Do(t, h, "PUT", "/api/drive/settings", `{"enabled":true,"folder_name":"a\nb","default_visibility":"private"}`); code != http.StatusBadRequest {
		t.Errorf("newline in the name: REST %d", code)
	}
	rpctest.Fails(t, h, "SaveDriveSettings newline", "bad_request", op("PUT", "/api/drive/settings",
		`{"enabled":true,"folder_name":"a\nb","default_visibility":"private"}`, drivev1connect.DriveServiceSaveDriveSettingsProcedure,
		&drivev1.SaveDriveSettingsRequest{FolderName: "a\nb", DefaultVisibility: commonv1.Visibility_VISIBILITY_PRIVATE},
		&drivev1.SaveDriveSettingsResponse{}))

	// Without Google access the card says so through both.
	f.tokens.err = ErrNotConnected
	if got := rpctest.Same(t, h, "GetDriveSettings not connected", get, settings).(map[string]any); got["connection"] != "not_connected" {
		t.Errorf("not connected: %v", got)
	}
}

func mustJSON(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
