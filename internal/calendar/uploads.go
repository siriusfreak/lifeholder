package calendar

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

// HiBob exports between their upload and the import (ARCH-V2 §2.5). A browser cannot stream a
// file into a Connect call, so the export goes up as multipart to POST
// /api/calendar/sources/hibob-file/uploads (under the CSRF exception for the HiBob file) and the
// RPC ImportHiBobFile names it by id. Deprecated since R2 wave 6 (X8): the web sends the file to the
// generic upload endpoint (POST /api/uploads, timeoff_source.go) instead; this path stays for one
// release. An upload is the uploader's own (RLS, visibility always
// private: it lists the person's absences), sealed at rest and gone after uploadTTL.

// UploadPath is where HiBob exports go up.
const UploadPath = "/api/calendar/sources/hibob-file/uploads"

// uploadTTL is how long an upload waits for its import.
const uploadTTL = time.Hour

// ErrUploadsOff: the server has no sealer, so exports cannot wait for an import.
var ErrUploadsOff = errors.New("calendar: uploads are not configured")

// Upload is a stored HiBob export.
type Upload struct {
	ID        uuid.UUID
	Filename  string
	Size      int64
	SHA256    string
	ExpiresAt time.Time
}

func uploadAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "calendar_import_uploads", RowID: id.String(), OwnerID: owner, Purpose: "hibob export upload"}
}

// PutUpload stores an export for the caller and drops the caller's expired uploads.
func (s *Service) PutUpload(ctx context.Context, sc scope.Scope, filename string, data []byte) (Upload, error) {
	if s.evidence.Sealer == nil {
		return Upload{}, ErrUploadsOff
	}
	if len(data) == 0 || len(data) > MaxExportBytes {
		return Upload{}, fmt.Errorf("%w: file size", ErrInvalid)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Upload{}, err
	}
	sealed, err := s.evidence.Sealer.Seal(data, uploadAD(id, sc.UserID))
	if err != nil {
		return Upload{}, err
	}
	sum := sha256.Sum256(data)
	now := s.clock.Now()
	up := Upload{ID: id, Filename: truncate(filename, 255), Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
		ExpiresAt: now.Add(uploadTTL)}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := deleteExpiredUploads(ctx, tx, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO calendar_import_uploads (id, owner_id, household_id, filename, size, sha256, sealed_data, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, up.ID, sc.UserID, sc.HouseholdID, up.Filename, up.Size, up.SHA256, sealed, up.ExpiresAt)
		return err
	})
	return up, err
}

// ImportHiBobUpload imports the caller's upload as ImportTimeOffFile does a posted file, with the
// named source's reader ("" = DefaultFileSource). The upload is taken by the statement that finds
// it, so of two imports of one upload sent at once only one runs (the other gets ErrNotFound); an
// import that fails puts it back, to be tried again.
func (s *Service) ImportHiBobUpload(ctx context.Context, sc scope.Scope, source string, id uuid.UUID) (ImportResult, error) {
	if s.evidence.Sealer == nil {
		return ImportResult{}, ErrUploadsOff
	}
	if _, err := s.fileSource(source); err != nil {
		return ImportResult{}, err
	}
	var filename, sha, sealed string
	var size int64
	var expires time.Time
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `DELETE FROM calendar_import_uploads WHERE id = $1 AND owner_id = $2 AND expires_at > $3
			RETURNING filename, size, sha256, sealed_data, expires_at`, id, sc.UserID, s.clock.Now()).
			Scan(&filename, &size, &sha, &sealed, &expires)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ImportResult{}, ErrNotFound
	}
	if err != nil {
		return ImportResult{}, err
	}
	data, err := s.evidence.Sealer.Open(sealed, uploadAD(id, sc.UserID))
	if err != nil {
		return ImportResult{}, err
	}
	res, err := s.ImportTimeOffFile(ctx, sc, source, filename, data)
	if err != nil {
		if rerr := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO calendar_import_uploads (id, owner_id, household_id, filename, size, sha256, sealed_data, expires_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (id) DO NOTHING`,
				id, sc.UserID, sc.HouseholdID, filename, size, sha, sealed, expires)
			return err
		}); rerr != nil {
			return ImportResult{}, errors.Join(err, rerr)
		}
		return ImportResult{}, err
	}
	return res, nil
}

// deleteExpiredUploads drops the expired uploads the transaction's scope may delete (its user's).
func deleteExpiredUploads(ctx context.Context, tx pgx.Tx, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM calendar_import_uploads WHERE owner_id = lh_user_id() AND expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func uploadToProto(up Upload) *commonv1.UploadResult {
	return &commonv1.UploadResult{Id: up.ID.String(), Filename: up.Filename, Size: up.Size, Sha256: up.SHA256,
		ExpiresAt: timestamppb.New(up.ExpiresAt)}
}

// UploadUseCases is what the upload handler and ImportHiBobFile need.
type UploadUseCases interface {
	PutUpload(ctx context.Context, sc scope.Scope, filename string, data []byte) (Upload, error)
	ImportHiBobUpload(ctx context.Context, sc scope.Scope, source string, id uuid.UUID) (ImportResult, error)
}

// TimeOffUploadUseCases is what ImportHiBobFile needs for a file of the generic upload endpoint.
type TimeOffUploadUseCases interface {
	ImportTimeOffUpload(ctx context.Context, sc scope.Scope, source, token string) (ImportResult, error)
}

func uploads(uc UseCases) (UploadUseCases, error) {
	if u, ok := uc.(UploadUseCases); ok {
		return u, nil
	}
	return nil, ErrUploadsOff
}

// uploadHandler is POST /api/calendar/sources/hibob-file/uploads: the multipart form of the REST
// import (the file part), answered with the UploadResult in protojson, errors as the REST problem
// with its code.
func (s *Server) uploadHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(err error) {
			if pr, ok := problem(err); ok {
				httpx.WriteProblemValue(w, r, pr.body)
				return
			}
			logger.ErrorContext(r.Context(), "calendar: HiBob export upload", "err", err)
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
		}
		sc, err := scope.Require(r.Context())
		if err != nil {
			fail(err)
			return
		}
		uc, err := uploads(s.uc)
		if err != nil {
			fail(err)
			return
		}
		mr, err := r.MultipartReader()
		if err != nil {
			fail(fmt.Errorf("%w: multipart body", ErrInvalid))
			return
		}
		name, data, err := readFilePart(mr)
		if err != nil {
			fail(err)
			return
		}
		up, err := uc.PutUpload(r.Context(), sc, name, data)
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
func (UploadUpkeepArgs) Kind() string { return "calendar.upload_upkeep" }

// UploadUpkeepWorker runs UploadUpkeepArgs.
type UploadUpkeepWorker struct {
	river.WorkerDefaults[UploadUpkeepArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *UploadUpkeepWorker) Work(ctx context.Context, _ *river.Job[UploadUpkeepArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "calendar: members with expired HiBob export uploads",
		`SELECT DISTINCT ON (owner_id) id, owner_id, household_id FROM calendar_import_uploads
			WHERE expires_at <= now() ORDER BY owner_id, id`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return UploadUpkeepUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicUploadUpkeep drops what nobody imported, once a day.
func PeriodicUploadUpkeep() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return UploadUpkeepArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}

// UploadUpkeepUserArgs deletes one member's expired uploads.
type UploadUpkeepUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (UploadUpkeepUserArgs) Kind() string { return "calendar.upload_upkeep_user" }

// UploadUpkeepUserWorker runs UploadUpkeepUserArgs.
type UploadUpkeepUserWorker struct {
	river.WorkerDefaults[UploadUpkeepUserArgs]
	db DB
}

// Work implements river.Worker.
func (w *UploadUpkeepUserWorker) Work(ctx context.Context, _ *river.Job[UploadUpkeepUserArgs]) error {
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		_, err := deleteExpiredUploads(ctx, tx, time.Now())
		return err
	})
}
