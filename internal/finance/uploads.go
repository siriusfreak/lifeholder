package finance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Statement files between their upload and the import (ARCH-V2 §2.5). A browser cannot stream a
// file into a Connect call, so the file goes up as multipart to POST /api/finance/imports/uploads
// (the CSRF exception for multipart and the import actor of the history apply to it as to the
// REST import) and the RPCs PreviewImport and CommitImport name it by id. An upload is the
// uploader's own (RLS, visibility always private), sealed at rest and gone after uploadTTL.

// UploadPath is where statement files go up.
const UploadPath = "/api/finance/imports/uploads"

// uploadTTL is how long an upload waits for its import.
const uploadTTL = time.Hour

// Upload is a stored statement file.
type Upload struct {
	ID        uuid.UUID
	Filename  string
	Size      int64
	SHA256    string
	ExpiresAt time.Time
}

// UploadStore keeps uploads in finance_import_uploads.
type UploadStore struct {
	db     DB
	sealer Sealer
	now    func() time.Time
}

// NewUploadStore builds the store; sealer seals the content.
func NewUploadStore(db DB, sealer Sealer, now func() time.Time) *UploadStore {
	return &UploadStore{db: db, sealer: sealer, now: now}
}

func uploadAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "finance_import_uploads", RowID: id.String(), OwnerID: owner, Purpose: "statement upload"}
}

// Put stores a file for the caller and drops the caller's expired uploads.
func (u *UploadStore) Put(ctx context.Context, sc scope.Scope, filename string, data []byte) (Upload, error) {
	if len(data) == 0 {
		return Upload{}, fmt.Errorf("%w: empty file", ErrInvalid)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Upload{}, err
	}
	sealed, err := u.sealer.Seal(data, uploadAD(id, sc.UserID))
	if err != nil {
		return Upload{}, err
	}
	sum := sha256.Sum256(data)
	now := u.now()
	up := Upload{ID: id, Filename: truncate(filename, 255), Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
		ExpiresAt: now.Add(uploadTTL)}
	err = u.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := deleteExpiredUploads(ctx, tx, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO finance_import_uploads (id, owner_id, household_id, filename, size, sha256, sealed_data, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, up.ID, sc.UserID, sc.HouseholdID, up.Filename, up.Size, up.SHA256, sealed, up.ExpiresAt)
		return err
	})
	return up, err
}

// Get returns the caller's upload and its content; ErrNotFound for another member's, an expired
// or an unknown one.
func (u *UploadStore) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Upload, []byte, error) {
	up := Upload{ID: id}
	var sealed string
	err := u.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT filename, size, sha256, sealed_data, expires_at FROM finance_import_uploads
			WHERE id = $1 AND owner_id = $2 AND expires_at > $3`, id, sc.UserID, u.now()).
			Scan(&up.Filename, &up.Size, &up.SHA256, &sealed, &up.ExpiresAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Upload{}, nil, ErrNotFound
	}
	if err != nil {
		return Upload{}, nil, err
	}
	data, err := u.sealer.Open(sealed, uploadAD(id, sc.UserID))
	if err != nil {
		return Upload{}, nil, err
	}
	return up, data, nil
}

// Delete drops the caller's upload (gone already is fine).
func (u *UploadStore) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return u.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM finance_import_uploads WHERE id = $1 AND owner_id = $2`, id, sc.UserID)
		return err
	})
}

// deleteExpiredUploads drops the expired uploads the transaction's scope may delete (its user's).
func deleteExpiredUploads(ctx context.Context, tx pgx.Tx, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM finance_import_uploads WHERE owner_id = lh_user_id() AND expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func uploadToProto(up Upload) *commonv1.UploadResult {
	return &commonv1.UploadResult{Id: up.ID.String(), Filename: up.Filename, Size: up.Size, Sha256: up.SHA256,
		ExpiresAt: timestamppb.New(up.ExpiresAt)}
}

// uploadHandler is POST /api/finance/imports/uploads: the multipart form of the REST import (the
// file part; other parts are ignored), answered with the UploadResult in protojson, errors as the
// REST problem with its code.
func (s *Server) uploadHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(err error) {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				err = ErrTooLarge
			}
			if pr, ok := errProblem(err); ok {
				httpx.WriteProblemValue(w, r, pr.body)
				return
			}
			logger.ErrorContext(r.Context(), "finance: statement upload", "err", err)
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
		}
		sc, err := scope.Require(r.Context())
		if err != nil {
			fail(err)
			return
		}
		if s.uploads == nil {
			fail(ErrNotFound)
			return
		}
		mr, err := r.MultipartReader()
		if err != nil {
			fail(fmt.Errorf("%w: multipart body", ErrInvalid))
			return
		}
		in, err := s.readForm(mr)
		if err != nil {
			fail(err)
			return
		}
		up, err := s.uploads.Put(r.Context(), sc, in.Filename, in.Data)
		if err != nil {
			fail(err)
			return
		}
		body, err := rpc.Codec().MarshalOptions.Marshal(uploadToProto(up))
		if err != nil {
			fail(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(body)
	})
}
