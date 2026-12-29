package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// Envelope encryption for blobs (§9.5): each object gets a random data key (DEK); the object is
// AES-256-GCM encrypted with it and the DEK is sealed with the key ring. Rotating the ring then
// only re-seals small DEKs, never re-uploads objects.

// MaxEnvelopeSize bounds a single object; blobs are mail, scans and PDFs, read fully in memory.
const MaxEnvelopeSize = 512 << 20

var errTooLarge = errors.New("crypto: object too large for envelope encryption")

// SealEnvelope encrypts plaintext under a fresh DEK. ad binds both the DEK and the object
// ciphertext to its storage key. The ciphertext layout is nonce || GCM(ct+tag).
func (s *Sealer) SealEnvelope(plaintext []byte, ad AD) (ciphertext []byte, sealedDEK string, err error) {
	if len(plaintext) > MaxEnvelopeSize {
		return nil, "", errTooLarge
	}
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return nil, "", err
	}
	aead, err := gcm(dek)
	if err != nil {
		return nil, "", err
	}
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plaintext)+aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, "", err
	}
	ciphertext = aead.Seal(nonce, nonce, plaintext, ad.bytes())
	sealedDEK, err = s.Seal(dek, AD{Table: ad.Table, RowID: ad.RowID, OwnerID: ad.OwnerID, Purpose: ad.Purpose + ".dek"})
	if err != nil {
		return nil, "", err
	}
	return ciphertext, sealedDEK, nil
}

// OpenEnvelope reverses SealEnvelope.
func (s *Sealer) OpenEnvelope(ciphertext []byte, sealedDEK string, ad AD) ([]byte, error) {
	dek, err := s.Open(sealedDEK, AD{Table: ad.Table, RowID: ad.RowID, OwnerID: ad.OwnerID, Purpose: ad.Purpose + ".dek"})
	if err != nil {
		return nil, err
	}
	aead, err := gcm(dek)
	if err != nil {
		return nil, ErrOpen
	}
	if len(ciphertext) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrOpen
	}
	nonce, ct := ciphertext[:aead.NonceSize()], ciphertext[aead.NonceSize():]
	pt, err := aead.Open(nil, nonce, ct, ad.bytes())
	if err != nil {
		return nil, ErrOpen
	}
	return pt, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
