package documents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Bulk edit of documents (ARCHITECTURE.md §9.57) and the record states the tax module's filed
// guard compares (§9.56). Hand-written handler (POST /api/documents/bulk), mounted by the
// composition root, and lifeholder.documents.v1.DocumentService.BulkUpdateDocuments over the same
// use case (rpc.go): share or unshare and set where the paper original is kept for up to maxBulk of
// the caller's own documents in one transaction. A document of the other member is skipped and
// counted, never changed.

// maxBulk bounds one bulk edit.
const maxBulk = 200

// BulkPatch is what a bulk edit sets; nil fields stay.
type BulkPatch struct {
	Visibility *scope.Visibility
	// OriginalLocation: "" clears it.
	OriginalLocation *string
}

// BulkResult counts what a bulk edit did.
type BulkResult struct {
	Matched   int `json:"matched"`
	Changed   int `json:"changed"`
	Unchanged int `json:"unchanged"`
	Forbidden int `json:"forbidden"`
	Missing   int `json:"missing"`
}

// BulkUpdate applies p to the caller's own documents among ids.
func (s *Service) BulkUpdate(ctx context.Context, sc scope.Scope, ids []uuid.UUID, p BulkPatch) (BulkResult, error) {
	ids = slices.Compact(slices.SortedFunc(slices.Values(ids), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }))
	if len(ids) == 0 || len(ids) > maxBulk {
		return BulkResult{}, fmt.Errorf("%w: choose 1 to %d documents", ErrInvalid, maxBulk)
	}
	if p.Visibility == nil && p.OriginalLocation == nil {
		return BulkResult{}, fmt.Errorf("%w: nothing to change", ErrInvalid)
	}
	if p.Visibility != nil && !p.Visibility.Valid() {
		return BulkResult{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var location *string
	if p.OriginalLocation != nil {
		l := strings.TrimSpace(strings.ToValidUTF8(*p.OriginalLocation, ""))
		if utf8.RuneCountInString(l) > MaxOriginalLocation {
			return BulkResult{}, fmt.Errorf("%w: original location too long", ErrInvalid)
		}
		location = &l
	}
	res := BulkResult{Matched: len(ids)}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, id := range ids {
			d, err := s.lockOwned(ctx, tx, sc, id)
			switch {
			case errors.Is(err, ErrNotFound):
				res.Missing++
				continue
			case errors.Is(err, ErrForbidden):
				res.Forbidden++
				continue
			case err != nil:
				return err
			}
			changed, eventVis := false, d.Visibility
			if location != nil && *location != deref(d.OriginalLocation) {
				var v any
				if *location != "" {
					v = *location
				}
				if _, err := tx.Exec(ctx, `UPDATE documents SET original_location = $2 WHERE id = $1`, id, v); err != nil {
					return err
				}
				changed = true
			}
			if p.Visibility != nil && *p.Visibility != d.Visibility {
				if err := s.setVisibilityTx(ctx, tx, d, *p.Visibility); err != nil {
					return err
				}
				eventVis, changed = scope.Household, true
			}
			if !changed {
				res.Unchanged++
				continue
			}
			if err := s.publish(ctx, tx, d, KindUpdated, eventVis); err != nil {
				return err
			}
			res.Changed++
		}
		return nil
	})
	return res, err
}

// BulkUseCases is the bulk edit BulkHandler and the RPCServer's BulkUpdateDocuments serve; the
// Service has it.
type BulkUseCases interface {
	BulkUpdate(ctx context.Context, sc scope.Scope, ids []uuid.UUID, p BulkPatch) (BulkResult, error)
}

var _ BulkUseCases = (*Service)(nil)

type bulkRequest struct {
	IDs              []uuid.UUID       `json:"ids"`
	Visibility       *scope.Visibility `json:"visibility,omitempty"`
	OriginalLocation *string           `json:"original_location,omitempty"`
}

// BulkHandler serves POST /api/documents/bulk {ids, visibility?, original_location?} → BulkResult.
func BulkHandler(s BulkUseCases, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, ok := httpx.RequireScope(w, r)
		if !ok {
			return
		}
		var req bulkRequest
		if err := httpx.DecodeJSON(w, r, &req); err != nil {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		res, err := s.BulkUpdate(r.Context(), sc, req.IDs, BulkPatch{Visibility: req.Visibility, OriginalLocation: req.OriginalLocation})
		if err != nil {
			if pr, ok := errProblem(err); ok {
				httpx.WriteProblemValue(w, r, pr.body)
				return
			}
			logger.ErrorContext(r.Context(), "documents: bulk edit failed", "error", err)
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, res)
	})
}

// RecordState is what the tax module's filed guard compares of a document behind a tax item.
type RecordState struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Shared  bool
	Label   string
	Fields  map[string]string
}

// RecordStates reads the states of the documents among ids the caller sees.
func (s *Service) RecordStates(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]RecordState, error) {
	var out []RecordState
	if len(ids) == 0 {
		return out, nil
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility = 'household', title, COALESCE(doc_type, ''),
				doc_date, COALESCE(total::text, ''), COALESCE(currency, ''), COALESCE(tax_category, ''), sha256
			FROM documents WHERE id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st RecordState
			var title, docType, total, currency, taxCat string
			var day *time.Time
			var sum []byte
			if err := rows.Scan(&st.ID, &st.OwnerID, &st.Shared, &title, &docType, &day, &total, &currency, &taxCat, &sum); err != nil {
				return err
			}
			date := ""
			if day != nil {
				date = day.Format(time.DateOnly)
			}
			st.Fields = map[string]string{"doc_type": docType, "date": date, "total": total, "currency": currency,
				"tax_category": taxCat, "file": fmt.Sprintf("%x", sum)}
			st.Label = truncate(title, 80)
			out = append(out, st)
		}
		return rows.Err()
	})
	return out, err
}
