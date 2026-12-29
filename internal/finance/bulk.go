package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	plhistory "github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Bulk edit of bookings (ARCHITECTURE.md §9.57): one run sets a category or sets/removes the tax tag
// on up to maxBulk bookings chosen by ids or by a view filter, in one transaction. Every booking's
// state before is kept (finance_bulk_run_items), so the run is undone as a whole; a booking changed
// again since is left alone. Locked (§9.56) and split bookings and bookings only their owner may
// change are skipped and counted. The run id is the change history's run (§9.55) of the request.

// maxBulk bounds one run.
const maxBulk = 500

// BulkOpKind is what a run does.
type BulkOpKind string

// Bulk operations.
const (
	BulkSetCategory  BulkOpKind = "set_category"
	BulkSetTaxTag    BulkOpKind = "set_tax_tag"
	BulkRemoveTaxTag BulkOpKind = "remove_tax_tag"
)

// BulkOp is one operation.
type BulkOp struct {
	Kind     BulkOpKind `json:"kind"`
	Category string     `json:"category,omitempty"`
	TaxTag   TaxTag     `json:"tax_tag,omitempty"`
}

func (o BulkOp) validate() error {
	switch o.Kind {
	case BulkSetCategory:
		if _, ok := LookupCategory(o.Category); !ok {
			return fmt.Errorf("%w: unknown category (list_categories lists the keys)", ErrInvalid)
		}
	case BulkSetTaxTag:
		if o.TaxTag == "" || !knownTaxTag(o.TaxTag) {
			return fmt.Errorf("%w: tax tag must be one of %s", ErrInvalid, taxTagList())
		}
	case BulkRemoveTaxTag:
	default:
		return fmt.Errorf("%w: operation", ErrInvalid)
	}
	return nil
}

// BulkInput selects bookings by IDs or, without ids, by Filter.
type BulkInput struct {
	IDs    []uuid.UUID
	Filter *ViewFilter
	Op     BulkOp
	// RunID names the run (an approved proposal's id, so its undo and «История» agree, §9.67);
	// nil takes the change history's run of the request or job.
	RunID *uuid.UUID
}

// BulkEditResult is what a run (or its undo) did.
type BulkEditResult struct {
	RunID     uuid.UUID
	Matched   int
	Changed   int
	Unchanged int
	Locked    int
	Split     int
	Forbidden int
	// Outcomes per booking, in id order: what the run did to each (the MCP preview, §9.67).
	Outcomes []BulkOutcome
}

// BulkOutcome is one booking's outcome in a run.
type BulkOutcome struct {
	ID      uuid.UUID `json:"id"`
	Outcome string    `json:"outcome"` // changed, unchanged, locked, split, forbidden
	From    string    `json:"from,omitempty"`
	To      string    `json:"to,omitempty"`
}

// BulkRun is a past run.
type BulkRun struct {
	ID        uuid.UUID
	Op        BulkOp
	Matched   int
	Changed   int
	UndoneAt  *time.Time
	CreatedAt time.Time
}

// BulkUseCases are what the HTTP adapter needs.
type BulkUseCases interface {
	BulkEdit(ctx context.Context, sc scope.Scope, in BulkInput) (BulkEditResult, error)
	UndoBulk(ctx context.Context, sc scope.Scope, runID uuid.UUID) (BulkEditResult, error)
	BulkRuns(ctx context.Context, sc scope.Scope) ([]BulkRun, error)
}

var _ BulkUseCases = (*Service)(nil)

// bulkState is the part of a booking a run changes and its undo restores.
const bulkState = `jsonb_build_object('category_key', category_key, 'category_source', category_source,
	'category_confidence', category_confidence, 'category_rule_id', category_rule_id, 'category_model', category_model,
	'suggested_category', suggested_category, 'needs_review', needs_review, 'tax_tag', tax_tag,
	'tax_tag_manual', tax_tag_manual, 'categorized_at', categorized_at, 'is_transfer', is_transfer,
	'pair_override', pair_override, 'pre_pair', pre_pair)`

func readBulkState(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]byte, error) {
	var b []byte
	err := tx.QueryRow(ctx, `SELECT `+bulkState+` FROM transactions WHERE id = $1`, id).Scan(&b)
	return b, err
}

// historyRun is the change-history run of the request or job (§9.55), or nil outside one. A bulk
// run takes it as its id (a second bulk edit in the same run gets a fresh one), so «История» and the bulk undo name the same run: the run's changes in
// entity_changes carry it, and "revert this run" there reverts the same bookings.
func historyRun(ctx context.Context) *uuid.UUID {
	if a, ok := plhistory.From(ctx); ok && a.RunID != uuid.Nil {
		return &a.RunID
	}
	return nil
}

// BulkEdit runs one operation over the selected bookings.
func (s *Service) BulkEdit(ctx context.Context, sc scope.Scope, in BulkInput) (BulkEditResult, error) {
	if err := in.Op.validate(); err != nil {
		return BulkEditResult{}, err
	}
	ids := slices.Compact(slices.SortedFunc(slices.Values(in.IDs), func(a, b uuid.UUID) int {
		return slices.Compare(a[:], b[:])
	}))
	if len(ids) == 0 && in.Filter == nil {
		return BulkEditResult{}, fmt.Errorf("%w: choose bookings or a filter", ErrInvalid)
	}
	if len(ids) > maxBulk {
		return BulkEditResult{}, fmt.Errorf("%w: at most %d bookings at once", ErrInvalid, maxBulk)
	}
	if len(ids) == 0 {
		if err := in.Filter.validate(); err != nil {
			return BulkEditResult{}, err
		}
	}
	opJSON, err := json.Marshal(in.Op)
	if err != nil {
		return BulkEditResult{}, err
	}
	var res BulkEditResult
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		res, err = s.bulkEditTx(ctx, tx, sc, ids, in, opJSON)
		return err
	})
	return res, err
}

// bulkEditTx is BulkEdit inside tx (the bulk_edit action runs it in the proposal's transaction).
func (s *Service) bulkEditTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, ids []uuid.UUID, in BulkInput, opJSON []byte) (BulkEditResult, error) {
	var res BulkEditResult
	runID := in.RunID
	if runID == nil {
		runID = historyRun(ctx)
	}
	err := func() error {
		if len(ids) == 0 {
			var err error
			if ids, err = viewIDs(ctx, tx, *in.Filter, maxBulk); err != nil {
				return err
			}
			if len(ids) > maxBulk {
				return fmt.Errorf("%w: more than %d bookings match: narrow the filter", ErrInvalid, maxBulk)
			}
		}
		res = BulkEditResult{Matched: len(ids)}
		if err := tx.QueryRow(ctx, `INSERT INTO finance_bulk_runs (id, owner_id, household_id, op, matched, changed)
			VALUES (COALESCE((SELECT $5::uuid WHERE NOT EXISTS (SELECT 1 FROM finance_bulk_runs WHERE id = $5::uuid)),
				gen_random_uuid()), $1, $2, $3, $4, 0) RETURNING id`,
			sc.UserID, sc.HouseholdID, opJSON, len(ids), runID).Scan(&res.RunID); err != nil {
			return err
		}
		locked, err := lockedSet(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.bulkOne(ctx, tx, sc, res.RunID, id, in.Op, locked[id], &res); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE finance_bulk_runs SET changed = $2 WHERE id = $1`, res.RunID, res.Changed)
		return err
	}()
	return res, err
}

// bulkOne applies op to one booking (a savepoint keeps a refused change from spoiling the run).
func (s *Service) bulkOne(ctx context.Context, tx pgx.Tx, sc scope.Scope, run, id uuid.UUID, op BulkOp, locked bool,
	res *BulkEditResult) error {
	out := BulkOutcome{ID: id}
	note := func(o string, n *int) error {
		*n++
		out.Outcome = o
		res.Outcomes = append(res.Outcomes, out)
		return nil
	}
	t, err := getTransaction(ctx, tx, id)
	if errors.Is(err, ErrNotFound) {
		return note("forbidden", &res.Forbidden)
	}
	if err != nil {
		return err
	}
	switch op.Kind {
	case BulkSetCategory:
		out.From, out.To = t.CategoryKey, op.Category
	case BulkSetTaxTag:
		out.From, out.To = string(t.TaxTag), string(op.TaxTag)
	case BulkRemoveTaxTag:
		out.From = string(t.TaxTag)
	}
	switch {
	case t.OwnerID != sc.UserID && t.Visibility != scope.Household:
		out.From, out.To = "", ""
		return note("forbidden", &res.Forbidden)
	case locked:
		return note("locked", &res.Locked)
	case t.CategorySource == SourceSplit:
		return note("split", &res.Split)
	}
	switch op.Kind {
	case BulkSetCategory:
		if t.CategoryKey == op.Category && t.CategorySource == SourceUser {
			return note("unchanged", &res.Unchanged)
		}
	case BulkSetTaxTag:
		if t.TaxTag == op.TaxTag {
			return note("unchanged", &res.Unchanged)
		}
	case BulkRemoveTaxTag:
		if t.TaxTag == "" {
			return note("unchanged", &res.Unchanged)
		}
	}
	before, err := readBulkState(ctx, tx, id)
	if err != nil {
		return err
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	switch op.Kind {
	case BulkSetCategory:
		_, err = s.setCategory(ctx, sp, sc, id, CategoryChange{Category: op.Category, Origin: "user"})
	default:
		var tag any
		if op.Kind == BulkSetTaxTag {
			tag = string(op.TaxTag)
		}
		if _, err = sp.Exec(ctx, `UPDATE transactions SET tax_tag = $2, tax_tag_manual = true WHERE id = $1`, id, tag); err == nil {
			err = s.publish(ctx, sp, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID, vis: t.Visibility},
				KindTxCategorized, "user", map[string]any{"category": t.CategoryKey, "source": string(SourceUser), "tax_tag": tag})
		}
	}
	if errors.Is(err, ErrForbidden) || errors.Is(err, ErrLocked) || isLockViolation(err) {
		if rbErr := sp.Rollback(ctx); rbErr != nil {
			return rbErr
		}
		if errors.Is(err, ErrForbidden) {
			return note("forbidden", &res.Forbidden)
		}
		return note("locked", &res.Locked)
	}
	if err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	if err := sp.Commit(ctx); err != nil {
		return err
	}
	after, err := readBulkState(ctx, tx, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO finance_bulk_run_items (owner_id, household_id, run_id, tx_id, before, after)
		VALUES ($1, $2, $3, $4, $5, $6)`, sc.UserID, sc.HouseholdID, run, id, before, after); err != nil {
		return err
	}
	return note("changed", &res.Changed)
}

// UndoBulk restores the bookings of one of the caller's runs; a booking changed again since the run
// (or now locked) is left as it is and counted.
func (s *Service) UndoBulk(ctx context.Context, sc scope.Scope, runID uuid.UUID) (BulkEditResult, error) {
	var res BulkEditResult
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		res, err = s.undoBulkTx(ctx, tx, sc, runID, nil)
		return err
	})
	return res, err
}

// undoBulkTx is UndoBulk inside tx. The run and its items are the author's rows: asAuthor (nil
// for the author's own undo) reads and closes them in the author's scope when the spouse reverts a
// plan's shared bookings, while the bookings are set back in sc. Outcomes says what happened to
// each booking: changed (set back), locked, forbidden (changed again since) or missing.
func (s *Service) undoBulkTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, runID uuid.UUID, asAuthor func(func() error) error) (BulkEditResult, error) {
	res := BulkEditResult{RunID: runID}
	if asAuthor == nil {
		asAuthor = func(fn func() error) error { return fn() }
	}
	err := func() error {
		type item struct {
			tx            uuid.UUID
			before, after []byte
		}
		var items []item
		if err := asAuthor(func() error {
			var undone *time.Time
			err := tx.QueryRow(ctx, `SELECT undone_at FROM finance_bulk_runs WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`,
				runID).Scan(&undone)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if undone != nil {
				return fmt.Errorf("%w: the run was undone already", ErrInvalid)
			}
			rows, err := tx.Query(ctx, `SELECT tx_id, before, after FROM finance_bulk_run_items WHERE run_id = $1 ORDER BY tx_id`, runID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var it item
				if err := rows.Scan(&it.tx, &it.before, &it.after); err != nil {
					return err
				}
				items = append(items, it)
			}
			return rows.Err()
		}); err != nil {
			return err
		}
		res.Matched = len(items)
		ids := make([]uuid.UUID, len(items))
		for i, it := range items {
			ids[i] = it.tx
		}
		locked, err := lockedSet(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, it := range items {
			if locked[it.tx] {
				res.Locked++
				res.Outcomes = append(res.Outcomes, BulkOutcome{ID: it.tx, Outcome: "locked"})
				continue
			}
			var same bool
			var vis string
			err := tx.QueryRow(ctx, `SELECT `+bulkState+` = $2::jsonb,
					CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END FROM transactions WHERE id = $1`,
				it.tx, it.after).Scan(&same, &vis)
			if errors.Is(err, pgx.ErrNoRows) {
				res.Forbidden++
				res.Outcomes = append(res.Outcomes, BulkOutcome{ID: it.tx, Outcome: "missing"})
				continue
			}
			if err != nil {
				return err
			}
			if !same {
				res.Forbidden++
				res.Outcomes = append(res.Outcomes, BulkOutcome{ID: it.tx, Outcome: "forbidden"})
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE transactions t SET category_key = x.b->>'category_key',
					category_source = x.b->>'category_source',
					category_confidence = (x.b->>'category_confidence')::numeric,
					category_rule_id = (SELECT r.id FROM finance_rules r WHERE r.id = (x.b->>'category_rule_id')::uuid),
					category_model = x.b->>'category_model', suggested_category = x.b->>'suggested_category',
					needs_review = (x.b->>'needs_review')::boolean, tax_tag = x.b->>'tax_tag',
					tax_tag_manual = (x.b->>'tax_tag_manual')::boolean, categorized_at = (x.b->>'categorized_at')::timestamptz,
					is_transfer = CASE WHEN t.owner_id = lh_user_id() THEN (x.b->>'is_transfer')::boolean ELSE t.is_transfer END,
					pair_override = CASE WHEN t.owner_id = lh_user_id() THEN x.b->>'pair_override' ELSE t.pair_override END,
					pre_pair = CASE WHEN t.owner_id = lh_user_id() THEN NULLIF(x.b->'pre_pair', 'null'::jsonb) ELSE t.pre_pair END
				FROM (SELECT $2::jsonb AS b) x WHERE t.id = $1`, it.tx, it.before); err != nil {
				return err
			}
			var before struct {
				Category *string `json:"category_key"`
			}
			_ = json.Unmarshal(it.before, &before)
			cat := ""
			if before.Category != nil {
				cat = *before.Category
			}
			if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: it.tx, owner: sc.UserID, hh: sc.HouseholdID,
				vis: scope.Visibility(vis)}, KindTxCategorized, "user", map[string]any{"category": cat, "source": "undo"}); err != nil {
				return err
			}
			res.Changed++
			res.Outcomes = append(res.Outcomes, BulkOutcome{ID: it.tx, Outcome: "changed", From: cat})
		}
		return asAuthor(func() error {
			_, err := tx.Exec(ctx, `UPDATE finance_bulk_runs SET undone_at = now() WHERE id = $1`, runID)
			return err
		})
	}()
	return res, err
}

// BulkRuns lists the caller's last runs.
func (s *Service) BulkRuns(ctx context.Context, sc scope.Scope) ([]BulkRun, error) {
	var out []BulkRun
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, op, matched, changed, undone_at, created_at FROM finance_bulk_runs
			WHERE owner_id = lh_user_id() ORDER BY created_at DESC, id DESC LIMIT 20`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r BulkRun
			var op []byte
			if err := rows.Scan(&r.ID, &op, &r.Matched, &r.Changed, &r.UndoneAt, &r.CreatedAt); err != nil {
				return err
			}
			if err := json.Unmarshal(op, &r.Op); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// ---- HTTP ----

func bulkResultToAPI(r BulkEditResult) api.BulkResult {
	return api.BulkResult{RunId: r.RunID, Matched: r.Matched, Changed: r.Changed, Unchanged: r.Unchanged, Locked: r.Locked,
		Split: r.Split, Forbidden: r.Forbidden}
}

func bulkOpToAPI(o BulkOp) api.BulkOp {
	out := api.BulkOp{Kind: api.BulkOpKind(o.Kind)}
	if o.Category != "" {
		c := o.Category
		out.Category = &c
	}
	if o.TaxTag != "" {
		t := api.TaxTag(o.TaxTag)
		out.TaxTag = &t
	}
	return out
}

// BulkEditTransactions implements api.StrictServerInterface.
func (s *Server) BulkEditTransactions(ctx context.Context, req api.BulkEditTransactionsRequestObject) (api.BulkEditTransactionsResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.BulkEditTransactionsResponseObject {
		return api.BulkEditTransactionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.BulkEditTransactionsResponseObject, error) {
		if req.Body == nil || s.bulk == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		in := BulkInput{Op: BulkOp{Kind: BulkOpKind(req.Body.Op.Kind)}}
		if req.Body.Op.Category != nil {
			in.Op.Category = *req.Body.Op.Category
		}
		if req.Body.Op.TaxTag != nil {
			in.Op.TaxTag = TaxTag(*req.Body.Op.TaxTag)
		}
		if req.Body.Ids != nil {
			in.IDs = *req.Body.Ids
		}
		if req.Body.Filter != nil && len(in.IDs) == 0 {
			f, err := viewFilterFromAPI(*req.Body.Filter)
			if err != nil {
				return nil, err
			}
			in.Filter = &f
		}
		r, err := s.bulk.BulkEdit(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return api.BulkEditTransactions200JSONResponse(bulkResultToAPI(r)), nil
	})
}

// UndoBulkRun implements api.StrictServerInterface.
func (s *Server) UndoBulkRun(ctx context.Context, req api.UndoBulkRunRequestObject) (api.UndoBulkRunResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.UndoBulkRunResponseObject {
		return api.UndoBulkRundefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.UndoBulkRunResponseObject, error) {
		if s.bulk == nil {
			return nil, ErrNotFound
		}
		r, err := s.bulk.UndoBulk(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.UndoBulkRun200JSONResponse(bulkResultToAPI(r)), nil
	})
}

// ListBulkRuns implements api.StrictServerInterface.
func (s *Server) ListBulkRuns(ctx context.Context, _ api.ListBulkRunsRequestObject) (api.ListBulkRunsResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.ListBulkRunsResponseObject {
		return api.ListBulkRunsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.ListBulkRunsResponseObject, error) {
		if s.bulk == nil {
			return nil, ErrNotFound
		}
		runs, err := s.bulk.BulkRuns(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := make(api.ListBulkRuns200JSONResponse, 0, len(runs))
		for _, r := range runs {
			out = append(out, api.BulkRun{Id: r.ID, Op: bulkOpToAPI(r.Op), Matched: r.Matched, Changed: r.Changed,
				UndoneAt: r.UndoneAt, CreatedAt: r.CreatedAt})
		}
		return out, nil
	})
}
