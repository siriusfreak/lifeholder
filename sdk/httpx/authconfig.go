package httpx

import (
	"encoding/json"
	"net/http"
)

// AuthConfigPath is where the SPA asks how people sign in. It answers without a session: the SPA
// needs it before anyone is signed in, and it names nothing about the household.
const AuthConfigPath = "/api/auth/config"

// AuthInfo is the SPA's view of the sign-in (AUTH_MODE).
type AuthInfo struct {
	// Mode is proxy, login, dev or demo.
	Mode string `json:"mode"`
	// LoginURL is where a 401 sends the browser, with ?return_to=<path>; empty when the page is
	// to be reloaded instead (a proxy signs people in on the full page load).
	LoginURL string `json:"login_url"`
	// LogoutURL is where «Sign out» goes; empty when there is no sign-out (dev).
	LogoutURL string `json:"logout_url"`
	// ProviderName names the OpenID provider; empty without one.
	ProviderName string `json:"provider_name"`
}

// AuthConfigHandler serves info at AuthConfigPath.
func AuthConfigHandler(info AuthInfo) http.Handler {
	body, _ := json.Marshal(info)
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// A redeploy may switch the mode: never cached.
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	})
}
