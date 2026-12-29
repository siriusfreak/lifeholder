package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// KindPoolUpdated: the participants or payments of a shared subscription changed (a person or the
// run). Detection does not follow it (no loop with subscription.updated).
const KindPoolUpdated = "subscription.pool_updated"

// poolTaskPrefix starts the dedupe key of a «behind» to-do: per participant, first unpaid charge and
// episode (behind_seq). The tasks module returns the task of a known key whatever its status, so
// each closing bumps the episode: behind again for the same charge (a credit rejected, a share
// raised for the past) opens a new to-do.
const poolTaskPrefix = "subscriptions.pool:"

func poolTaskKey(memberID uuid.UUID, firstUnpaid time.Time, seq int) string {
	return poolTaskPrefix + memberID.String() + ":" + firstUnpaid.Format(time.DateOnly) + ":" + strconv.Itoa(seq)
}

// poolLookbackYears bounds the bookings a pool reads when it started long ago.
const poolLookbackYears = 3

// PoolView is a shared subscription as the caller sees it.
type PoolView struct {
	Sub      Subscription
	State    poolState
	Payments []PoolPayment // visible ones, newest first, rejected credits left out
	Editable bool
}

// PoolMemberInput is one participant as a person enters them.
type PoolMemberInput struct {
	ID         *uuid.UUID
	Name       string
	MatchWords string
	IBANs      []string
	ShareKind  string
	ShareValue *decimal.Decimal
	JoinedOn   *time.Time
	LeftOn     *time.Time
	// ShareSince is the first charge day a changed share of an existing participant applies to
	// (nil: the charges after today; the join day or earlier: every charge, a correction).
	ShareSince *time.Time
}

// NewPoolPayment is a payment a person enters: cash (in or out) or a charge a participant paid to
// the provider themselves.
type NewPoolPayment struct {
	MemberID  uuid.UUID
	Kind      string
	Direction string
	Amount    decimal.Decimal
	PaidOn    time.Time
	Note      string
}

// PoolDebt is a participant who owes the caller's pools money (the page's card).
type PoolDebt struct {
	SubscriptionID uuid.UUID
	Subscription   string
	MemberID       uuid.UUID
	Name           string
	Owes           decimal.Decimal
	Currency       string
	PeriodsBehind  int
}

// PoolResult counts what a matching run did.
type PoolResult struct {
	Pools    int
	Matched  int
	Released int
	Tasks    int
}

// editableSub reads a subscription the caller may manage (own, or shared): a private one of the
// other member is not found.
func editableSub(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Subscription, error) {
	sub, err := getSub(ctx, tx, id, false)
	if err != nil {
		return sub, err
	}
	if sub.OwnerID != sc.UserID && sub.Visibility != scope.Household {
		return sub, ErrNotFound
	}
	if sub.MergedInto != nil {
		return sub, fmt.Errorf("%w: merged into another subscription", ErrInvalid)
	}
	return sub, nil
}

// loadPool reads one pool in tx: the subscription, its charges, participants and payments.
func loadPool(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, today time.Time) (PoolView, []PoolMember, error) {
	sub, err := getSub(ctx, tx, id, false)
	if err != nil {
		return PoolView{}, nil, err
	}
	charges, err := listCharges(ctx, tx, id)
	if err != nil {
		return PoolView{}, nil, err
	}
	members, err := poolMembers(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return PoolView{}, nil, err
	}
	payments, err := poolPayments(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return PoolView{}, nil, err
	}
	hidden, err := poolHiddenTotals(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return PoolView{}, nil, err
	}
	v := PoolView{Sub: sub, Editable: sub.OwnerID == sc.UserID || sub.Visibility == scope.Household}
	v.State = computePoolWith(sub, charges, members, payments, hidden, today)
	for _, p := range payments {
		if !p.Rejected {
			v.Payments = append(v.Payments, p)
		}
	}
	slices.Reverse(v.Payments)
	return v, members, nil
}

// Pool returns a subscription's pool with what everyone owes and paid.
func (s *Service) Pool(ctx context.Context, sc scope.Scope, id uuid.UUID) (PoolView, error) {
	var v PoolView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		v, _, err = loadPool(ctx, tx, sc, id, s.today())
		if err != nil {
			return err
		}
		all, err := labeledSubs(ctx, tx)
		for _, x := range all {
			if x.ID == id {
				v.Sub.Display = x.Display
			}
		}
		return err
	})
	if err != nil {
		return PoolView{}, err
	}
	return v, s.nameBookings(ctx, sc, v.Payments)
}

// nameBookings fills the payer and account of the bank payments from the bookings the caller sees.
func (s *Service) nameBookings(ctx context.Context, sc scope.Scope, ps []PoolPayment) error {
	if s.bookings == nil || len(ps) == 0 {
		return nil
	}
	since := s.today()
	for _, p := range ps {
		if p.Kind == PayBank && p.PaidOn.Before(since) {
			since = p.PaidOn
		}
	}
	bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: since.AddDate(0, 0, -1)})
	if err != nil {
		return err
	}
	byID := make(map[uuid.UUID]finport.Booking, len(bs))
	for _, b := range bs {
		byID[b.ID] = b
	}
	for i := range ps {
		if ps[i].TransactionID == nil {
			continue
		}
		if b, ok := byID[*ps[i].TransactionID]; ok {
			ps[i].BookingName, ps[i].AccountName = b.Name, b.AccountName
		}
	}
	return nil
}

// validate cleans and checks one participant.
func (in *PoolMemberInput) validate() error {
	in.Name = clean(in.Name)
	in.MatchWords = strings.Join(strings.Fields(in.MatchWords), " ")
	if in.Name == "" || len([]rune(in.Name)) > 100 || len([]rune(in.MatchWords)) > 200 || len(in.IBANs) > 5 {
		return fmt.Errorf("%w: participant name, words or IBANs", ErrInvalid)
	}
	ibans := make([]string, 0, len(in.IBANs))
	for _, x := range in.IBANs {
		x = normPoolIBAN(x)
		if x == "" {
			continue
		}
		if !poolIBANRe.MatchString(x) {
			return fmt.Errorf("%w: IBAN %q", ErrInvalid, x)
		}
		if !slices.Contains(ibans, x) {
			ibans = append(ibans, x)
		}
	}
	in.IBANs = ibans
	switch in.ShareKind {
	case "", ShareEqual:
		in.ShareKind, in.ShareValue = ShareEqual, nil
	case SharePercent:
		if in.ShareValue == nil || !in.ShareValue.IsPositive() || in.ShareValue.GreaterThan(decimal.NewFromInt(100)) {
			return fmt.Errorf("%w: percentage", ErrInvalid)
		}
	case ShareFixed:
		if in.ShareValue == nil || !in.ShareValue.IsPositive() || in.ShareValue.GreaterThan(decimal.NewFromInt(100000)) {
			return fmt.Errorf("%w: fixed share", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: share kind", ErrInvalid)
	}
	if in.ShareValue != nil {
		v := in.ShareValue.Round(2)
		in.ShareValue = &v
	}
	if in.JoinedOn != nil && in.LeftOn != nil && in.LeftOn.Before(*in.JoinedOn) {
		return fmt.Errorf("%w: left before joining", ErrInvalid)
	}
	return nil
}

// SetPoolMembers replaces the participants of a subscription (owner or, on a shared one, the other
// member): rows with an id are edited, new ones added, missing ones removed with their payments.
// A participant joins by default on the last charge (the current period is shared), else today.
// An empty list ends the pool.
func (s *Service) SetPoolMembers(ctx context.Context, sc scope.Scope, id uuid.UUID, in []PoolMemberInput) (PoolView, error) {
	if len(in) > maxPoolMembers {
		return PoolView{}, fmt.Errorf("%w: at most %d participants", ErrInvalid, maxPoolMembers)
	}
	percent := decimal.Zero
	for i := range in {
		if err := in[i].validate(); err != nil {
			return PoolView{}, err
		}
		if in[i].ShareKind == SharePercent {
			percent = percent.Add(*in[i].ShareValue)
		}
	}
	if percent.GreaterThan(decimal.NewFromInt(100)) {
		return PoolView{}, fmt.Errorf("%w: the percentages add up to more than 100", ErrInvalid)
	}
	today := s.today()
	var closeKeys []string
	var owner scope.Scope
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := editableSub(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		cur, err := poolMembers(ctx, tx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		byID := map[uuid.UUID]PoolMember{}
		for _, m := range cur {
			byID[m.ID] = m
		}
		keep := map[uuid.UUID]bool{}
		joinDefault := today
		if sub.LastCharge != nil && !day(*sub.LastCharge).After(today) {
			joinDefault = day(*sub.LastCharge)
		}
		for pos, m := range in {
			joined := joinDefault
			if m.JoinedOn != nil {
				joined = day(*m.JoinedOn)
			} else if m.ID != nil {
				if old, ok := byID[*m.ID]; ok {
					joined = old.JoinedOn
				}
			}
			if m.LeftOn != nil && m.LeftOn.Before(joined) {
				return fmt.Errorf("%w: left before joining", ErrInvalid)
			}
			var value any
			if m.ShareValue != nil {
				value = m.ShareValue.StringFixed(2)
			}
			if m.ID != nil {
				old, ok := byID[*m.ID]
				if !ok {
					return fmt.Errorf("%w: participant %s", ErrNotFound, *m.ID)
				}
				keep[*m.ID] = true
				// A changed share applies from the next charge on (what was charged keeps its split),
				// unless a person says from when.
				hist := old.ShareHistory
				if old.ShareKind != m.ShareKind || !sameAmount(old.ShareValue, m.ShareValue) {
					from := today.AddDate(0, 0, 1)
					if m.ShareSince != nil {
						from = day(*m.ShareSince)
					}
					old.JoinedOn = joined
					hist = old.shareChange(from)
				}
				histJSON, err := encodeShareHistory(hist)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE subscription_pool_members SET name = $2, match_words = $3, ibans = $4,
						share_kind = $5, share_value = $6::numeric, joined_on = $7, left_on = $8, position = $9,
						share_history = $10::jsonb
					WHERE id = $1`, *m.ID, m.Name, m.MatchWords, m.IBANs, m.ShareKind, value, joined.Format(time.DateOnly),
					nullDate(m.LeftOn), pos, histJSON); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO subscription_pool_members (owner_id, household_id, visibility, subscription_id,
					name, match_words, ibans, share_kind, share_value, joined_on, left_on, position)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10, $11, $12)`,
				sub.OwnerID, sc.HouseholdID, string(sub.Visibility), id, m.Name, m.MatchWords, m.IBANs, m.ShareKind, value,
				joined.Format(time.DateOnly), nullDate(m.LeftOn), pos); err != nil {
				return err
			}
		}
		var gone []uuid.UUID
		for _, m := range cur {
			if !keep[m.ID] {
				gone = append(gone, m.ID)
			}
		}
		if len(gone) > 0 {
			// Their open «behind» to-dos (the subscription owner's) close after the commit.
			if closeKeys, err = poolBehindKeys(ctx, tx, id, gone); err != nil {
				return err
			}
			owner = scope.Scope{UserID: sub.OwnerID, HouseholdID: sub.HouseholdID}
			rows, err := tx.Query(ctx, `SELECT id FROM subscription_pool_payments WHERE member_id = ANY($1)`, gone)
			if err != nil {
				return err
			}
			pays, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			if err := deletePoolLinks(ctx, tx, pays); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM subscription_pool_members WHERE id = ANY($1)`, gone); err != nil {
				return err
			}
			if err := syncPoolPrivateTotals(ctx, tx, sc); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, KindPoolUpdated, SubjectSubscription, id, sc, sub.Visibility, "user",
			map[string]string{"change": "members"})
	})
	if err != nil {
		return PoolView{}, err
	}
	// The to-dos are the owner's (their run opened them): closed in their name, as the run would.
	s.closeTasks(ctx, owner, closeKeys)
	return s.afterPoolChange(ctx, sc, id)
}

// poolBehindKeys lists the dedupe keys of the open «behind» to-dos of a subscription's participants
// (members nil: all of them).
func poolBehindKeys(ctx context.Context, tx pgx.Tx, subID uuid.UUID, members []uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT id, behind_for, behind_seq FROM subscription_pool_members WHERE subscription_id = $1
		AND behind_for IS NOT NULL AND ($2::uuid[] IS NULL OR id = ANY($2))`, subID, members)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id uuid.UUID
		var on time.Time
		var seq int
		if err := rows.Scan(&id, &on, &seq); err != nil {
			return nil, err
		}
		out = append(out, poolTaskKey(id, day(on), seq))
	}
	return out, rows.Err()
}

func sameAmount(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// afterPoolChange matches the caller's credits anew (best effort: the next run tries again) and
// returns the pool.
func (s *Service) afterPoolChange(ctx context.Context, sc scope.Scope, id uuid.UUID) (PoolView, error) {
	if _, err := s.MatchPools(ctx, sc); err != nil {
		s.logger.WarnContext(ctx, "subscriptions: pool matching failed", "error", err)
	}
	return s.Pool(ctx, sc, id)
}

// AddPoolPayment records cash handed over (in or out) or a charge a participant paid the provider.
func (s *Service) AddPoolPayment(ctx context.Context, sc scope.Scope, id uuid.UUID, n NewPoolPayment) (PoolView, error) {
	n.Note = strings.TrimSpace(n.Note)
	if n.Direction == "" {
		n.Direction = DirIn
	}
	if (n.Kind != PayCash && n.Kind != PayProvider) || (n.Direction != DirIn && n.Direction != DirOut) ||
		(n.Kind == PayProvider && n.Direction != DirIn) || !n.Amount.IsPositive() || n.Amount.GreaterThan(decimal.NewFromInt(1000000)) ||
		n.PaidOn.IsZero() || n.PaidOn.After(s.today().AddDate(0, 0, 1)) || len([]rune(n.Note)) > 200 {
		return PoolView{}, fmt.Errorf("%w: payment", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := editableSub(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if err := poolMemberOf(ctx, tx, id, n.MemberID); err != nil {
			return err
		}
		currency, err := poolCurrency(ctx, tx, sub)
		if err != nil {
			return err
		}
		mid := n.MemberID
		if _, err := insertPoolPayment(ctx, tx, sc, PoolPayment{SubscriptionID: id, Visibility: sub.Visibility, MemberID: &mid,
			Kind: n.Kind, Direction: n.Direction, PaidOn: day(n.PaidOn), Amount: n.Amount.Round(2), Currency: currency,
			Note: n.Note, Manual: true}); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindPoolUpdated, SubjectSubscription, id, sc, sub.Visibility, "user",
			map[string]string{"change": "payment"})
	})
	if err != nil {
		return PoolView{}, err
	}
	return s.afterPoolChange(ctx, sc, id)
}

// poolCurrency is the currency the pool of sub counts in (poolTerms over its charges).
func poolCurrency(ctx context.Context, tx pgx.Tx, sub Subscription) (string, error) {
	charges, err := listCharges(ctx, tx, sub.ID)
	if err != nil {
		return "", err
	}
	c, _ := poolTerms(sub, charges)
	return c, nil
}

func poolMemberOf(ctx context.Context, tx pgx.Tx, subID, memberID uuid.UUID) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscription_pool_members WHERE id = $1 AND subscription_id = $2)`,
		memberID, subID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: participant", ErrNotFound)
	}
	return nil
}

// DeletePoolPayment removes a payment: a cash or provider entry is deleted, a credit is unassigned
// and stays rejected for this pool (the run does not give it back).
func (s *Service) DeletePoolPayment(ctx context.Context, sc scope.Scope, id, paymentID uuid.UUID) (PoolView, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := lockPools(ctx, tx, sc); err != nil {
			return err
		}
		sub, err := editableSub(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		ps, err := poolPayments(ctx, tx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		i := slices.IndexFunc(ps, func(p PoolPayment) bool { return p.ID == paymentID && !p.Rejected })
		if i < 0 {
			return ErrNotFound
		}
		p := ps[i]
		if err := deletePoolLinks(ctx, tx, []uuid.UUID{p.ID}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM subscription_pool_payments WHERE id = $1`, p.ID); err != nil {
			return err
		}
		if p.Kind == PayBank {
			// The rejection has the payment's visibility: the other member's run must not take it back.
			if _, err := insertPoolPayment(ctx, tx, sc, PoolPayment{SubscriptionID: id, Visibility: p.Visibility,
				Kind: PayBank, TransactionID: p.TransactionID, PaidOn: p.PaidOn, Amount: p.Amount, Currency: p.Currency,
				Manual: true, Rejected: true}); err != nil {
				return err
			}
		}
		if err := syncPoolPrivateTotals(ctx, tx, sc); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindPoolUpdated, SubjectSubscription, id, sc, sub.Visibility, "user",
			map[string]string{"change": "payment"})
	})
	if err != nil {
		return PoolView{}, err
	}
	return s.afterPoolChange(ctx, sc, id)
}

// AssignPoolCredit gives a visible credit to a participant by hand (memberID nil: not for this
// pool, rejected). A credit another pool holds by the caller's run moves; one a person or the other
// member gave elsewhere, or that settles a receivable, is a conflict.
func (s *Service) AssignPoolCredit(ctx context.Context, sc scope.Scope, id, txID uuid.UUID, memberID *uuid.UUID) (PoolView, error) {
	b, err := s.visibleCredit(ctx, sc, txID)
	if err != nil {
		return PoolView{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := lockPools(ctx, tx, sc); err != nil {
			return err
		}
		sub, err := editableSub(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		currency, err := poolCurrency(ctx, tx, sub)
		if err != nil {
			return err
		}
		if b.Currency != "" && b.Currency != currency {
			return fmt.Errorf("%w: currency", ErrInvalid)
		}
		if memberID != nil {
			if err := poolMemberOf(ctx, tx, id, *memberID); err != nil {
				return err
			}
			elsewhere, err := settledElsewhere(ctx, tx)
			if err != nil {
				return err
			}
			if elsewhere[txID] {
				return fmt.Errorf("%w: the credit settles a receivable", ErrConflict)
			}
			rows, err := tx.Query(ctx, `SELECT `+poolPaymentColumns+` FROM subscription_pool_payments WHERE transaction_id = $1
				AND NOT rejected AND subscription_id <> $2`, txID, id)
			if err != nil {
				return err
			}
			others, err := pgx.CollectRows(rows, scanPoolPayment)
			if err != nil {
				return err
			}
			for _, o := range others {
				if o.Manual || o.OwnerID != sc.UserID {
					return fmt.Errorf("%w: the credit is another subscription's", ErrConflict)
				}
				if err := deletePoolCredit(ctx, tx, o.SubscriptionID, txID); err != nil {
					return err
				}
			}
		}
		// The other member's row for this credit here (their run's, or their own decision: the latest
		// decision of either member stands) gives way.
		// Their links first: the policy that lets the caller delete them needs the payment.
		rows, err := tx.Query(ctx, `SELECT id FROM subscription_pool_payments WHERE transaction_id = $1 AND subscription_id = $2
			AND owner_id <> lh_user_id() AND visibility = 'household'`, txID, id)
		if err != nil {
			return err
		}
		gone, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		if err := deletePoolLinks(ctx, tx, gone); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM subscription_pool_payments WHERE id = ANY($1)`, gone); err != nil {
			return err
		}
		// Shared when the subscription and the booking are (a rejection too: the other member's run
		// must not take the credit back).
		vis := scope.Private
		if sub.Visibility == scope.Household && b.Shared {
			vis = scope.Household
		}
		if _, err := insertPoolPayment(ctx, tx, sc, PoolPayment{SubscriptionID: id, Visibility: vis, MemberID: memberID,
			Kind: PayBank, TransactionID: &txID, PaidOn: day(b.BookingDate), Amount: b.Amount, Currency: currency,
			Manual: true, Rejected: memberID == nil}); err != nil {
			if errors.Is(err, errPoolCreditTaken) {
				return fmt.Errorf("%w: the credit pays this subscription already", ErrConflict)
			}
			return err
		}
		if err := syncPoolPrivateTotals(ctx, tx, sc); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindPoolUpdated, SubjectSubscription, id, sc, sub.Visibility, "user",
			map[string]string{"change": "assign"})
	})
	if err != nil {
		return PoolView{}, err
	}
	return s.afterPoolChange(ctx, sc, id)
}

// visibleCredit reads one incoming booking the caller sees (not a transfer between own accounts).
func (s *Service) visibleCredit(ctx context.Context, sc scope.Scope, txID uuid.UUID) (finport.Booking, error) {
	if s.bookings == nil {
		return finport.Booking{}, ErrNotFound
	}
	bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: s.today().AddDate(-poolLookbackYears, 0, 0)})
	if err != nil {
		return finport.Booking{}, err
	}
	for _, b := range bs {
		if b.ID == txID {
			if !b.Amount.IsPositive() || b.IsTransfer {
				return b, fmt.Errorf("%w: not an incoming payment", ErrInvalid)
			}
			return b, nil
		}
	}
	return finport.Booking{}, fmt.Errorf("%w: booking", ErrNotFound)
}

// PoolCandidates lists the credits a person may assign to the pool's participants: those with some
// evidence (all: every incoming credit since the pool started), the ambiguous ones the run left.
func (s *Service) PoolCandidates(ctx context.Context, sc scope.Scope, id uuid.UUID, all bool) ([]PoolCandidate, error) {
	var pools []poolCtx
	var self poolCtx
	assigned := map[uuid.UUID]bool{}
	today := s.today()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := editableSub(ctx, tx, sc, id); err != nil {
			return err
		}
		var err error
		if pools, err = loadPools(ctx, tx, sc, today); err != nil {
			return err
		}
		elsewhere, err := settledElsewhere(ctx, tx)
		if err != nil {
			return err
		}
		ps, err := poolPayments(ctx, tx, nil)
		if err != nil {
			return err
		}
		for _, p := range ps {
			if p.TransactionID != nil && !p.Rejected {
				assigned[*p.TransactionID] = true
			}
		}
		for t := range elsewhere {
			assigned[t] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(pools, func(p poolCtx) bool { return p.Sub.ID == id })
	if i < 0 {
		return nil, nil // no participants yet
	}
	self = pools[i]
	credits, err := s.poolCredits(ctx, sc, pools)
	if err != nil {
		return nil, err
	}
	return poolCandidates(self, pools, credits, assigned, all), nil
}

// poolCredits reads the incoming credits the pools may be paid with (visible, not transfers).
func (s *Service) poolCredits(ctx context.Context, sc scope.Scope, pools []poolCtx) ([]finport.Booking, error) {
	if s.bookings == nil || len(pools) == 0 {
		return nil, nil
	}
	since := poolLookback(pools, s.today())
	if floor := s.today().AddDate(-poolLookbackYears, 0, 0); since.Before(floor) {
		since = floor
	}
	bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: since})
	if err != nil {
		return nil, err
	}
	out := bs[:0]
	for _, b := range bs {
		if b.Amount.IsPositive() && !b.IsTransfer {
			out = append(out, b)
		}
	}
	return out, nil
}

// loadPools reads every visible pool the caller manages (own or shared subscriptions with
// participants, not merged into another), with the dues computed.
func loadPools(ctx context.Context, tx pgx.Tx, sc scope.Scope, today time.Time) ([]poolCtx, error) {
	members, err := poolMembers(ctx, tx, nil)
	if err != nil || len(members) == 0 {
		return nil, err
	}
	bySub := map[uuid.UUID][]PoolMember{}
	var ids []uuid.UUID
	for _, m := range members {
		if _, ok := bySub[m.SubscriptionID]; !ok {
			ids = append(ids, m.SubscriptionID)
		}
		bySub[m.SubscriptionID] = append(bySub[m.SubscriptionID], m)
	}
	payments, err := poolPayments(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	hidden, err := poolHiddenTotals(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	paysBySub := map[uuid.UUID][]PoolPayment{}
	for _, p := range payments {
		paysBySub[p.SubscriptionID] = append(paysBySub[p.SubscriptionID], p)
	}
	var out []poolCtx
	for _, id := range ids {
		sub, err := getSub(ctx, tx, id, false)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if sub.MergedInto != nil || (sub.OwnerID != sc.UserID && sub.Visibility != scope.Household) {
			continue
		}
		charges, err := listCharges(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		st := computePoolWith(sub, charges, bySub[id], paysBySub[id], hidden, today)
		p := poolCtx{Sub: sub, Currency: st.Currency, Members: st.Members, Rejected: map[uuid.UUID]bool{}}
		for _, x := range paysBySub[id] {
			if x.Rejected && x.TransactionID != nil {
				p.Rejected[*x.TransactionID] = true
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// MatchPools is one member's matching run: the credits they see go to the participants of the
// pools they manage; their own automatic rows are decided anew (a person's decisions and the other
// member's rows stay), the visibility of their bank rows follows the bookings, and the owner's
// «behind» to-dos open and close. The writes hold the household's pool lock, so the two members'
// runs never both pay a participant with one credit.
func (s *Service) MatchPools(ctx context.Context, sc scope.Scope) (PoolResult, error) {
	var res PoolResult
	today := s.today()
	var pools []poolCtx
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		pools, err = loadPools(ctx, tx, sc, today)
		return err
	}); err != nil {
		return res, err
	}
	credits, err := s.poolCredits(ctx, sc, pools)
	if err != nil {
		return res, err
	}
	shared := make(map[uuid.UUID]bool, len(credits))
	byID := make(map[uuid.UUID]finport.Booking, len(credits))
	for _, b := range credits {
		shared[b.ID], byID[b.ID] = b.Shared, b
	}
	var ops []poolTaskOp
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := lockPools(ctx, tx, sc); err != nil {
			return err
		}
		// Rows of pools gone (the subscription deleted, the participant removed) leave links behind.
		if _, err := tx.Exec(ctx, `DELETE FROM evidence_links l WHERE l.owner_id = lh_user_id() AND l.from_kind = $1
			AND NOT EXISTS (SELECT 1 FROM subscription_pool_payments p WHERE p.id = l.from_id)`, poolLinkKind); err != nil {
			return err
		}
		res.Pools = len(pools)
		taken, err := settledElsewhere(ctx, tx)
		if err != nil {
			return err
		}
		all, err := poolPayments(ctx, tx, nil)
		if err != nil {
			return err
		}
		var mine []PoolPayment // the caller's automatic rows: decided anew
		for _, p := range all {
			switch {
			case p.TransactionID == nil || p.Rejected:
			case p.OwnerID == sc.UserID && !p.Manual:
				mine = append(mine, p)
			default:
				taken[*p.TransactionID] = true
			}
		}
		hits := matchPools(pools, credits, taken)
		subs := map[uuid.UUID]poolCtx{}
		for _, p := range pools {
			subs[p.Sub.ID] = p
		}
		// The caller's rows of a subscription they no longer see (the other member made it private)
		// stay: a household one still counts for the owner, a private one no longer does (its private
		// total goes in syncPoolPrivateTotals).
		hidden, err := unseenSubs(ctx, tx, mine, subs)
		if err != nil {
			return err
		}
		changed := map[uuid.UUID]bool{}
		kept := map[uuid.UUID]bool{}
		for _, p := range mine {
			if hidden[p.SubscriptionID] {
				continue
			}
			h, ok := hits[*p.TransactionID]
			if ok && h.SubID == p.SubscriptionID && p.MemberID != nil && h.MemberID == *p.MemberID {
				kept[*p.TransactionID] = true
				continue
			}
			if err := deletePoolCredit(ctx, tx, p.SubscriptionID, *p.TransactionID); err != nil {
				return err
			}
			changed[p.SubscriptionID] = true
			res.Released++
		}
		for txID, h := range hits {
			if kept[txID] {
				continue
			}
			pc := subs[h.SubID]
			b := byID[txID]
			vis := scope.Private
			if pc.Sub.Visibility == scope.Household && b.Shared {
				vis = scope.Household
			}
			mid := h.MemberID
			_, err := insertPoolPayment(ctx, tx, sc, PoolPayment{SubscriptionID: h.SubID, Visibility: vis, MemberID: &mid,
				Kind: PayBank, TransactionID: &txID, PaidOn: day(b.BookingDate), Amount: b.Amount, Currency: pc.Currency})
			if errors.Is(err, errPoolCreditTaken) {
				continue // a row the caller does not see pays the pool with it already
			}
			if err != nil {
				return err
			}
			changed[h.SubID] = true
			res.Matched++
		}
		for _, p := range pools {
			if _, err := setPoolVisibility(ctx, tx, sc.UserID, p.Sub.ID, func(t uuid.UUID) bool { return shared[t] }); err != nil {
				return err
			}
		}
		if err := syncPoolPrivateTotals(ctx, tx, sc); err != nil {
			return err
		}
		for id := range changed {
			vis := scope.Private // a pool the run does not compute (merged): the caller's own news
			if p, ok := subs[id]; ok {
				vis = p.Sub.Visibility
			}
			if err := s.publish(ctx, tx, KindPoolUpdated, SubjectSubscription, id, sc, vis, "ingest",
				map[string]string{"change": "matched"}); err != nil {
				return err
			}
		}
		ops, err = s.poolTaskOps(ctx, tx, sc, pools, today)
		return err
	})
	if err != nil {
		return res, err
	}
	n, err := s.applyPoolTaskOps(ctx, sc, ops)
	res.Tasks = n
	return res, err
}

// unseenSubs lists the subscriptions of payments outside the run's pools that the caller cannot see.
func unseenSubs(ctx context.Context, tx pgx.Tx, ps []PoolPayment, pools map[uuid.UUID]poolCtx) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, p := range ps {
		if _, ok := pools[p.SubscriptionID]; !ok && !out[p.SubscriptionID] {
			out[p.SubscriptionID] = true
			ids = append(ids, p.SubscriptionID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM subscriptions WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	seen, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	for _, id := range seen {
		delete(out, id)
	}
	return out, nil
}

// poolTaskOp is one participant's «behind» to-do change: open the one for want, close the one for
// old (episode seq); behind_for moves to want once both are done, and behind_seq on past a closed one.
type poolTaskOp struct {
	member uuid.UUID
	old    *time.Time
	want   *time.Time
	seq    int
	open   *tasksport.NewTask
}

// nextSeq is the episode after op: a closed to-do ends its episode.
func (op poolTaskOp) nextSeq() int {
	if op.old != nil {
		return op.seq + 1
	}
	return op.seq
}

// poolTaskOps works out the owner's «behind» to-dos (a participant more than one period behind)
// against what behind_for says is open; participants of pools the run no longer computes (merged,
// no longer visible) have theirs closed.
func (s *Service) poolTaskOps(ctx context.Context, tx pgx.Tx, sc scope.Scope, pools []poolCtx, today time.Time) ([]poolTaskOp, error) {
	locale, err := userLocale(ctx, tx)
	if err != nil {
		return nil, err
	}
	var ops []poolTaskOp
	seen := map[uuid.UUID]bool{}
	for _, p := range pools {
		if p.Sub.OwnerID != sc.UserID {
			continue
		}
		v, _, err := loadPool(ctx, tx, sc, p.Sub.ID, today)
		if err != nil {
			return nil, err
		}
		for _, m := range v.State.Members {
			seen[m.Member.ID] = true
			var want *time.Time
			if m.PeriodsBehind >= 2 && m.Owes.IsPositive() && m.FirstUnpaid != nil {
				want = m.FirstUnpaid
			}
			old := m.Member.BehindFor
			if old != nil {
				o := day(*old)
				old = &o
			}
			if (old == nil && want == nil) || (old != nil && want != nil && old.Equal(*want)) {
				continue
			}
			op := poolTaskOp{member: m.Member.ID, old: old, want: want, seq: m.Member.BehindSeq}
			if want != nil {
				due := today
				title, notes := poolBehindText(v.Sub, v.State.Currency, m, locale)
				op.open = &tasksport.NewTask{Title: truncateRunes(title, 200), Notes: notes, Due: &due,
					SourceKind: SubjectSubscription, SourceID: v.Sub.ID, DedupeKey: poolTaskKey(m.Member.ID, *want, op.nextSeq()),
					Visibility: v.Sub.Visibility}
			}
			ops = append(ops, op)
		}
	}
	rows, err := tx.Query(ctx, `SELECT id, behind_for, behind_seq FROM subscription_pool_members WHERE owner_id = lh_user_id()
		AND behind_for IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var on time.Time
		var seq int
		if err := rows.Scan(&id, &on, &seq); err != nil {
			return nil, err
		}
		if !seen[id] {
			o := day(on)
			ops = append(ops, poolTaskOp{member: id, old: &o, seq: seq})
		}
	}
	return ops, rows.Err()
}

// applyPoolTaskOps opens and closes the to-dos, then moves behind_for of the participants whose
// changes all went through: a failed one is tried again by the next run (opening is idempotent by
// the dedupe key). It returns the to-dos created; an error opening one fails the run (River retries).
func (s *Service) applyPoolTaskOps(ctx context.Context, sc scope.Scope, ops []poolTaskOp) (int, error) {
	if s.tasks == nil || len(ops) == 0 {
		return 0, nil
	}
	created := 0
	var done []poolTaskOp
	var openErr error
	for _, op := range ops {
		if op.open != nil {
			_, c, err := s.tasks.CreateTask(ctx, sc, *op.open)
			if err != nil {
				openErr = errors.Join(openErr, err)
				continue
			}
			if c {
				created++
			}
		}
		if op.old != nil {
			if _, err := s.tasks.CloseTask(ctx, sc, poolTaskKey(op.member, *op.old, op.seq)); err != nil {
				s.logger.WarnContext(ctx, "subscriptions: closing a pool to-do failed", "error", err)
				continue
			}
		}
		done = append(done, op)
	}
	if len(done) > 0 {
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			for _, op := range done {
				if _, err := tx.Exec(ctx, `UPDATE subscription_pool_members SET behind_for = $2, behind_seq = $3 WHERE id = $1`,
					op.member, nullDate(op.want), op.nextSeq()); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return created, errors.Join(openErr, err)
		}
	}
	return created, openErr
}

// poolBehindText is the «behind» to-do in the owner's language.
func poolBehindText(sub Subscription, currency string, m poolMemberState, locale string) (string, string) {
	name := sub.Name
	owes := money(m.Owes, currency, locale)
	since := m.FirstUnpaid.Format("02.01.2006")
	if locale != "ru" {
		return fmt.Sprintf("%s owes %s for %s (shared subscription)", m.Member.Name, owes, name),
			fmt.Sprintf("%d charges not covered since %s. Ask for the money or record a cash payment in the subscription.",
				m.PeriodsBehind, since)
	}
	return fmt.Sprintf("%s должен(а) %s за %s (складчина)", m.Member.Name, owes, name),
		fmt.Sprintf("Не оплачено списаний: %d, начиная с %s. Напомните или отметьте оплату наличными в подписке.",
			m.PeriodsBehind, since)
}

// PoolDebts lists the participants who owe the caller money (the pools of the caller's own
// subscriptions; a shared one of the other member is owed to them), most first.
func (s *Service) PoolDebts(ctx context.Context, sc scope.Scope) ([]PoolDebt, error) {
	var out []PoolDebt
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		pools, err := loadPools(ctx, tx, sc, s.today())
		if err != nil || len(pools) == 0 {
			return err
		}
		labeled, err := labeledSubs(ctx, tx)
		if err != nil {
			return err
		}
		names := map[uuid.UUID]string{}
		for _, x := range labeled {
			names[x.ID] = x.Display
		}
		for _, p := range pools {
			// The card says «owed to you»: the money is owed to who pays the provider, the owner.
			if p.Sub.OwnerID != sc.UserID {
				continue
			}
			n := names[p.Sub.ID]
			if n == "" {
				n = p.Sub.Name
			}
			for _, m := range p.Members {
				if m.Owes.GreaterThanOrEqual(decimal.RequireFromString("0.01")) {
					out = append(out, PoolDebt{SubscriptionID: p.Sub.ID, Subscription: n, MemberID: m.Member.ID,
						Name: m.Member.Name, Owes: m.Owes, Currency: p.Currency, PeriodsBehind: m.PeriodsBehind})
				}
			}
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b PoolDebt) int { return b.Owes.Cmp(a.Owes) })
	return out, err
}

// RequestPoolMatch queues the caller's matching run (after a detection run: the charges moved).
func (s *Service) RequestPoolMatch(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queuePool(ctx, s.jobs, tx, sc, nil) })
}
