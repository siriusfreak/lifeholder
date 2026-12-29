package rent

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// bookingT is finance's booking as the run reads it.
type bookingT = finport.Booking

// CheckResult counts what one member's run did.
type CheckResult struct {
	ProposedLeases int
	ProposedSteps  int
	Statements     int
	Tasks          int
}

// Check is one member's run, in their scope: tenancies proposed from the contracts register and from
// rent series in the bank data, the landlord's IBAN filled in, steps of the paid rent proposed,
// the caller's own statement documents read into cost lines, and the to-dos of the rows the caller
// owns (only the owner's run makes or closes a row's to-do: the tasks port dedupes per owner).
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	bs, err := s.visibleBookings(ctx, sc)
	if err != nil {
		return res, err
	}
	var contracts []RentContract
	if s.contracts != nil {
		if contracts, err = s.contracts.RentContracts(ctx, sc); err != nil {
			return res, err
		}
	}
	var sources []SourceStatement
	if s.statements != nil {
		if sources, err = s.statements.OwnStatements(ctx, sc); err != nil {
			return res, err
		}
	}
	today := s.today()
	law := s.law(ctx, sc)
	city := s.defaultCity(ctx, sc, law)
	var ls []Lease
	var sts []Statement
	var locale string
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// Both spouses' runs propose household rows from the same shared contracts and bookings: one
		// run per household at a time, so the second (READ COMMITTED) sees the first's rows and skips.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('rent.check:' || $1::text, 0))`,
			sc.HouseholdID); err != nil {
			return err
		}
		var err error
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		if ls, err = listLeases(ctx, tx); err != nil {
			return err
		}
		changed := map[uuid.UUID]scope.Visibility{}
		if err := s.proposeLeases(ctx, tx, sc, &ls, contracts, bs, today, city, changed, &res); err != nil {
			return err
		}
		if ls, err = listLeases(ctx, tx); err != nil {
			return err
		}
		if err := s.proposeSteps(ctx, tx, sc, ls, bs, changed, &res); err != nil {
			return err
		}
		if err := s.importStatements(ctx, tx, sc, law, ls, sources, changed, &res); err != nil {
			return err
		}
		if ls, err = listLeases(ctx, tx); err != nil {
			return err
		}
		if sts, err = listStatements(ctx, tx); err != nil {
			return err
		}
		for id, vis := range changed {
			if err := s.publish(ctx, tx, sc, id, vis, "ingest"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Tasks = s.syncTasks(ctx, sc, law, ls, sts, today, locale)
	return res, nil
}

// proposeLeases proposes a tenancy per rent contract no tenancy carries, fills a tenancy's empty
// landlord IBAN from the rent series whose payee its contract names, and proposes a tenancy per
// active rent series no tenancy claims. Dismissed proposals stay as tombstones (never again).
func (s *Service) proposeLeases(ctx context.Context, tx pgx.Tx, sc scope.Scope, ls *[]Lease, contracts []RentContract,
	bs []bookingT, today time.Time, city string, changed map[uuid.UUID]scope.Visibility, res *CheckResult) error {
	hasKey := func(key string) bool {
		return slices.ContainsFunc(*ls, func(l Lease) bool { return l.SourceKey == key })
	}
	for _, c := range contracts {
		key := "contract:" + c.ID.String()
		if hasKey(key) || slices.ContainsFunc(*ls, func(l Lease) bool { return l.ContractID != nil && *l.ContractID == c.ID }) {
			continue
		}
		l := Lease{Visibility: scope.Private, Status: LeaseProposed, Title: c.Name, Landlord: c.Merchant, ContractID: &c.ID,
			DocumentID: c.DocumentID, City: city, StartOn: civilPtr(c.Start), EndOn: civilPtr(c.Ends),
			RentKind: KindStandard, Source: SourceContract, SourceKey: key}
		if c.Shared {
			l.Visibility = scope.Household
		}
		id, err := insertLease(ctx, tx, sc, l)
		if err != nil {
			return err
		}
		if id != uuid.Nil {
			l.ID, l.OwnerID = id, sc.UserID
			*ls = append(*ls, l)
			changed[id] = l.Visibility
			res.ProposedLeases++
		}
	}

	if err := repairLeases(ctx, tx, sc, *ls, bs, changed); err != nil {
		return err
	}
	fresh, err := listLeases(ctx, tx)
	if err != nil {
		return err
	}
	*ls = fresh
	known := map[string]bool{}
	for _, l := range *ls {
		if l.LandlordIBAN != "" {
			known[l.LandlordIBAN] = true
		}
	}
	series := BuildSeries(bs, known)
	var open []*Series // rent series no tenancy names
	for iban, se := range series {
		if !known[iban] {
			open = append(open, se)
		}
	}
	slices.SortFunc(open, func(a, b *Series) int { return b.Last.Compare(a.Last) })
	// Fill the IBAN: a series whose payee the tenancy's landlord names; else the only open series
	// for the only tenancy without one. Never a private series into a shared tenancy.
	var noIBAN []int
	for i, l := range *ls {
		if l.LandlordIBAN == "" && (l.Status == LeaseActive || l.Status == LeaseProposed) {
			noIBAN = append(noIBAN, i)
		}
	}
	for _, i := range noIBAN {
		l := &(*ls)[i]
		var pick *Series
		for _, se := range open {
			if l.Landlord != "" && namesMatch(l.Landlord, se.Name) && !known[se.IBAN] {
				pick = se
				break
			}
		}
		// The only open series for the only tenancy without one — if it is still paid and overlaps
		// the tenancy (the previous flat's landlord, paid until the move, is not this one's).
		if pick == nil && len(noIBAN) == 1 && len(open) == 1 && !known[open[0].IBAN] && open[0].Active(today) &&
			overlaps(open[0], *l) {
			pick = open[0]
		}
		if pick == nil || (l.Visibility == scope.Household && !pick.Shared) {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE rent_leases SET landlord_iban = $2, landlord = CASE WHEN landlord = '' THEN $3 ELSE landlord END
			WHERE id = $1 AND landlord_iban = ''`, l.ID, pick.IBAN, pick.Name); err != nil {
			return err
		}
		l.LandlordIBAN = pick.IBAN
		known[pick.IBAN] = true
		changed[l.ID] = l.Visibility
	}
	for _, se := range open {
		key := "iban:" + se.IBAN
		if known[se.IBAN] || hasKey(key) || len(se.Points) < 3 || !se.Active(today) {
			continue
		}
		l := Lease{Visibility: scope.Private, Status: LeaseProposed, Title: se.Name, Landlord: se.Name, LandlordIBAN: se.IBAN,
			City: city, RentKind: KindStandard, Source: SourceBookings, SourceKey: key, StartOn: dayPtr(se.Points[0].Month)}
		if se.Shared {
			l.Visibility = scope.Household
		}
		id, err := insertLease(ctx, tx, sc, l)
		if err != nil {
			return err
		}
		if id != uuid.Nil {
			known[se.IBAN] = true
			changed[id] = l.Visibility
			res.ProposedLeases++
		}
	}
	return nil
}

// overlaps: the series was paid while the tenancy ran (its start to its end, either open).
func overlaps(se *Series, l Lease) bool {
	return (l.StartOn == nil || !se.Last.Before(firstOfMonth(*l.StartOn))) && (l.EndOn == nil || !se.First.After(*l.EndOn))
}

// repairLeases undoes what an older check got wrong on the caller's proposed tenancies (nobody
// confirmed them; idempotent, every check runs it): a landlord IBAN the «only open series» fallback
// filled from a series that ended before the tenancy began (the previous flat's landlord) is
// cleared with the bank steps it proposed; and a tenancy proposed from bookings whose landlord a
// proposed contract tenancy without IBAN names (a short acronym the old name match skipped) is
// folded into it: the contract tenancy takes the IBAN, the bookings one stays as a dismissed
// tombstone so it is never proposed again. Never a private series into a shared tenancy, and never
// a tenancy a person edited (their IBAN, or one they cleared on purpose, is not the old check's).
func repairLeases(ctx context.Context, tx pgx.Tx, sc scope.Scope, ls []Lease, bs []bookingT, changed map[uuid.UUID]scope.Visibility) error {
	known := map[string]bool{}
	for _, l := range ls {
		if l.LandlordIBAN != "" {
			known[l.LandlordIBAN] = true
		}
	}
	series := BuildSeries(bs, known)
	dropSteps := func(id uuid.UUID) error {
		_, err := tx.Exec(ctx, `DELETE FROM rent_steps WHERE lease_id = $1 AND owner_id = lh_user_id() AND status = 'proposed'
			AND source = 'bank'`, id)
		return err
	}
	for i := range ls {
		l := &ls[i]
		if l.OwnerID != sc.UserID || l.Status != LeaseProposed || l.Edited || l.Source != SourceContract || l.LandlordIBAN == "" ||
			l.StartOn == nil {
			continue
		}
		if se := series[l.LandlordIBAN]; se != nil && se.Last.Before(firstOfMonth(*l.StartOn)) {
			if _, err := tx.Exec(ctx, `UPDATE rent_leases SET landlord_iban = '' WHERE id = $1 AND status = 'proposed' AND NOT edited`,
				l.ID); err != nil {
				return err
			}
			if err := dropSteps(l.ID); err != nil {
				return err
			}
			l.LandlordIBAN = ""
			changed[l.ID] = l.Visibility
		}
	}
	for i := range ls {
		c := &ls[i]
		if c.OwnerID != sc.UserID || c.Status != LeaseProposed || c.Edited || c.Source != SourceContract || c.LandlordIBAN != "" ||
			c.Landlord == "" {
			continue
		}
		for j := range ls {
			b := &ls[j]
			if b.OwnerID != sc.UserID || b.Status != LeaseProposed || b.Edited || b.Source != SourceBookings || b.LandlordIBAN == "" ||
				!namesMatch(c.Landlord, b.Landlord) || (c.Visibility == scope.Household && b.Visibility != scope.Household) {
				continue
			}
			iban := b.LandlordIBAN
			if _, err := tx.Exec(ctx, `UPDATE rent_leases SET status = 'dismissed', landlord_iban = '' WHERE id = $1
				AND status = 'proposed' AND NOT edited`, b.ID); err != nil {
				return err
			}
			if err := dropSteps(b.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE rent_leases SET landlord_iban = $2 WHERE id = $1 AND landlord_iban = '' AND NOT edited`, c.ID, iban); err != nil {
				return err
			}
			b.Status, b.LandlordIBAN, c.LandlordIBAN = LeaseDismissed, "", iban
			changed[b.ID], changed[c.ID] = b.Visibility, c.Visibility
			break
		}
	}
	return nil
}

// proposeSteps proposes, per tenancy with a landlord IBAN, the paid amount's first level (when the
// history is empty) and every later step, unless a step a person entered lies within a month of it.
// A step is household only when the tenancy is and every booking of the series is shared.
func (s *Service) proposeSteps(ctx context.Context, tx pgx.Tx, sc scope.Scope, ls []Lease, bs []bookingT,
	changed map[uuid.UUID]scope.Visibility, res *CheckResult) error {
	known := map[string]bool{}
	for _, l := range ls {
		if l.LandlordIBAN != "" {
			known[l.LandlordIBAN] = true
		}
	}
	series := BuildSeries(bs, known)
	for _, l := range ls {
		se := series[l.LandlordIBAN]
		if l.LandlordIBAN == "" || se == nil || len(se.Points) == 0 || (l.Status != LeaseActive && l.Status != LeaseProposed) {
			continue
		}
		vis := scope.Private
		if l.Visibility == scope.Household && se.Shared {
			vis = scope.Household
		}
		near := func(d time.Time) bool {
			return slices.ContainsFunc(l.Steps, func(st Step) bool {
				return !st.From.Before(addMonths(d, -1)) && !st.From.After(addMonths(d, 1))
			})
		}
		propose := func(st Step) error {
			st.Visibility, st.LeaseID, st.Status, st.Source = vis, l.ID, StepProposed, SourceBank
			id, err := insertStep(ctx, tx, sc, st)
			if err == nil && id != uuid.Nil {
				changed[l.ID] = l.Visibility
				res.ProposedSteps++
			}
			return err
		}
		if len(l.Steps) == 0 {
			first := se.Points[0]
			from := first.Month
			if l.StartOn != nil && l.StartOn.After(from.AddDate(0, -2, 0)) && l.StartOn.Before(from.AddDate(0, 2, 0)) {
				from = *l.StartOn
			}
			amt := first.Amount
			if len(se.Steps) == 0 || se.Steps[0].From.After(first.Month) {
				// The first level (the first month may be a partial one).
				if len(se.Points) > 1 && !sameAmount(se.Points[1].Amount, first.Amount) {
					amt = se.Points[1].Amount
				}
			}
			if err := propose(Step{From: from, Gross: &amt, Kind: StepStart,
				SourceKey: "bank:" + l.ID.String() + ":start"}); err != nil {
				return err
			}
			// The series' first step is that start: no second step on the same day and amount.
			l.Steps = append(l.Steps, Step{From: from, Gross: &amt, Kind: StepStart})
		}
		for _, x := range se.Steps {
			if near(x.From) {
				continue
			}
			gross := x.New
			if err := propose(Step{From: x.From, Gross: &gross, Kind: StepUnknown,
				SourceKey: "bank:" + l.ID.String() + ":" + x.From.Format("2006-01") + ":" + x.New.StringFixed(2)}); err != nil {
				return err
			}
		}
	}
	return nil
}

// importStatements reads the caller's own statement documents into cost lines. A person's lines
// and heating facts are kept; the visibility follows the document; a document no longer a
// statement drops its row. A statement without a tenancy goes to the only active one.
func (s *Service) importStatements(ctx context.Context, tx pgx.Tx, sc scope.Scope, law rentlaw.Law, ls []Lease, sources []SourceStatement,
	changed map[uuid.UUID]scope.Visibility, res *CheckResult) error {
	if s.statements == nil {
		return nil
	}
	existing, err := query(ctx, tx, scanStatement, `SELECT `+statementCols+` FROM rent_statements
		WHERE owner_id = lh_user_id() AND source = 'document'`)
	if err != nil {
		return err
	}
	byDoc := map[uuid.UUID]Statement{}
	for _, st := range existing {
		byDoc[*st.DocumentID] = st
	}
	var only *uuid.UUID
	var actives []uuid.UUID
	for _, l := range ls {
		if l.Status == LeaseActive {
			actives = append(actives, l.ID)
		}
	}
	if len(actives) == 1 {
		only = &actives[0]
	}
	seen := map[uuid.UUID]bool{}
	for _, src := range sources {
		seen[src.DocumentID] = true
		vis := scope.Private
		if src.Shared {
			vis = scope.Household
		}
		lines := law.ParseCostLines(src.Text)
		mode, remote := law.DetectHeating(src.Text)
		received := src.ReceivedOn
		if received == nil {
			received = src.IssuedOn
		}
		title := src.Title
		if title == "" {
			title = src.Landlord
		}
		st, ok := byDoc[src.DocumentID]
		if !ok {
			doc := src.DocumentID
			st = Statement{Visibility: vis, LeaseID: only, DocumentID: &doc, Source: SourceDocument, Title: title,
				PeriodFrom: civilPtr(src.PeriodFrom), PeriodTo: civilPtr(src.PeriodTo), ReceivedOn: civilPtr(received),
				Lines: lines, HeatingMode: mode, RemoteReadable: remote, MonthlyInfo: Unknown, Balance: src.Balance,
				Advances: src.Advances}
			id, err := insertStatement(ctx, tx, sc, st)
			if err != nil {
				return err
			}
			changed[id] = vis
			res.Statements++
			continue
		}
		before := st
		if !st.LinesManual {
			st.Lines = lines
		}
		if !st.HeatingManual {
			st.HeatingMode = mode
		}
		if st.RemoteReadable == Unknown {
			st.RemoteReadable = remote
		}
		if st.PeriodFrom == nil {
			st.PeriodFrom = civilPtr(src.PeriodFrom)
		}
		if st.PeriodTo == nil {
			st.PeriodTo = civilPtr(src.PeriodTo)
		}
		if st.ReceivedOn == nil {
			st.ReceivedOn = civilPtr(received)
		}
		if st.Balance == nil {
			st.Balance = src.Balance
		}
		if st.Advances == nil {
			st.Advances = src.Advances
		}
		if st.LeaseID == nil {
			st.LeaseID = only
		}
		if !sameStatement(before, st) {
			if err := saveStatement(ctx, tx, st); err != nil {
				return err
			}
			changed[st.ID] = st.Visibility
		}
		if st.Visibility != vis {
			if _, err := tx.Exec(ctx, `UPDATE rent_statements SET visibility = $2 WHERE id = $1`, st.ID, string(vis)); err != nil {
				return err
			}
			changed[st.ID] = vis
		}
	}
	for doc, st := range byDoc {
		if !seen[doc] {
			if _, err := tx.Exec(ctx, `DELETE FROM rent_statements WHERE id = $1`, st.ID); err != nil {
				return err
			}
			changed[st.ID] = st.Visibility
		}
	}
	return nil
}

func sameStatement(a, b Statement) bool {
	eqD := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	eqM := func(x, y *decimal.Decimal) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	eqU := func(x, y *uuid.UUID) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	if len(a.Lines) != len(b.Lines) {
		return false
	}
	for i := range a.Lines {
		if a.Lines[i].Cat != b.Lines[i].Cat || a.Lines[i].Label != b.Lines[i].Label || !a.Lines[i].Amount.Equal(b.Lines[i].Amount) {
			return false
		}
	}
	return a.HeatingMode == b.HeatingMode && a.RemoteReadable == b.RemoteReadable && eqD(a.PeriodFrom, b.PeriodFrom) &&
		eqD(a.PeriodTo, b.PeriodTo) && eqD(a.ReceivedOn, b.ReceivedOn) && eqM(a.Balance, b.Balance) &&
		eqM(a.Advances, b.Advances) && eqU(a.LeaseID, b.LeaseID)
}

// ---- to-dos ----

func replyKey(r Request) string  { return "rent.reply:" + r.ID.String() }
func mpbKey(l Lease) string      { return "rent.mpb:" + l.ID.String() }
func stepTaskKey(st Step) string { return "rent.step:" + st.ID.String() }
func heatKey(st Statement) string {
	if st.DocumentID != nil {
		return tasksport.FollowDocumentPrefix + "rent.heat:" + st.DocumentID.String()
	}
	return "rent.heat:" + st.ID.String()
}

func (s *Service) closeKeys(ctx context.Context, sc scope.Scope, keys []string) {
	if s.tasks == nil {
		return
	}
	for _, k := range keys {
		if _, err := s.tasks.CloseTask(ctx, sc, k); err != nil {
			s.logger.WarnContext(ctx, "rent: closing a to-do failed", "err", err)
		}
	}
}

func (s *Service) closeLeaseTasks(ctx context.Context, sc scope.Scope, l Lease) {
	keys := []string{mpbKey(l)}
	for _, r := range l.Requests {
		if r.OwnerID == sc.UserID {
			keys = append(keys, replyKey(r))
		}
	}
	for _, st := range l.Steps {
		if st.OwnerID == sc.UserID {
			keys = append(keys, stepTaskKey(st))
		}
	}
	s.closeKeys(ctx, sc, keys)
}

func (s *Service) create(ctx context.Context, sc scope.Scope, t tasksport.NewTask) int {
	if s.tasks == nil {
		return 0
	}
	_, created, err := s.tasks.CreateTask(ctx, sc, t)
	if err != nil {
		s.logger.WarnContext(ctx, "rent: creating a to-do failed", "err", err)
		return 0
	}
	if created {
		return 1
	}
	return 0
}

func (s *Service) localeOf(ctx context.Context, sc scope.Scope) string {
	locale := "en"
	_ = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		locale, err = userLocale(ctx, tx)
		return err
	})
	return locale
}

// syncRequestTask opens the «answer by» to-do of an open request (due on the law's reply deadline:
// the German Zustimmungsfrist's last day; for an index declaration, within the month) and closes it
// once decided, or when the household's law sets no deadline. Only the request's owner holds it.
func (s *Service) syncRequestTask(ctx context.Context, sc scope.Scope, l Lease, r Request) int {
	if r.OwnerID != sc.UserID {
		return 0
	}
	law := s.law(ctx, sc)
	due, ok := law.ReplyDeadline(r.ReceivedOn)
	if r.Decision != DecisionOpen || l.Status == LeaseDismissed || !ok {
		s.closeKeys(ctx, sc, []string{replyKey(r)})
		return 0
	}
	c := law.CheckRequest(l, r)
	if c.ReplyBy == nil { // §557b: nothing to consent to; check it before the new rent is owed
		c.ReplyBy = &due
	}
	title, notes := law.ReplyTask(l, r, c, s.localeOf(ctx, sc))
	return s.create(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectRent,
		SourceID: r.ID, DedupeKey: replyKey(r), Visibility: r.Visibility})
}

// syncHeatTask opens the «deduct the Heizkosten» to-do of the owner's statement billed by area (due
// on the objection deadline) while the window is open, and closes it otherwise.
func (s *Service) syncHeatTask(ctx context.Context, sc scope.Scope, law rentlaw.Law, v StatementView) int {
	key := heatKey(v.Statement)
	open := !v.Dismissed && v.HeatingMode == HeatFlat && v.Check.HeatCut.IsPositive() &&
		(v.Check.ObjectionBy == nil || !v.Check.ObjectionBy.Before(s.today()))
	if !open {
		s.closeKeys(ctx, sc, []string{key})
		return 0
	}
	title, notes := law.HeatTask(v.Statement, v.Check, s.localeOf(ctx, sc))
	t := tasksport.NewTask{Title: title, Notes: notes, Due: v.Check.ObjectionBy, SourceKind: SubjectRent, SourceID: v.ID,
		DedupeKey: key, Visibility: v.Visibility}
	if v.DocumentID != nil {
		t.SourceKind, t.SourceID = "document", *v.DocumentID
	}
	return s.create(ctx, sc, t)
}

// stepTaskWindow: a rise the bank shows is worth a question for a year (a §558 increase paid without
// consent may count as consent; a §560 or Staffel step only needs to be named).
const stepTaskWindow = 365

// syncTasks makes and closes the to-dos of the rows the caller owns.
func (s *Service) syncTasks(ctx context.Context, sc scope.Scope, law rentlaw.Law, ls []Lease, sts []Statement, today time.Time,
	locale string) int {
	n := 0
	byID := leaseByID(ls)
	city := s.defaultCity(ctx, sc, law)
	for _, l := range ls {
		for _, r := range l.Requests {
			n += s.syncRequestTask(ctx, sc, l, r)
		}
		if l.OwnerID == sc.UserID {
			c := law.CheckStart(l, today)
			if l.Status == LeaseActive && c.Over && c.RuegeBy != nil && !c.RuegeBy.Before(today) {
				title, notes := law.StartRentTask(l, c, locale)
				n += s.create(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: c.RuegeBy, SourceKind: SubjectRent,
					SourceID: l.ID, DedupeKey: mpbKey(l), Visibility: l.Visibility})
			} else {
				s.closeKeys(ctx, sc, []string{mpbKey(l)})
			}
		}
		for _, st := range l.Steps {
			if st.OwnerID != sc.UserID || st.Source != SourceBank {
				continue
			}
			if st.Status != StepProposed || st.Kind != StepUnknown || st.Gross == nil {
				s.closeKeys(ctx, sc, []string{stepTaskKey(st)})
				continue
			}
			old := previousGross(l.Steps, st)
			if old == nil || !st.Gross.GreaterThan(*old) || st.From.Before(today.AddDate(0, 0, -stepTaskWindow)) {
				continue
			}
			title, notes := law.StepTask(l, st, *old, locale)
			n += s.create(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, SourceKind: SubjectRent, SourceID: st.ID,
				DedupeKey: stepTaskKey(st), Visibility: st.Visibility})
		}
	}
	for _, st := range sts {
		if st.OwnerID != sc.UserID {
			continue
		}
		v := s.statementView(law, city, st, sc.UserID, byID)
		n += s.syncHeatTask(ctx, sc, law, v)
	}
	return n
}

// previousGross is the paid amount before st (the latest step before it with a gross amount).
func previousGross(steps []Step, st Step) *decimal.Decimal {
	var out *decimal.Decimal
	for _, x := range steps {
		if x.ID != st.ID && x.Gross != nil && x.From.Before(st.From) && x.Status != StepDismissed {
			out = x.Gross // steps come oldest first: the last one before st wins
		}
	}
	return out
}
