package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const version = "v1"

var b64 = base64.RawURLEncoding

// ErrOpen is returned for any value that cannot be opened: wrong key id, tampered ciphertext or
// associated data that does not match (a value copied to another row). One error for all cases so
// callers cannot leak which check failed.
var ErrOpen = errors.New("crypto: cannot open sealed value")

// AD is the associated data that binds a sealed value to the row it belongs to (§9.5). Moving the
// ciphertext to another row, owner or purpose makes Open fail.
type AD struct {
	Table   string
	RowID   string
	OwnerID uuid.UUID
	Purpose string
}

func (a AD) bytes() []byte {
	return []byte(a.Table + "|" + a.RowID + "|" + a.OwnerID.String() + "|" + a.Purpose)
}

// Sealer seals small secrets (tokens, session ids) with AES-256-GCM under a key ring. New values use
// the active key; any key in the ring opens, which is what makes rotation possible without downtime.
type Sealer struct {
	keys   map[string]cipher.AEAD
	active string
}

// NewSealer builds a sealer from 32-byte keys by id (config SEAL_KEYS) and the active id.
func NewSealer(keys map[string][]byte, active string) (*Sealer, error) {
	if len(keys) == 0 {
		return nil, errors.New("crypto: no keys")
	}
	s := &Sealer{keys: make(map[string]cipher.AEAD, len(keys)), active: active}
	for id, k := range keys {
		if id == "" || strings.Contains(id, ":") {
			return nil, fmt.Errorf("crypto: invalid key id %q", id)
		}
		if len(k) != 32 {
			return nil, fmt.Errorf("crypto: key %q must be 32 bytes", id)
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		s.keys[id] = aead
	}
	if _, ok := s.keys[active]; !ok {
		return nil, fmt.Errorf("crypto: active key %q not in key ring", active)
	}
	return s, nil
}

// Seal returns v1:<key_id>:<nonce>:<ciphertext> (base64url without padding).
func (s *Sealer) Seal(plaintext []byte, ad AD) (string, error) {
	aead := s.keys[s.active]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := aead.Seal(nil, nonce, plaintext, ad.bytes())
	return version + ":" + s.active + ":" + b64.EncodeToString(nonce) + ":" + b64.EncodeToString(ct), nil
}

// Open reverses Seal; ad must be exactly the one used to seal.
func (s *Sealer) Open(sealed string, ad AD) ([]byte, error) {
	kid, nonce, ct, err := parse(sealed)
	if err != nil {
		return nil, ErrOpen
	}
	aead, ok := s.keys[kid]
	if !ok || len(nonce) != aead.NonceSize() {
		return nil, ErrOpen
	}
	pt, err := aead.Open(nil, nonce, ct, ad.bytes())
	if err != nil {
		return nil, ErrOpen
	}
	return pt, nil
}

// NeedsRotation reports whether sealed was produced with a key other than the active one.
func (s *Sealer) NeedsRotation(sealed string) bool {
	kid, _, _, err := parse(sealed)
	return err != nil || kid != s.active
}

// Rotate re-seals a value under the active key (a no-op re-encryption if it already is).
func (s *Sealer) Rotate(sealed string, ad AD) (string, error) {
	pt, err := s.Open(sealed, ad)
	if err != nil {
		return "", err
	}
	return s.Seal(pt, ad)
}

// KeyID returns the key id a sealed value was produced with.
func KeyID(sealed string) (string, error) {
	kid, _, _, err := parse(sealed)
	return kid, err
}

func parse(sealed string) (kid string, nonce, ct []byte, err error) {
	parts := strings.Split(sealed, ":")
	if len(parts) != 4 || parts[0] != version || parts[1] == "" {
		return "", nil, nil, ErrOpen
	}
	if nonce, err = b64.DecodeString(parts[2]); err != nil {
		return "", nil, nil, ErrOpen
	}
	if ct, err = b64.DecodeString(parts[3]); err != nil {
		return "", nil, nil, ErrOpen
	}
	return parts[1], nonce, ct, nil
}
