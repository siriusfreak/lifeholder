package mail

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config is the module's own configuration (module settings stay out of platform config).
type Config struct {
	// The Google OAuth client (GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET, GOOGLE_OAUTH_*_URL) and the
	// Gmail API (MAIL_GMAIL_BASE_URL) are the google and gmail plugins' since R2 wave 6; linking is
	// on while the google plugin is configured. The redirect and the state stay the module's.
	//
	// RedirectURL is the registered callback, <PUBLIC_ORIGIN>/api/google/callback by default.
	RedirectURL string
	// StateKey signs the OAuth state (user + expiry) and derives the PKCE verifier.
	StateKey []byte
	// IgnoredEnv lists deprecated variables that were set and are ignored (logged at startup):
	// MAIL_BACKFILL_DAYS gave way to the household's "load data since" date (Settings).
	IgnoredEnv []string
	// SyncInterval is the period of the incremental history sync (default 90 s).
	SyncInterval time.Duration
	// LLMFallbackEnabled is the global kill switch for the secondary LLM provider on mail; a mail
	// goes there only when this is on AND its owner opted in (§9.3). With both, mail triage runs
	// on the secondary provider first (SecondaryModel) with the primary (LLMModel) as its stand-in.
	LLMFallbackEnabled bool
	// LLMModel classifies and extracts mail on the primary provider (bulk triage model, §2); a
	// Claude id runs as the primary's default model on another provider.
	LLMModel string
	// SecondaryModel is the model for mail triage on the secondary provider (MAIL_SECONDARY_MODEL,
	// formerly MAIL_TF_MODEL, which is still read; default OPENAI_COMPAT_MODEL; empty = that
	// provider's default model).
	SecondaryModel string
}

// Defaults.
const (
	DefaultSyncInterval = 90 * time.Second
	DefaultLLMModel     = "claude-haiku-5-5"
	callbackPath        = "/api/google/callback"
)

// LoadConfig reads GOOGLE_REDIRECT_URL, GOOGLE_OAUTH_STATE_KEY, MAIL_SYNC_INTERVAL, MAIL_LLM_FALLBACK, MAIL_LLM_MODEL and MAIL_SECONDARY_MODEL (or the older
// MAIL_TF_MODEL; default OPENAI_COMPAT_MODEL). publicOrigin is
// PUBLIC_ORIGIN (platform config) for the default redirect URL. stateKeyGenerated reports that no
// state key was configured and a random one is used, so links started before a restart fail.
// MAIL_BACKFILL_DAYS is accepted with any value and ignored (Config.IgnoredEnv): how far back mail
// is read is the household's "load data since" setting now.
func LoadConfig(getenv func(string) string, publicOrigin string) (cfg Config, stateKeyGenerated bool, err error) {
	env := func(k string) string { return strings.TrimSpace(getenv(k)) }
	cfg = Config{
		RedirectURL:        env("GOOGLE_REDIRECT_URL"),
		SyncInterval:       DefaultSyncInterval,
		LLMFallbackEnabled: true,
		LLMModel:           DefaultLLMModel,
	}
	if cfg.RedirectURL == "" && publicOrigin != "" {
		cfg.RedirectURL = strings.TrimRight(publicOrigin, "/") + callbackPath
	}
	if cfg.RedirectURL != "" {
		u, err := url.Parse(cfg.RedirectURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return Config{}, false, errors.New("mail: GOOGLE_REDIRECT_URL must be an absolute URL")
		}
	}
	if v := env("GOOGLE_OAUTH_STATE_KEY"); v != "" {
		key, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(key) < 32 {
			return Config{}, false, errors.New("mail: GOOGLE_OAUTH_STATE_KEY must be base64 of at least 32 bytes")
		}
		cfg.StateKey = key
	} else {
		cfg.StateKey = make([]byte, 32)
		if _, err := rand.Read(cfg.StateKey); err != nil {
			return Config{}, false, err
		}
		stateKeyGenerated = true
	}
	if env("MAIL_BACKFILL_DAYS") != "" {
		cfg.IgnoredEnv = append(cfg.IgnoredEnv, "MAIL_BACKFILL_DAYS")
	}
	if v := env("MAIL_SYNC_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 30*time.Second || d > time.Hour {
			return Config{}, false, errors.New("mail: MAIL_SYNC_INTERVAL must be a duration from 30s to 1h")
		}
		cfg.SyncInterval = d
	}
	if v := env("MAIL_LLM_FALLBACK"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, false, errors.New("mail: MAIL_LLM_FALLBACK must be a boolean")
		}
		cfg.LLMFallbackEnabled = b
	}
	if v := env("MAIL_LLM_MODEL"); v != "" {
		cfg.LLMModel = v
	}
	cfg.SecondaryModel = env("MAIL_SECONDARY_MODEL")
	if cfg.SecondaryModel == "" {
		cfg.SecondaryModel = env("MAIL_TF_MODEL")
	}
	if cfg.SecondaryModel == "" {
		cfg.SecondaryModel = env("OPENAI_COMPAT_MODEL")
	}
	return cfg, stateKeyGenerated, nil
}
