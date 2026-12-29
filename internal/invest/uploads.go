package invest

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
	"github.com/riverqueue/river"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Broker files between their upload and the import (ARCH-V2 §2.5). A browser cannot stream a file
// into a Connect call, so the file goes up as multipart to POST /api/invest/imports/uploads (the
// CSRF exception for multipart and the import actor of the history apply to it as to the REST
// imports) and the RPCs PreviewImport, CommitImport and ImportUpcomingVests name it by id. An
// upload is the uploader's own (RLS, visibility always private), sealed at rest and gone after
// uploadTTL.

// UploadPath is where broker files go up.
const UploadPath = "/api/invest/imports/uploads"

// uploadTTL is how long an upload waits for its import.
const uploadTTL = time.Hour

// Upload is a stored broker file.
type Upload struct {
	ID        uuid.UUID
	Filename  string
	Size      int64
	SHA256    string
	ExpiresAt time.Time
}

// UploadStore keeps uploads in invest_import_uploads.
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
	return crypto.AD{Table: "invest_import_uploads", RowID: id.String(), OwnerID: owner, Purpose: "broker file upload"}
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
		_, err := tx.Exec(ctx, `INSERT INTO invest_import_uploads (id, owner_id, household_id, filename, size, sha256, sealed_data, expires_at)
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
		return tx.QueryRow(ctx, `SELECT filename, size, sha256, sealed_data, expires_at FROM invest_import_uploads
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

// Claim takes the caller's upload for an import: it is deleted by the statement that finds it, so
// of two imports of one upload sent at once only one runs (the other gets ErrNotFound). The
// returned restore puts it back as it was, for an import that failed and may be tried again.
func (u *UploadStore) Claim(ctx context.Context, sc scope.Scope, id uuid.UUID) (restore func(context.Context) error, err error) {
	var filename, sha, sealed string
	var size int64
	var expires time.Time
	err = u.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `DELETE FROM invest_import_uploads WHERE id = $1 AND owner_id = $2 AND expires_at > $3
			RETURNING filename, size, sha256, sealed_data, expires_at`, id, sc.UserID, u.now()).
			Scan(&filename, &size, &sha, &sealed, &expires)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		return u.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO invest_import_uploads (id, owner_id, household_id, filename, size, sha256, sealed_data, expires_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (id) DO NOTHING`,
				id, sc.UserID, sc.HouseholdID, filename, size, sha, sealed, expires)
			return err
		})
	}, nil
}

// Delete drops the caller's upload (gone already is fine).
func (u *UploadStore) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return u.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM invest_import_uploads WHERE id = $1 AND owner_id = $2`, id, sc.UserID)
		return err
	})
}

// deleteExpiredUploads drops the expired uploads the transaction's scope may delete (its user's).
func deleteExpiredUploads(ctx context.Context, tx pgx.Tx, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM invest_import_uploads WHERE owner_id = lh_user_id() AND expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func uploadToProto(up Upload) *commonv1.UploadResult {
	return &commonv1.UploadResult{Id: up.ID.String(), Filename: up.Filename, Size: up.Size, Sha256: up.SHA256,
		ExpiresAt: timestamppb.New(up.ExpiresAt)}
}

// uploadHandler is POST /api/invest/imports/uploads: the multipart form of the REST imports (the
// file part; the other fields are the RPCs' ImportOptions), answered with the UploadResult in
// protojson, errors as the REST problem with its code.
func (s *Server) uploadHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(err error) {
			if pr, ok := errProblem(err); ok {
				httpx.WriteProblemValue(w, r, pr.body)
				return
			}
			logger.ErrorContext(r.Context(), "invest: broker file upload", "err", err)
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
		}
		sc, err := scope.Require(r.Context())
		if err != nil {
			fail(err)
			return
		}
		if s.uploads == nil {
			fail(ErrNoSealer)
			return
		}
		mr, err := r.MultipartReader()
		if err != nil {
			fail(fmt.Errorf("%w: multipart body", ErrInvalid))
			return
		}
		f, err := s.readUpload(mr)
		if err != nil {
			fail(err)
			return
		}
		up, err := s.uploads.Put(r.Context(), sc, f.Filename, f.Data)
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

// ---- upkeep ----

// UploadUpkeepArgs is the daily fan-out: one UploadUpkeepUserArgs per member with expired uploads.
type UploadUpkeepArgs struct{}

// Kind implements river.JobArgs.
func (UploadUpkeepArgs) Kind() string { return "invest.upload_upkeep" }

// UploadUpkeepWorker runs UploadUpkeepArgs.
type UploadUpkeepWorker struct {
	river.WorkerDefaults[UploadUpkeepArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewUploadUpkeepWorker builds the worker.
func NewUploadUpkeepWorker(db SystemDB, ins jobs.ManyInserter) *UploadUpkeepWorker {
	return &UploadUpkeepWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *UploadUpkeepWorker) Work(ctx context.Context, _ *river.Job[UploadUpkeepArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "invest: members with expired broker file uploads",
		`SELECT DISTINCT ON (owner_id) id, owner_id, household_id FROM invest_import_uploads
			WHERE expires_at <= now() ORDER BY owner_id, id`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return UploadUpkeepUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicUploadUpkeep drops what nobody imported, once a night (03:40 in loc).
func PeriodicUploadUpkeep(loc *time.Location) *river.PeriodicJob {
	if loc == nil {
		loc = time.UTC
	}
	return river.NewPeriodicJob(DailyAt{Hour: 3, Minute: 40, Loc: loc},
		func() (river.JobArgs, *river.InsertOpts) { return UploadUpkeepArgs{}, nil }, nil)
}

// UploadUpkeepUserArgs deletes one member's expired uploads.
type UploadUpkeepUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (UploadUpkeepUserArgs) Kind() string { return "invest.upload_upkeep_user" }

// UploadUpkeepUserWorker runs UploadUpkeepUserArgs.
type UploadUpkeepUserWorker struct {
	river.WorkerDefaults[UploadUpkeepUserArgs]
	db DB
}

// NewUploadUpkeepUserWorker builds the worker.
func NewUploadUpkeepUserWorker(db DB) *UploadUpkeepUserWorker { return &UploadUpkeepUserWorker{db: db} }

// Work implements river.Worker.
func (w *UploadUpkeepUserWorker) Work(ctx context.Context, job *river.Job[UploadUpkeepUserArgs]) error {
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		_, err := deleteExpiredUploads(ctx, tx, time.Now())
		return err
	})
}
