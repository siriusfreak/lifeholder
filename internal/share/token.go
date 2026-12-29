package share

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// A token is 32 random bytes (256 bits) in unpadded base64url: 43 characters. Only its SHA-256 is
// stored; the creator sees the link once.
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func tokenHint(token string) string { return token[len(token)-4:] }

// PINs: PBKDF2-SHA256 with a per-bundle 16-byte salt. A PIN has little entropy, so the online guess
// is what the lock (MaxPINFailures) bounds; the hash only keeps the PIN itself out of the database.
const pinIterations = 210_000

func hashPIN(pin string, salt []byte) []byte {
	k, err := pbkdf2.Key(sha256.New, pin, salt, pinIterations, 32)
	if err != nil { // only for parameters outside FIPS bounds, which these are not
		panic(err)
	}
	return k
}

func newPIN(pin string) (salt, hash []byte, err error) {
	salt = make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, err
	}
	return salt, hashPIN(pin, salt), nil
}

func checkPIN(pin string, salt, hash []byte) bool {
	return subtle.ConstantTimeCompare(hashPIN(pin, salt), hash) == 1
}

// The unlock cookie proves the PIN was entered: issued time + HMAC keyed with the PIN hash (which
// never leaves the server), so knowing the token alone cannot forge it, and a changed PIN or an
// ended bundle voids it. Valid for unlockTTL.
const (
	unlockCookie = "lh_share"
	unlockTTL    = 12 * time.Hour
)

func unlockValue(bundle uuid.UUID, pinHash []byte, issued time.Time) string {
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(issued.Unix()))
	m := hmac.New(sha256.New, pinHash)
	m.Write([]byte("lifeholder-share-unlock|"))
	m.Write(bundle[:])
	m.Write(ts[:])
	return base64.RawURLEncoding.EncodeToString(append(ts[:], m.Sum(nil)...))
}

func validUnlock(v string, bundle uuid.UUID, pinHash []byte, now time.Time) bool {
	raw, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil || len(raw) != 8+sha256.Size {
		return false
	}
	issued := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0)
	if issued.After(now.Add(time.Minute)) || now.Sub(issued) > unlockTTL {
		return false
	}
	return hmac.Equal([]byte(unlockValue(bundle, pinHash, issued)), []byte(v))
}

// ClientPrefix is the client's address (httpx.ClientIP: behind TRUSTED_PROXIES, from
// X-Forwarded-For; else the peer), cut to /24 for IPv4 and /48 for IPv6. The full address is never
// kept.
func ClientPrefix(r *http.Request) string { return ipPrefix(httpx.ClientIP(r)) }

func ipPrefix(raw string) string {
	ip := net.ParseIP(strings.Trim(raw, "[]"))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return (&net.IPNet{IP: v4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}).String()
	}
	return (&net.IPNet{IP: ip.Mask(net.CIDRMask(48, 128)), Mask: net.CIDRMask(48, 128)}).String()
}
