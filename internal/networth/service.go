package networth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	identityport "github.com/siriusfreak/lifeholder/internal/identity/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in a member's scope.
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

// ClaimSource lists the open receivables the caller sees (the Kaution, money lent): the
// receivables module's port, adapted in server; nil until that module is wired.
type ClaimSource interface {
	Claims(ctx context.Context, s scope.Scope) ([]Claim, error)
}

// Tasks creates and closes the savings-term to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Sources are the read ports, all called in the caller's scope.
type Sources struct {
	Finance  finport.ForecastReader
	Bookings finport.Bookings
	// Health marks accounts whose feed is stale or drifting (optional).
	Health finport.FeedHealth
	// Undisclosed are the sums of shared accounts' bookings their owner hid from the viewer
	// (optional): the viewer's balance history of such an account still agrees with the bank.
	Undisclosed finport.Undisclosed
	// Valuations are the broker accounts' values (optional).
	Valuations investport.ValuationReader
	// Receivables are open claims (optional).
	Receivables  ClaimSource
	HistoryStart identityport.HistoryStart
}

// Event kinds and subjects.
const (
	KindUpdated   = "networth.updated"
	SubjectMember = "networth_member"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectMember,
		Description: "a member's net worth items, shares or snapshots changed (visibility of what changed; no payload)"}}
}

// Errors.
var (
	ErrNotFound = errors.New("networth: not found")
	ErrInvalid  = errors.New("networth: invalid input")
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	src       Sources
	tasks     Tasks
	jobs      JobClient
	publisher events.Publisher
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
	// fx converts non-EUR accounts (§9.53; nil: they stay out, Excluded).
	fx fxport.Reader
}

func (s *Service) today() time.Time { return day(s.clock.Now().In(s.loc)) }

func (s *Service) historyStart(ctx context.Context, sc scope.Scope) (time.Time, error) {
	if s.src.HistoryStart == nil {
		return identityport.DefaultHistoryStart, nil
	}
	return s.src.HistoryStart.HistoryStart(ctx, sc)
}

// stored is what the module keeps itself, read in one transaction.
type stored struct {
	members     []Member
	shares      map[ItemKey][]Share
	optIn       map[ItemKey]bool
	assets      []Asset
	liabilities []Liability
	terms       []SavingsTerm
	locale      string
}

func (s *Service) readStored(ctx context.Context, sc scope.Scope) (stored, error) {
	var st stored
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st.members, err = listMembers(ctx, tx, sc.UserID); err != nil {
			return err
		}
		if st.shares, err = listShares(ctx, tx); err != nil {
			return err
		}
		if st.optIn, err = listOptIn(ctx, tx); err != nil {
			return err
		}
		if st.assets, err = listAssets(ctx, tx); err != nil {
			return err
		}
		if st.liabilities, err = listLiabilities(ctx, tx); err != nil {
			return err
		}
		if st.terms, err = listTerms(ctx, tx); err != nil {
			return err
		}
		st.locale, err = userLocale(ctx, tx)
		return err
	})
	return st, err
}

// inputs reads everything for the given days in the caller's scope.
func (s *Service) inputs(ctx context.Context, sc scope.Scope, st stored, days []time.Time, since time.Time) (Inputs, error) {
	in := Inputs{Viewer: sc.UserID, Members: st.members, Days: days, Since: since, Assets: st.assets, Liabilities: st.liabilities,
		Shares: st.shares, OptIn: st.optIn, Unreliable: map[uuid.UUID]bool{}}
	var err error
	if in.Accounts, err = s.src.Finance.AccountBalances(ctx, sc); err != nil {
		return in, err
	}
	if len(days) > 0 {
		ccys := make([]string, 0, len(in.Accounts))
		for _, a := range in.Accounts {
			ccys = append(ccys, a.Currency)
		}
		if in.FX, err = fxport.Load(ctx, s.fx, sc, ccys, days[0], days[len(days)-1]); err != nil {
			return in, err
		}
	}
	// Every booking from the history start on: walking a balance back needs all of them.
	if in.Bookings, err = s.src.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: since}); err != nil {
		return in, err
	}
	if s.src.Undisclosed != nil {
		if in.Undisclosed, err = s.src.Undisclosed.UndisclosedDays(ctx, sc, since); err != nil {
			return in, err
		}
	}
	if s.src.Health != nil {
		hs, err := s.src.Health.AccountHealth(ctx, sc)
		if err != nil {
			return in, err
		}
		for _, h := range hs {
			in.Unreliable[h.AccountID] = !h.Reliable
		}
	}
	if s.src.Valuations != nil && len(days) > 0 {
		if in.Valuations, err = s.src.Valuations.Valuations(ctx, sc, days); err != nil {
			return in, err
		}
	}
	if s.src.Receivables != nil {
		if in.Claims, err = s.src.Receivables.Claims(ctx, sc); err != nil {
			return in, err
		}
	}
	return in, nil
}

// ---- overview ----

// ItemView is an item as the page lists it, valued today.
type ItemView struct {
	Item
	Value decimal.Decimal
	Class Class
	Held  bool
	Mine  bool
	// MyPct / MyValue: the viewer's part (100 % of their own private items).
	MyPct   decimal.Decimal
	MyValue decimal.Decimal
	// Liabilities: paid instalments and how many are overdue against the schedule.
	Paid   int
	Behind int
	// Term: the savings term of a bank account, if any.
	Term *SavingsTerm
	// Native and Rate: a non-EUR account's balance in its currency and the ECB fixing Value was
	// converted with (Item.Currency names the currency).
	Native *decimal.Decimal
	Rate   *fxport.Quote
}

// Exposure is the part of the view's assets held in one currency (by the viewer's share in
// «mine», at 100 % in the household view). Broker accounts and manual assets count as EUR: invest
// values them in euros.
type Exposure struct {
	Currency string
	Value    decimal.Decimal
	Pct      decimal.Decimal
}

// exposure groups the held, positive asset values of the listed items by currency, largest first.
func exposure(items []ItemView, view View) []Exposure {
	by := map[string]decimal.Decimal{}
	total := decimal.Zero
	for _, iv := range items {
		v := iv.Value
		if view == ViewMine {
			v = iv.MyValue
		}
		if !iv.Held || iv.Covered || iv.Class == ClassLiabilities || !v.IsPositive() {
			continue
		}
		c := "EUR"
		if iv.Currency != "" {
			c = iv.Currency
		}
		by[c] = by[c].Add(v)
		total = total.Add(v)
	}
	out := make([]Exposure, 0, len(by))
	for c, v := range by {
		out = append(out, Exposure{Currency: c, Value: v, Pct: v.Mul(hundred).Div(total).Round(1)})
	}
	slices.SortFunc(out, func(a, b Exposure) int {
		return cmp.Or(b.Value.Cmp(a.Value), fxport.Compare(a.Currency, b.Currency))
	})
	return out
}

// MemberNet is one member's part of the household view.
type MemberNet struct {
	Member
	Shared decimal.Decimal
	OptIn  decimal.Decimal
	Net    decimal.Decimal
	// OptInKnown: for the spouse, whether their snapshot reported an opt-in total.
	OptInKnown bool
}

// HistoryPoint is one month of the chart.
type HistoryPoint struct {
	Month       time.Time
	AsOf        time.Time
	Assets      decimal.Decimal
	Liabilities decimal.Decimal
	Net         decimal.Decimal
	Estimated   bool
}

// TermView is a savings term with what it earns.
type TermView struct {
	SavingsTerm
	AccountName string
	Balance     decimal.Decimal
	// YearlyInterest is balance × rate; PromoDrop what a year at the follow rate costs.
	YearlyInterest decimal.Decimal
	PromoDrop      *decimal.Decimal
	PromoTaskDue   *time.Time
	MatureTaskDue  *time.Time
	Mine           bool
}

// Overview is everything the page shows for one view.
type Overview struct {
	View   View
	AsOf   time.Time
	Totals Totals
	// Household lists the members (for editing shares); Members is the household view's split.
	Household []Member
	Members   []MemberNet
	// OptIn: household view — the viewer's opted-in private items and the spouse's opted-in total.
	OptIn        Totals
	PartnerOptIn decimal.Decimal
	Items        []ItemView
	History      []HistoryPoint
	Terms        []TermView
	Suggestions  []Suggestion
	// Exposure: the assets by currency (§9.53); one EUR row when nothing is foreign.
	Exposure []Exposure
	Excluded int
	// ExcludedNames name the accounts left out.
	ExcludedNames []string
	Estimated     bool
	// Pending: no snapshot yet (the job is queued); the chart has today only.
	Pending bool
}

// Overview computes the view live for today and reads the chart from the snapshots.
func (s *Service) Overview(ctx context.Context, sc scope.Scope, view View) (Overview, error) {
	if view != ViewMine && view != ViewHousehold {
		return Overview{}, fmt.Errorf("%w: view", ErrInvalid)
	}
	today := s.today()
	start, err := s.historyStart(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	st, err := s.readStored(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	in, err := s.inputs(ctx, sc, st, []time.Time{today}, day(start))
	if err != nil {
		return Overview{}, err
	}
	res := Evaluate(in)
	p := res.Points[0]
	o := Overview{View: view, AsOf: today, Household: st.members, Excluded: res.Excluded, ExcludedNames: res.ExcludedNames,
		Estimated: p.Estimated}
	if view == ViewHousehold {
		o.Estimated = p.HouseholdEstimated
	}

	// A term follows its account's visibility now (the stored flag may predate a re-share): a term
	// of an account the caller no longer sees is not shown at all.
	st.terms = currentTerms(st.terms, in.Accounts)
	termByAccount := map[uuid.UUID]*SavingsTerm{}
	for i := range st.terms {
		termByAccount[st.terms[i].AccountID] = &st.terms[i]
	}
	for _, it := range res.Items {
		mine := it.OwnerID == sc.UserID
		if view == ViewHousehold && !it.Shared && !(mine && it.IncludeHousehold) {
			continue
		}
		iv := ItemView{Item: it, Value: it.Values[0], Class: it.Classes[0], Held: it.Present[0], Mine: mine,
			MyPct: hundred, MyValue: it.Values[0]}
		if it.Shared {
			iv.MyPct = decimal.Zero
			for _, sh := range it.Shares {
				if sh.UserID == sc.UserID {
					iv.MyPct = sh.Pct
				}
			}
			iv.MyValue = Split(it.Values[0], it.Shares)[sc.UserID]
		}
		if !iv.Held || it.Covered {
			iv.MyValue = decimal.Zero
		}
		if it.Plan != nil {
			iv.Paid = it.Plan.paidBy(today, it.Payments)
			due := 0
			for _, r := range it.Plan.Rows {
				if !r.Due.After(today.AddDate(0, 0, -5)) {
					due++
				}
			}
			iv.Behind = max(due-iv.Paid, 0)
		}
		if it.Key.Kind == ItemBank {
			iv.Term = termByAccount[it.Key.ID]
		}
		if it.Currency != "" && len(it.Native) > 0 {
			native, q := it.Native[0], it.Rates[0]
			iv.Native, iv.Rate = &native, &q
		}
		o.Items = append(o.Items, iv)
	}
	o.Exposure = exposure(o.Items, view)

	partnerOptIn, partnerKnown, snaps, err := s.readSnapshots(ctx, sc, view, today)
	if err != nil {
		return Overview{}, err
	}
	if view == ViewMine {
		o.Totals = p.Mine
	} else {
		o.OptIn = p.OptIn
		o.PartnerOptIn = partnerOptIn
		o.Totals = p.Shared.Plus(p.OptIn)
		o.Totals.Assets = o.Totals.Assets.Add(decimal.Max(partnerOptIn, decimal.Zero))
		o.Totals.Liabilities = o.Totals.Liabilities.Add(decimal.Max(partnerOptIn.Neg(), decimal.Zero))
		for _, m := range st.members {
			mn := MemberNet{Member: m, Shared: p.MemberShared[m.ID]}
			if m.ID == sc.UserID {
				mn.OptIn, mn.OptInKnown = p.OptIn.Net(), true
			} else {
				mn.OptIn, mn.OptInKnown = partnerOptIn, partnerKnown[m.ID]
			}
			mn.Net = mn.Shared.Add(mn.OptIn)
			o.Members = append(o.Members, mn)
		}
	}
	o.History = snaps
	thisMonth := monthStart(today)
	o.History = slices.DeleteFunc(o.History, func(h HistoryPoint) bool { return !h.Month.Before(thisMonth) })
	o.Pending = len(o.History) == 0 && monthStart(day(start)).Before(thisMonth)
	o.History = append(o.History, HistoryPoint{Month: thisMonth, AsOf: today, Assets: o.Totals.AssetsTotal(),
		Liabilities: o.Totals.Liabilities, Net: o.Totals.Net(), Estimated: o.Estimated})

	for _, t := range st.terms {
		tv := TermView{SavingsTerm: t, Mine: t.OwnerID == sc.UserID}
		for _, it := range res.Items {
			if it.Key == (ItemKey{ItemBank, t.AccountID}) {
				tv.AccountName, tv.Balance = it.Name, it.Values[0]
			}
		}
		if view == ViewHousehold && !t.Shared {
			continue
		}
		tv.YearlyInterest = tv.Balance.Mul(t.Rate).Div(hundred).Round(2)
		if t.PromoUntil != nil && t.FollowRate != nil {
			d := tv.Balance.Mul(t.Rate.Sub(*t.FollowRate)).Div(hundred).Round(2)
			tv.PromoDrop = &d
		}
		for _, nt := range termTasks(t, tv.AccountName, st.locale, today) {
			due := *nt.Due
			if strings.HasPrefix(nt.DedupeKey, "networth.promo:") {
				tv.PromoTaskDue = &due
			} else {
				tv.MatureTaskDue = &due
			}
		}
		o.Terms = append(o.Terms, tv)
	}
	if view == ViewMine {
		o.Suggestions = SuggestPlans(in.Bookings, st.liabilities, in.Accounts, today)
	}
	if o.Pending {
		if err := s.RequestRebuild(ctx, sc, false); err != nil {
			s.logger.WarnContext(ctx, "networth: queue snapshot", "err", err)
		}
	}
	return o, nil
}

// currentTerms keeps the terms of accounts the caller sees, each with its account's visibility.
func currentTerms(ts []SavingsTerm, accounts []finport.AccountBalance) []SavingsTerm {
	out := make([]SavingsTerm, 0, len(ts))
	for _, t := range ts {
		i := slices.IndexFunc(accounts, func(a finport.AccountBalance) bool { return a.ID == t.AccountID })
		if i < 0 || accounts[i].OwnerID != t.OwnerID {
			continue
		}
		t.Shared = accounts[i].Shared
		out = append(out, t)
	}
	return out
}

// readSnapshots returns the chart of a view (stored months), plus for the household view the
// spouse's opted-in total of the running month (their latest household row).
func (s *Service) readSnapshots(ctx context.Context, sc scope.Scope, view View, today time.Time) (
	decimal.Decimal, map[uuid.UUID]bool, []HistoryPoint, error) {
	stored := viewPersonal
	if view == ViewHousehold {
		stored = viewHousehold
	}
	var rows []Snapshot
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		rows, err = listSnapshots(ctx, tx, stored)
		return err
	}); err != nil {
		return decimal.Zero, nil, nil, err
	}
	known := map[uuid.UUID]bool{}
	partner := decimal.Zero
	if view == ViewMine {
		out := make([]HistoryPoint, 0, len(rows))
		for _, r := range rows {
			out = append(out, HistoryPoint{Month: r.Month, AsOf: r.AsOf, Assets: r.Totals.AssetsTotal(), Liabilities: r.Totals.Liabilities,
				Net: r.Totals.Net(), Estimated: r.Estimated})
		}
		return partner, known, out, nil
	}
	// Household: per month the freshest row's shared part plus every member's opt-in.
	type acc struct {
		shared   Snapshot
		optIn    Totals
		est      bool
		hasShare bool
	}
	byMonth := map[time.Time]*acc{}
	var months []time.Time
	latest := map[uuid.UUID]Snapshot{}
	for _, r := range rows {
		a, ok := byMonth[r.Month]
		if !ok {
			a = &acc{}
			byMonth[r.Month] = a
			months = append(months, r.Month)
		}
		if !a.hasShare || r.ComputedAt.After(a.shared.ComputedAt) {
			a.shared, a.hasShare = r, true
		}
		a.optIn = a.optIn.Plus(r.OptIn)
		a.est = a.est || r.Estimated
		if r.OwnerID != sc.UserID {
			if l, ok := latest[r.OwnerID]; !ok || r.Month.After(l.Month) {
				latest[r.OwnerID] = r
			}
		}
	}
	for id, r := range latest {
		partner = partner.Add(r.OptIn.Net())
		known[id] = true
	}
	slices.SortFunc(months, func(a, b time.Time) int { return a.Compare(b) })
	out := make([]HistoryPoint, 0, len(months))
	for _, m := range months {
		a := byMonth[m]
		t := a.shared.Totals.Plus(a.optIn)
		out = append(out, HistoryPoint{Month: m, AsOf: a.shared.AsOf, Assets: t.AssetsTotal(), Liabilities: t.Liabilities, Net: t.Net(),
			Estimated: a.est})
	}
	return partner, known, out, nil
}

// ---- snapshots ----

// SnapshotRun is what one run stored.
type SnapshotRun struct {
	Months int
	Tasks  int
}

// Snapshot stores the caller's monthly rows: every month without one and the last two months
// (bookings arrive late), or every month since the history start when full (a setting changed).
// It also makes sure the to-dos of the caller's savings terms exist.
func (s *Service) Snapshot(ctx context.Context, sc scope.Scope, full bool) (SnapshotRun, error) {
	var run SnapshotRun
	today := s.today()
	start, err := s.historyStart(ctx, sc)
	if err != nil {
		return run, err
	}
	st, err := s.readStored(ctx, sc)
	if err != nil {
		return run, err
	}
	all := MonthDays(start, today)
	days := all
	if !full {
		var have map[time.Time]bool
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			have, err = snapshotMonths(ctx, tx)
			return err
		}); err != nil {
			return run, err
		}
		recent := monthStart(addMonths(monthStart(today), -1))
		days = slices.DeleteFunc(slices.Clone(all), func(d time.Time) bool {
			return have[monthStart(d)] && monthStart(d).Before(recent)
		})
	}
	if len(days) > 0 {
		in, err := s.inputs(ctx, sc, st, days, day(start))
		if err != nil {
			return run, err
		}
		res := Evaluate(in)
		now := s.clock.Now()
		err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			// Rows are only written when their values change, so a run caused by a private change
			// (a sync, a new private account) leaves the household rows — and their timestamps, which
			// the other member reads — untouched.
			pruned, err := pruneSnapshots(ctx, tx, start)
			if err != nil {
				return err
			}
			personal, household := pruned, pruned
			for _, p := range res.Points {
				ch, err := upsertSnapshot(ctx, tx, sc, Snapshot{View: viewPersonal, Month: p.Day, AsOf: p.Day, Totals: p.Mine,
					Estimated: p.Estimated}, now)
				if err != nil {
					return err
				}
				personal = personal || ch
				if ch, err = upsertSnapshot(ctx, tx, sc, Snapshot{View: viewHousehold, Month: p.Day, AsOf: p.Day, Totals: p.Shared,
					OptIn: p.OptIn, Estimated: p.HouseholdEstimated}, now); err != nil {
					return err
				}
				household = household || ch
			}
			run.Months = len(res.Points)
			switch {
			case household:
				return s.publish(ctx, tx, sc, scope.Household, "system")
			case personal:
				return s.publish(ctx, tx, sc, scope.Private, "system")
			}
			return nil
		})
		if err != nil {
			return run, err
		}
	}
	n, err := s.ensureTermTasks(ctx, sc, st, today)
	run.Tasks = n
	return run, err
}

// ensureTermTasks creates the to-dos of the caller's own savings terms (idempotent by key). A term
// whose account changed visibility follows it: the stored row is updated and the to-dos of the old
// visibility are closed (a joint account made private no longer shows its term or to-do to the
// spouse); the to-dos of a term whose account is gone are closed.
func (s *Service) ensureTermTasks(ctx context.Context, sc scope.Scope, st stored, today time.Time) (int, error) {
	var own []SavingsTerm
	for _, t := range st.terms {
		if t.OwnerID == sc.UserID {
			own = append(own, t)
		}
	}
	if len(own) == 0 {
		return 0, nil
	}
	accounts, err := s.src.Finance.AccountBalances(ctx, sc)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, t := range own {
		i := slices.IndexFunc(accounts, func(a finport.AccountBalance) bool { return a.ID == t.AccountID && a.OwnerID == sc.UserID })
		var stale []tasksport.NewTask
		switch {
		case i < 0:
			stale = termTasks(t, "", st.locale, today)
		case accounts[i].Shared != t.Shared:
			stale = termTasks(t, "", st.locale, today)
			t.Shared = accounts[i].Shared
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				if err := setTermVisibility(ctx, tx, t.ID, t.Shared); err != nil {
					return err
				}
				return s.changed(ctx, tx, sc, true)
			}); err != nil {
				return n, err
			}
		}
		if s.tasks != nil {
			for _, nt := range stale {
				if _, err := s.tasks.CloseTask(ctx, sc, nt.DedupeKey); err != nil {
					return n, err
				}
			}
		}
		if i < 0 || s.tasks == nil {
			continue
		}
		name := accountName(accounts, t.AccountID)
		for _, nt := range termTasks(t, name, st.locale, today) {
			_, created, err := s.tasks.CreateTask(ctx, sc, nt)
			if err != nil {
				return n, err
			}
			if created {
				n++
			}
		}
	}
	return n, nil
}

func accountName(accounts []finport.AccountBalance, id uuid.UUID) string {
	for _, a := range accounts {
		if a.ID == id {
			return cmp.Or(a.Name, a.BankName)
		}
	}
	return ""
}

// ---- changes ----

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, vis scope.Visibility, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectMember, SubjectID: sc.UserID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: origin})
}

// changed publishes networth.updated and queues a full rebuild: for every member after a change to
// a household item, for the caller alone after a private one.
func (s *Service) changed(ctx context.Context, tx pgx.Tx, sc scope.Scope, shared bool) error {
	vis := scope.Private
	if shared {
		vis = scope.Household
	}
	if err := s.publish(ctx, tx, sc, vis, "user"); err != nil {
		return err
	}
	targets := []scope.Scope{sc}
	if shared {
		ms, err := listMembers(ctx, tx, sc.UserID)
		if err != nil {
			return err
		}
		targets = targets[:0]
		for _, m := range ms {
			targets = append(targets, scope.Scope{UserID: m.ID, HouseholdID: sc.HouseholdID})
		}
	}
	for _, t := range targets {
		if err := queueSnapshot(ctx, s.jobs, tx, t, true, nil); err != nil {
			return err
		}
	}
	return nil
}

// RequestRebuild queues the caller's snapshot run («Пересчитать»: full).
func (s *Service) RequestRebuild(ctx context.Context, sc scope.Scope, full bool) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueSnapshot(ctx, s.jobs, tx, sc, full, nil) })
}

// SetShares saves the split of a household item; nil goes back to the equal split.
func (s *Service) SetShares(ctx context.Context, sc scope.Scope, key ItemKey, shares []Share) error {
	if !key.Kind.shareable() {
		return fmt.Errorf("%w: kind", ErrInvalid)
	}
	shared, _, err := s.itemVisibility(ctx, sc, key)
	if err != nil {
		return err
	}
	if !shared {
		return fmt.Errorf("%w: only a household item has shares", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if shares == nil {
			if err := deleteShares(ctx, tx, key); err != nil {
				return err
			}
			return s.changed(ctx, tx, sc, true)
		}
		ms, err := listMembers(ctx, tx, sc.UserID)
		if err != nil {
			return err
		}
		if err := validateShares(shares, ms); err != nil {
			return err
		}
		if err := saveShares(ctx, tx, sc, key, shares); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, true)
	})
}

func validateShares(shares []Share, members []Member) error {
	if !sameMembers(shares, members) {
		return fmt.Errorf("%w: one share per household member", ErrInvalid)
	}
	sum := decimal.Zero
	for _, sh := range shares {
		if sh.Pct.IsNegative() || sh.Pct.GreaterThan(hundred) || !sh.Pct.Equal(sh.Pct.Round(2)) {
			return fmt.Errorf("%w: share %s", ErrInvalid, sh.Pct)
		}
		sum = sum.Add(sh.Pct)
	}
	if !sum.Equal(hundred) {
		return fmt.Errorf("%w: shares add up to %s, not 100", ErrInvalid, sum)
	}
	return nil
}

// itemVisibility finds an item the caller sees: whether it is shared and who owns it.
func (s *Service) itemVisibility(ctx context.Context, sc scope.Scope, key ItemKey) (shared bool, owner uuid.UUID, err error) {
	switch key.Kind {
	case ItemBank:
		accs, err := s.src.Finance.AccountBalances(ctx, sc)
		if err != nil {
			return false, uuid.Nil, err
		}
		for _, a := range accs {
			if a.ID == key.ID {
				return a.Shared, a.OwnerID, nil
			}
		}
	case ItemBroker:
		if s.src.Valuations == nil {
			return false, uuid.Nil, ErrNotFound
		}
		vs, err := s.src.Valuations.Valuations(ctx, sc, []time.Time{s.today()})
		if err != nil {
			return false, uuid.Nil, err
		}
		for _, v := range vs {
			if v.AccountID == key.ID {
				return v.Visibility == scope.Household, v.OwnerID, nil
			}
		}
	case ItemAsset, ItemLiability:
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			if key.Kind == ItemAsset {
				a, err := getAsset(ctx, tx, key.ID)
				shared, owner = a.Shared, a.OwnerID
				return err
			}
			l, err := getLiability(ctx, tx, key.ID)
			shared, owner = l.Shared, l.OwnerID
			return err
		})
		return shared, owner, err
	}
	return false, uuid.Nil, ErrNotFound
}

// SetOptIn lets the owner count one of their private bank or broker accounts in the household
// view (default off).
func (s *Service) SetOptIn(ctx context.Context, sc scope.Scope, key ItemKey, include bool) error {
	if key.Kind != ItemBank && key.Kind != ItemBroker {
		return fmt.Errorf("%w: kind", ErrInvalid)
	}
	shared, owner, err := s.itemVisibility(ctx, sc, key)
	if err != nil {
		return err
	}
	if owner != sc.UserID {
		return ErrNotFound
	}
	if shared {
		return fmt.Errorf("%w: a household account always counts", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := saveOptIn(ctx, tx, sc, key, include); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, false)
	})
}

// ---- assets ----

func validateAsset(a Asset) error {
	switch {
	case !a.Kind.valid():
		return fmt.Errorf("%w: kind", ErrInvalid)
	case strings.TrimSpace(a.Name) == "" || len(a.Name) > 120:
		return fmt.Errorf("%w: name", ErrInvalid)
	case a.Value.IsNegative() || a.ResidualValue.IsNegative():
		return fmt.Errorf("%w: value", ErrInvalid)
	case a.Linear && (a.PurchasePrice == nil || a.AcquiredOn == nil || a.DepreciationYrs < 1 || a.DepreciationYrs > 50):
		return fmt.Errorf("%w: a linear depreciation needs the purchase price, day and years", ErrInvalid)
	case a.DisposedOn != nil && a.AcquiredOn != nil && a.DisposedOn.Before(*a.AcquiredOn):
		return fmt.Errorf("%w: disposed before acquired", ErrInvalid)
	case len(a.Note) > 500:
		return fmt.Errorf("%w: note", ErrInvalid)
	}
	return nil
}

// CreateAsset adds a manual asset.
func (s *Service) CreateAsset(ctx context.Context, sc scope.Scope, a Asset) (Asset, error) {
	a.Name = strings.TrimSpace(a.Name)
	if err := validateAsset(a); err != nil {
		return Asset{}, err
	}
	var out Asset
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, err := insertAsset(ctx, tx, sc, a)
		if err != nil {
			return err
		}
		if out, err = getAsset(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, a.Shared)
	})
	return out, err
}

// UpdateAsset changes an asset (the owner, or either member for a household one; only the owner
// changes its visibility).
func (s *Service) UpdateAsset(ctx context.Context, sc scope.Scope, id uuid.UUID, a Asset) (Asset, error) {
	a.Name = strings.TrimSpace(a.Name)
	if err := validateAsset(a); err != nil {
		return Asset{}, err
	}
	var out Asset
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getAsset(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.OwnerID != sc.UserID {
			a.Shared, a.IncludeHousehold = cur.Shared, cur.IncludeHousehold
		}
		if err := updateAsset(ctx, tx, id, a); err != nil {
			return err
		}
		if out, err = getAsset(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, a.Shared || cur.Shared)
	})
	return out, err
}

// DeleteAsset removes the caller's own asset.
func (s *Service) DeleteAsset(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getAsset(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := deleteRow(ctx, tx, "networth_assets", id); err != nil {
			return err
		}
		if cur.Shared {
			if err := deleteShares(ctx, tx, ItemKey{ItemAsset, id}); err != nil {
				return err
			}
		}
		return s.changed(ctx, tx, sc, cur.Shared)
	})
}

// ---- liabilities ----

func validateLiability(l Liability) error {
	switch {
	case !l.Kind.valid():
		return fmt.Errorf("%w: kind", ErrInvalid)
	case strings.TrimSpace(l.Name) == "" || len(l.Name) > 120 || len(l.Creditor) > 120 || len(l.MatchText) > 120:
		return fmt.Errorf("%w: name", ErrInvalid)
	case !l.Principal.IsPositive():
		return fmt.Errorf("%w: principal", ErrInvalid)
	case l.Installments < 1 || l.Installments > 600:
		return fmt.Errorf("%w: installments", ErrInvalid)
	case l.AnnualRate == nil && l.InstallmentAmount == nil:
		return fmt.Errorf("%w: a rate or an instalment amount is needed", ErrInvalid)
	case l.AnnualRate != nil && (l.AnnualRate.IsNegative() || l.AnnualRate.GreaterThan(hundred)):
		return fmt.Errorf("%w: rate", ErrInvalid)
	case l.InstallmentAmount != nil && !l.InstallmentAmount.IsPositive():
		return fmt.Errorf("%w: instalment", ErrInvalid)
	case l.FirstDue.IsZero():
		return fmt.Errorf("%w: first due", ErrInvalid)
	case len(l.Note) > 500:
		return fmt.Errorf("%w: note", ErrInvalid)
	}
	return nil
}

// checkCoveringAccount: the account carrying the debt must count wherever the debt does — a
// household account for a household debt (a member's private account is not in the household
// view, so the debt would be counted nowhere), the owner's own or a household account for a
// private one.
func (s *Service) checkCoveringAccount(ctx context.Context, sc scope.Scope, owner uuid.UUID, l Liability) error {
	if l.AccountID == nil {
		return nil
	}
	accs, err := s.src.Finance.AccountBalances(ctx, sc)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(accs, func(a finport.AccountBalance) bool {
		return a.ID == *l.AccountID && (a.Shared || (!l.Shared && a.OwnerID == owner))
	}) {
		return fmt.Errorf("%w: account", ErrInvalid)
	}
	return nil
}

func normLiability(l Liability) Liability {
	l.Name, l.Creditor, l.MatchText = strings.TrimSpace(l.Name), strings.TrimSpace(l.Creditor), strings.TrimSpace(l.MatchText)
	l.FirstDue = day(l.FirstDue)
	return l
}

// CreateLiability adds a liability.
func (s *Service) CreateLiability(ctx context.Context, sc scope.Scope, l Liability) (Liability, error) {
	l = normLiability(l)
	if err := validateLiability(l); err != nil {
		return Liability{}, err
	}
	if err := s.checkCoveringAccount(ctx, sc, sc.UserID, l); err != nil {
		return Liability{}, err
	}
	var out Liability
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, err := insertLiability(ctx, tx, sc, l)
		if err != nil {
			return err
		}
		if out, err = getLiability(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, l.Shared)
	})
	return out, err
}

// UpdateLiability changes a liability.
func (s *Service) UpdateLiability(ctx context.Context, sc scope.Scope, id uuid.UUID, l Liability) (Liability, error) {
	l = normLiability(l)
	if err := validateLiability(l); err != nil {
		return Liability{}, err
	}
	var cur Liability
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		cur, err = getLiability(ctx, tx, id)
		return err
	}); err != nil {
		return Liability{}, err
	}
	if cur.OwnerID != sc.UserID {
		l.Shared, l.IncludeHousehold = cur.Shared, cur.IncludeHousehold
	}
	if err := s.checkCoveringAccount(ctx, sc, cur.OwnerID, l); err != nil {
		return Liability{}, err
	}
	var out Liability
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getLiability(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.OwnerID != sc.UserID {
			l.Shared, l.IncludeHousehold = cur.Shared, cur.IncludeHousehold
		}
		if err := updateLiability(ctx, tx, id, l); err != nil {
			return err
		}
		if out, err = getLiability(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, l.Shared || cur.Shared)
	})
	return out, err
}

// DeleteLiability removes the caller's own liability.
func (s *Service) DeleteLiability(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getLiability(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := deleteRow(ctx, tx, "networth_liabilities", id); err != nil {
			return err
		}
		if cur.Shared {
			if err := deleteShares(ctx, tx, ItemKey{ItemLiability, id}); err != nil {
				return err
			}
		}
		return s.changed(ctx, tx, sc, cur.Shared)
	})
}

// LiabilityDetail is a liability with its schedule and matched payments.
type LiabilityDetail struct {
	Liability Liability
	Plan      Plan
	Payments  Payments
}

// Schedule returns a liability's full schedule, the rows marked with their matched payments.
func (s *Service) Schedule(ctx context.Context, sc scope.Scope, id uuid.UUID) (LiabilityDetail, error) {
	var ls []Liability
	var found *Liability
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ls, err = listLiabilities(ctx, tx)
		return err
	}); err != nil {
		return LiabilityDetail{}, err
	}
	for i := range ls {
		if ls[i].ID == id {
			found = &ls[i]
		}
	}
	if found == nil {
		return LiabilityDetail{}, ErrNotFound
	}
	start, err := s.historyStart(ctx, sc)
	if err != nil {
		return LiabilityDetail{}, err
	}
	bookings, err := s.src.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: day(start)})
	if err != nil {
		return LiabilityDetail{}, err
	}
	plans := map[uuid.UUID]Plan{}
	for _, l := range ls {
		plans[l.ID] = BuildPlan(l)
	}
	pays := MatchPayments(ls, plans, bookings, day(start))[id]
	plan := plans[id]
	for i, p := range pays.Dates {
		if j := pays.Before + i; j < len(plan.Rows) {
			plan.Rows[j].PaidOn = &p
		}
	}
	return LiabilityDetail{Liability: *found, Plan: plan, Payments: pays}, nil
}

// ---- savings terms ----

// termLead is how many days before a promo end or a maturity the to-do is due.
const termLead = 21

// termTasks are the to-dos a term needs: 21 days before the promo rate ends and before the
// deposit matures (today when that is already past), for dates not yet passed.
func termTasks(t SavingsTerm, account, locale string, today time.Time) []tasksport.NewTask {
	var out []tasksport.NewTask
	ru := locale == "ru"
	label := cmp.Or(account, "Tagesgeld")
	mk := func(kind string, on time.Time, title, notes string) {
		if on.Before(today) {
			return
		}
		due := on.AddDate(0, 0, -termLead)
		if due.Before(today) {
			due = today
		}
		// The key names the visibility, so a term whose account is re-shared or made private gets a
		// new to-do with the right visibility (and the old one is closed by its own key).
		key := fmt.Sprintf("networth.%s:%s:%s", kind, t.AccountID, on.Format(time.DateOnly))
		if t.Shared {
			key += ":household"
		}
		out = append(out, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: "networth_savings_term", SourceID: t.ID,
			DedupeKey: key, Visibility: visibilityOf(t.Shared)})
	}
	if t.PromoUntil != nil {
		on := day(*t.PromoUntil)
		follow := "?"
		if t.FollowRate != nil {
			follow = t.FollowRate.StringFixed(2) + " %"
		}
		if ru {
			mk("promo", on, fmt.Sprintf("Aktionszins заканчивается %s: %s", on.Format("02.01.2006"), label),
				fmt.Sprintf("Ставка %s %% до %s, потом %s. Сравните предложения Tagesgeld и при необходимости переведите деньги.",
					t.Rate.StringFixed(2), on.Format("02.01.2006"), follow))
		} else {
			mk("promo", on, fmt.Sprintf("Promo rate ends %s: %s", on.Format("02.01.2006"), label),
				fmt.Sprintf("Rate %s %% until %s, then %s. Compare Tagesgeld offers and move the money if needed.",
					t.Rate.StringFixed(2), on.Format("02.01.2006"), follow))
		}
	}
	if t.MaturesOn != nil {
		on := day(*t.MaturesOn)
		if ru {
			mk("matures", on, fmt.Sprintf("Festgeld погашается %s: %s", on.Format("02.01.2006"), label),
				"Решите, куда пойдут деньги: продлить, новый Festgeld или Tagesgeld. Без указаний банк часто переводит на счёт с низкой ставкой.")
		} else {
			mk("matures", on, fmt.Sprintf("Festgeld matures %s: %s", on.Format("02.01.2006"), label),
				"Decide where the money goes: renew, a new Festgeld or Tagesgeld. Without instructions banks often move it to a low-rate account.")
		}
	}
	return out
}

func validateTerm(t SavingsTerm) error {
	bad := func(d *decimal.Decimal) bool { return d != nil && (d.IsNegative() || d.GreaterThan(hundred)) }
	switch {
	case t.Rate.IsNegative() || t.Rate.GreaterThan(hundred) || bad(t.FollowRate):
		return fmt.Errorf("%w: rate", ErrInvalid)
	case t.FollowRate != nil && t.PromoUntil == nil:
		return fmt.Errorf("%w: a follow rate needs the promo end", ErrInvalid)
	case len(t.Note) > 500:
		return fmt.Errorf("%w: note", ErrInvalid)
	}
	return nil
}

// SaveTerm sets the savings term of one of the caller's own accounts (its visibility follows the
// account) and opens its to-dos; the to-dos of a date that changed or went are closed.
func (s *Service) SaveTerm(ctx context.Context, sc scope.Scope, t SavingsTerm) (SavingsTerm, error) {
	if err := validateTerm(t); err != nil {
		return SavingsTerm{}, err
	}
	accs, err := s.src.Finance.AccountBalances(ctx, sc)
	if err != nil {
		return SavingsTerm{}, err
	}
	i := slices.IndexFunc(accs, func(a finport.AccountBalance) bool { return a.ID == t.AccountID })
	if i < 0 || accs[i].OwnerID != sc.UserID {
		return SavingsTerm{}, ErrNotFound
	}
	t.Shared, t.OwnerID = accs[i].Shared, sc.UserID
	t.PromoUntil, t.MaturesOn = civilPtr(t.PromoUntil), civilPtr(t.MaturesOn)
	var old SavingsTerm
	var had bool
	var locale string
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if old, had, err = getOwnTerm(ctx, tx, t.AccountID); err != nil {
			return err
		}
		if t.ID, err = upsertTerm(ctx, tx, sc, t); err != nil {
			return err
		}
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, t.Shared)
	})
	if err != nil {
		return SavingsTerm{}, err
	}
	if s.tasks == nil {
		return t, nil
	}
	today := s.today()
	name := accountName(accs, t.AccountID)
	want := map[string]bool{}
	for _, nt := range termTasks(t, name, locale, today) {
		want[nt.DedupeKey] = true
		if _, _, err := s.tasks.CreateTask(ctx, sc, nt); err != nil {
			return t, err
		}
	}
	if had {
		for _, nt := range termTasks(old, name, locale, today) {
			if !want[nt.DedupeKey] {
				if _, err := s.tasks.CloseTask(ctx, sc, nt.DedupeKey); err != nil {
					return t, err
				}
			}
		}
	}
	return t, nil
}

// DeleteTerm removes the caller's term of an account and closes its to-dos.
func (s *Service) DeleteTerm(ctx context.Context, sc scope.Scope, accountID uuid.UUID) error {
	var old SavingsTerm
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var had bool
		var err error
		if old, had, err = getOwnTerm(ctx, tx, accountID); err != nil {
			return err
		}
		if !had {
			return ErrNotFound
		}
		if err := deleteRow(ctx, tx, "networth_savings_terms", old.ID); err != nil {
			return err
		}
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, old.Shared)
	})
	if err != nil || s.tasks == nil {
		return err
	}
	for _, nt := range termTasks(old, "", locale, s.today()) {
		if _, err := s.tasks.CloseTask(ctx, sc, nt.DedupeKey); err != nil {
			return err
		}
	}
	return nil
}

// UseFX hands the net worth the ECB rates (fx/port, §9.53): non-EUR accounts count at the rate of
// each day instead of being left out. Called once while wiring, before serving.
func (s *Service) UseFX(r fxport.Reader) { s.fx = r }
