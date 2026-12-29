package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
)

// ErrNotFound is returned by Get for an unknown key.
var ErrNotFound = errors.New("blob: not found")

// ErrTooLarge is returned by Put when the object exceeds MaxSize.
var ErrTooLarge = errors.New("blob: object too large")

// MaxSize bounds a single object. Objects are read into memory for envelope encryption.
const MaxSize = crypto.MaxEnvelopeSize

// Object describes a stored blob. Size is the plaintext size.
type Object struct {
	Key         uuid.UUID
	ContentType string
	Size        int64
}

// Store is the BlobStore port. Keys are random UUIDs chosen by the store, never derived from
// source ids (Gmail ids, file names), and blobs are served only by app handlers that first read
// the owning row under RLS — so there are no presigned URLs in this interface on purpose.
type Store interface {
	Put(ctx context.Context, r io.Reader, contentType string) (Object, error)
	Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, Object, error)
	Delete(ctx context.Context, key uuid.UUID) error
}

// Envelope is the part of crypto.Sealer the stores need.
type Envelope interface {
	SealEnvelope(plaintext []byte, ad crypto.AD) ([]byte, string, error)
	OpenEnvelope(ciphertext []byte, sealedDEK string, ad crypto.AD) ([]byte, error)
}

const (
	metaDEK  = "Lh-Dek"
	metaSize = "Lh-Size"
)

func adFor(key uuid.UUID) crypto.AD {
	return crypto.AD{Table: "blobs", RowID: key.String(), Purpose: "blob"}
}

func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("blob: read: %w", err)
	}
	if len(data) > MaxSize {
		return nil, ErrTooLarge
	}
	return data, nil
}

// encode returns the bytes to store and the metadata to keep next to them. Without an envelope the
// plaintext is stored as is (BLOB_SEAL=false, local dev only).
func encode(env Envelope, key uuid.UUID, plaintext []byte) ([]byte, map[string]string, error) {
	meta := map[string]string{metaSize: strconv.Itoa(len(plaintext))}
	if env == nil {
		return plaintext, meta, nil
	}
	ct, dek, err := env.SealEnvelope(plaintext, adFor(key))
	if err != nil {
		return nil, nil, fmt.Errorf("blob: seal: %w", err)
	}
	meta[metaDEK] = dek
	return ct, meta, nil
}

// ErrUnsealed is returned by Get when sealing is on and an object carries no sealed DEK. Serving it
// would let anyone with bucket write access (credentials, a versioning restore) swap a document's
// bytes for content of their choosing that the app then serves and extracts as the user's file.
var ErrUnsealed = errors.New("blob: object is not sealed")

func decode(env Envelope, key uuid.UUID, stored []byte, meta map[string]string) ([]byte, error) {
	dek, sealed := meta[metaDEK]
	switch {
	case sealed && env == nil:
		return nil, errors.New("blob: object is sealed but no key ring is configured")
	case !sealed && env != nil:
		return nil, fmt.Errorf("%w: %s", ErrUnsealed, key)
	case !sealed:
		return stored, nil
	}
	pt, err := env.OpenEnvelope(stored, dek, adFor(key))
	if err != nil {
		return nil, fmt.Errorf("blob: open %s: %w", key, err)
	}
	return pt, nil
}

func nopCloser(b []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(b)) }
