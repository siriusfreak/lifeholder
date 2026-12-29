package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UploadsPath is the generic upload endpoint (ADR 0001 §9): a member posts one file as multipart
// form field "file" and gets a token, which a unit's RPC accepts instead of a multipart route of
// its own.
const UploadsPath = "/api/uploads"

// UploadTTL is how long a token is valid; MaxUpload bounds a file.
const (
	UploadTTL = time.Hour
	MaxUpload = 32 << 20
)

const uploadPurpose = "plugin.upload"

// UploadStore keeps uploads in the blob store until a unit takes them. The token is the upload's
// description sealed with the installation's key and bound to the member, so it cannot be forged,
// read or used by another member. Taking it deletes the blob, so a token works once. An upload
// nobody takes is deleted when its token expires, by the process that stored it (one that stops
// before leaves the blob behind, unreferenced and sealed like every blob).
type UploadStore struct {
	Blobs  blob.Store
	Sealer Sealer
	Now    func() time.Time
	Logger *slog.Logger

	mu      sync.Mutex
	pending map[uuid.UUID]time.Time
}

type uploadToken struct {
	Key         uuid.UUID `json:"k"`
	Household   uuid.UUID `json:"h"`
	Name        string    `json:"n"`
	ContentType string    `json:"c"`
	Expires     int64     `json:"e"`
}

// UploadAnswer is the endpoint's JSON answer.
type UploadAnswer struct {
	Token     string    `json:"token"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Put stores data for the member of sc and returns its token.
func (u *UploadStore) Put(ctx context.Context, sc scope.Scope, name, contentType string, data []byte) (UploadAnswer, error) {
	if err := sc.Validate(); err != nil {
		return UploadAnswer{}, err
	}
	u.sweep(ctx)
	obj, err := u.Blobs.Put(ctx, bytes.NewReader(data), contentType)
	if err != nil {
		return UploadAnswer{}, err
	}
	exp := u.Now().Add(UploadTTL)
	b, _ := json.Marshal(uploadToken{Key: obj.Key, Household: sc.HouseholdID, Name: name, ContentType: contentType,
		Expires: exp.Unix()})
	tok, err := u.Sealer.Seal(b, crypto.AD{Purpose: uploadPurpose, OwnerID: sc.UserID})
	if err != nil {
		_ = u.Blobs.Delete(context.WithoutCancel(ctx), obj.Key)
		return UploadAnswer{}, err
	}
	u.mu.Lock()
	if u.pending == nil {
		u.pending = map[uuid.UUID]time.Time{}
	}
	u.pending[obj.Key] = exp
	u.mu.Unlock()
	return UploadAnswer{Token: tok, Name: name, Size: int64(len(data)), ExpiresAt: exp.UTC()}, nil
}

// Take implements Uploads.
func (u *UploadStore) Take(ctx context.Context, sc scope.Scope, token string) (Upload, error) {
	if !sc.Valid() {
		return Upload{}, ErrUploadGone
	}
	b, err := u.Sealer.Open(token, crypto.AD{Purpose: uploadPurpose, OwnerID: sc.UserID})
	if err != nil {
		return Upload{}, ErrUploadGone
	}
	var t uploadToken
	if json.Unmarshal(b, &t) != nil || t.Household != sc.HouseholdID || u.Now().Unix() > t.Expires {
		return Upload{}, ErrUploadGone
	}
	rc, _, err := u.Blobs.Get(ctx, t.Key)
	if err != nil {
		return Upload{}, ErrUploadGone
	}
	data, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return Upload{}, err
	}
	if err := u.Blobs.Delete(ctx, t.Key); err != nil {
		return Upload{}, err
	}
	u.mu.Lock()
	delete(u.pending, t.Key)
	u.mu.Unlock()
	return Upload{Name: t.Name, ContentType: t.ContentType, Data: data}, nil
}

// sweep deletes the expired uploads this process stored and nobody took.
func (u *UploadStore) sweep(ctx context.Context) {
	now := u.Now()
	u.mu.Lock()
	var gone []uuid.UUID
	for k, exp := range u.pending {
		if now.After(exp) {
			gone = append(gone, k)
			delete(u.pending, k)
		}
	}
	u.mu.Unlock()
	for _, k := range gone {
		if err := u.Blobs.Delete(context.WithoutCancel(ctx), k); err != nil && u.Logger != nil {
			u.Logger.WarnContext(ctx, "uploads: deleting an expired upload failed", "error", err)
		}
	}
}

// Handler is POST /api/uploads behind the session chain: one multipart field "file" of at most
// MaxUpload bytes; the answer is the token (201).
func (u *UploadStore) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, err := scope.Require(r.Context())
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "no member")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxUpload+1<<20)
		f, hdr, err := r.FormFile("file")
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "too_large",
					fmt.Sprintf("a file has at most %d MiB", MaxUpload>>20))
				return
			}
			httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid", "send one multipart field named file")
			return
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(io.LimitReader(f, MaxUpload+1))
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid", "the file could not be read")
			return
		}
		if len(data) > MaxUpload {
			httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "too_large",
				fmt.Sprintf("a file has at most %d MiB", MaxUpload>>20))
			return
		}
		ctype := hdr.Header.Get("Content-Type")
		if _, _, err := mime.ParseMediaType(ctype); err != nil {
			ctype = http.DetectContentType(data)
		}
		ans, err := u.Put(r.Context(), sc, filepath.Base(hdr.Filename), ctype, data)
		if err != nil {
			if u.Logger != nil {
				u.Logger.ErrorContext(r.Context(), "uploads: storing failed", "error", err)
			}
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "the file could not be stored")
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, ans)
	})
}
