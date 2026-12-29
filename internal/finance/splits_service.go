package finance

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SplitUseCases are the split use cases the HTTP adapter needs (§9.47).
type SplitUseCases interface {
	TransactionSplit(ctx context.Context, sc scope.Scope, txID uuid.UUID) (TxSplit, error)
	SetTransactionSplit(ctx context.Context, sc scope.Scope, txID uuid.UUID, in SplitInput) (TxSplit, error)
	DeleteTransactionSplit(ctx context.Context, sc scope.Scope, txID uuid.UUID) (TxSplit, error)
	ShareSplitLabels(ctx context.Context, sc scope.Scope, txID uuid.UUID, shared bool) (TxSplit, error)
}

// SplitService splits bookings by line items. Receipts (may be nil) are the linked receipts and
// documents the suggestions are made from.
type SplitService struct {
	svc      *Service
	receipts *ReceiptService
}

var _ SplitUseCases = (*SplitService)(nil)

// NewSplitService builds the split use cases.
func NewSplitService(svc *Service, receipts *ReceiptService) *SplitService {
	return &SplitService{svc: svc, receipts: receipts}
}

// splitHead is the split's head row.
type splitHead struct {
	ID         uuid.UUID
	CreatedBy  uuid.UUID
	PrevCat    *string
	PrevSource *string
	PrevConf   *float64
	PrevTag    *string
	PrevManual bool
	PrevReview bool
}

func loadSplitHead(ctx context.Context, tx pgx.Tx, txID uuid.UUID, lock bool) (*splitHead, error) {
	q := `SELECT id, created_by, prev_category, prev_source, prev_confidence::float8, prev_tax_tag, prev_tax_manual, prev_review
		FROM finance_tx_splits WHERE tx_id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var h splitHead
	err := tx.QueryRow(ctx, q, txID).Scan(&h.ID, &h.CreatedBy, &h.PrevCat, &h.PrevSource, &h.PrevConf, &h.PrevTag,
		&h.PrevManual, &h.PrevReview)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// loadSplitParts reads the parts of the bookings ids in order, with the item names the caller may
// see (RLS on finance_tx_split_labels).
func loadSplitParts(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]SplitPart, map[uuid.UUID]labelState, error) {
	parts := map[uuid.UUID][]SplitPart{}
	states := map[uuid.UUID]labelState{}
	if len(ids) == 0 {
		return parts, states, nil
	}
	rows, err := tx.Query(ctx, `SELECT p.tx_id, p.category_key, p.amount::text, COALESCE(p.tax_tag, ''), p.person_id, p.remainder,
			p.labelled, l.label, COALESCE(l.source, ''), l.source_id, COALESCE(l.item_index, -1),
			COALESCE(l.owner_id = lh_user_id(), false), COALESCE(l.visibility = 'household', false)
		FROM finance_tx_split_parts p LEFT JOIN finance_tx_split_labels l ON l.part_id = p.id
		WHERE p.tx_id = ANY($1) ORDER BY p.tx_id, p.position`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var p SplitPart
		var amount, tag string
		var person, source *uuid.UUID
		var label *string
		var mine, shared bool
		var idx int
		if err := rows.Scan(&id, &p.Category, &amount, &tag, &person, &p.Remainder, &p.Labelled, &label, &p.Source, &source,
			&idx, &mine, &shared); err != nil {
			return nil, nil, err
		}
		if p.Amount, err = parseDecimal(amount); err != nil {
			return nil, nil, err
		}
		p.TaxTag, p.ItemIndex = TaxTag(tag), idx
		if person != nil {
			p.PersonID = *person
		}
		if source != nil {
			p.SourceID = *source
		}
		st := states[id]
		if label != nil {
			p.Label, p.LabelShared = *label, shared
			if mine {
				st.mine = true
				st.shared = st.shared || shared
			}
		} else if p.Labelled {
			st.hidden = true
		}
		states[id] = st
		parts[id] = append(parts[id], p)
	}
	return parts, states, rows.Err()
}

type labelState struct{ mine, shared, hidden bool }

// canSplit reports whether the caller may split t: a payment (not a transfer) they own or see as
// shared.
func canSplit(t Transaction, me uuid.UUID) bool {
	return t.Amount.IsNegative() && !t.IsTransfer && (t.OwnerID == me || t.Visibility == scope.Household)
}

// TransactionSplit returns the booking's split and suggestions from the linked receipts the caller
// sees.
func (s *SplitService) TransactionSplit(ctx context.Context, sc scope.Scope, txID uuid.UUID) (TxSplit, error) {
	var out TxSplit
	var t Transaction
	learnt := map[string]string{}
	err := s.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if t, err = getTransaction(ctx, tx, txID); err != nil {
			return err
		}
		if out, err = readSplit(ctx, tx, sc, t); err != nil {
			return err
		}
		if !out.CanEdit {
			return nil
		}
		// What the caller named before teaches the categories of new lines (their own labels only).
		rows, err := tx.Query(ctx, `SELECT l.label, p.category_key FROM finance_tx_split_labels l
			JOIN finance_tx_split_parts p ON p.id = l.part_id
			WHERE l.owner_id = lh_user_id() ORDER BY l.updated_at LIMIT 5000`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var label, cat string
			if err := rows.Scan(&label, &cat); err != nil {
				return err
			}
			if k := itemKey(label); k != "" {
				learnt[k] = cat
			}
		}
		return rows.Err()
	})
	if err != nil || !out.CanEdit || s.receipts == nil {
		return out, err
	}
	receipts, err := s.receipts.ForTransaction(ctx, sc, txID)
	if err != nil {
		return out, err
	}
	fallback := splitFallbackCategory(t.CategoryKey, out.PrevCategory)
	if t.CategorySource == SourceSplit {
		fallback = splitFallbackCategory(out.PrevCategory, "")
	}
	for _, r := range receipts {
		if r.Currency != "" && r.Currency != t.Currency {
			continue
		}
		paid := false
		for _, l := range r.Links {
			paid = paid || (l.ID == txID && l.Role == RolePayment)
		}
		if !paid {
			continue
		}
		sg := suggestSplit(t.Amount, r.Items, fallback, learnt)
		if len(sg.Parts) == 0 {
			continue
		}
		sg.Source, sg.SourceID, sg.Merchant, sg.Mine = r.Source, r.ID, r.Merchant, r.OwnerID == sc.UserID
		if sg.Source == "" {
			sg.Source = SplitMail
		}
		out.Suggestions = append(out.Suggestions, sg)
	}
	sortSuggestions(out.Suggestions)
	return out, nil
}

// readSplit reads t's split as the caller sees it.
func readSplit(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Transaction) (TxSplit, error) {
	out := TxSplit{TxID: t.ID, Currency: t.Currency, CanEdit: canSplit(t, sc.UserID)}
	h, err := loadSplitHead(ctx, tx, t.ID, false)
	if err != nil || h == nil {
		return out, err
	}
	out.ByMe = h.CreatedBy == sc.UserID
	out.PrevCategory = deref(h.PrevCat)
	parts, states, err := loadSplitParts(ctx, tx, []uuid.UUID{t.ID})
	if err != nil {
		return out, err
	}
	out.Parts = parts[t.ID]
	st := states[t.ID]
	out.LabelsMine, out.LabelsShared, out.LabelsHidden = st.mine, st.shared, st.hidden
	return out, nil
}

// lockSplittable locks the booking and checks the caller may split it.
func lockSplittable(ctx context.Context, tx pgx.Tx, sc scope.Scope, txID uuid.UUID) (Transaction, error) {
	t, err := getTransaction(ctx, tx, txID)
	if err != nil {
		return Transaction{}, err
	}
	if t, err = getTransactionForUpdate(ctx, tx, txID); err != nil {
		return Transaction{}, err
	}
	if t.OwnerID != sc.UserID && t.Visibility != scope.Household {
		return Transaction{}, ErrNotFound
	}
	if !canSplit(t, sc.UserID) {
		return Transaction{}, fmt.Errorf("%w: only a payment that is not a transfer can be split", ErrInvalid)
	}
	return t, nil
}

// SetTransactionSplit stores (or replaces) the booking's split. The parts must sum to the booking;
// the booking gets the largest part's category (source split). Item names are the caller's,
// household-visible only when they share them on a shared booking; a receipt named as the source
// must be one the caller sees linked to this booking.
func (s *SplitService) SetTransactionSplit(ctx context.Context, sc scope.Scope, txID uuid.UUID, in SplitInput) (TxSplit, error) {
	linked := false
	if in.Source == SplitMail || in.Source == SplitDocument {
		if s.receipts != nil {
			rs, err := s.receipts.ForTransaction(ctx, sc, txID)
			if err != nil {
				return TxSplit{}, err
			}
			for _, r := range rs {
				linked = linked || (r.ID == in.SourceID && (r.Source == in.Source || (r.Source == "" && in.Source == SplitMail)))
			}
		}
	}
	var out TxSplit
	err := s.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.setSplitTx(ctx, tx, sc, txID, in, linked, nil)
		return err
	})
	return out, err
}

// setSplitTx is SetTransactionSplit's write inside tx. linked says the split's receipt (in.SourceID)
// is linked to the booking as the caller sees it; partLinked names further receipts linked to it,
// whose ids a part may carry as its own source (a Klarna debit split by the orders it paid, one
// receipt per part).
func (s *SplitService) setSplitTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, txID uuid.UUID, in SplitInput, linked bool,
	partLinked map[uuid.UUID]bool) (TxSplit, error) {
	var out TxSplit
	err := func() error {
		t, err := lockSplittable(ctx, tx, sc, txID)
		if err != nil {
			return err
		}
		if err := ensureUnlocked(ctx, tx, txID); err != nil { // §9.56
			return err
		}
		if (in.Source == SplitMail || in.Source == SplitDocument) && !linked {
			// A receipt the caller does not see linked: the names keep its provenance only when the
			// split being replaced already carries it in names the caller sees (the other member's
			// shared names of their private receipt); otherwise they are the caller's own names
			// (an undo of an undo of such a split, or a stale draft) and say nothing of the receipt.
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_tx_split_labels
					WHERE tx_id = $1 AND source = $2 AND source_id = $3)`, txID, string(in.Source), in.SourceID).
				Scan(&linked); err != nil {
				return err
			}
			if !linked {
				in.Source, in.SourceID = SplitManual, uuid.Nil
			}
		}
		norm, err := normalizeSplit(in, t.Amount)
		if err != nil {
			return err
		}
		for i, p := range norm.Parts {
			if p.PersonID == uuid.Nil {
				continue
			}
			var member bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND household_id = lh_household_id())`,
				p.PersonID).Scan(&member); err != nil {
				return err
			}
			if !member {
				return fmt.Errorf("%w: part %d: person", ErrInvalid, i+1)
			}
		}
		h, err := loadSplitHead(ctx, tx, txID, true)
		if err != nil {
			return err
		}
		vis := string(t.Visibility)
		if h == nil {
			h = &splitHead{}
			if err := tx.QueryRow(ctx, `INSERT INTO finance_tx_splits (owner_id, household_id, visibility, tx_id, created_by,
					prev_category, prev_source, prev_confidence, prev_tax_tag, prev_tax_manual, prev_review)
				SELECT owner_id, household_id, CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END, id, $2,
					category_key, category_source, category_confidence, tax_tag, tax_tag_manual, needs_review
				FROM transactions WHERE id = $1 RETURNING id`, txID, sc.UserID).Scan(&h.ID); err != nil {
				return err
			}
		} else {
			// Replacing: the old parts go, and with them every old item name (FK cascade, also the
			// other member's private ones: they named parts that no longer exist).
			if _, err := tx.Exec(ctx, `DELETE FROM finance_tx_split_parts WHERE split_id = $1`, h.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE finance_tx_splits SET created_by = $2 WHERE id = $1`, h.ID, sc.UserID); err != nil {
				return err
			}
		}
		labelVis := scope.Private
		if norm.ShareLabels && t.Visibility == scope.Household {
			labelVis = scope.Household
		}
		for i, p := range norm.Parts {
			var person any
			if p.PersonID != uuid.Nil {
				person = p.PersonID
			}
			var partID uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO finance_tx_split_parts (owner_id, household_id, visibility, split_id, tx_id,
					position, category_key, amount, tax_tag, person_id, remainder, labelled)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id`,
				t.OwnerID, t.HouseholdID, vis, h.ID, txID, i, p.Category, p.Amount, nullable(string(p.TaxTag)), person,
				p.Remainder, p.Labelled).Scan(&partID); err != nil {
				return err
			}
			if !p.Labelled {
				continue
			}
			var src any
			idx := any(nil)
			source := SplitManual
			if norm.Source != SplitManual && p.ItemIndex >= 0 {
				source, src, idx = norm.Source, norm.SourceID, p.ItemIndex
			} else if p.Source == SplitMail && p.SourceID != uuid.Nil && partLinked[p.SourceID] {
				source, src = SplitMail, p.SourceID
			}
			if _, err := tx.Exec(ctx, `INSERT INTO finance_tx_split_labels (owner_id, household_id, visibility, part_id, tx_id,
					label, source, source_id, item_index)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, sc.UserID, sc.HouseholdID, string(labelVis), partID, txID,
				p.Label, source, src, idx); err != nil {
				return err
			}
		}
		main := norm.Parts[mainPart(norm.Parts)]
		if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = 'split', category_confidence = 1,
				category_rule_id = NULL, category_model = NULL, suggested_category = NULL, needs_review = false,
				tax_tag = NULL, tax_tag_manual = false, categorized_at = $3 WHERE id = $1`,
			txID, main.Category, s.svc.clock.Now()); err != nil {
			return err
		}
		if err := s.svc.publish(ctx, tx, subject{kind: SubjectTransaction, id: txID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: t.Visibility}, KindTxCategorized, "user",
			map[string]any{"category": main.Category, "source": string(SourceSplit), "parts": len(norm.Parts)}); err != nil {
			return err
		}
		t.CategoryKey, t.CategorySource = main.Category, SourceSplit
		out, err = readSplit(ctx, tx, sc, t)
		return err
	}()
	return out, err
}

// DeleteTransactionSplit undoes the split: the parts and names go, and the booking gets back the
// categorisation it had before (one without a category goes back to the pipeline).
func (s *SplitService) DeleteTransactionSplit(ctx context.Context, sc scope.Scope, txID uuid.UUID) (TxSplit, error) {
	var out TxSplit
	err := s.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.deleteSplitTx(ctx, tx, sc, txID)
		return err
	})
	return out, err
}

// deleteSplitTx is DeleteTransactionSplit's write inside tx.
func (s *SplitService) deleteSplitTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, txID uuid.UUID) (TxSplit, error) {
	var out TxSplit
	err := func() error {
		t, err := lockSplittable(ctx, tx, sc, txID)
		if err != nil {
			return err
		}
		if err := ensureUnlocked(ctx, tx, txID); err != nil { // §9.56
			return err
		}
		h, err := loadSplitHead(ctx, tx, txID, true)
		if err != nil {
			return err
		}
		if h == nil {
			out, err = readSplit(ctx, tx, sc, t)
			return err
		}
		if err := dropSplit(ctx, tx, h.ID); err != nil {
			return err
		}
		if t.CategorySource == SourceSplit {
			src := deref(h.PrevSource)
			if src == string(SourceSplit) {
				src = string(SourceUser)
			}
			if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = $3,
					category_confidence = $4, tax_tag = $5, tax_tag_manual = $6, needs_review = $7, categorized_at = $8
				WHERE id = $1`, txID, h.PrevCat, nullable(src), h.PrevConf, h.PrevTag, h.PrevManual, h.PrevReview,
				s.svc.clock.Now()); err != nil {
				return err
			}
			if h.PrevCat == nil && !h.PrevReview {
				// Uncategorised before: the owner's pipeline picks it up again.
				if _, err := s.svc.jobs.InsertTx(ctx, tx, CategorizeArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: t.OwnerID,
					HouseholdID: t.HouseholdID})}, nil); err != nil {
					return err
				}
			}
			t.CategoryKey, t.CategorySource = deref(h.PrevCat), CategorySource(src)
		}
		if err := s.svc.publish(ctx, tx, subject{kind: SubjectTransaction, id: txID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: t.Visibility}, KindTxCategorized, "user",
			map[string]any{"category": t.CategoryKey, "source": string(t.CategorySource), "unsplit": true}); err != nil {
			return err
		}
		out, err = readSplit(ctx, tx, sc, t)
		return err
	}()
	return out, err
}

// dropSplit removes a split head; its parts and every item name go with it (FK cascades, which RLS
// does not narrow: the other member's private names of parts that no longer exist go too).
func dropSplit(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM finance_tx_splits WHERE id = $1`, id)
	return err
}

// ShareSplitLabels shows the caller's item names of a shared booking's split to the household, or
// takes them back. Only the caller's own names change.
func (s *SplitService) ShareSplitLabels(ctx context.Context, sc scope.Scope, txID uuid.UUID, shared bool) (TxSplit, error) {
	var out TxSplit
	err := s.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTransaction(ctx, tx, txID)
		if err != nil {
			return err
		}
		vis := scope.Private
		if shared {
			if t.Visibility != scope.Household {
				return fmt.Errorf("%w: only a shared booking's item names can be shared", ErrInvalid)
			}
			vis = scope.Household
		}
		if _, err := tx.Exec(ctx, `UPDATE finance_tx_split_labels SET visibility = $2
			WHERE tx_id = $1 AND owner_id = lh_user_id() AND visibility <> $2`, txID, string(vis)); err != nil {
			return err
		}
		if err := s.svc.publish(ctx, tx, subject{kind: SubjectTransaction, id: txID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: t.Visibility}, KindTxCategorized, "user", map[string]any{"source": string(SourceSplit)}); err != nil {
			return err
		}
		out, err = readSplit(ctx, tx, sc, t)
		return err
	})
	return out, err
}

// dropSplitOnCategory removes the booking's split when a person sets one category for it (the
// correction replaces the parts). Called inside setCategory's transaction.
func dropSplitOnCategory(ctx context.Context, tx pgx.Tx, txID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM finance_tx_splits WHERE tx_id = $1`, txID)
	return err
}

// setSplitVisibility makes the splits of an account's bookings follow the account (owner only,
// inside UpdateAccount): heads and parts get the bookings' visibility; the caller's own item names
// turn private with them (shared names of a private booking would say nothing to anyone but stay
// tidy).
func setSplitVisibility(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, v scope.Visibility) error {
	// Heads and parts take their booking's visibility (set before this runs): a booking hidden from
	// other members, also from some only, keeps its split private when the account is shared again.
	for _, q := range []string{
		`UPDATE finance_tx_splits s SET visibility = ` + derivedTxVis + ` FROM transactions t
			WHERE t.id = s.tx_id AND t.account_id = $1 AND s.visibility <> ` + derivedTxVis,
		`UPDATE finance_tx_split_parts s SET visibility = ` + derivedTxVis + ` FROM transactions t
			WHERE t.id = s.tx_id AND t.account_id = $1 AND s.visibility <> ` + derivedTxVis,
	} {
		if _, err := tx.Exec(ctx, q, accountID); err != nil {
			return err
		}
	}
	if v == scope.Private {
		if _, err := tx.Exec(ctx, `UPDATE finance_tx_split_labels s SET visibility = 'private' FROM transactions t
			WHERE t.id = s.tx_id AND t.account_id = $1 AND s.owner_id = lh_user_id() AND s.visibility <> 'private'`,
			accountID); err != nil {
			return err
		}
	}
	return nil
}
