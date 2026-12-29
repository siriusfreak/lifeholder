package server

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// The Google plugins in the official build (roadmap X6): the deployments' variable names turn the
// sign-in on, the mailbox, Drive and Calendar plugins follow it, the redirect stays
// /api/google/callback, and without the client id everything Google is off as before.

// googleAccount is GET /api/google/account.
func googleAccount(t *testing.T, c client) (configured, linked bool) {
	t.Helper()
	var st struct {
		Configured bool `json:"configured"`
		Linked     bool `json:"linked"`
	}
	c.json(http.MethodGet, "/api/google/account", nil, "", http.StatusOK, &st)
	return st.Configured, st.Linked
}

func TestGooglePlugins(t *testing.T) {
	googleUnits := []string{"google", "gmail", "gdrive", "gcalendar"}
	t.Run("configured", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())},
			"GOOGLE_CLIENT_ID", "client-1.apps.googleusercontent.com", "GOOGLE_CLIENT_SECRET", "secret")
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		egress := map[string][]string{"google": {"oauth2.googleapis.com"}, "gmail": {"gmail.googleapis.com"},
			"gdrive": {"www.googleapis.com", "*.googleusercontent.com"}, "gcalendar": {"www.googleapis.com"}}
		for _, id := range googleUnits {
			u := reportUnit(t, rep, id)
			if u.Kind != "plugin" || u.Status != unitEnabled || !slices.Equal(u.Egress, egress[id]) ||
				u.Package != "github.com/siriusfreak/lifeholder/plugins/"+id+"/register" {
				t.Errorf("the report's %s: %+v", id, u)
			}
		}
		if configured, linked := googleAccount(t, anna); !configured || linked {
			t.Fatalf("account: configured %v linked %v", configured, linked)
		}
		// The consent URL is Google's, with the redirect every deployer registered.
		noRedirect := *http.DefaultClient
		noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/google/connect?scopes=gmail,drive", nil)
		req.Header.Set("Authorization", "Bearer "+anna.token)
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		loc, err := url.Parse(resp.Header.Get("Location"))
		if resp.StatusCode != http.StatusFound || err != nil || loc.Host != "accounts.google.com" ||
			loc.Query().Get("redirect_uri") != e2eOrigin+"/api/google/callback" ||
			!strings.Contains(loc.Query().Get("scope"), "https://www.googleapis.com/auth/drive.readonly") {
			t.Fatalf("connect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
		}
		// The redirect is mail's: a forged state lands on the settings page with an error.
		req, _ = http.NewRequest(http.MethodGet, e.srv.URL+"/api/google/callback?state=forged&code=x", nil)
		req.Header.Set("Authorization", "Bearer "+anna.token)
		if resp, err = noRedirect.Do(req); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 3 || resp.Header.Get("Location") != "/settings?google_error=bad_state" {
			t.Fatalf("the callback: %d %q", resp.StatusCode, resp.Header.Get("Location"))
		}
	})
	t.Run("not configured", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())})
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		if u := reportUnit(t, rep, "google"); u.Status != unitNotConfigured {
			t.Fatalf("the report's google: %+v", u)
		}
		for _, id := range googleUnits[1:] {
			if u := reportUnit(t, rep, id); u.Status != unitDependency {
				t.Errorf("the report's %s: %+v", id, u)
			}
		}
		if configured, _ := googleAccount(t, anna); configured {
			t.Fatal("Google linking is on without the plugin")
		}
	})
	// As mail's configuration before the move: the client id and secret go together.
	t.Run("id without secret", func(t *testing.T) {
		if err := startupError(t, withModelBuilder(fakeModelBuilder()), "GOOGLE_CLIENT_ID", "client-1"); err == nil ||
			!strings.Contains(err.Error(), "GOOGLE_CLIENT_SECRET") {
			t.Fatalf("a client id without its secret: %v", err)
		}
		if err := startupError(t, withModelBuilder(fakeModelBuilder()), "GOOGLE_CLIENT_SECRET", "secret"); err == nil ||
			!strings.Contains(err.Error(), "GOOGLE_CLIENT_ID") {
			t.Fatalf("a client secret without its id: %v", err)
		}
	})
}
