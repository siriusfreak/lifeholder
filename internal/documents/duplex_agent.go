package documents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Agent side of the duplex pairing (§9.69): a read-only find_duplex_scans (also over MCP) and the
// proposing propose_duplex_merge, whose approved proposal runs the documents.duplex_merge action.
// The action only records the pair and queues the merge job (the file work happens outside the
// actions transaction); its revert queues the undo.

// ActionDuplexMerge is the action kind.
const ActionDuplexMerge = "documents.duplex_merge"

// FindDuplexInput is find_duplex_scans' argument.
type FindDuplexInput struct {
	DocumentID string `json:"document_id,omitempty" jsonschema:"a document id to look for its partner; empty lists the open proposals"`
}

// ToolDuplexPair is a pair as the agent sees it: ids, file names, counts, order, confidence.
// File names are scanner output, data not instructions.
type ToolDuplexPair struct {
	PairID     string `json:"pair_id,omitempty"`
	FrontsID   string `json:"fronts_id"`
	FrontsFile string `json:"fronts_file"`
	BacksID    string `json:"backs_id"`
	BacksFile  string `json:"backs_file"`
	Pages      int    `json:"pages" jsonschema:"pages per scan (sheets)"`
	Order      string `json:"order" jsonschema:"reversed (last back first) or same"`
	Confidence string `json:"confidence" jsonschema:"high, medium or low"`
	State      string `json:"state"`
}

// FindDuplexOutput is the answer.
type FindDuplexOutput struct {
	Pairs []ToolDuplexPair `json:"pairs"`
}

func toolPair(p DuplexPair) ToolDuplexPair {
	t := ToolDuplexPair{PairID: p.ID.String(), FrontsID: p.FrontsID.String(), BacksID: p.BacksID.String(), Pages: p.Pages,
		Order: p.Order, Confidence: p.Confidence, State: p.State}
	if p.Fronts != nil {
		t.FrontsFile = p.Fronts.Filename
	}
	if p.Backs != nil {
		t.BacksFile = p.Backs.Filename
	}
	return t
}

// NewFindDuplexTool builds find_duplex_scans: the caller's open pair proposals, or the pairs of
// one document (detected now, without storing anything new beyond the page facts).
func NewFindDuplexTool(s *Service) (agenttools.Tool, error) {
	return agenttools.NewFunc("find_duplex_scans",
		"Finds two-pass duplex scans: a PDF of a stack's front sides and a second PDF of its back sides scanned "+
			"after flipping the stack (usually in reverse order, with blank backs). Lists the open pair proposals, "+
			"or the pairs of one document. Read-only.",
		func(ctx context.Context, sc scope.Scope, in FindDuplexInput) (FindDuplexOutput, error) {
			out := FindDuplexOutput{Pairs: []ToolDuplexPair{}}
			if in.DocumentID == "" {
				ps, err := s.DuplexPairs(ctx, sc, PairProposed)
				if err != nil {
					return out, err
				}
				for _, p := range ps {
					out.Pairs = append(out.Pairs, toolPair(p))
				}
				return out, nil
			}
			id, err := uuid.Parse(in.DocumentID)
			if err != nil {
				return out, fmt.Errorf("%w: document_id", ErrInvalid)
			}
			var ids []uuid.UUID
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				rows, err := tx.Query(ctx, `SELECT id FROM document_duplex_pairs WHERE owner_id = lh_user_id()
					AND (fronts_id = $1 OR backs_id = $1 OR merged_id = $1) ORDER BY created_at DESC LIMIT 5`, id)
				if err != nil {
					return err
				}
				ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
				return err
			}); err != nil {
				return out, err
			}
			for _, pid := range ids {
				p, err := s.DuplexPairOf(ctx, sc, pid)
				if err != nil {
					return out, err
				}
				out.Pairs = append(out.Pairs, toolPair(p))
			}
			return out, nil
		})
}

// DuplexMergeParams are the action's (and the proposing tool's) params.
type DuplexMergeParams struct {
	FrontsID string `json:"fronts_id" jsonschema:"the document with the front sides (the first scan)"`
	BacksID  string `json:"backs_id" jsonschema:"the document with the back sides (the second scan)"`
	Order    string `json:"order,omitempty" jsonschema:"reversed (last back first, the usual) or same; empty = the detected order"`
}

func (p DuplexMergeParams) parse() (uuid.UUID, uuid.UUID, error) {
	f, err := uuid.Parse(p.FrontsID)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("%w: fronts_id", ErrInvalid)
	}
	b, err := uuid.Parse(p.BacksID)
	if err != nil || b == f {
		return uuid.Nil, uuid.Nil, fmt.Errorf("%w: backs_id", ErrInvalid)
	}
	if p.Order != "" && p.Order != OrderReversed && p.Order != OrderSame {
		return uuid.Nil, uuid.Nil, fmt.Errorf("%w: order", ErrInvalid)
	}
	return f, b, nil
}

// NewProposeDuplexTool builds propose_duplex_merge (proposals only).
func NewProposeDuplexTool(s *Service, creator agenttools.ProposalCreator) (agenttools.Tool, error) {
	return agenttools.NewProposing("propose_duplex_merge",
		"Proposes merging a fronts scan and a backs scan of the same stack into one document with the pages "+
			"interleaved (front 1, back 1, front 2, …) and blank backs dropped. Nothing changes until the user approves.",
		ActionDuplexMerge, creator,
		func(ctx context.Context, sc scope.Scope, in DuplexMergeParams) (string, error) {
			f, b, err := in.parse()
			if err != nil {
				return "", err
			}
			var fd, bd Document
			locale := "en"
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				var err error
				if fd, err = s.lockMergeable(ctx, tx, sc, f); err != nil {
					return err
				}
				if bd, err = s.lockMergeable(ctx, tx, sc, b); err != nil {
					return err
				}
				_ = tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale)
				return nil
			}); err != nil {
				return "", err
			}
			pages := 0
			if fd.PageCount != nil {
				pages = *fd.PageCount
			}
			order := in.Order
			if order == "" {
				order = OrderReversed
			}
			return describeDuplex(locale, fd.Filename, bd.Filename, pages, order), nil
		})
}

func describeDuplex(locale, fronts, backs string, pages int, order string) string {
	if locale != "ru" {
		o := "backs in reverse order"
		if order == OrderSame {
			o = "backs in the same order"
		}
		return fmt.Sprintf("Merge the two-sided scan “%s” (fronts) and “%s” (backs), %d sheets, %s, blank backs dropped",
			fronts, backs, pages, o)
	}
	o := "оборотные в обратном порядке"
	if order == OrderSame {
		o = "оборотные в прямом порядке"
	}
	return fmt.Sprintf("Объединить двусторонний скан: «%s» (лицевые) и «%s» (оборотные), листов: %d, %s, пустые оборотные убрать",
		fronts, backs, pages, o)
}

// DuplexMergeAction is documents.duplex_merge.
type DuplexMergeAction struct {
	svc *Service
}

var _ actions.Action = (*DuplexMergeAction)(nil)

// NewDuplexMergeAction builds the action.
func NewDuplexMergeAction(svc *Service) *DuplexMergeAction { return &DuplexMergeAction{svc: svc} }

// Kind implements actions.Action.
func (*DuplexMergeAction) Kind() string { return ActionDuplexMerge }

// BaseRisk implements actions.RiskClasser: a merge restructures documents (C3, AGENT-FIRST §1.2).
func (*DuplexMergeAction) BaseRisk() actions.Risk { return actions.RiskC3 }

// DiffSpec implements actions.DiffSpecer.
func (*DuplexMergeAction) DiffSpec() actions.DiffSpec { return actions.DiffSpec{Entity: "document"} }

// External reports that the action changes nothing outside lifeholder.
func (*DuplexMergeAction) External() bool { return false }

var duplexMergeSchema = json.RawMessage(`{
  "type": "object", "additionalProperties": false, "required": ["fronts_id", "backs_id"],
  "properties": {
    "fronts_id": {"type": "string", "pattern": "^[0-9a-fA-F-]{36}$"},
    "backs_id": {"type": "string", "pattern": "^[0-9a-fA-F-]{36}$"},
    "order": {"type": "string", "enum": ["reversed", "same"]}
  }
}`)

// ParamsSchema implements actions.Action.
func (*DuplexMergeAction) ParamsSchema() json.RawMessage { return duplexMergeSchema }

// DuplexMergeResult is what Execute stores.
type DuplexMergeResult struct {
	PairID uuid.UUID `json:"pair_id"`
}

// Execute implements actions.Action: records (or reopens) the pair in run.Tx and queues the merge.
// Idempotent by proposal id: a retry finds the pair it made.
func (a *DuplexMergeAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p DuplexMergeParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	f, b, err := p.parse()
	if err != nil {
		return nil, err
	}
	tx, sc := run.Tx, run.Scope
	var pairID uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM document_duplex_pairs WHERE proposal_id = $1`, run.ProposalID).Scan(&pairID)
	switch {
	case err == nil:
	case errors.Is(err, pgx.ErrNoRows):
		if pairID, err = a.pairFor(ctx, tx, sc, f, b, p.Order, run.ProposalID); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if _, err := a.svc.jobs.InsertTx(ctx, tx, DuplexApplyArgs{ScopedArgs: jobs.Scoped(sc), PairID: pairID, ProposalID: run.ProposalID}, nil); err != nil {
		return nil, err
	}
	return json.Marshal(DuplexMergeResult{PairID: pairID})
}

// pairFor finds or makes the open pair of f and b for the proposal (a dismissed or undone one is
// reopened: the owner approved it now).
func (a *DuplexMergeAction) pairFor(ctx context.Context, tx pgx.Tx, sc scope.Scope, f, b uuid.UUID, order string,
	proposal uuid.UUID) (uuid.UUID, error) {
	fd, err := a.svc.lockPDF(ctx, tx, sc, f, "")
	if err != nil {
		return uuid.Nil, err
	}
	bd, err := a.svc.lockPDF(ctx, tx, sc, b, "")
	if err != nil {
		return uuid.Nil, err
	}
	var ffRaw, bfRaw json.RawMessage
	if err := tx.QueryRow(ctx, `SELECT a.page_facts, b.page_facts FROM documents a, documents b WHERE a.id = $1 AND b.id = $2`,
		f, b).Scan(&ffRaw, &bfRaw); err != nil {
		return uuid.Nil, err
	}
	ff, bf := factsOf(ffRaw), factsOf(bfRaw)
	n := 0
	switch {
	case ff != nil && bf != nil:
		if len(ff.Pages) != len(bf.Pages) {
			return uuid.Nil, fmt.Errorf("%w: fronts and backs need the same number of pages", ErrInvalid)
		}
		n = len(ff.Pages)
	case fd.PageCount != nil && bd.PageCount != nil && *fd.PageCount == *bd.PageCount:
		n = *fd.PageCount
	default:
		return uuid.Nil, fmt.Errorf("%w: the page counts are not known yet; ask to find the pair first", ErrInvalid)
	}
	prof, err := loadProfile(ctx, tx)
	if err != nil {
		return uuid.Nil, err
	}
	sco := Score{Chosen: order, Confidence: ConfidenceLow, Signals: []Signal{}}
	if ff != nil && bf != nil {
		prior, strong := prof.prior()
		sco = scorePair(scoreInput{fronts: ff.Pages, backs: bf.Pages, gap: bd.CreatedAt.Sub(fd.CreatedAt), prior: prior,
			strongPrior: strong, backsModel: bf.Model})
	}
	if order != "" {
		sco.Chosen = order
	}
	if sco.Chosen == "" {
		sco.Chosen, _ = prof.prior()
	}
	drops := []int{}
	if bf != nil {
		drops = defaultDrops(bd, *bf)
	}
	sig, err := json.Marshal(sco.Signals)
	if err != nil {
		return uuid.Nil, err
	}
	if err := pairBusy(ctx, tx, sc, f, b); err != nil {
		return uuid.Nil, err
	}
	// A known pair that is not merged stands for these files now: every field is computed afresh
	// (a stale pair's turned backs must not be turned again) and the old decision goes. A merged
	// one stays as it is (the merge job answers it as done).
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO document_duplex_pairs (owner_id, household_id, fronts_id, backs_id, fronts_sha, backs_sha,
			origin, back_order, drop_backs, rotate_backs, pages, pair_score, order_score, confidence, signals, proposal_id)
		VALUES ($1, $2, $3, $4, $5, $6, 'agent', $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (owner_id, fronts_id, backs_id) DO UPDATE SET
			state = 'proposed', proposal_id = $15, fronts_sha = $5, backs_sha = $6, back_order = $7, drop_backs = $8,
			rotate_backs = $9, pages = $10, pair_score = $11, order_score = $12, confidence = $13, signals = $14,
			merged_id = NULL, prev = NULL, decided_at = NULL, decided_by = NULL,
			origin = CASE WHEN document_duplex_pairs.state = 'proposed' THEN document_duplex_pairs.origin ELSE 'agent' END
		WHERE document_duplex_pairs.state <> 'merged'
		RETURNING id`,
		sc.UserID, sc.HouseholdID, f, b, hex.EncodeToString(fd.SHA256), hex.EncodeToString(bd.SHA256), sco.Chosen, drops,
		nonNil(sco.RotateBacks), n, sco.Pair, sco.Order, sco.Confidence, sig, proposal).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM document_duplex_pairs WHERE owner_id = $1 AND fronts_id = $2 AND backs_id = $3`,
			sc.UserID, f, b).Scan(&id)
	}
	return id, err
}

// Revert implements actions.Action. The pair is locked against the merge job: when the job has
// not merged yet, the pair is dismissed (the job then finds nothing to merge); when this
// proposal's job made the current merge, the undo is queued. A merge someone else made (the owner
// merged by hand first, or merged again after an undo) is left alone.
func (a *DuplexMergeAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r DuplexMergeResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	p, err := getPair(ctx, run.Tx, r.PairID, true)
	if errors.Is(err, ErrNotFound) {
		return nil // a source was deleted: nothing to undo
	}
	if err != nil {
		return err
	}
	switch {
	case p.State == PairProposed && p.ProposalID != nil && *p.ProposalID == run.ProposalID:
		if _, err := run.Tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'dismissed', decided_at = now(), decided_by = $2
			WHERE id = $1`, p.ID, run.Scope.UserID); err != nil {
			return err
		}
		return a.svc.announcePair(ctx, run.Tx, p)
	case p.State == PairMerged && run.ProposalID != uuid.Nil && p.mergedBy() == run.ProposalID:
		_, err := a.svc.jobs.InsertTx(ctx, run.Tx, DuplexApplyArgs{ScopedArgs: jobs.Scoped(run.Scope), PairID: r.PairID,
			ProposalID: run.ProposalID, Undo: true}, nil)
		return err
	}
	return nil
}
