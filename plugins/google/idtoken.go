package google

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

// idClaims are the id_token claims a link needs.
type idClaims struct {
	Iss           string `json:"iss"`
	Aud           string `json:"aud"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Exp           int64  `json:"exp"`
}

// parseIDToken reads the id_token received directly from Google's token endpoint: issuer,
// audience, expiry and a verified email are checked, and the email is lower-cased.
func parseIDToken(raw, clientID string, now time.Time) (idClaims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return idClaims{}, mail.ErrBadIDToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return idClaims{}, mail.ErrBadIDToken
	}
	var c idClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return idClaims{}, mail.ErrBadIDToken
	}
	if (c.Iss != "accounts.google.com" && c.Iss != "https://accounts.google.com") || c.Aud != clientID ||
		c.Sub == "" || c.Email == "" || !c.EmailVerified || now.Unix() > c.Exp {
		return idClaims{}, mail.ErrBadIDToken
	}
	c.Email = strings.ToLower(c.Email)
	return c, nil
}

// safe wraps err with a content-free message (job errors and logs never carry Google's text).
func safe(msg string, err error) error { return jobs.Safe(msg, err) }
