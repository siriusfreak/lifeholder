package calendar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	calendarv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/calendar/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// otherSource is a second time-off source the way the generic timeoff plugin contributes one: its
// own key (registered in the vocabulary), feeds on its own hosts, an export reader.
func otherSource(hosts ...string) TimeOffSource {
	return TimeOffSource{Name: "timeoff", Source: "timeoff", FeedHosts: hosts, ParseFeed: ParseICS, ParseFile: ParseExport}
}

func useOtherVocabulary(t *testing.T, f *fixture) {
	t.Helper()
	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocabtest.Owner("calendar", &Module{}),
		vocab.Declared{Unit: "timeoff", Entries: append(vocab.Values(SetEvidenceSource, "timeoff"), vocab.Values(SetDaySource, "timeoff")...)}))
}

// Sources are contributed once each; an export names its source (empty = hibob) and its rows store
// that source's key; a source this build lacks is ErrSourceOff (not_configured).
func TestTimeOffSourcesFiles(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.svc.UseTimeOffSources(kitSource()); err == nil {
		t.Error("a source contributed twice")
	}
	if err := f.svc.UseTimeOffSources(TimeOffSource{Name: "x"}); err == nil {
		t.Error("a source without a key")
	}
	if _, err := f.svc.ImportTimeOffFile(ctx, f.hh.A, "timeoff", "t.csv", []byte(sampleCSV)); !errors.Is(err, ErrSourceOff) {
		t.Fatalf("a missing source: %v", err)
	}
	if pr, ok := problem(ErrSourceOff); !ok || pr.status != http.StatusServiceUnavailable || *pr.body.Code != "not_configured" {
		t.Errorf("problem = %+v", pr)
	}
	if err := f.svc.UseTimeOffSources(otherSource()); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.FileSources(); strings.Join(got, ",") != "hibob,timeoff" {
		t.Errorf("file sources = %v", got)
	}
	// The key is not registered yet: the vocabulary refuses the rows.
	if _, err := f.svc.ImportTimeOffFile(ctx, f.hh.A, "timeoff", "t.csv", []byte(sampleCSV)); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("an unregistered key: %v", err)
	}
	useOtherVocabulary(t, f)
	csv := "Type;Start date;End date;Status\nVacation;2026-03-02;2026-03-04;Approved\n"
	if _, err := f.svc.ImportTimeOffFile(ctx, f.hh.A, "timeoff", "leave.csv", []byte(csv)); err != nil {
		t.Fatal(err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2026, 3, 3)); d.Kind != KindVacation || d.Source != "timeoff" {
		t.Errorf("generic export day = %+v", d)
	}
	if _, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "time-off.csv", []byte(sampleCSV)); err != nil {
		t.Fatal(err)
	}
	src, err := f.svc.Sources(ctx, f.hh.A)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[Source]int{}
	for _, e := range src.Evidence {
		keys[e.Source]++
	}
	if keys["timeoff"] != 1 || keys[SourceHiBob] == 0 {
		t.Errorf("evidence sources = %v", keys)
	}
}

// fakeUploads is the generic upload endpoint's store: a token works once, for its member.
type fakeUploads struct {
	files map[string][]byte
	owner scope.Scope
}

func (u *fakeUploads) Take(_ context.Context, sc scope.Scope, token string) (string, []byte, error) {
	data, ok := u.files[token]
	if !ok || sc.UserID != u.owner.UserID {
		return "", nil, errors.New("gone")
	}
	delete(u.files, token)
	return "export.csv", data, nil
}

// A file of the generic upload endpoint imports by its token, once, only for its uploader.
func TestImportTimeOffUpload(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.ImportTimeOffUpload(ctx, f.hh.A, "", "tok"); !errors.Is(err, ErrUploadsOff) {
		t.Fatalf("without the endpoint: %v", err)
	}
	up := &fakeUploads{files: map[string][]byte{"tok": []byte(sampleCSV)}, owner: f.hh.A}
	f.svc.UseEvidence(EvidenceDeps{Uploads: up})
	if _, err := f.svc.ImportTimeOffUpload(ctx, f.hh.B, "", "tok"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member's token: %v", err)
	}
	if _, err := f.svc.ImportTimeOffUpload(ctx, f.hh.A, "nosuch", "tok"); !errors.Is(err, ErrSourceOff) {
		t.Fatalf("a missing source: %v", err)
	}
	// Through the RPC: upload_token, not with upload_id as well.
	rpc := NewRPCServer(f.svc)
	actx := scope.With(ctx, f.hh.A)
	if _, err := rpc.ImportHiBobFile(actx, &calendarv1.ImportHiBobFileRequest{UploadToken: "tok",
		UploadId: "0190f3c4-0000-7000-8000-000000000000"}); err == nil {
		t.Error("both upload_id and upload_token")
	}
	res, err := rpc.ImportHiBobFile(actx, &calendarv1.ImportHiBobFileRequest{UploadToken: "tok"})
	if err != nil || res.GetImported() == 0 {
		t.Fatalf("import = %+v %v", res, err)
	}
	if _, err := f.svc.ImportTimeOffUpload(ctx, f.hh.A, "", "tok"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a token used twice: %v", err)
	}
}

// A feed is read by the source whose hosts name its host; the feed URLs accepted are the union of
// the sources' hosts; without a source for the host the feed is not_configured.
func TestFeedReadByItsSource(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(sampleICS))
	}))
	t.Cleanup(srv.Close)
	f.svc.UseEvidence(EvidenceDeps{Sealer: testSealer(t), HTTP: srv.Client(), AllowHTTP: true,
		Sources: []TimeOffSource{{Name: "hibob", Source: SourceHiBob, FeedHosts: []string{"hibob.com"}, ParseFeed: ParseICS}}})
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, srv.URL+"/feed.ics"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a host no source lists: %v", err)
	}
	if err := f.svc.UseTimeOffSources(otherSource("127.0.0.1")); err != nil {
		t.Fatal(err)
	}
	useOtherVocabulary(t, f)
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, srv.URL+"/feed.ics"); err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.RefreshEvidence(ctx, f.hh.A); err != nil || res.FeedStatus != FeedOK || !res.Changed {
		t.Fatalf("refresh = %+v %v", res, err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 4)); d.Kind != KindVacation || d.Source != "timeoff" {
		t.Errorf("feed day = %+v", d)
	}
	if !hostUnder("x.hibob.com", "hibob.com") || hostUnder("xhibob.com", "hibob.com") || hostUnder("hibob.com", " ") {
		t.Error("hostUnder")
	}
}

// A session adapter that answers APISession is read by the source its provider names, and the rows
// store that source's key; a provider this build lacks is ErrSourceOff. The credentials never print.
func TestImportSessionThroughASource(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var got TimeOffCredentials
	api := TimeOffSource{Name: "hr", Source: SourceHiBob, ReadAPI: func(_ context.Context, c TimeOffCredentials, _ time.Time) (TimeOffSync, error) {
		got = c
		return TimeOffSync{Leaves: []Leave{leave("Holiday", Date(2026, 9, 28), Date(2026, 10, 1))}, Pages: 1, Requests: 1}, nil
	}}
	cred := TimeOffCredentials{Provider: "hr", Base: "https://hr.example.org", Account: "42", Header: http.Header{"Cookie": {"secret-cookie"}}}
	f.svc.UseEvidence(EvidenceDeps{Session: apiAdapter{cred: cred}})
	if _, err := f.svc.ImportSession(ctx, f.hh.A, "session x"); !errors.Is(err, ErrSourceOff) {
		t.Fatalf("no source for the provider: %v", err)
	}
	if err := f.svc.UseTimeOffSources(api); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	res, err := f.svc.ImportSession(ctx, f.hh.A, "session x")
	if err != nil || res.Imported != 1 || got.Account != "42" {
		t.Fatalf("sync = %+v %v (%v)", res, err, got.Account)
	}
	if d := f.dayAt(t, f.hh.A, Date(2026, 9, 29)); d.Kind != KindVacation || d.Source != SourceHiBob {
		t.Errorf("day = %+v", d)
	}
	for _, s := range []string{cred.String(), cred.GoString(), APISession(cred).(fmt.Stringer).String()} {
		if strings.Contains(s, "secret") || strings.Contains(s, "42") {
			t.Errorf("printed %q", s)
		}
	}
	if _, err := APISession(cred).Read(ctx, time.Now()); !errors.Is(err, ErrSourceOff) {
		t.Errorf("an unresolved session read: %v", err)
	}
}

// apiAdapter parses every "session " text into the same credentials.
type apiAdapter struct{ cred TimeOffCredentials }

func (a apiAdapter) Parse(text string) (SessionReader, error) {
	if !strings.HasPrefix(text, "session ") {
		return nil, ErrInvalid
	}
	return APISession(a.cred), nil
}
