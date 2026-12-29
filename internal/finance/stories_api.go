package finance

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The use cases of stories: reading them (any member, in their scope: a private story is its
// owner's alone) and changing them (the bookings' owner only: links, the «not one story»
// decisions, expectations and names are the owner's own and private).

// LinkStory is the review queue's kind for two bookings of one story (review.go).
const LinkStory LinkKind = "story"

// Review queue reasons of story suggestions.
const (
	ReasonRefundLike        = "refund_like"
	ReasonReimbursementLike = "reimbursement_like"
	ReasonReversalLike      = "reversal_like"
)

// TxStory is a booking's story (nil: none) and the caller's own bookings that may join it.
type TxStory struct {
	Story      *Story
	Candidates []StoryCandidate
	CanEdit    bool
}

// StoryCandidate is a booking that may belong to the story, with the link it would get.
type StoryCandidate struct {
	Role       string
	Confidence float64
	From, To   uuid.UUID
	Tx         TxBrief
}

// StoryExpectationInput is the owner's «wait for a refund» or «X owes me».
type StoryExpectationInput struct {
	Kind         string // ExpectRefund or ExpectOwed
	Amount       decimal.Decimal
	Counterparty string
	Note         string
}

// StoryUseCases is what the HTTP layer needs for stories.
type StoryUseCases interface {
	ListStories(ctx context.Context, sc scope.Scope, status StoryStatus) ([]Story, error)
	TransactionStory(ctx context.Context, sc scope.Scope, id uuid.UUID) (TxStory, error)
	LinkStoryTxs(ctx context.Context, sc scope.Scope, a, b uuid.UUID, role string) (TxStory, error)
	RemoveFromStory(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SetStoryExpectation(ctx context.Context, sc scope.Scope, id uuid.UUID, in StoryExpectationInput) (TxStory, error)
	ClearStoryExpectation(ctx context.Context, sc scope.Scope, id uuid.UUID, kind string) (TxStory, error)
	CloseStory(ctx context.Context, sc scope.Scope, id uuid.UUID, closed bool) (TxStory, error)
	NamePerson(ctx context.Context, sc scope.Scope, txID uuid.UUID, name string) error
}

var _ StoryUseCases = (*Service)(nil)

func briefOfStory(t storyTx) TxBrief {
	return TxBrief{ID: t.ID, AccountID: t.AccountID, AccountName: t.AccountName, Date: t.Date, Amount: t.Amount,
		Currency: t.Currency, Name: firstNonEmpty(t.Display, t.Counterparty, t.Merchant, t.Purpose), Source: t.Source,
		Shared: t.Shared}
}

// visibleStories derives the stories the caller sees (only those of storyIDs when given).
func (s *Service) visibleStories(ctx context.Context, tx pgx.Tx, sc scope.Scope, storyIDs []uuid.UUID) ([]Story, error) {
	q := `SELECT tx_id, story_id FROM finance_story_members`
	var args []any
	if storyIDs != nil {
		q += ` WHERE story_id = ANY($1)`
		args = append(args, storyIDs)
	}
	groups := map[uuid.UUID][]uuid.UUID{}
	var ids []uuid.UUID
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, story uuid.UUID
		if err := rows.Scan(&id, &story); err != nil {
			rows.Close()
			return nil, err
		}
		groups[story] = append(groups[story], id)
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := loadStoryTxs(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	txs := make(map[uuid.UUID]storyTx, len(list))
	for _, t := range list {
		txs[t.ID] = t
	}
	links, err := visibleStoryLinks(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	plain := make([]storyLink, 0, len(links))
	for _, l := range links {
		plain = append(plain, l.storyLink)
	}
	marks, err := ownStoryMarks(ctx, tx)
	if err != nil {
		return nil, err
	}
	people, err := ownPeople(ctx, tx)
	if err != nil {
		return nil, err
	}
	today := calDay(s.clock.Now())
	out := make([]Story, 0, len(groups))
	for _, g := range groups {
		var members []uuid.UUID
		for _, id := range g {
			if _, ok := txs[id]; ok {
				members = append(members, id)
			}
		}
		if len(members) == 0 {
			continue
		}
		slices.SortFunc(members, func(a, b uuid.UUID) int {
			if c := txs[a].Date.Compare(txs[b].Date); c != 0 {
				return c
			}
			return cmp.Compare(a.String(), b.String())
		})
		out = append(out, deriveStory(members, plain, marks, txs, people, sc.UserID, today))
	}
	slices.SortFunc(out, func(a, b Story) int {
		if a.Status != b.Status {
			if a.Status == StoryOpen {
				return -1
			}
			return 1
		}
		la, lb := a.Members[len(a.Members)-1].Date, b.Members[len(b.Members)-1].Date
		if c := lb.Compare(la); c != 0 {
			return c
		}
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
	return out, nil
}

// ListStories returns the stories the caller sees, open first, newest first.
func (s *Service) ListStories(ctx context.Context, sc scope.Scope, status StoryStatus) ([]Story, error) {
	if status != "" && status != StoryOpen && status != StoryClosed {
		return nil, fmt.Errorf("%w: status", ErrInvalid)
	}
	var out []Story
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		all, err := s.visibleStories(ctx, tx, sc, nil)
		if err != nil {
			return err
		}
		for _, st := range all {
			if status == "" || st.Status == status {
				out = append(out, st)
			}
		}
		return nil
	})
	return out, err
}

// TransactionStory returns the story of booking id and, for the caller's own booking, what may
// join it: the matcher's suggestions first, then the caller's bookings close by with the same
// person, merchant or amount.
func (s *Service) TransactionStory(ctx context.Context, sc scope.Scope, id uuid.UUID) (TxStory, error) {
	var out TxStory
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.txStory(ctx, tx, sc, id)
		return err
	})
	return out, err
}

func (s *Service) txStory(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (TxStory, error) {
	var out TxStory
	var owner uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT owner_id FROM transactions WHERE id = $1`, id).Scan(&owner); err != nil {
		if err == pgx.ErrNoRows {
			return out, ErrNotFound
		}
		return out, err
	}
	out.CanEdit = owner == sc.UserID
	var story uuid.UUID
	err := tx.QueryRow(ctx, `SELECT story_id FROM finance_story_members WHERE tx_id = $1 LIMIT 1`, id).Scan(&story)
	switch {
	case err == pgx.ErrNoRows:
	case err != nil:
		return out, err
	default:
		stories, err := s.visibleStories(ctx, tx, sc, []uuid.UUID{story})
		if err != nil {
			return out, err
		}
		for i := range stories {
			if slices.ContainsFunc(stories[i].Members, func(m StoryMember) bool { return m.ID == id }) {
				out.Story = &stories[i]
				break
			}
		}
	}
	if !out.CanEdit {
		return out, nil
	}
	w, err := loadStoryWorld(ctx, tx)
	if err != nil {
		return out, err
	}
	self, ok := w.txs[id]
	if !ok {
		return out, nil // a transfer between own accounts: no story
	}
	in := map[uuid.UUID]bool{id: true}
	if out.Story != nil {
		for _, m := range out.Story.Members {
			in[m.ID] = true
		}
	}
	var fixed []storyLink
	for _, l := range w.links {
		if l.Owner == sc.UserID {
			fixed = append(fixed, l.storyLink)
		}
	}
	_, sugg := findStoryLinks(storyInput{Txs: w.own, Fixed: fixed, Rejected: w.rejected})
	seen := map[uuid.UUID]bool{}
	for _, l := range sugg {
		other := l.From
		if in[other] {
			other = l.To
		}
		if !(in[l.From] || in[l.To]) || in[other] || seen[other] {
			continue
		}
		seen[other] = true
		out.Candidates = append(out.Candidates, StoryCandidate{Role: l.Role, Confidence: l.Confidence, From: l.From, To: l.To,
			Tx: briefOfStory(w.txs[other])})
	}
	// Close by: the same person or merchant, or the same amount (or a share of it) the other way.
	var near []storyTx
	for _, t := range w.own {
		if in[t.ID] || seen[t.ID] {
			continue
		}
		d := daysBetween(self.Date, t.Date)
		if d < -refundWindow || d > refundWindow {
			continue
		}
		related := (self.IBAN != "" && t.IBAN == self.IBAN) || (self.MerchantKey != "" && t.MerchantKey == self.MerchantKey) ||
			(t.Amount.Sign() != self.Amount.Sign() && (shareOf(t.Amount, self.Amount) > 0 || shareOf(self.Amount, t.Amount) > 0))
		if related && max(d, -d) <= returnWindow {
			near = append(near, t)
		}
	}
	slices.SortFunc(near, func(a, b storyTx) int {
		da, db := daysBetween(self.Date, a.Date), daysBetween(self.Date, b.Date)
		return cmp.Compare(max(da, -da), max(db, -db))
	})
	for _, t := range near {
		if len(out.Candidates) >= 8 {
			break
		}
		out.Candidates = append(out.Candidates, StoryCandidate{Role: RoleSameStory, Confidence: 0.3, From: id, To: t.ID,
			Tx: briefOfStory(t)})
	}
	return out, nil
}

// ownStoryTx returns the caller's booking id if it may take part in a story (ErrNotFound: not
// visible; ErrForbidden: another member's; ErrInvalid: a transfer between own accounts).
func ownStoryTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (storyTx, error) {
	var owner uuid.UUID
	var transfer bool
	if err := tx.QueryRow(ctx, `SELECT owner_id, is_transfer FROM transactions WHERE id = $1 FOR UPDATE`, id).Scan(&owner,
		&transfer); err != nil {
		if err == pgx.ErrNoRows {
			return storyTx{}, ErrNotFound
		}
		return storyTx{}, err
	}
	if owner != sc.UserID {
		return storyTx{}, ErrForbidden
	}
	if transfer {
		return storyTx{}, fmt.Errorf("%w: a transfer between own accounts is no part of a story", ErrInvalid)
	}
	list, err := loadStoryTxs(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return storyTx{}, err
	}
	if len(list) == 0 {
		return storyTx{}, ErrNotFound
	}
	return list[0], nil
}

// orient puts a link of role the way the role reads (refund_of: credit → purchase;
// reimbursed_by: purchase → credit; returned_to: later → earlier).
func orient(role string, a, b storyTx) (storyTx, storyTx) {
	switch role {
	case RoleRefundOf:
		if a.debit() && b.credit() {
			return b, a
		}
	case RoleReimbursedBy:
		if a.credit() && b.debit() {
			return b, a
		}
	case RoleReturnedTo:
		if a.Date.Before(b.Date) {
			return b, a
		}
	}
	return a, b
}

// storyChange runs fn, then re-runs the caller's stories in tx; the to-dos follow after the commit.
func (s *Service) storyChange(ctx context.Context, sc scope.Scope, id uuid.UUID, fn func(tx pgx.Tx) error) (TxStory, error) {
	var work storyTaskWork
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		var err error
		_, work, err = s.storiesTx(ctx, tx, sc)
		return err
	})
	if err != nil {
		return TxStory{}, err
	}
	if _, err := s.syncStoryTasks(ctx, sc, work); err != nil {
		return TxStory{}, err
	}
	if id == uuid.Nil {
		return TxStory{}, nil
	}
	return s.TransactionStory(ctx, sc, id)
}

// LinkStoryTxs puts two of the caller's bookings into one story by hand (role "" = same_story).
func (s *Service) LinkStoryTxs(ctx context.Context, sc scope.Scope, a, b uuid.UUID, role string) (TxStory, error) {
	if role == "" {
		role = RoleSameStory
	}
	if a == b || !validStoryRole(role) {
		return TxStory{}, fmt.Errorf("%w: story link", ErrInvalid)
	}
	return s.storyChange(ctx, sc, a, func(tx pgx.Tx) error { return linkStoryTx(ctx, tx, sc, a, b, role) })
}

// linkStoryTx is LinkStoryTxs's link in tx, before the stories run.
func linkStoryTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, a, b uuid.UUID, role string) error {
	x, err := ownStoryTx(ctx, tx, sc, a)
	if err != nil {
		return err
	}
	y, err := ownStoryTx(ctx, tx, sc, b)
	if err != nil {
		return err
	}
	if x.Currency != y.Currency {
		return fmt.Errorf("%w: currencies differ", ErrInvalid)
	}
	from, to := orient(role, x, y)
	if _, err := tx.Exec(ctx, `DELETE FROM finance_link_rejections WHERE owner_id = lh_user_id() AND kind = 'story'
		AND ((a_id = $1 AND b_id = $2) OR (a_id = $2 AND b_id = $1))`, a, b); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'transaction'
		AND to_kind = 'transaction' AND role = ANY($3) AND ((from_id = $1 AND to_id = $2) OR (from_id = $2 AND to_id = $1))`,
		a, b, storyRoles); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
			to_id, role, confidence, manual) VALUES ($1, $2, $3, 'transaction', $4, 'transaction', $5, $6, 1, true)`,
		sc.UserID, sc.HouseholdID, string(visOf(from.Shared && to.Shared)), from.ID, to.ID, role)
	return err
}

// RemoveFromStory takes the caller's booking out of its story: its story links go, and none of
// them is made automatically again.
func (s *Service) RemoveFromStory(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	_, err := s.storyChange(ctx, sc, uuid.Nil, func(tx pgx.Tx) error {
		if _, err := ownStoryTx(ctx, tx, sc, id); err != nil {
			return err
		}
		return dropStoryLinks(ctx, tx, sc, id, uuid.Nil)
	})
	return err
}

// dropStoryLinks removes the caller's story links of id (with other only, unless uuid.Nil) and
// remembers «not one story» for each.
func dropStoryLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, id, other uuid.UUID) error {
	rows, err := tx.Query(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'transaction'
			AND to_kind = 'transaction' AND role = ANY($2) AND (from_id = $1 OR to_id = $1)
			AND ($3::uuid IS NULL OR from_id = $3 OR to_id = $3)
		RETURNING CASE WHEN from_id = $1 THEN to_id ELSE from_id END`, id, storyRoles, nullUUID(other))
	if err != nil {
		return err
	}
	ends, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	if other != uuid.Nil && !slices.Contains(ends, other) {
		ends = append(ends, other)
	}
	for _, e := range ends {
		if _, err := tx.Exec(ctx, `INSERT INTO finance_link_rejections (owner_id, household_id, kind, a_id, b_id)
			SELECT $1, $2, 'story', $3, $4 WHERE NOT EXISTS (SELECT 1 FROM finance_link_rejections
				WHERE owner_id = $1 AND kind = 'story' AND ((a_id = $3 AND b_id = $4) OR (a_id = $4 AND b_id = $3)))`,
			sc.UserID, sc.HouseholdID, id, e); err != nil {
			return err
		}
	}
	if other == uuid.Nil {
		_, err = tx.Exec(ctx, `DELETE FROM finance_story_marks WHERE owner_id = lh_user_id() AND tx_id = $1 AND kind <> 'task'`, id)
	}
	return err
}

// storyMemberIDs are the caller's bookings in the story of id (id alone when it has none).
func storyMemberIDs(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT m.tx_id FROM finance_story_members m
		WHERE m.owner_id = lh_user_id() AND m.story_id = (SELECT story_id FROM finance_story_members
			WHERE owner_id = lh_user_id() AND tx_id = $1)`, id)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ids, id) {
		ids = append(ids, id)
	}
	return ids, nil
}

// markKind maps an expectation kind to its mark.
func markKind(kind string) (string, bool) {
	switch kind {
	case ExpectRefund:
		return markExpectRefund, true
	case ExpectOwed:
		return markOwed, true
	}
	return "", false
}

// SetStoryExpectation records the owner's «wait for a refund» (the event was cancelled) or «X owes
// me Y» on the story of booking id (private; an overdue one gets a to-do).
func (s *Service) SetStoryExpectation(ctx context.Context, sc scope.Scope, id uuid.UUID, in StoryExpectationInput) (TxStory, error) {
	kind, ok := markKind(in.Kind)
	in.Counterparty, in.Note = strings.TrimSpace(in.Counterparty), strings.TrimSpace(in.Note)
	if !ok || in.Amount.Sign() < 0 || (kind == markOwed && in.Amount.Sign() == 0) || len([]rune(in.Counterparty)) > 200 ||
		len([]rune(in.Note)) > 500 {
		return TxStory{}, fmt.Errorf("%w: expectation", ErrInvalid)
	}
	return s.storyChange(ctx, sc, id, func(tx pgx.Tx) error {
		if _, err := ownStoryTx(ctx, tx, sc, id); err != nil {
			return err
		}
		ids, err := storyMemberIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM finance_story_marks WHERE owner_id = lh_user_id() AND tx_id = ANY($1)
			AND kind = ANY($2)`, ids, []string{kind, markClosed}); err != nil {
			return err
		}
		var amount any
		if in.Amount.Sign() > 0 {
			amount = in.Amount.StringFixed(2)
		}
		_, err = tx.Exec(ctx, `INSERT INTO finance_story_marks (owner_id, household_id, tx_id, kind, amount, counterparty, note)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, sc.UserID, sc.HouseholdID, id, kind, amount, in.Counterparty, in.Note)
		return err
	})
}

// ClearStoryExpectation drops the caller's expectation of kind on the story of booking id.
func (s *Service) ClearStoryExpectation(ctx context.Context, sc scope.Scope, id uuid.UUID, kind string) (TxStory, error) {
	mk, ok := markKind(kind)
	if !ok {
		return TxStory{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	return s.storyChange(ctx, sc, id, func(tx pgx.Tx) error {
		if _, err := ownStoryTx(ctx, tx, sc, id); err != nil {
			return err
		}
		ids, err := storyMemberIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM finance_story_marks WHERE owner_id = lh_user_id() AND tx_id = ANY($1) AND kind = $2`,
			ids, mk)
		return err
	})
}

// CloseStory closes the story of booking id by hand (nothing is waited for any more) or opens it
// again.
func (s *Service) CloseStory(ctx context.Context, sc scope.Scope, id uuid.UUID, closed bool) (TxStory, error) {
	return s.storyChange(ctx, sc, id, func(tx pgx.Tx) error {
		if _, err := ownStoryTx(ctx, tx, sc, id); err != nil {
			return err
		}
		ids, err := storyMemberIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM finance_story_marks WHERE owner_id = lh_user_id() AND tx_id = ANY($1)
			AND kind = 'closed'`, ids); err != nil {
			return err
		}
		if !closed {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO finance_story_marks (owner_id, household_id, tx_id, kind) VALUES ($1, $2, $3, 'closed')`,
			sc.UserID, sc.HouseholdID, id)
		return err
	})
}

// NamePerson names the private person behind booking txID's IBAN for the caller (private); an
// empty name removes it.
func (s *Service) NamePerson(ctx context.Context, sc scope.Scope, txID uuid.UUID, name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if len([]rune(name)) > 80 {
		return fmt.Errorf("%w: name", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var iban string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(counterparty_iban, '') FROM transactions WHERE id = $1`, txID).Scan(&iban); err != nil {
			if err == pgx.ErrNoRows {
				return ErrNotFound
			}
			return err
		}
		if iban = NormalizeIBAN(iban); iban == "" {
			return fmt.Errorf("%w: the booking names no IBAN", ErrInvalid)
		}
		if name == "" {
			_, err := tx.Exec(ctx, `DELETE FROM finance_people WHERE owner_id = lh_user_id() AND iban = $1`, iban)
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO finance_people (owner_id, household_id, iban, name) VALUES ($1, $2, $3, $4)
			ON CONFLICT (owner_id, iban) DO UPDATE SET name = EXCLUDED.name`, sc.UserID, sc.HouseholdID, iban, name)
		return err
	})
}

// storySuggestionsTx are the stories matcher's «похоже на возврат / на возмещение» for the
// review queue (the caller's own bookings only).
func storySuggestionsTx(ctx context.Context, tx pgx.Tx, sc scope.Scope) ([]LinkSuggestion, error) {
	w, err := loadStoryWorld(ctx, tx)
	if err != nil {
		return nil, err
	}
	var fixed []storyLink
	for _, l := range w.links {
		if l.Owner == sc.UserID {
			fixed = append(fixed, l.storyLink)
		}
	}
	_, sugg := findStoryLinks(storyInput{Txs: w.own, Fixed: fixed, Rejected: w.rejected})
	out := make([]LinkSuggestion, 0, len(sugg))
	for _, l := range sugg {
		reason := ReasonReversalLike
		switch l.Role {
		case RoleRefundOf:
			reason = ReasonRefundLike
		case RoleReimbursedBy:
			reason = ReasonReimbursementLike
		}
		b := briefOfStory(w.txs[l.To])
		out = append(out, LinkSuggestion{Kind: LinkStory, Reason: reason, Confidence: l.Confidence,
			A: briefOfStory(w.txs[l.From]), B: &b})
	}
	return out, nil
}

// confirmStoryLink is the review queue's «yes» on a story suggestion: the link the matcher
// offered (or same_story), made by hand.
func (s *Service) confirmStoryLink(ctx context.Context, sc scope.Scope, a, b uuid.UUID) error {
	var role string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		role, err = suggestedStoryRole(ctx, tx, sc, a, b)
		return err
	}); err != nil {
		return err
	}
	_, err := s.LinkStoryTxs(ctx, sc, a, b, role)
	return err
}

// suggestedStoryRole is the role the stories matcher offers for a and b (same_story when it
// offers none).
func suggestedStoryRole(ctx context.Context, tx pgx.Tx, sc scope.Scope, a, b uuid.UUID) (string, error) {
	sugg, err := storySuggestionsTx(ctx, tx, sc)
	if err != nil {
		return "", err
	}
	role := RoleSameStory
	for _, x := range sugg {
		if keyOf(x.A.ID, x.B.ID) == keyOf(a, b) {
			role = map[string]string{ReasonRefundLike: RoleRefundOf, ReasonReimbursementLike: RoleReimbursedBy,
				ReasonReversalLike: RoleReturnedTo}[x.Reason]
		}
	}
	return role, nil
}

// rejectStoryLink is the review queue's «no» on a story suggestion (or undoing a story link):
// remembered, never made again.
func (s *Service) rejectStoryLink(ctx context.Context, sc scope.Scope, a, b uuid.UUID) error {
	_, err := s.storyChange(ctx, sc, uuid.Nil, func(tx pgx.Tx) error { return rejectStoryTx(ctx, tx, sc, a, b) })
	return err
}

// rejectStoryTx is rejectStoryLink's «no» in tx, before the stories run.
func rejectStoryTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, a, b uuid.UUID) error {
	if _, err := ownStoryTx(ctx, tx, sc, a); err != nil {
		return err
	}
	if _, err := ownStoryTx(ctx, tx, sc, b); err != nil {
		return err
	}
	return dropStoryLinks(ctx, tx, sc, a, b)
}
