package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Spending reads finance's bookings in the caller's scope (finance/port.TaxPurchases.Outflows:
// with the stories' netting of refunds and reimbursements).
type Spending interface {
	Outflows(ctx context.Context, s scope.Scope, f finport.OutflowFilter) ([]finport.Outflow, error)
}

// Accounts lists the accounts the caller sees with their last bank balance (finance/port.ForecastReader).
type Accounts interface {
	AccountBalances(ctx context.Context, s scope.Scope) ([]finport.AccountBalance, error)
}

// Tasks creates and closes the alert to-dos (tasks/port): notify and the ICS feeds pick them up.
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// CategoryNamer names a finance category key in a locale (server adapts finance's tree).
type CategoryNamer func(key, locale string) string

// Event kinds and subjects.
const (
	KindUpdated = "budget.updated"
	KindAlert   = "budget.alert"
	Subject     = "budget"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindUpdated, SubjectKind: Subject,
			Description: "budget settings, an envelope, a pot, an allowance or a shared allowance total changed (the row's visibility)"},
		{Kind: KindAlert, SubjectKind: Subject,
			Description: "an envelope or the owner's allowance reached 80 or 100 % of its limit (payload level, source)"},
	}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound = errors.New("budget: not found")
	ErrInvalid  = errors.New("budget: invalid input")
	ErrConflict = errors.New("budget: already exists")
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	spending  Spending
	accounts  Accounts
	salary    payport.Salary
	tasks     Tasks
	names     CategoryNamer
	regions   region.Resolver // nil: the installation default
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
	// fx converts non-EUR bookings (§9.53; nil: they count nowhere).
	fx fxport.Reader
}

// today is the household's calendar day.
func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, id uuid.UUID, vis scope.Visibility,
	payload any, origin string) error {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: Subject, SubjectID: id, OwnerID: sc.UserID,
		HouseholdID: sc.HouseholdID, Visibility: vis, Payload: raw, Origin: origin})
}

// ---- reading ----

// state is what the database holds for the caller.
type state struct {
	settings  Settings
	envelopes []Envelope
	pots      []Pot
	moveSums  map[uuid.UUID]decimal.Decimal
	moves     map[uuid.UUID][]Move
	allowance *Allowance
	partner   *AllowanceShare
}

// movesShown is how many recent moves a virtual pot lists.
const movesShown = 5

func (s *Service) readState(ctx context.Context, sc scope.Scope) (state, error) {
	var st state
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st.settings, err = getSettings(ctx, tx); err != nil {
			return err
		}
		if st.envelopes, err = listEnvelopes(ctx, tx); err != nil {
			return err
		}
		if st.pots, err = listPots(ctx, tx); err != nil {
			return err
		}
		if st.moveSums, err = moveTotals(ctx, tx); err != nil {
			return err
		}
		if st.moves, err = recentMoves(ctx, tx, movesShown); err != nil {
			return err
		}
		if st.allowance, err = getAllowance(ctx, tx); err != nil {
			return err
		}
		st.partner, err = partnerShare(ctx, tx)
		return err
	})
	return st, err
}

// spendingFrom is the first day the overview of period p needs bookings from: the rollover periods
// and the paying-account lookback.
func spendingFrom(st state, rule Rule, p Period, today time.Time) time.Time {
	from := p.Start
	if t := today.AddDate(0, 0, -payingLookback); t.Before(from) {
		from = t
	}
	for _, e := range st.envelopes {
		if e.Rollover {
			if r := rolloverStart(e, rule, p); r.Start.Before(from) {
				from = r.Start
			}
		}
	}
	return from
}

// readSpends loads the spending rows of [from, to) in the caller's scope.
func (s *Service) readSpends(ctx context.Context, sc scope.Scope, from, to time.Time) ([]spend, error) {
	if s.spending == nil {
		return nil, nil
	}
	rows, err := s.spending.Outflows(ctx, sc, finport.OutflowFilter{From: from, To: to.AddDate(0, 0, -1), WithInflows: true})
	if err != nil {
		return nil, err
	}
	// A refund's purchase may lie before the range: read it to count the refund in its category.
	in := make(map[uuid.UUID]bool, len(rows))
	for _, r := range rows {
		in[r.ID] = true
	}
	var missing []uuid.UUID
	for _, r := range rows {
		if r.StoryNet == finport.StoryNetPurchase && r.StoryAnchor != uuid.Nil && !in[r.StoryAnchor] && !slices.Contains(missing, r.StoryAnchor) {
			missing = append(missing, r.StoryAnchor)
		}
	}
	var anchors []finport.Outflow
	if len(missing) > 0 {
		if anchors, err = s.spending.Outflows(ctx, sc, finport.OutflowFilter{IDs: missing}); err != nil {
			return nil, err
		}
	}
	fx, err := s.rates(ctx, sc, append(slices.Clone(rows), anchors...))
	if err != nil {
		return nil, err
	}
	return spends(rows, anchors, fx), nil
}

// rates loads the ECB rates of the foreign bookings' currencies and days (§9.53).
func (s *Service) rates(ctx context.Context, sc scope.Scope, rows []finport.Outflow) (fxport.Table, error) {
	var ccys []string
	var from, to time.Time
	for _, r := range rows {
		if fxport.IsEUR(r.Currency) {
			continue
		}
		ccys = append(ccys, r.Currency)
		if from.IsZero() || r.BookingDate.Before(from) {
			from = r.BookingDate
		}
		if r.BookingDate.After(to) {
			to = r.BookingDate
		}
	}
	return fxport.Load(ctx, s.fx, sc, ccys, from, to)
}

// UseFX hands the budget the ECB rates (fx/port, §9.53): a non-EUR booking counts at the rate of
// its booking day. Called once while wiring, before serving.
func (s *Service) UseFX(r fxport.Reader) { s.fx = r }

// Overview computes the period containing the day (nil: today) in the caller's scope.
func (s *Service) Overview(ctx context.Context, sc scope.Scope, at *time.Time) (Overview, error) {
	st, err := s.readState(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	return s.compute(ctx, sc, st, at)
}

func (s *Service) compute(ctx context.Context, sc scope.Scope, st state, at *time.Time) (Overview, error) {
	today := s.today()
	day := today
	if at != nil {
		day = civil(*at)
	}
	rule := st.settings.Rule(s.calendar(ctx, sc))
	p := rule.PeriodAt(day)
	out := Overview{Viewer: sc.UserID, Today: today, Settings: st.settings, Period: p}
	from := spendingFrom(st, rule, p, today)
	to := p.End
	if today.AddDate(0, 0, 1).After(to) {
		to = today.AddDate(0, 0, 1)
	}
	rows, err := s.readSpends(ctx, sc, from, to)
	if err != nil {
		return Overview{}, err
	}
	var balances []finport.AccountBalance
	if s.accounts != nil {
		if balances, err = s.accounts.AccountBalances(ctx, sc); err != nil {
			return Overview{}, err
		}
	}
	byAccount := map[uuid.UUID]finport.AccountBalance{}
	for _, a := range balances {
		byAccount[a.ID] = a
		out.Accounts = append(out.Accounts, AccountRef{ID: a.ID, OwnerID: a.OwnerID, Name: accountName(a), Kind: a.Kind, Shared: a.Shared})
	}
	// Every booking counts in one envelope at most (or the allowance), so the totals and the
	// forecast's planned spending never count it twice.
	cl := attribute(st.envelopes, sc.UserID, rows)
	for _, e := range st.envelopes {
		es := envelopeStatus(e, rule, p, rows, cl, today)
		out.Envelopes = append(out.Envelopes, es)
		out.Budgeted = out.Budgeted.Add(es.Limit)
		out.Spent = out.Spent.Add(es.Spent)
	}
	for _, pot := range st.pots {
		ps := s.potStatus(pot, st, byAccount, today)
		out.Pots = append(out.Pots, ps)
		out.MonthlyNeed = out.MonthlyNeed.Add(ps.MonthlyNeed)
	}
	if st.allowance != nil {
		a := allowanceStatus(*st.allowance, sc.UserID, rows, cl, p, today)
		out.Allowance = &a
	}
	out.Partner = st.partner
	return out, nil
}

func (s *Service) potStatus(pot Pot, st state, byAccount map[uuid.UUID]finport.AccountBalance, today time.Time) PotStatus {
	saved, known, name := st.moveSums[pot.ID], true, ""
	if pot.AccountID != nil {
		a, ok := byAccount[*pot.AccountID]
		known = ok && a.Balance != nil
		saved = decimal.Zero
		if known {
			saved = *a.Balance
		}
		if ok {
			name = accountName(a)
		}
	}
	ps := potStatus(pot, saved, known, today)
	ps.AccountName = name
	if pot.AccountID == nil {
		ps.Moves = st.moves[pot.ID]
	}
	return ps
}

func accountName(a finport.AccountBalance) string {
	n := strings.TrimSpace(a.Name)
	if n == "" {
		n = strings.TrimSpace(a.BankName)
	}
	if a.IBANTail != "" {
		n += " ·" + a.IBANTail
	}
	return n
}

// ---- settings ----

// SettingsInput is a change of the period rule; PaydayPerson is "me", "partner" or "".
type SettingsInput struct {
	Mode         string
	AnchorDay    int
	PaydayPerson string
}

// SaveSettings stores the household's period rule (either member). Switching to the pay day queues
// the payday person's check, which learns the day from their salary credits.
func (s *Service) SaveSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error) {
	if in.Mode != ModeMonth && in.Mode != ModeDay && in.Mode != ModePayday {
		return Settings{}, fmt.Errorf("%w: period_mode", ErrInvalid)
	}
	if in.AnchorDay < 1 || in.AnchorDay > 31 {
		return Settings{}, fmt.Errorf("%w: anchor_day", ErrInvalid)
	}
	var out Settings
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getSettings(ctx, tx)
		if err != nil {
			return err
		}
		next := Settings{Mode: in.Mode, AnchorDay: in.AnchorDay}
		if in.Mode == ModeMonth {
			next.AnchorDay = 1
		}
		if in.Mode == ModePayday {
			person, err := s.resolvePerson(ctx, tx, sc, in.PaydayPerson)
			if err != nil {
				return err
			}
			next.PaydayPerson = &person
			// The learnt day stays while the payday person does; a new person's run learns again.
			if cur.Mode == ModePayday && cur.PaydayPerson != nil && *cur.PaydayPerson == person {
				next.LearnedOn = cur.LearnedOn
			}
		}
		if err := saveSettings(ctx, tx, sc, next); err != nil {
			return err
		}
		if next.PaydayPerson != nil {
			if err := queueCheck(ctx, s.jobs, tx, scope.Scope{UserID: *next.PaydayPerson, HouseholdID: sc.HouseholdID}, nil); err != nil {
				return err
			}
		}
		if out, err = getSettings(ctx, tx); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, sc.HouseholdID, scope.Household, map[string]string{"what": "settings"}, "user")
	})
	return out, err
}

func (s *Service) resolvePerson(ctx context.Context, tx pgx.Tx, sc scope.Scope, who string) (uuid.UUID, error) {
	switch who {
	case "", "me":
		return sc.UserID, nil
	case "partner":
		ms, err := householdMembers(ctx, tx)
		if err != nil {
			return uuid.Nil, err
		}
		for _, m := range ms {
			if m != sc.UserID {
				return m, nil
			}
		}
	}
	return uuid.Nil, fmt.Errorf("%w: payday_person", ErrInvalid)
}

// ---- envelopes ----

var categoryPattern = regexp.MustCompile(`^[a-z_]{1,40}(\.[a-z_]{1,40})?$`)

// maxAmount bounds envelope and allowance amounts.
var maxAmount = decimal.NewFromInt(1000000)

func validAmount(d decimal.Decimal, limit decimal.Decimal) bool {
	return d.IsPositive() && d.LessThanOrEqual(limit) && d.Equal(d.Round(2))
}

// EnvelopeInput creates an envelope.
type EnvelopeInput struct {
	CategoryKey string
	Amount      decimal.Decimal
	Rollover    bool
	Source      string
	Shared      bool
}

func validSource(src string, shared bool) error {
	switch src {
	case SourceShared:
		return nil
	case SourceMine, SourceAll:
		if !shared {
			return nil
		}
	}
	return fmt.Errorf("%w: source (a household envelope counts shared accounts only)", ErrInvalid)
}

// CreateEnvelope adds an envelope; a household one counts the shared accounts only.
func (s *Service) CreateEnvelope(ctx context.Context, sc scope.Scope, in EnvelopeInput) (EnvelopeStatus, error) {
	if !categoryPattern.MatchString(in.CategoryKey) || !spendingCategory(in.CategoryKey) {
		return EnvelopeStatus{}, fmt.Errorf("%w: category_key", ErrInvalid)
	}
	if !validAmount(in.Amount, maxAmount) {
		return EnvelopeStatus{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	if err := validSource(in.Source, in.Shared); err != nil {
		return EnvelopeStatus{}, err
	}
	vis := scope.Private
	if in.Shared {
		vis = scope.Household
	}
	cal := s.calendar(ctx, sc)
	var id uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		set, err := getSettings(ctx, tx)
		if err != nil {
			return err
		}
		e, err := insertEnvelope(ctx, tx, sc, Envelope{Visibility: vis, CategoryKey: in.CategoryKey, Amount: in.Amount,
			Rollover: in.Rollover, Source: in.Source, Since: set.Rule(cal).PeriodAt(s.today()).Start})
		if err != nil {
			return err
		}
		id = e.ID
		return s.publish(ctx, tx, sc, KindUpdated, e.ID, vis, map[string]string{"what": "envelope"}, "user")
	})
	if err != nil {
		return EnvelopeStatus{}, err
	}
	return s.envelopeByID(ctx, sc, id)
}

func (s *Service) envelopeByID(ctx context.Context, sc scope.Scope, id uuid.UUID) (EnvelopeStatus, error) {
	o, err := s.Overview(ctx, sc, nil)
	if err != nil {
		return EnvelopeStatus{}, err
	}
	for _, e := range o.Envelopes {
		if e.ID == id {
			return e, nil
		}
	}
	return EnvelopeStatus{}, ErrNotFound
}

// EnvelopeUpdate changes an envelope's cap, rollover and source.
type EnvelopeUpdate struct {
	Amount   decimal.Decimal
	Rollover bool
	Source   string
}

// UpdateEnvelope changes an envelope (a household one by either member).
func (s *Service) UpdateEnvelope(ctx context.Context, sc scope.Scope, id uuid.UUID, in EnvelopeUpdate) (EnvelopeStatus, error) {
	if !validAmount(in.Amount, maxAmount) {
		return EnvelopeStatus{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := getEnvelope(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := validSource(in.Source, e.Visibility == scope.Household); err != nil {
			return err
		}
		e.Amount, e.Rollover, e.Source = in.Amount, in.Rollover, in.Source
		_, err = s.writeEnvelope(ctx, tx, sc, e, "user")
		return err
	})
	if err != nil {
		return EnvelopeStatus{}, err
	}
	return s.envelopeByID(ctx, sc, id)
}

// writeEnvelope stores an envelope's cap, rollover and source (the page's update and
// budget_plan_change's apply and revert), queues the owner's run, which opens or closes the alerts at
// the new cap, and publishes the change.
func (s *Service) writeEnvelope(ctx context.Context, tx pgx.Tx, sc scope.Scope, e Envelope, origin string) (Envelope, error) {
	out, err := updateEnvelope(ctx, tx, e)
	if err != nil {
		return Envelope{}, err
	}
	if err := queueCheck(ctx, s.jobs, tx, scope.Scope{UserID: e.OwnerID, HouseholdID: sc.HouseholdID}, nil); err != nil {
		return Envelope{}, err
	}
	return out, s.publish(ctx, tx, sc, KindUpdated, e.ID, e.Visibility, map[string]string{"what": "envelope"}, origin)
}

// DeleteEnvelope removes an envelope and closes the caller's alert to-dos of its current period.
func (s *Service) DeleteEnvelope(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	cal := s.calendar(ctx, sc)
	var p Period
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := getEnvelope(ctx, tx, id)
		if err != nil {
			return err
		}
		set, err := getSettings(ctx, tx)
		if err != nil {
			return err
		}
		p = set.Rule(cal).PeriodAt(s.today())
		ok, err := deleteEnvelope(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return s.publish(ctx, tx, sc, KindUpdated, id, e.Visibility, map[string]string{"what": "envelope"}, "user")
	})
	if err != nil {
		return err
	}
	return s.closeAlerts(ctx, sc, sourceEnvelope, id, p)
}

// ---- pots ----

var maxTarget = decimal.NewFromInt(10000000)

// PotInput creates a pot.
type PotInput struct {
	Name       string
	Target     decimal.Decimal
	TargetDate *time.Time
	Monthly    *decimal.Decimal
	AccountID  *uuid.UUID
	Shared     bool
}

// PotUpdate replaces a pot's fields.
type PotUpdate struct {
	Name       string
	Target     decimal.Decimal
	TargetDate *time.Time
	Monthly    *decimal.Decimal
	AccountID  *uuid.UUID
	Archived   bool
}

func (s *Service) validPot(ctx context.Context, sc scope.Scope, name string, target decimal.Decimal, date *time.Time,
	monthly *decimal.Decimal, account *uuid.UUID, shared bool) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return "", fmt.Errorf("%w: name", ErrInvalid)
	}
	if !validAmount(target, maxTarget) {
		return "", fmt.Errorf("%w: target", ErrInvalid)
	}
	if monthly != nil && !validAmount(*monthly, maxAmount) {
		return "", fmt.Errorf("%w: monthly", ErrInvalid)
	}
	if date != nil && (date.Year() < 2000 || date.Year() > 2100) {
		return "", fmt.Errorf("%w: target_date", ErrInvalid)
	}
	if account == nil {
		return name, nil
	}
	if s.accounts == nil {
		return "", fmt.Errorf("%w: account_id", ErrInvalid)
	}
	accs, err := s.accounts.AccountBalances(ctx, sc)
	if err != nil {
		return "", err
	}
	for _, a := range accs {
		if a.ID != *account {
			continue
		}
		// A household pot shows its balance to both members: only a shared account can back it.
		if shared && !a.Shared {
			return "", fmt.Errorf("%w: account_id (a household pot needs a shared account)", ErrInvalid)
		}
		if !a.Shared && a.OwnerID != sc.UserID {
			break
		}
		return name, nil
	}
	return "", fmt.Errorf("%w: account_id", ErrInvalid)
}

// CreatePot adds a pot.
func (s *Service) CreatePot(ctx context.Context, sc scope.Scope, in PotInput) (PotStatus, error) {
	name, err := s.validPot(ctx, sc, in.Name, in.Target, in.TargetDate, in.Monthly, in.AccountID, in.Shared)
	if err != nil {
		return PotStatus{}, err
	}
	vis := scope.Private
	if in.Shared {
		vis = scope.Household
	}
	var id uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := insertPot(ctx, tx, sc, Pot{Visibility: vis, Name: name, Target: in.Target, TargetDate: civilPtr(in.TargetDate),
			Monthly: in.Monthly, AccountID: in.AccountID})
		if err != nil {
			return err
		}
		id = p.ID
		return s.publish(ctx, tx, sc, KindUpdated, p.ID, vis, map[string]string{"what": "pot"}, "user")
	})
	if err != nil {
		return PotStatus{}, err
	}
	return s.potByID(ctx, sc, id)
}

func (s *Service) potByID(ctx context.Context, sc scope.Scope, id uuid.UUID) (PotStatus, error) {
	o, err := s.Overview(ctx, sc, nil)
	if err != nil {
		return PotStatus{}, err
	}
	for _, p := range o.Pots {
		if p.ID == id {
			return p, nil
		}
	}
	return PotStatus{}, ErrNotFound
}

// UpdatePot replaces a pot's fields (a household one by either member).
func (s *Service) UpdatePot(ctx context.Context, sc scope.Scope, id uuid.UUID, in PotUpdate) (PotStatus, error) {
	var cur Pot
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		cur, err = getPot(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return PotStatus{}, err
	}
	shared := cur.Visibility == scope.Household
	// Keeping the link the other member made is always fine; a new link must be the caller's to make.
	account := in.AccountID
	check := account
	if account != nil && cur.AccountID != nil && *account == *cur.AccountID {
		check = nil
	}
	name, err := s.validPot(ctx, sc, in.Name, in.Target, in.TargetDate, in.Monthly, check, shared)
	if err != nil {
		return PotStatus{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getPot(ctx, tx, id, true)
		if err != nil {
			return err
		}
		p.Name, p.Target, p.TargetDate, p.Monthly, p.AccountID, p.Archived = name, in.Target, civilPtr(in.TargetDate), in.Monthly,
			account, in.Archived
		if _, err := updatePot(ctx, tx, p); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, p.ID, p.Visibility, map[string]string{"what": "pot"}, "user")
	})
	if err != nil {
		return PotStatus{}, err
	}
	return s.potByID(ctx, sc, id)
}

// DeletePot removes a pot and its moves.
func (s *Service) DeletePot(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getPot(ctx, tx, id, true)
		if err != nil {
			return err
		}
		ok, err := deletePot(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return s.publish(ctx, tx, sc, KindUpdated, id, p.Visibility, map[string]string{"what": "pot"}, "user")
	})
}

// MoveInput is money put into (positive) or taken out of a virtual pot.
type MoveInput struct {
	Amount decimal.Decimal
	Note   string
	Day    *time.Time
}

// AddMove records a move of a virtual pot (a linked pot follows its account's balance instead).
func (s *Service) AddMove(ctx context.Context, sc scope.Scope, potID uuid.UUID, in MoveInput) (Move, error) {
	if in.Amount.IsZero() || in.Amount.Abs().GreaterThan(maxTarget) || !in.Amount.Equal(in.Amount.Round(2)) {
		return Move{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > 200 {
		return Move{}, fmt.Errorf("%w: note", ErrInvalid)
	}
	day := s.today()
	if in.Day != nil {
		day = civil(*in.Day)
		if day.Year() < 2000 || day.After(s.today()) {
			return Move{}, fmt.Errorf("%w: day", ErrInvalid)
		}
	}
	var out Move
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getPot(ctx, tx, potID, false)
		if err != nil {
			return err
		}
		if p.AccountID != nil {
			return fmt.Errorf("%w: a linked pot follows its account's balance", ErrInvalid)
		}
		if out, err = insertMove(ctx, tx, sc, p.Visibility, Move{PotID: potID, Day: day, Amount: in.Amount, Note: note}); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, potID, p.Visibility, map[string]string{"what": "pot"}, "user")
	})
	return out, err
}

// DeleteMove removes one of the caller's own moves.
func (s *Service) DeleteMove(ctx context.Context, sc scope.Scope, potID, moveID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getPot(ctx, tx, potID, false)
		if err != nil {
			return err
		}
		ok, err := deleteMove(ctx, tx, potID, moveID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return s.publish(ctx, tx, sc, KindUpdated, potID, p.Visibility, map[string]string{"what": "pot"}, "user")
	})
}

// ---- allowance ----

// maxAllowanceAccounts bounds the chosen accounts.
const maxAllowanceAccounts = 20

// SaveAllowance sets the caller's private allowance. Only the caller's own private accounts may
// count; turning share_total off removes the total the partner saw at once.
func (s *Service) SaveAllowance(ctx context.Context, sc scope.Scope, a Allowance) (AllowanceStatus, error) {
	if !validAmount(a.Amount, maxAmount) {
		return AllowanceStatus{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	if len(a.AccountIDs) > maxAllowanceAccounts {
		return AllowanceStatus{}, fmt.Errorf("%w: account_ids", ErrInvalid)
	}
	ids := slices.Clone(a.AccountIDs)
	slices.SortFunc(ids, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
	ids = slices.Compact(ids)
	if len(ids) > 0 {
		if s.accounts == nil {
			return AllowanceStatus{}, fmt.Errorf("%w: account_ids", ErrInvalid)
		}
		accs, err := s.accounts.AccountBalances(ctx, sc)
		if err != nil {
			return AllowanceStatus{}, err
		}
		own := map[uuid.UUID]bool{}
		for _, x := range accs {
			own[x.ID] = x.OwnerID == sc.UserID && !x.Shared
		}
		for _, id := range ids {
			if !own[id] {
				return AllowanceStatus{}, fmt.Errorf("%w: account_ids (own private accounts only)", ErrInvalid)
			}
		}
	}
	a.AccountIDs = ids
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := saveAllowance(ctx, tx, sc, a); err != nil {
			return err
		}
		if !a.ShareTotal {
			gone, err := deleteShare(ctx, tx)
			if err != nil {
				return err
			}
			if gone {
				if err := s.publish(ctx, tx, sc, KindUpdated, sc.UserID, scope.Household, map[string]string{"what": "allowance_share"}, "user"); err != nil {
					return err
				}
			}
		}
		return s.publish(ctx, tx, sc, KindUpdated, sc.UserID, scope.Private, map[string]string{"what": "allowance"}, "user")
	})
	if err != nil {
		return AllowanceStatus{}, err
	}
	if a.ShareTotal {
		if err := s.refreshShare(ctx, sc); err != nil {
			return AllowanceStatus{}, err
		}
	}
	o, err := s.Overview(ctx, sc, nil)
	if err != nil {
		return AllowanceStatus{}, err
	}
	if o.Allowance == nil {
		return AllowanceStatus{}, ErrNotFound
	}
	return *o.Allowance, nil
}

// DeleteAllowance removes the caller's allowance and its shared total.
func (s *Service) DeleteAllowance(ctx context.Context, sc scope.Scope) error {
	cal := s.calendar(ctx, sc)
	var p Period
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		set, err := getSettings(ctx, tx)
		if err != nil {
			return err
		}
		p = set.Rule(cal).PeriodAt(s.today())
		if err := deleteAllowance(ctx, tx); err != nil {
			return err
		}
		gone, err := deleteShare(ctx, tx)
		if err != nil {
			return err
		}
		if gone {
			if err := s.publish(ctx, tx, sc, KindUpdated, sc.UserID, scope.Household, map[string]string{"what": "allowance_share"}, "user"); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, sc, KindUpdated, sc.UserID, scope.Private, map[string]string{"what": "allowance"}, "user")
	})
	if err != nil {
		return err
	}
	return s.closeAlerts(ctx, sc, sourceAllowance, sc.UserID, p)
}

// refreshShare writes the caller's shared allowance total for the current period (or removes it).
func (s *Service) refreshShare(ctx context.Context, sc scope.Scope) error {
	o, err := s.Overview(ctx, sc, nil)
	if err != nil {
		return err
	}
	_, err = s.writeShare(ctx, sc, o)
	return err
}

// writeShare stores the caller's total while they share it and removes it otherwise.
func (s *Service) writeShare(ctx context.Context, sc scope.Scope, o Overview) (bool, error) {
	var changed bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if o.Allowance == nil || !o.Allowance.ShareTotal {
			changed, err = deleteShare(ctx, tx)
		} else {
			changed, err = upsertShare(ctx, tx, sc, AllowanceShare{PeriodStart: o.Period.Start, PeriodEnd: o.Period.End,
				Amount: o.Allowance.Amount, Spent: o.Allowance.Spent})
		}
		if err != nil || !changed {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, sc.UserID, scope.Household, map[string]string{"what": "allowance_share"}, "system")
	})
	return changed, err
}

// RequestCheck queues the caller's check now.
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}
