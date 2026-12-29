//go:build dev

package httpx

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestDevAuth(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	member := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	tests := []struct {
		name    string
		env     map[string]string
		email   string
		addr    string
		wantErr bool
	}{
		{"local", nil, "Anna@example.test", "127.0.0.1:8080", false},
		{"localhost", nil, "Anna@example.test", "localhost:8080", false},
		{"ipv6 loopback", nil, "Anna@example.test", "[::1]:8080", false},
		{"all interfaces", nil, "a@example.test", ":8080", true},
		{"lan address", nil, "a@example.test", "192.168.1.5:8080", true},
		{"wildcard", nil, "a@example.test", "0.0.0.0:8080", true},
		{"inside kubernetes", map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}, "a@example.test", "127.0.0.1:8080", true},
		{"next to oidc", map[string]string{"OIDC_ISSUER": "https://kc"}, "a@example.test", "127.0.0.1:8080", true},
		{"empty", nil, " ", "127.0.0.1:8080", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := &fakeResolver{scope: member}
			mw, err := DevAuth(tc.email, tc.addr, res, func(k string) string { return tc.env[k] }, logger)
			if tc.wantErr {
				if err == nil {
					t.Fatal("dev auth started")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rr := httptest.NewRecorder()
			mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s, _ := scope.From(r.Context()); s != member {
					t.Error("scope not bound")
				}
			})).ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
			if res.got.Email != "anna@example.test" || !res.got.EmailVerified || rr.Code != 200 {
				t.Fatalf("claims = %+v code = %d", res.got, rr.Code)
			}
		})
	}
}
