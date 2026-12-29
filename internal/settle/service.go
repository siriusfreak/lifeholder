package settle

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service is the module's use cases. A member's run writes only rows they own, built from their own
// bookings; every member reads the household's aggregates.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	accounts  Accounts
	bookings  Bookings
	income    Income
	tasks     Tasks
	sealer    Sealer
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

// maxMonths bounds the months the overview lists (the balance still counts every month since the start).
const maxMonths = 24

// maxHistory bounds how far back the start month may lie: a run reads the member's bookings since it.
const maxHistory = 60

func incomeAD(member uuid.UUID) crypto.AD {
	return crypto.AD{Table: "settle_members", RowID: member.String(), OwnerID: member, Purpose: "net_income"}
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin string) error {
	if s.publisher == nil {
		return nil
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectSettle, SubjectID: sc.HouseholdID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Household, Origin: origin})
}

// queueMembers queues the runs of every household member (others only when others is set).
func (s *Service) queueMembers(ctx context.Context, tx pgx.Tx, sc scope.Scope, members []memberRow, others bool) error {
	if s.jobs == nil {
		return nil
	}
	for _, m := range members {
		if others && m.ID == sc.UserID {
			continue
		}
		var o *river.InsertOpts // the actor's own run: at once
		if m.ID != sc.UserID {
			v := RunArgs{}.InsertOpts()
			v.ScheduledAt = s.clock.Now().Add(followDelay)
			o = &v
		}
		if err := queueRun(ctx, s.jobs, tx, scope.Scope{UserID: m.ID, HouseholdID: sc.HouseholdID}, o); err != nil {
			return err
		}
	}
	return nil
}

// ---- overview ----

// Overview computes the page in the caller's scope.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	var ov Overview
	var members []memberRow
	var contribs []Contribution
	var modes map[uuid.UUID]string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if ov.Settings, err = ensureSettings(ctx, tx, sc, s.today()); err != nil {
			return err
		}
		if members, err = householdMembers(ctx, tx); err != nil {
			return err
		}
		ov.Settings = resolve(ov.Settings, members, sc.UserID)
		if contribs, err = listContributions(ctx, tx, ov.Settings.EffectiveStart); err != nil {
			return err
		}
		if ov.Entries, err = listEntries(ctx, tx); err != nil {
			return err
		}
		modes, err = accountModes(ctx, tx)
		return err
	})
	if err != nil {
		return ov, err
	}
	var accounts []Account
	if s.accounts != nil {
		if accounts, err = s.accounts.SettleAccounts(ctx, sc); err != nil {
			return ov, err
		}
	}
	ids := make([]uuid.UUID, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ID)
	}
	incomes := s.openIncomes(ov.Settings, members)
	pct, reason := shares(ov.Settings, ids, incomes)
	ov.ShareReason = reason

	for _, a := range accounts {
		if !a.Shared {
			continue
		}
		mode := modes[a.ID]
		if mode == "" {
			mode = AccountJoint
		}
		ov.Accounts = append(ov.Accounts, SharedAccount{ID: a.ID, Name: a.Name, OwnerID: a.OwnerID, Mode: mode})
	}
	sort.Slice(ov.Accounts, func(i, j int) bool {
		if ov.Accounts[i].Name != ov.Accounts[j].Name {
			return ov.Accounts[i].Name < ov.Accounts[j].Name
		}
		return ov.Accounts[i].ID.String() < ov.Accounts[j].ID.String()
	})
	markCounted(ov.Entries)
	var bal map[uuid.UUID]decimal.Decimal
	ov.Months, bal = ledger(ov.Settings.EffectiveStart, ids, pct, contribs, ov.Entries)
	if len(ov.Months) > maxMonths {
		ov.Months = ov.Months[:maxMonths]
	}
	for _, m := range members {
		ov.Members = append(ov.Members, Member{ID: m.ID, Name: m.Name, SharePct: pct[m.ID],
			IncomeKnown: incomes[m.ID].Sign() > 0, CheckedAt: m.CheckedAt, Net: bal[m.ID].Round(2)})
	}
	ov.Settled = allSettled(ids, bal)
	ov.Transfers = settlements(ids, bal, ov.Settings.Threshold)
	ov.Balance = balanceOf(ids, bal)
	var joint []SharedAccount
	for _, a := range ov.Accounts {
		if a.Mode == AccountJoint {
			joint = append(joint, a)
		}
	}
	ov.Proposal = proposalOf(ov.Balance, ov.Settings.Threshold, pct, joint)
	return ov, nil
}

// openIncomes opens the members' sealed net incomes, only while the split is by income. A value
// that does not open counts as unknown.
func (s *Service) openIncomes(st Settings, members []memberRow) map[uuid.UUID]decimal.Decimal {
	out := map[uuid.UUID]decimal.Decimal{}
	if st.Mode != ModeIncome || s.sealer == nil {
		return out
	}
	for _, m := range members {
		if m.IncomeSealed == "" {
			continue
		}
		raw, err := s.sealer.Open(m.IncomeSealed, incomeAD(m.ID))
		if err != nil {
			continue
		}
		if v, err := decimal.NewFromString(string(raw)); err == nil && v.Sign() > 0 {
			out[m.ID] = v
		}
	}
	return out
}

// ---- settings ----

// SettingsInput changes the split; nil fields stay.
type SettingsInput struct {
	Mode        string
	FixedUserID *uuid.UUID
	FixedPct    *decimal.Decimal
	// FixedShares are every member's share of the fixed split in per cent, summing to 100 (N-way);
	// in a household of two they set FixedUserID (the caller) and FixedPct (the caller's share).
	FixedShares map[uuid.UUID]decimal.Decimal
	Categories  []string
	StartMonth  *time.Time
	Threshold   *decimal.Decimal
}

var rxCategory = regexp.MustCompile(`^[a-z_]{1,40}(\.[a-z_]{1,40})?$`)

// UpdateSettings changes the household's split (either member) and queues both members' runs.
func (s *Service) UpdateSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error) {
	today := s.today()
	var out Settings
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := ensureSettings(ctx, tx, sc, today)
		if err != nil {
			return err
		}
		members, err := householdMembers(ctx, tx)
		if err != nil {
			return err
		}
		switch in.Mode {
		case ModeEqual, ModeFixed, ModeIncome:
			st.Mode = in.Mode
		default:
			return fmt.Errorf("%w: mode", ErrInvalid)
		}
		if in.FixedUserID != nil {
			if !slices.ContainsFunc(members, func(m memberRow) bool { return m.ID == *in.FixedUserID }) {
				return fmt.Errorf("%w: fixed_user_id", ErrInvalid)
			}
			st.FixedUserID = *in.FixedUserID
		}
		if in.FixedPct != nil {
			if in.FixedPct.IsNegative() || in.FixedPct.GreaterThan(hundred) {
				return fmt.Errorf("%w: fixed_pct", ErrInvalid)
			}
			st.FixedPct = in.FixedPct.Round(2)
		}
		if in.FixedShares != nil {
			if err := setFixedShares(&st, in.FixedShares, members, sc.UserID); err != nil {
				return err
			}
		}
		if len(members) <= 2 {
			// A household of two keeps fixed_user_id and fixed_pct; shares left from a larger one go.
			st.FixedShares = nil
		}
		if st.Mode == ModeFixed && st.FixedUserID == uuid.Nil {
			st.FixedUserID = sc.UserID
		}
		if st.Mode == ModeFixed && len(members) > 2 && !fixedSharesFit(st.FixedShares, memberIDs(members)) {
			// N-way: a fixed split names every member's share.
			return fmt.Errorf("%w: fixed_shares", ErrInvalid)
		}
		st = resolve(st, members, sc.UserID)
		// The categories are the caller's own: a member's run counts only what that member (and the
		// other) chose, so the spouse never decides what of the owner's private bookings is shared.
		cats := st.Categories
		if in.Categories != nil {
			cats = make([]string, 0, len(in.Categories))
			for _, c := range in.Categories {
				if !rxCategory.MatchString(c) {
					return fmt.Errorf("%w: category %q", ErrInvalid, truncate(c, 50))
				}
				if !slices.Contains(cats, c) {
					cats = append(cats, c)
				}
			}
			if len(cats) > 80 {
				return fmt.Errorf("%w: categories", ErrInvalid)
			}
			slices.Sort(cats)
		}
		// The earliest month the caller's own bookings count: what they agreed to before (the
		// household's first start when never), moved only by a start month they submit themselves.
		from := st.createdMonth
		if i := slices.IndexFunc(members, func(m memberRow) bool { return m.ID == sc.UserID }); i >= 0 && members[i].ShareFrom != nil {
			from = *members[i].ShareFrom
		}
		if in.StartMonth != nil {
			m := monthOf(*in.StartMonth)
			if m.After(monthOf(today)) || m.Before(monthOf(today).AddDate(0, -maxHistory, 0)) {
				return fmt.Errorf("%w: start_month", ErrInvalid)
			}
			st.StartMonth, from = m, m
		}
		if in.Threshold != nil {
			if in.Threshold.IsNegative() || in.Threshold.GreaterThan(decimal.NewFromInt(10000)) {
				return fmt.Errorf("%w: threshold", ErrInvalid)
			}
			st.Threshold = in.Threshold.Round(2)
		}
		if err := updateSettings(ctx, tx, st); err != nil {
			return err
		}
		if err := saveConsent(ctx, tx, sc, cats, from); err != nil {
			return err
		}
		if members, err = householdMembers(ctx, tx); err != nil {
			return err
		}
		st = resolve(st, members, sc.UserID)
		st.Configured = true
		out = st
		if err := s.queueMembers(ctx, tx, sc, members, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, "user")
	})
	return out, err
}

func memberIDs(members []memberRow) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ID)
	}
	return ids
}

// setFixedShares checks shares (exactly the household's members, each 0-100 with two decimals at
// most, summing to 100) and stores them: in a household of two as the caller's fixed percentage,
// the form the previous release reads too; in a larger one as FixedShares, with the caller's share
// in FixedUserID and FixedPct (the column check wants a fixed member).
func setFixedShares(st *Settings, shares map[uuid.UUID]decimal.Decimal, members []memberRow, me uuid.UUID) error {
	if !fixedSharesFit(shares, memberIDs(members)) {
		return fmt.Errorf("%w: fixed_shares", ErrInvalid)
	}
	st.FixedUserID, st.FixedPct = me, shares[me].Round(2)
	if len(members) == 2 {
		st.FixedShares = nil
		return nil
	}
	st.FixedShares = make(map[uuid.UUID]decimal.Decimal, len(shares))
	for id, v := range shares {
		st.FixedShares[id] = v.Round(2)
	}
	return nil
}

// ---- accounts ----

// SetAccountMode marks one of the caller's own shared accounts joint or «paid by me».
func (s *Service) SetAccountMode(ctx context.Context, sc scope.Scope, id uuid.UUID, mode string) error {
	if mode != AccountJoint && mode != AccountPayer {
		return fmt.Errorf("%w: mode", ErrInvalid)
	}
	if s.accounts == nil {
		return ErrNotFound
	}
	accounts, err := s.accounts.SettleAccounts(ctx, sc)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(accounts, func(a Account) bool { return a.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if a := accounts[i]; !a.Shared || a.OwnerID != sc.UserID {
		return ErrForbidden
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := setAccountMode(ctx, tx, sc, id, mode); err != nil {
			return err
		}
		members, err := householdMembers(ctx, tx)
		if err != nil {
			return err
		}
		if err := s.queueMembers(ctx, tx, sc, members, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, "user")
	})
}

// ---- entries ----

// EntryInput is a settlement paid outside the bank feed or an adjustment.
type EntryInput struct {
	Kind    string
	PayerID uuid.UUID
	PayeeID uuid.UUID
	Amount  decimal.Decimal
	Day     time.Time
	Note    string
}

// AddEntry records a manual settlement or adjustment between the two members.
func (s *Service) AddEntry(ctx context.Context, sc scope.Scope, in EntryInput) (Entry, error) {
	if in.Kind != EntryTransfer && in.Kind != EntryAdjustment {
		return Entry{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	if in.PayerID == in.PayeeID {
		return Entry{}, fmt.Errorf("%w: payer and payee are the same", ErrInvalid)
	}
	if in.Amount.Sign() <= 0 || in.Amount.GreaterThan(decimal.NewFromInt(1_000_000)) || !in.Amount.Equal(in.Amount.Round(2)) {
		return Entry{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	today := s.today()
	day := civil(in.Day)
	if day.After(today.AddDate(0, 0, 1)) || day.Before(today.AddDate(-maxHistory/12, 0, 0)) {
		return Entry{}, fmt.Errorf("%w: day", ErrInvalid)
	}
	note := truncate(in.Note, 300)
	var out Entry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		members, err := householdMembers(ctx, tx)
		if err != nil {
			return err
		}
		has := func(id uuid.UUID) bool {
			return slices.ContainsFunc(members, func(m memberRow) bool { return m.ID == id })
		}
		if !has(in.PayerID) || !has(in.PayeeID) {
			return fmt.Errorf("%w: not a household member", ErrInvalid)
		}
		if out, err = insertEntry(ctx, tx, sc, Entry{Kind: in.Kind, PayerID: in.PayerID, PayeeID: in.PayeeID,
			Amount: in.Amount, Day: day, Note: note}); err != nil {
			return err
		}
		out.Counted = true
		if err := s.queueMembers(ctx, tx, sc, members, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, "user")
	})
	return out, err
}

// DeleteEntry removes one of the caller's own entries. A recognised bank transfer is voided instead
// (and its booking excluded, so every run keeps it voided): the other member's record of the same
// transfer then counts nowhere either.
func (s *Service) DeleteEntry(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := scanEntry(tx.QueryRow(ctx, `SELECT `+entryCols+` FROM settle_entries WHERE id = $1`, id))
		if err != nil {
			if err == pgx.ErrNoRows {
				return ErrNotFound
			}
			return err
		}
		if e.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if e.Source == SourceBank {
			if _, err := tx.Exec(ctx, `UPDATE settle_entries SET voided = true WHERE id = $1 AND owner_id = $2`, id, sc.UserID); err != nil {
				return err
			}
			if err := setOverride(ctx, tx, sc, e.TxID, OverrideExclude); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `DELETE FROM settle_entries WHERE id = $1 AND owner_id = $2`, id, sc.UserID); err != nil {
			return err
		}
		members, err := householdMembers(ctx, tx)
		if err != nil {
			return err
		}
		if err := s.queueMembers(ctx, tx, sc, members, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, "user")
	})
}

// ---- own bookings ----

// classifier builds the caller's classification environment (one transaction for the stored parts).
func (s *Service) classifier(ctx context.Context, sc scope.Scope, accounts []Account) (classifyEnv, Settings, []memberRow, error) {
	var st Settings
	var members []memberRow
	var modes map[uuid.UUID]string
	var overrides map[uuid.UUID]bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st, err = ensureSettings(ctx, tx, sc, s.today()); err != nil {
			return err
		}
		if members, err = householdMembers(ctx, tx); err != nil {
			return err
		}
		if modes, err = accountModes(ctx, tx); err != nil {
			return err
		}
		overrides, err = listOverrides(ctx, tx, sc)
		return err
	})
	if err != nil {
		return classifyEnv{}, st, nil, err
	}
	hashes := map[uuid.UUID][]string{}
	for _, m := range members {
		hashes[m.ID] = m.Hashes
	}
	st = resolve(st, members, sc.UserID)
	return newEnv(sc.UserID, sc.HouseholdID, st.CountedCategories, accounts, modes, hashes, overrides), st, members, nil
}

func (s *Service) visibleAccounts(ctx context.Context, sc scope.Scope) ([]Account, error) {
	if s.accounts == nil {
		return nil, nil
	}
	return s.accounts.SettleAccounts(ctx, sc)
}

// Bookings lists the caller's own bookings of a month and how each counts. It never lists another
// member's booking: finance is asked for the caller's own only and the rows are filtered again.
func (s *Service) Bookings(ctx context.Context, sc scope.Scope, month time.Time) ([]OwnBooking, error) {
	if s.bookings == nil {
		return []OwnBooking{}, nil
	}
	accounts, err := s.visibleAccounts(ctx, sc)
	if err != nil {
		return nil, err
	}
	env, _, _, err := s.classifier(ctx, sc, accounts)
	if err != nil {
		return nil, err
	}
	from := monthOf(month)
	to := from.AddDate(0, 1, -1)
	bs, err := s.bookings.Outflows(ctx, sc, finport.OutflowFilter{From: from, To: to, OwnOnly: true, WithInflows: true})
	if err != nil {
		return nil, err
	}
	out := make([]OwnBooking, 0, len(bs))
	for _, b := range bs {
		if b.OwnerID != sc.UserID {
			continue
		}
		c := env.classify(b)
		ob := OwnBooking{ID: b.ID, Day: civil(b.BookingDate), Name: truncate(b.Name, 200), Amount: b.Amount,
			Category: b.CategoryKey, Role: c.role, Counted: c.counted(), Override: c.override}
		if a, ok := env.accounts[b.AccountID]; ok {
			ob.AccountName = a.Name
		}
		out = append(out, ob)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Day.Equal(out[j].Day) {
			return out[i].Day.After(out[j].Day)
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

// SetOverride counts one of the caller's own bookings, never counts it, or returns it to the rules.
func (s *Service) SetOverride(ctx context.Context, sc scope.Scope, txID uuid.UUID, mode string) error {
	if mode != OverrideAuto && mode != OverrideInclude && mode != OverrideExclude {
		return fmt.Errorf("%w: mode", ErrInvalid)
	}
	if s.bookings == nil {
		return ErrNotFound
	}
	bs, err := s.bookings.Outflows(ctx, sc, finport.OutflowFilter{IDs: []uuid.UUID{txID}})
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(bs, func(b finport.Outflow) bool { return b.ID == txID && b.OwnerID == sc.UserID }) {
		return ErrNotFound
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := setOverride(ctx, tx, sc, txID, mode); err != nil {
			return err
		}
		return queueRun(ctx, s.jobs, tx, sc, nil)
	})
}

// RequestRun queues the caller's run now.
func (s *Service) RequestRun(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueRun(ctx, s.jobs, tx, sc, nil) })
}

// ---- the run ----

// Run is a member's run: it stores the member's IBAN hashes and (for the split by income) sealed
// net pay, rebuilds the member's monthly contributions and recognised transfers from their own
// bookings since the start month, and opens or closes the member's settle-up to-do.
func (s *Service) Run(ctx context.Context, sc scope.Scope) (RunResult, error) {
	var res RunResult
	now := s.clock.Now()
	today := s.today()
	accounts, err := s.visibleAccounts(ctx, sc)
	if err != nil {
		return res, err
	}
	env, st, members, err := s.classifier(ctx, sc, accounts)
	if err != nil {
		return res, err
	}
	var hashes []string
	for _, a := range accounts {
		if a.OwnerID != sc.UserID {
			continue
		}
		if h := ibanHash(sc.HouseholdID, a.IBAN); h != "" && !slices.Contains(hashes, h) {
			hashes = append(hashes, h)
		}
	}
	slices.Sort(hashes)
	if len(hashes) > 50 {
		hashes = hashes[:50]
	}
	var sealed *string
	months := 0
	if st.Mode == ModeIncome && s.income != nil && s.sealer != nil {
		net, n, err := s.income.NetIncome(ctx, sc)
		if err != nil {
			return res, err
		}
		if n > 0 && net.Sign() > 0 {
			v, err := s.sealer.Seal([]byte(net.Round(2).String()), incomeAD(sc.UserID))
			if err != nil {
				return res, err
			}
			sealed, months = &v, min(n, 12)
		}
	}
	var cs []classified
	if s.bookings != nil {
		bs, err := s.bookings.Outflows(ctx, sc, finport.OutflowFilter{From: st.EffectiveStart, To: today, OwnOnly: true,
			WithInflows: true})
		if err != nil {
			return res, err
		}
		for _, b := range bs {
			if b.OwnerID == sc.UserID {
				cs = append(cs, env.classify(b))
			}
		}
	}
	contribs, entries := aggregate(cs)
	res.Contributions, res.Entries = len(contribs), len(entries)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		memberChanged, err := saveMember(ctx, tx, sc, hashes, sealed, months, now)
		if err != nil {
			return err
		}
		c1, err := replaceContributions(ctx, tx, sc, contribs)
		if err != nil {
			return err
		}
		c2, err := replaceBankEntries(ctx, tx, sc, entries)
		if err != nil {
			return err
		}
		res.Changed = c1 || c2
		if memberChanged || res.Changed {
			// The other member's balance (and their run's transfer recognition) depends on these rows.
			if err := s.queueMembers(ctx, tx, sc, members, true); err != nil {
				return err
			}
		}
		if res.Changed {
			return s.publish(ctx, tx, sc, "system")
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Task, err = s.syncTask(ctx, sc, today)
	return res, err
}

func payKey(month time.Time) string { return "settle.pay:" + month.Format("2006-01") }

// syncTask opens the debtor's to-do of this month when the balance is at or above the threshold
// and closes it (and the earlier months' ones) once it is not.
func (s *Service) syncTask(ctx context.Context, sc scope.Scope, today time.Time) (string, error) {
	if s.tasks == nil {
		return "", nil
	}
	ov, err := s.Overview(ctx, sc)
	if err != nil {
		return "", err
	}
	month := monthOf(today)
	for i := 1; i <= 3; i++ {
		if _, err := s.tasks.CloseTask(ctx, sc, payKey(month.AddDate(0, -i, 0))); err != nil {
			return "", err
		}
	}
	// Two members: the proposal, as before. More: the caller's due transfers of the N-way plan.
	p := ov.Proposal
	var mine []Transfer
	if len(ov.Members) > 2 {
		for _, t := range ov.Transfers {
			if t.PayerID == sc.UserID && t.Due {
				mine = append(mine, t)
			}
		}
	}
	owes := (p != nil && p.DebtorID == sc.UserID) || len(mine) > 0
	if !owes || !ov.Settings.Configured {
		closed, err := s.tasks.CloseTask(ctx, sc, payKey(month))
		if closed {
			return "closed", err
		}
		return "", err
	}
	var locale string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return "", err
	}
	nameOf := func(id uuid.UUID) string {
		for _, m := range ov.Members {
			if m.ID == id {
				return m.Name
			}
		}
		return ""
	}
	var title, notes string
	if len(mine) > 0 {
		title, notes = taskTextN(locale, mine, nameOf)
	} else {
		title, notes = taskText(locale, nameOf(p.CreditorID), *p)
	}
	due := today.AddDate(0, 0, 7)
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
		DedupeKey: payKey(month), Visibility: scope.Private})
	if created {
		return "created", err
	}
	return "", err
}
