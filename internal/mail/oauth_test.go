package mail

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestStateSigner(t *testing.T) {
	now := t0
	signer := stateSigner{key: []byte("0123456789abcdef0123456789abcdef"), now: func() time.Time { return now }}
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := scope.Scope{UserID: uuid.New(), HouseholdID: owner.HouseholdID}
	state, st, err := signer.Sign(owner, []port.Capability{port.CapGmail, port.CapDrive})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := signer.Verify(state, owner); err != nil || !slices.Equal(got.Caps, st.Caps) {
		t.Fatalf("verify own state: %+v %v", got, err)
	}
	payload, sig, _ := strings.Cut(state, ".")
	flip := func(s string) string {
		b := []byte(s)
		if b[0] == 'A' {
			b[0] = 'B'
		} else {
			b[0] = 'A'
		}
		return string(b)
	}
	other := stateSigner{key: []byte("another key of thirty-two bytes!"), now: signer.now}
	otherState, _, _ := other.Sign(owner, []port.Capability{port.CapGmail})

	tests := []struct {
		name  string
		state string
		as    scope.Scope
		at    time.Time
		want  error
	}{
		{"tampered payload", flip(payload) + "." + sig, owner, now, ErrBadState},
		{"tampered signature", payload + "." + flip(sig), owner, now, ErrBadState},
		{"no signature", payload, owner, now, ErrBadState},
		{"garbage", "!!!.???", owner, now, ErrBadState},
		{"signed with another key", otherState, owner, now, ErrBadState},
		{"replayed by the spouse", state, spouse, now, ErrStateUser},
		{"expired", state, owner, now.Add(stateTTL + time.Second), ErrStateExpired},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			at := tc.at
			s := stateSigner{key: signer.key, now: func() time.Time { return at }}
			if _, err := s.Verify(tc.state, tc.as); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	// The PKCE verifier is deterministic per state and secret-derived (RFC 7636: 43..128 chars).
	v := signer.Verifier(st)
	if v != signer.Verifier(st) || len(v) < 43 || v == other.Verifier(st) {
		t.Fatalf("verifier %q", v)
	}
}

func TestGrantedCapabilities(t *testing.T) {
	tests := []struct {
		scopes []string
		want   []port.Capability
	}{
		{nil, nil},
		{scopesFor([]port.Capability{port.CapGmail}), []port.Capability{port.CapGmail}},
		{scopesFor(Capabilities), Capabilities},
		// Calendar needs both of its scopes.
		{[]string{"https://www.googleapis.com/auth/calendar.events.readonly"}, nil},
	}
	for _, tc := range tests {
		if got := grantedCapabilities(tc.scopes); !slices.Equal(got, tc.want) {
			t.Errorf("grantedCapabilities(%v) = %v, want %v", tc.scopes, got, tc.want)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, generated, err := LoadConfig(env(map[string]string{}), "https://lh.example")
	if err != nil || !generated || len(cfg.StateKey) != 32 ||
		cfg.RedirectURL != "https://lh.example/api/google/callback" || len(cfg.IgnoredEnv) != 0 ||
		cfg.SyncInterval != DefaultSyncInterval || !cfg.LLMFallbackEnabled || cfg.LLMModel != DefaultLLMModel || cfg.SecondaryModel != "" {
		t.Fatalf("defaults: %+v generated=%v err=%v", cfg, generated, err)
	}
	// MAIL_SECONDARY_MODEL defaults to the OpenAI-compatible model of the whole app and overrides
	// it when set; the older MAIL_TF_MODEL still works under it.
	if cfg, _, _ := LoadConfig(env(map[string]string{"OPENAI_COMPAT_MODEL": "glm"}), ""); cfg.SecondaryModel != "glm" {
		t.Fatalf("SecondaryModel default = %q", cfg.SecondaryModel)
	}
	if cfg, _, _ := LoadConfig(env(map[string]string{"OPENAI_COMPAT_MODEL": "glm", "MAIL_TF_MODEL": "deepseek"}), ""); cfg.SecondaryModel != "deepseek" {
		t.Fatalf("SecondaryModel from MAIL_TF_MODEL = %q", cfg.SecondaryModel)
	}
	if cfg, _, _ := LoadConfig(env(map[string]string{"MAIL_TF_MODEL": "deepseek", "MAIL_SECONDARY_MODEL": "qwen"}), ""); cfg.SecondaryModel != "qwen" {
		t.Fatalf("SecondaryModel = %q", cfg.SecondaryModel)
	}
	// GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET are the google plugin's: the module ignores them.
	cfg, generated, err = LoadConfig(env(map[string]string{"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "s",
		"GOOGLE_OAUTH_STATE_KEY": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "MAIL_BACKFILL_DAYS": "30",
		"MAIL_SYNC_INTERVAL": "2m", "MAIL_LLM_FALLBACK": "false"}), "https://lh.example")
	if err != nil || generated || !slices.Equal(cfg.IgnoredEnv, []string{"MAIL_BACKFILL_DAYS"}) ||
		cfg.SyncInterval != 2*time.Minute ||
		cfg.LLMFallbackEnabled {
		t.Fatalf("configured: %+v %v", cfg, err)
	}
	for name, m := range map[string]map[string]string{
		"short state key":   {"GOOGLE_OAUTH_STATE_KEY": "c2hvcnQ="},
		"sync too fast":     {"MAIL_SYNC_INTERVAL": "1s"},
		"relative redirect": {"GOOGLE_REDIRECT_URL": "/api/google/callback"},
		"bad fallback":      {"MAIL_LLM_FALLBACK": "maybe"},
	} {
		if _, _, err := LoadConfig(env(m), "https://lh.example"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
