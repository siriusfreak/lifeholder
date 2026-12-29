package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

type noDemoMembers struct{}

func (noDemoMembers) DemoMembers(context.Context) ([]httpx.DemoMember, error) { return nil, nil }

// The composition root checks the demo's preconditions again, whatever built the config: no demo
// sign-in without LIFEHOLDER_DEMO=1, none next to a provider whose tokens it would then ignore.
func TestNewAuthDemoGuards(t *testing.T) {
	sealer, err := crypto.NewSealer(map[string][]byte{"k": make([]byte, 32)}, "k")
	if err != nil {
		t.Fatal(err)
	}
	base := config.Config{AuthMode: config.AuthDemo, Demo: true, PublicOrigin: "http://localhost:8088",
		OIDC: config.OIDC{SessionTTL: time.Hour}}
	for name, tc := range map[string]struct {
		mut  func(*config.Config)
		want string
	}{
		"without LIFEHOLDER_DEMO": {func(c *config.Config) { c.Demo = false }, "LIFEHOLDER_DEMO=1"},
		"next to a provider":      {func(c *config.Config) { c.OIDC.Issuer = "https://idp.example.test" }, "LIFEHOLDER_DEMO=1"},
		"a real member": {func(c *config.Config) {
			c.HouseholdMembers = []string{"anna@example.com", "someone@gmail.com"}
		}, "invented"},
	} {
		c := base
		tc.mut(&c)
		if _, err := newAuth(context.Background(), c, nil, &fakeSessionStore{}, sealer, envFunc(nil), discardLogger(),
			noDemoMembers{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	a, err := newAuth(context.Background(), base, nil, &fakeSessionStore{}, sealer, envFunc(nil), discardLogger(), noDemoMembers{})
	if err != nil || a.demo == nil || a.verifier != nil || a.login != nil || a.info.Mode != "demo" || a.info.LoginURL != httpx.DemoPath {
		t.Fatalf("demo auth = %+v, %v", a, err)
	}
}

type fakeSessionStore struct{}

func (*fakeSessionStore) CreateSession(context.Context, httpx.NewSession) error { return nil }
func (*fakeSessionStore) LookupSession(context.Context, []byte) (httpx.Session, error) {
	return httpx.Session{}, httpx.ErrNoSession
}
func (*fakeSessionStore) DeleteSession(context.Context, []byte) (httpx.Session, error) {
	return httpx.Session{}, httpx.ErrNoSession
}
