package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/notify"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The deadlines adapter carries a chore's assignee to notify, which reminds only that member.
func TestNotifyDeadlinesCarryAssignee(t *testing.T) {
	who := uuid.New()
	task := &tasks.Task{ID: uuid.New(), OwnerID: uuid.New(), Visibility: scope.Household, AssigneeID: who}
	got, _, err := notifyDeadlines{}.convert([]tasks.DeadlineItem{{Key: "task:x", Kind: "task", Task: task},
		{Key: "tax:filing:2025", Kind: "filing", Upcoming: &tasks.Upcoming{}}}, time.Now(), nil)
	if err != nil || len(got) != 2 || got[0].AssigneeID != who || got[1].AssigneeID != uuid.Nil {
		t.Fatalf("got %+v %v", got, err)
	}
}

// TestNotifyChannelPlugins: the official build's push channels are the ntfy and webhook plugins,
// bound into notify (bindNotify). A webhook to a host of NOTIFY_ALLOWED_HOSTS is created and its
// test push signed and delivered through notify's client; a host off the list is refused; the
// startup report names the plugins with their egress. LIFEHOLDER_DISABLE=ntfy leaves the ntfy
// kind out: a new ntfy channel is refused, webhooks keep working.
func TestNotifyChannelPlugins(t *testing.T) {
	var got []byte
	var sig string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		sig = r.Header.Get("X-Lifeholder-Signature")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()
	hookURL, _ := url.Parse(hook.URL)

	e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())}, "NOTIFY_ALLOWED_HOSTS", hookURL.Host)
	m := need[*notify.Module](e.app.graph)
	if kinds := m.ChannelKinds(); !slices.Equal(kinds, []notify.ChannelKind{"ntfy", "webhook"}) {
		t.Fatalf("channel kinds %v", kinds)
	}
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var rep unitReport
	anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
	if u := reportUnit(t, rep, "ntfy"); u.Status != unitEnabled || !slices.Equal(u.Egress, []string{"ntfy.sh"}) {
		t.Fatalf("report ntfy: %+v", u)
	}
	if u := reportUnit(t, rep, "webhook"); u.Status != unitEnabled || len(u.Egress) != 0 {
		t.Fatalf("report webhook: %+v", u)
	}
	anna.json(http.MethodPost, "/api/notify/channels", strings.NewReader(`{"kind":"ntfy","label":"phone","ntfy_topic":"lh-x1"}`),
		"application/json", http.StatusCreated, nil)
	var ch struct {
		ID   string `json:"id"`
		Hint string `json:"target_hint"`
	}
	anna.json(http.MethodPost, "/api/notify/channels", strings.NewReader(`{"kind":"webhook","label":"hook","webhook_url":"`+
		hook.URL+`/in","webhook_secret":"k"}`), "application/json", http.StatusCreated, &ch)
	if ch.Hint != hookURL.Host {
		t.Fatalf("hint %q", ch.Hint)
	}
	var res struct {
		Sent bool `json:"sent"`
	}
	anna.json(http.MethodPost, "/api/notify/channels/"+ch.ID+"/test", nil, "", http.StatusOK, &res)
	if !res.Sent || !strings.HasPrefix(sig, "sha256=") || !strings.Contains(string(got), `"reason":"test"`) {
		t.Fatalf("test push: %+v sig %q body %s", res, sig, got)
	}
	resp, _ := anna.do(http.MethodPost, "/api/notify/channels", strings.NewReader(`{"kind":"webhook","label":"x","webhook_url":"https://hooks.example.net/x"}`),
		"application/json")
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Fatalf("an unlisted webhook host: %d", resp.StatusCode)
	}

	off := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())}, disableEnv, "ntfy")
	if kinds := need[*notify.Module](off.app.graph).ChannelKinds(); !slices.Equal(kinds, []notify.ChannelKind{"webhook"}) {
		t.Fatalf("channel kinds without ntfy %v", kinds)
	}
	boris := client{t: t, base: off.srv.URL, token: off.idp.token(t, "sub-boris", "boris@example.test")}
	resp, _ = boris.do(http.MethodPost, "/api/notify/channels", strings.NewReader(`{"kind":"ntfy","label":"phone","ntfy_topic":"lh-x1"}`),
		"application/json")
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Fatalf("an ntfy channel without the plugin: %d", resp.StatusCode)
	}
}
