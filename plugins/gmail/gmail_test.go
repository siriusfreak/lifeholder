package gmail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// fakeGmail is an httptest Gmail: the slice of the API the client uses.
type fakeGmail struct {
	mu          sync.Mutex
	historyID   uint64
	historyGone bool
	history     []histEntry
	messages    map[string]fakeMsg
	labels      []mail.Label
	nextLabel   int
	auth        []string
}

type histEntry struct {
	id  uint64
	msg string
}

type fakeMsg struct {
	at     time.Time
	labels []string
	raw    []byte
}

func newFakeGmail(t *testing.T) (*fakeGmail, *httptest.Server) {
	f := &fakeGmail{messages: map[string]fakeMsg{}, historyID: 1000}
	mux := http.NewServeMux()
	g := "/gmail/v1/users/me/"
	mux.HandleFunc("GET "+g+"profile", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		writeJSON(w, http.StatusOK, map[string]any{"emailAddress": "me@example.com", "historyId": strconv.FormatUint(f.historyID, 10)})
	})
	mux.HandleFunc("GET "+g+"messages", f.list)
	mux.HandleFunc("GET "+g+"messages/{id}", f.get)
	mux.HandleFunc("POST "+g+"messages/{id}/modify", f.modify)
	mux.HandleFunc("GET "+g+"history", f.historyList)
	mux.HandleFunc("GET "+g+"labels", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		ls := []map[string]string{}
		for _, l := range f.labels {
			ls = append(ls, map[string]string{"id": l.ID, "name": l.Name})
		}
		writeJSON(w, http.StatusOK, map[string]any{"labels": ls})
	})
	mux.HandleFunc("POST "+g+"labels", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.nextLabel++
		l := mail.Label{ID: fmt.Sprintf("Label_%d", f.nextLabel), Name: in.Name}
		f.labels = append(f.labels, l)
		writeJSON(w, http.StatusOK, map[string]string{"id": l.ID, "name": l.Name})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, `{"error":{"code":404,"message":"Requested entity was not found.","errors":[{"reason":"notFound"}]}}`)
}

func (f *fakeGmail) addMessage(id string, at time.Time, labels []string, raw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages[id] = fakeMsg{at: at, labels: labels, raw: []byte(raw)}
	f.historyID++
	f.history = append(f.history, histEntry{id: f.historyID, msg: id})
}

func (f *fakeGmail) list(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	after, before := int64(0), int64(math.MaxInt64)
	for _, term := range strings.Fields(q.Get("q")) {
		if v, ok := strings.CutPrefix(term, "after:"); ok {
			after, _ = strconv.ParseInt(v, 10, 64)
		}
		if v, ok := strings.CutPrefix(term, "before:"); ok {
			before, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	var ids []string
	for id, m := range f.messages {
		if m.at.Unix() > after && m.at.Unix() < before {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return f.messages[ids[i]].at.After(f.messages[ids[j]].at) })
	start, _ := strconv.Atoi(q.Get("pageToken"))
	size, _ := strconv.Atoi(q.Get("maxResults"))
	end := min(start+size, len(ids))
	var ms []map[string]string
	for _, id := range ids[start:end] {
		ms = append(ms, map[string]string{"id": id, "threadId": id})
	}
	out := map[string]any{"messages": ms}
	if end < len(ids) {
		out["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, out)
}

func (f *fakeGmail) get(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.messages[r.PathValue("id")]
	if !ok {
		notFound(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "threadId": r.PathValue("id"), "labelIds": m.labels,
		"internalDate": strconv.FormatInt(m.at.UnixMilli(), 10), "raw": base64.URLEncoding.EncodeToString(m.raw)})
}

func (f *fakeGmail) historyList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	start, _ := strconv.ParseUint(r.URL.Query().Get("startHistoryId"), 10, 64)
	if f.historyGone {
		notFound(w)
		return
	}
	var hs []map[string]any
	for _, h := range f.history {
		if h.id > start {
			hs = append(hs, map[string]any{"id": strconv.FormatUint(h.id, 10),
				"messagesAdded": []map[string]any{{"message": map[string]string{"id": h.msg}}}})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": hs, "historyId": strconv.FormatUint(f.historyID, 10)})
}

func (f *fakeGmail) modify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AddLabelIds    []string `json:"addLabelIds"`
		RemoveLabelIds []string `json:"removeLabelIds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	defer f.mu.Unlock()
	id := r.PathValue("id")
	m, ok := f.messages[id]
	if !ok {
		notFound(w)
		return
	}
	labels := slices.DeleteFunc(slices.Clone(m.labels), func(l string) bool { return slices.Contains(in.RemoveLabelIds, l) })
	for _, l := range in.AddLabelIds {
		if !slices.Contains(labels, l) {
			labels = append(labels, l)
		}
	}
	m.labels = labels
	f.messages[id] = m
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "labelIds": labels})
}

func rawMail(from, subject, body string) string {
	return "From: " + from + "\r\nTo: me@example.com\r\nSubject: " + subject + "\r\nDate: Wed, 18 Nov 2026 18:42:00 +0100\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n"
}

func TestGmailAdapter(t *testing.T) {
	fake, srv := newFakeGmail(t)
	ctx := context.Background()
	gm, err := NewFactory(srv.Client(), srv.URL)(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "at"}))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 18, 17, 42, 0, 0, time.UTC)
	fake.addMessage("18c1", at, []string{"INBOX"}, rawMail("a@b.example", "Hi", "body"))
	fake.addMessage("18c2", at.Add(time.Hour), []string{"INBOX"}, rawMail("a@b.example", "Hi 2", "body"))

	hid, err := gm.Profile(ctx)
	if err != nil || hid != 1002 || fake.auth[0] != "Bearer at" {
		t.Fatalf("profile: %d %v %v", hid, err, fake.auth)
	}
	ids, next, err := gm.ListMessageIDs(ctx, "after:0", "", 1)
	if err != nil || !slices.Equal(ids, []string{"18c2"}) || next == "" {
		t.Fatalf("list page 1: %v %q %v", ids, next, err)
	}
	ids, next, err = gm.ListMessageIDs(ctx, "after:0", next, 1)
	if err != nil || !slices.Equal(ids, []string{"18c1"}) || next != "" {
		t.Fatalf("list page 2: %v %q %v", ids, next, err)
	}
	m, err := gm.GetRaw(ctx, "18c1")
	if err != nil || !m.InternalAt.Equal(at) || !strings.Contains(string(m.Raw), "Subject: Hi") || m.ThreadID != "18c1" {
		t.Fatalf("get raw: %+v %v", m, err)
	}
	if _, err := gm.GetRaw(ctx, "ffff"); !errors.Is(err, mail.ErrMessageGone) {
		t.Fatalf("missing message: %v", err)
	}
	added, _, hid, err := gm.History(ctx, 1001, "")
	if err != nil || !slices.Equal(added, []string{"18c2"}) || hid != 1002 {
		t.Fatalf("history: %v %d %v", added, hid, err)
	}
	fake.historyGone = true
	if _, _, _, err := gm.History(ctx, 1, ""); !errors.Is(err, mail.ErrHistoryGone) {
		t.Fatalf("history 404: %v", err)
	}
	l, err := gm.CreateLabel(ctx, "lh/receipt")
	if err != nil || l.ID == "" {
		t.Fatalf("create label: %+v %v", l, err)
	}
	if ls, err := gm.Labels(ctx); err != nil || len(ls) != 1 || ls[0] != l {
		t.Fatalf("labels: %v %v", ls, err)
	}
	labels, err := gm.ModifyLabels(ctx, "18c1", []string{l.ID}, []string{"INBOX"})
	if err != nil || !slices.Equal(labels, []string{l.ID}) {
		t.Fatalf("modify: %v %v", labels, err)
	}
}

func TestGmailErrors(t *testing.T) {
	for name, in := range map[string]*googleapi.Error{
		"429":            {Code: 429},
		"403 rate limit": {Code: 403, Errors: []googleapi.ErrorItem{{Reason: "userRateLimitExceeded"}}},
	} {
		var rl *jobs.RateLimitError
		if !errors.As(gmailErr(in), &rl) {
			t.Errorf("%s is not a rate limit", name)
		}
	}
	err := gmailErr(&googleapi.Error{Code: 500, Message: "subject: secret"})
	if strings.Contains(jobs.Redact(err).Error(), "secret") {
		t.Errorf("api error text leaks: %v", jobs.Redact(err))
	}
}

// api answers every request with an empty profile and records where it went.
type api struct {
	mu    sync.Mutex
	calls []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, r.URL.Host+r.URL.Path)
	a.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"historyId":"7"}`)), Request: r}, nil
}

// TestPlugin: the plugin contributes the mailbox (provider gmail), which reaches the API through
// the host's client on Gmail's host only.
func TestPlugin(t *testing.T) {
	a := &api{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: a})
	var ls []mail.MailboxLink
	for _, c := range host.Contributions[mail.MailboxLink](b.Graph) {
		ls = append(ls, c.Value)
	}
	if len(ls) != 1 || ls[0].Provider != "gmail" || ls[0].Open == nil {
		t.Fatalf("contributions = %+v", ls)
	}
	gm, err := ls[0].Open(context.Background(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "at"}))
	if err != nil {
		t.Fatal(err)
	}
	if hid, err := gm.Profile(context.Background()); err != nil || hid != 7 {
		t.Fatalf("profile %d %v", hid, err)
	}
	if len(a.calls) != 1 || a.calls[0] != "gmail.googleapis.com/gmail/v1/users/me/profile" {
		t.Fatalf("calls = %v", a.calls)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
	if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: map[string]string{KeyBaseURL: "https://gmail.example/"}}); err == nil ||
		!strings.Contains(err.Error(), "egress") {
		t.Fatalf("base URL off the egress: %v", err)
	}
}
