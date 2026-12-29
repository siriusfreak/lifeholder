package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	doc     Document
	created bool
	err     error
	upload  UploadInput
	filter  ListFilter
	patch   Patch
	content string
	copies  []Document
	related []Related
	older   *uuid.UUID
	vers    VersionsView

	facetScope ListScope
	combined   []Part
	combName   string
	combOpts   FileOptions
	rendered   FileOptions
}

func (f *fakeUseCases) Versions(context.Context, scope.Scope, uuid.UUID) (VersionsView, error) {
	return f.vers, f.err
}

func (f *fakeUseCases) SetSupersedes(_ context.Context, _ scope.Scope, _ uuid.UUID, older *uuid.UUID) (Document, error) {
	f.older = older
	return f.doc, f.err
}

func (f *fakeUseCases) DetectVersions(context.Context, scope.Scope) (int, error) { return 3, f.err }

func (f *fakeUseCases) Combine(_ context.Context, _ scope.Scope, parts []Part, name string, o FileOptions) (Combined, error) {
	f.combined, f.combName, f.combOpts = parts, name, o
	return Combined{Data: []byte(f.content), Filename: combinedName(name)}, f.err
}

func (f *fakeUseCases) Render(_ context.Context, _ scope.Scope, _ uuid.UUID, o FileOptions) (Rendered, error) {
	f.rendered = o
	return Rendered{Data: []byte(f.content), MIMEType: "application/pdf", Filename: renderedName("slip.pdf", o.Pages, false)}, f.err
}

func (f *fakeUseCases) Upload(_ context.Context, _ scope.Scope, in UploadInput) (Document, bool, error) {
	f.upload = in
	return f.doc, f.created, f.err
}
func (f *fakeUseCases) List(_ context.Context, _ scope.Scope, fl ListFilter) (Page, error) {
	f.filter = fl
	return Page{Items: []Document{f.doc}, NextCursor: "next", Total: 42}, f.err
}
func (f *fakeUseCases) Detail(context.Context, scope.Scope, uuid.UUID) (Document, []Document, error) {
	return f.doc, f.copies, f.err
}
func (f *fakeUseCases) Facets(_ context.Context, _ scope.Scope, ls ListScope) (Facets, error) {
	f.facetScope = ls
	return Facets{Merchants: []Facet{{Value: "REWE", Count: 3}}}, f.err
}
func (f *fakeUseCases) Related(context.Context, scope.Scope, uuid.UUID) ([]Related, error) {
	return f.related, f.err
}
func (f *fakeUseCases) Open(context.Context, scope.Scope, uuid.UUID) (Content, error) {
	if f.err != nil {
		return Content{}, f.err
	}
	return Content{Body: io.NopCloser(strings.NewReader(f.content)), MIMEType: f.doc.MIMEType, Size: int64(len(f.content)), Filename: "Bescheid ä.pdf"}, nil
}
func (f *fakeUseCases) Update(_ context.Context, _ scope.Scope, _ uuid.UUID, p Patch) (Document, error) {
	f.patch = p
	return f.doc, f.err
}
func (f *fakeUseCases) Delete(context.Context, scope.Scope, uuid.UUID) error { return f.err }

const origin = "https://lh.example.test"

var me = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func withScope(s scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func newHTTP(uc UseCases, s scope.Scope, maxSize int64) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s), httpx.CSRF(origin, "/api/documents")}, NewServer(uc, maxSize), discard)
	return mux
}

func sampleDoc() Document {
	dt := "invoice"
	return Document{ID: uuid.New(), OwnerID: me.UserID, HouseholdID: me.HouseholdID, Visibility: scope.Private,
		Title: "Rechnung", Filename: "r.pdf", MIMEType: "application/pdf", SizeBytes: 3, SHA256: []byte{0xab, 0xcd},
		Source: SourceUpload, Status: StatusExtracted, DocType: &dt, Extracted: json.RawMessage(`{"doc_type":"invoice"}`),
		CreatedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)}
}

func multipartBody(t *testing.T, fields map[string]string, file []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	if file != nil {
		fw, err := w.CreateFormFile("file", "scan.pdf")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(file)
	}
	_ = w.Close()
	return &buf, w.FormDataContentType()
}

func unsafeReq(method, target string, body io.Reader, ct string) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("Origin", origin)
	r.Header.Set(httpx.CSRFHeader, "1")
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	return r
}

func TestHTTPUpload(t *testing.T) {
	tests := []struct {
		name     string
		fields   map[string]string
		file     []byte
		created  bool
		err      error
		csrf     bool
		status   int
		wantVis  scope.Visibility
		wantName string
	}{
		{"created", map[string]string{"visibility": "household", "title": "T"}, pdf, true, nil, true, 201, scope.Household, "scan.pdf"},
		{"duplicate", nil, pdf, false, nil, true, 200, "", "scan.pdf"},
		{"no file", map[string]string{"visibility": "private"}, nil, false, nil, true, 400, "", ""},
		{"too large", nil, make([]byte, 2048), false, nil, true, 413, "", ""},
		{"unsupported", nil, pdf, false, ErrUnsupportedType, true, 415, "", ""},
		{"no csrf header", nil, pdf, false, nil, false, 403, "", ""},
		{"internal", nil, pdf, false, errors.New("boom secret"), true, 500, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := &fakeUseCases{doc: sampleDoc(), created: tc.created, err: tc.err}
			body, ct := multipartBody(t, tc.fields, tc.file)
			req := unsafeReq("POST", "/api/documents", body, ct)
			if !tc.csrf {
				req.Header.Del(httpx.CSRFHeader)
			}
			rec := httptest.NewRecorder()
			newHTTP(uc, me, 1024).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "secret") {
				t.Error("internal error leaked")
			}
			if tc.status/100 == 2 {
				if uc.upload.Visibility != tc.wantVis || uc.upload.Filename != tc.wantName || !bytes.Equal(uc.upload.Data, tc.file) {
					t.Errorf("upload input = %+v", uc.upload)
				}
				var got map[string]any
				_ = json.Unmarshal(rec.Body.Bytes(), &got)
				if got["is_mine"] != true || got["sha256"] != "abcd" || got["status"] != "extracted" {
					t.Errorf("body = %s", rec.Body)
				}
			}
		})
	}
}

func TestHTTPMultipartOnlyForDocuments(t *testing.T) {
	// The CSRF middleware allows multipart only under /api/documents; another module's route
	// with the same chain must refuse it.
	mux := http.NewServeMux()
	chain := httpx.Chain{withScope(me), httpx.CSRF(origin, "/api/documents")}
	mux.Handle("POST /api/other", chain.ThenFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	body, ct := multipartBody(t, nil, pdf)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, unsafeReq("POST", "/api/other", body, ct))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestHTTPList(t *testing.T) {
	uc := &fakeUseCases{doc: sampleDoc()}
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents?scope=household&source=drive&status=failed&cursor=c1&limit=7", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	want := ListFilter{Scope: ListHousehold, Source: SourceDrive, Status: StatusFailed, Cursor: "c1", Limit: 7}
	if uc.filter != want {
		t.Errorf("filter = %+v", uc.filter)
	}
	var got struct {
		Items      []map[string]any `json:"items"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Items) != 1 || got.NextCursor != "next" {
		t.Fatalf("body = %s", rec.Body)
	}

	for _, bad := range []string{"?scope=everyone", "?limit=0", "?limit=abc"} {
		rec := httptest.NewRecorder()
		newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents"+bad, nil))
		if rec.Code != 400 {
			t.Errorf("%s: status = %d", bad, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	newHTTP(uc, scope.Scope{}, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents", nil))
	if rec.Code != 401 {
		t.Errorf("unauthenticated status = %d", rec.Code)
	}
}

func TestHTTPGetPatchDelete(t *testing.T) {
	id := uuid.New()
	tests := []struct {
		name   string
		req    *http.Request
		err    error
		status int
	}{
		{"get", httptest.NewRequest("GET", "/api/documents/"+id.String(), nil), nil, 200},
		{"get missing", httptest.NewRequest("GET", "/api/documents/"+id.String(), nil), ErrNotFound, 404},
		{"get bad id", httptest.NewRequest("GET", "/api/documents/not-a-uuid", nil), nil, 400},
		{"patch", unsafeReq("PATCH", "/api/documents/"+id.String(), strings.NewReader(`{"visibility":"household"}`), "application/json"), nil, 200},
		{"patch not owner", unsafeReq("PATCH", "/api/documents/"+id.String(), strings.NewReader(`{"title":"x"}`), "application/json"), ErrForbidden, 403},
		{"delete", unsafeReq("DELETE", "/api/documents/"+id.String(), nil, ""), nil, 204},
		{"delete missing", unsafeReq("DELETE", "/api/documents/"+id.String(), nil, ""), ErrNotFound, 404},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := &fakeUseCases{doc: sampleDoc(), err: tc.err}
			rec := httptest.NewRecorder()
			newHTTP(uc, me, 1024).ServeHTTP(rec, tc.req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.name == "get" && !strings.Contains(rec.Body.String(), `"extracted":{"doc_type":"invoice"}`) {
				t.Errorf("body = %s", rec.Body)
			}
			if tc.name == "patch" && (uc.patch.Visibility == nil || *uc.patch.Visibility != scope.Household) {
				t.Errorf("patch = %+v", uc.patch)
			}
		})
	}
}

func TestHTTPDownload(t *testing.T) {
	uc := &fakeUseCases{doc: sampleDoc(), content: "%PDF"}
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+uuid.NewString()+"/content", nil))
	if rec.Code != 200 || rec.Body.String() != "%PDF" {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body)
	}
	h := rec.Header()
	want := map[string]string{
		"Content-Type":           "application/pdf",
		"Content-Length":         "4",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "private, no-store",
		"Content-Disposition":    `attachment; filename*=utf-8''Bescheid%20%C3%A4.pdf`,
	}
	for k, v := range want {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
	if !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("CSP = %q", h.Get("Content-Security-Policy"))
	}

	uc.err = ErrNotFound
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+uuid.NewString()+"/content", nil))
	if rec.Code != 404 {
		t.Errorf("hidden document: status = %d", rec.Code)
	}
}

func TestHTTPVersions(t *testing.T) {
	older := uuid.New()
	uc := &fakeUseCases{doc: sampleDoc(), vers: VersionsView{KeepOriginal: "signed_contract",
		Chain: []Version{{ID: uuid.New(), Title: "Mietvertrag", Current: true, Source: "manual"}, {ID: older, Title: "Alt"}}}}
	h := newHTTP(uc, me, 1024)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+uuid.NewString()+"/versions", nil))
	var got struct {
		Chain        []map[string]any `json:"chain"`
		Candidates   []map[string]any `json:"candidates"`
		KeepOriginal string           `json:"keep_original"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || len(got.Chain) != 2 || got.Candidates == nil ||
		got.KeepOriginal != "signed_contract" || got.Chain[0]["current"] != true {
		t.Fatalf("versions = %d %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, unsafeReq("PUT", "/api/documents/"+uuid.NewString()+"/supersedes",
		strings.NewReader(`{"older_id":"`+older.String()+`"}`), "application/json"))
	if rec.Code != 200 || uc.older == nil || *uc.older != older {
		t.Fatalf("supersedes = %d %s", rec.Code, rec.Body)
	}

	uc.err = ErrConflict
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, unsafeReq("PUT", "/api/documents/"+uuid.NewString()+"/supersedes", strings.NewReader(`{}`), "application/json"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict = %d", rec.Code)
	}
	uc.err = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, unsafeReq("POST", "/api/documents/versions/detect", strings.NewReader(`{}`), "application/json"))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"changed":3`) {
		t.Fatalf("detect = %d %s", rec.Code, rec.Body)
	}
}
