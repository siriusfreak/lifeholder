package crypto

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func key(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func newSealer(t *testing.T, active string) *Sealer {
	t.Helper()
	s, err := NewSealer(map[string][]byte{"k1": key(1), "k2": key(2)}, active)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSealOpen(t *testing.T) {
	s := newSealer(t, "k1")
	owner := uuid.New()
	ad := AD{Table: "google_accounts", RowID: "row-1", OwnerID: owner, Purpose: "refresh_token"}
	sealed, err := s.Seal([]byte("1//refresh"), ad)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "v1:k1:") || strings.Count(sealed, ":") != 3 || strings.Contains(sealed, "refresh") {
		t.Fatalf("format: %s", sealed)
	}
	pt, err := s.Open(sealed, ad)
	if err != nil || string(pt) != "1//refresh" {
		t.Fatalf("Open = %q, %v", pt, err)
	}

	tampered := []byte(sealed)
	tampered[len(tampered)-2] ^= 1
	tests := []struct {
		name   string
		sealed string
		ad     AD
	}{
		{"other row (AAD swap)", sealed, AD{Table: "google_accounts", RowID: "row-2", OwnerID: owner, Purpose: "refresh_token"}},
		{"other owner", sealed, AD{Table: "google_accounts", RowID: "row-1", OwnerID: uuid.New(), Purpose: "refresh_token"}},
		{"other purpose", sealed, AD{Table: "google_accounts", RowID: "row-1", OwnerID: owner, Purpose: "access_token"}},
		{"other table", sealed, AD{Table: "bank_sessions", RowID: "row-1", OwnerID: owner, Purpose: "refresh_token"}},
		{"tampered", string(tampered), ad},
		{"unknown key", strings.Replace(sealed, ":k1:", ":k9:", 1), ad},
		{"wrong version", strings.Replace(sealed, "v1:", "v2:", 1), ad},
		{"garbage", "v1:k1:!!:!!", ad},
		{"empty", "", ad},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.Open(tc.sealed, tc.ad); !errors.Is(err, ErrOpen) {
				t.Fatalf("Open = %v, want ErrOpen", err)
			}
		})
	}
}

func TestRotation(t *testing.T) {
	old := newSealer(t, "k1")
	ad := AD{Table: "ibkr_tokens", RowID: "r", OwnerID: uuid.New(), Purpose: "flex_token"}
	sealed, _ := old.Seal([]byte("tok"), ad)

	rotated := newSealer(t, "k2")
	if !rotated.NeedsRotation(sealed) || old.NeedsRotation(sealed) {
		t.Fatal("NeedsRotation wrong")
	}
	// Old values still open after the active key changes.
	if pt, err := rotated.Open(sealed, ad); err != nil || string(pt) != "tok" {
		t.Fatalf("open old value: %v", err)
	}
	re, err := rotated.Rotate(sealed, ad)
	if err != nil {
		t.Fatal(err)
	}
	if kid, _ := KeyID(re); kid != "k2" || rotated.NeedsRotation(re) {
		t.Fatalf("rotated key id = %s", kid)
	}
	// Once k1 is retired only rotated values open.
	retired, _ := NewSealer(map[string][]byte{"k2": key(2)}, "k2")
	if _, err := retired.Open(sealed, ad); !errors.Is(err, ErrOpen) {
		t.Fatal("retired key still opens")
	}
	if _, err := retired.Open(re, ad); err != nil {
		t.Fatal(err)
	}
}

func TestNewSealerErrors(t *testing.T) {
	tests := []struct {
		name   string
		keys   map[string][]byte
		active string
	}{
		{"no keys", nil, "k"},
		{"short key", map[string][]byte{"k": key(1)[:16]}, "k"},
		{"colon id", map[string][]byte{"a:b": key(1)}, "a:b"},
		{"active missing", map[string][]byte{"k": key(1)}, "x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewSealer(tc.keys, tc.active); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestEnvelope(t *testing.T) {
	s := newSealer(t, "k1")
	ad := AD{Table: "blobs", RowID: uuid.NewString(), Purpose: "blob"}
	data := bytes.Repeat([]byte("scan"), 10000)
	ct, dek, err := s.SealEnvelope(data, ad)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("scanscan")) {
		t.Fatal("ciphertext contains plaintext")
	}
	pt, err := s.OpenEnvelope(ct, dek, ad)
	if err != nil || !bytes.Equal(pt, data) {
		t.Fatalf("OpenEnvelope: %v", err)
	}
	other := ad
	other.RowID = uuid.NewString()
	if _, err := s.OpenEnvelope(ct, dek, other); !errors.Is(err, ErrOpen) {
		t.Fatalf("object moved to another key opened: %v", err)
	}
	_, dek2, _ := s.SealEnvelope([]byte("x"), ad)
	if _, err := s.OpenEnvelope(ct, dek2, ad); !errors.Is(err, ErrOpen) {
		t.Fatalf("wrong DEK opened: %v", err)
	}
	if _, err := s.OpenEnvelope(ct[:5], dek, ad); !errors.Is(err, ErrOpen) {
		t.Fatalf("short ciphertext: %v", err)
	}
	empty, edek, err := s.SealEnvelope(nil, ad)
	if err != nil {
		t.Fatal(err)
	}
	if pt, err := s.OpenEnvelope(empty, edek, ad); err != nil || len(pt) != 0 {
		t.Fatalf("empty: %v", err)
	}
}
