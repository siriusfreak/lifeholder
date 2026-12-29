package mail

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Google OAuth scopes per capability (§9.6). openid + email bind the token to the Google account.
// They stay the core's while google_accounts.scopes holds Google's spelling (ADR 0002 list 26): the
// identity provider (plugins/google) asks for what it is handed.
var (
	baseScopes       = []string{"openid", "email"}
	capabilityScopes = map[port.Capability][]string{
		port.CapGmail:    {"https://www.googleapis.com/auth/gmail.modify"},
		port.CapDrive:    {"https://www.googleapis.com/auth/drive.readonly"},
		port.CapCalendar: {"https://www.googleapis.com/auth/calendar.events.readonly", "https://www.googleapis.com/auth/calendar.app.created"},
	}
	// Capabilities in display order.
	Capabilities = []port.Capability{port.CapGmail, port.CapDrive, port.CapCalendar}
)

// ParseCapability reads "gmail", "drive" or "calendar".
func ParseCapability(s string) (port.Capability, bool) {
	c := port.Capability(s)
	_, ok := capabilityScopes[c]
	return c, ok
}

// scopesFor returns the OAuth scopes to request for caps.
func scopesFor(caps []port.Capability) []string {
	out := slices.Clone(baseScopes)
	for _, c := range caps {
		out = append(out, capabilityScopes[c]...)
	}
	return out
}

// grantedCapabilities maps granted scope strings back to capabilities; a capability counts only
// when every one of its scopes was granted.
func grantedCapabilities(scopes []string) []port.Capability {
	var out []port.Capability
	for _, c := range Capabilities {
		all := true
		for _, s := range capabilityScopes[c] {
			all = all && slices.Contains(scopes, s)
		}
		if all {
			out = append(out, c)
		}
	}
	return out
}

func hasCapability(scopes []string, c port.Capability) bool {
	return slices.Contains(grantedCapabilities(scopes), c)
}

// stateTTL bounds how long a user may take on Google's consent screen.
const stateTTL = 15 * time.Minute

// oauthState is what the signed state carries: who started the link, which capabilities, until
// when, and a nonce that also derives the PKCE verifier.
type oauthState struct {
	UserID      uuid.UUID         `json:"u"`
	HouseholdID uuid.UUID         `json:"h"`
	Caps        []port.Capability `json:"c"`
	Expires     int64             `json:"e"`
	Nonce       string            `json:"n"`
}

// Errors of the OAuth flow.
var (
	ErrBadState     = errors.New("mail: invalid or tampered OAuth state")
	ErrStateExpired = errors.New("mail: OAuth state expired")
	ErrStateUser    = errors.New("mail: OAuth state belongs to another user")
)

var b64 = base64.RawURLEncoding

// stateSigner signs and verifies OAuth states with HMAC-SHA256 (§9.6: bound to user + expiry), so
// the callback needs no server-side storage and a state cannot be replayed by the other spouse.
type stateSigner struct {
	key []byte
	now func() time.Time
}

func (s stateSigner) mac(purpose string, data []byte) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(purpose))
	m.Write([]byte{0})
	m.Write(data)
	return m.Sum(nil)
}

// Sign returns the state for sc requesting caps.
func (s stateSigner) Sign(sc scope.Scope, caps []port.Capability) (string, oauthState, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", oauthState{}, err
	}
	st := oauthState{UserID: sc.UserID, HouseholdID: sc.HouseholdID, Caps: caps,
		Expires: s.now().Add(stateTTL).Unix(), Nonce: b64.EncodeToString(nonce)}
	payload, err := json.Marshal(st)
	if err != nil {
		return "", oauthState{}, err
	}
	return b64.EncodeToString(payload) + "." + b64.EncodeToString(s.mac("state", payload)), st, nil
}

// Verify checks signature, expiry and that the callback is served to the user who started it.
func (s stateSigner) Verify(state string, sc scope.Scope) (oauthState, error) {
	p, sig, ok := strings.Cut(state, ".")
	if !ok {
		return oauthState{}, ErrBadState
	}
	payload, err := b64.DecodeString(p)
	if err != nil {
		return oauthState{}, ErrBadState
	}
	got, err := b64.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.mac("state", payload)) {
		return oauthState{}, ErrBadState
	}
	var st oauthState
	if err := json.Unmarshal(payload, &st); err != nil || st.Nonce == "" {
		return oauthState{}, ErrBadState
	}
	if s.now().Unix() > st.Expires {
		return oauthState{}, ErrStateExpired
	}
	if st.UserID != sc.UserID || st.HouseholdID != sc.HouseholdID {
		return oauthState{}, ErrStateUser
	}
	for _, c := range st.Caps {
		if _, ok := capabilityScopes[c]; !ok {
			return oauthState{}, ErrBadState
		}
	}
	return st, nil
}

// Verifier derives the PKCE code verifier (43 chars of base64url) from the state's nonce, so the
// flow is PKCE-protected without storing the verifier between the two requests.
func (s stateSigner) Verifier(st oauthState) string {
	return b64.EncodeToString(s.mac("pkce", []byte(st.Nonce)))
}

// ErrBadIDToken is returned when the token response carries no usable id_token (the provider's
// check, port.ErrBadIDToken).
var ErrBadIDToken = port.ErrBadIDToken
