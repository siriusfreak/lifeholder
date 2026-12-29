package dunning

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service is the module's use cases. Every call runs in the caller's scope; a letter is its
// owner's alone (RLS + CHECK visibility = 'private'), so the spouse never reads, counts or changes it.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	docs      Documents
	mail      Mail
	invoices  Invoices
	contracts Contracts
	bookings  Bookings
	tasks     Tasks
	regions   region.Resolver                  // nil: the installation default
	laws      regimes.Resolver[dunninglaw.Law] // nil: no law, the register without legal checks
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

// View is a letter with what is computed on read: its case, the checks and the deadline.
type View struct {
	Letter
	Eval Evaluation
	// CaseID is the id of the case's first letter; CaseSize how many letters the case has; Latest
	// whether this is the case's newest letter (only it carries the to-do).
	CaseID   uuid.UUID
	CaseSize int
	Latest   bool
	Payment  *Payment
	// Steps are the letters of the case, oldest first (the timeline: reminder → Mahnung → Inkasso).
	Steps []Step
}

// Step is one letter of a case's timeline.
type Step struct {
	ID     uuid.UUID
	Stage  string
	Level  int
	Day    time.Time
	Status string
	Total  *decimal.Decimal
	Sender string
}

// payment is the letter's linked payment as the run last saw it.
func (l Letter) payment() *Payment {
	lk, ok := l.link(RolePayment)
	if !ok || l.Snap.PaymentOn == nil || l.Snap.PaymentAmount == nil {
		return nil
	}
	return &Payment{TxID: lk.ToID, Date: *l.Snap.PaymentOn, Amount: *l.Snap.PaymentAmount, Name: l.Snap.PaymentName,
		Account: l.Snap.PaymentAccount, Score: 5, Basis: l.Snap.PaymentBasis, Count: l.Snap.PaymentCount}
}

func (l Letter) invoice() *Invoice {
	lk, ok := l.link(RoleInvoice)
	if !ok {
		return nil
	}
	inv := Invoice{Kind: lk.ToKind, ID: lk.ToID, Title: l.Snap.InvoiceTitle, Date: l.Snap.InvoiceDate}
	if l.Snap.InvoiceTotal != nil {
		inv.Total = *l.Snap.InvoiceTotal
	}
	return &inv
}

// views evaluates the letters (dismissed ones are evaluated alone and belong to no case) under the
// law and the deadline rules of the owner's household.
func views(law dunninglaw.Law, rules region.DeadlineRules, ls []Letter, today time.Time) []View {
	var live []Letter
	for _, l := range ls {
		if l.Status != StatusDismissed {
			live = append(live, l)
		}
	}
	caseOf := cases(live)
	members := map[uuid.UUID][]Letter{}
	for _, l := range live {
		members[caseOf[l.ID]] = append(members[caseOf[l.ID]], l)
	}
	for k := range members {
		sort.SliceStable(members[k], func(i, j int) bool { return earlier(members[k][i], members[k][j]) })
	}
	out := make([]View, 0, len(ls))
	for _, l := range ls {
		v := View{Letter: l, CaseID: l.ID, CaseSize: 1, Latest: true, Payment: l.payment()}
		var earlier []Letter
		if l.Status != StatusDismissed {
			m := members[caseOf[l.ID]]
			v.CaseID, v.CaseSize = caseOf[l.ID], len(m)
			v.Steps = make([]Step, 0, len(m))
			for _, x := range m {
				v.Steps = append(v.Steps, Step{ID: x.ID, Stage: x.Stage, Level: x.Level, Day: x.day(), Status: x.Status,
					Total: x.Total, Sender: who(x)})
			}
			for i, x := range m {
				if x.ID == l.ID {
					earlier = m[:i]
					v.Latest = i == len(m)-1
				}
			}
		}
		_, hasContract := l.link(RoleContract)
		v.Eval = Evaluate(CheckInput{Letter: l, Earlier: earlier, Invoice: l.invoice(), HasContract: hasContract,
			Payment: v.Payment, Today: today, Rules: rules, Law: law})
		out = append(out, v)
	}
	return out
}

// Status groups of the list.
const (
	GroupActive = "active"
	GroupClosed = "closed"
	GroupStale  = "stale" // «Архив / устарело»
	GroupAll    = "all"
)

// Summary counts the caller's open letters.
type Summary struct {
	Open       int
	Court      int
	PaidBefore int
	TimeBarred int
	// Stale counts the archived cases (each case once).
	Stale int
	// OpenTotal adds up what the open letters claim (each case once: its latest letter).
	OpenTotal decimal.Decimal
	// NextDeadline is the earliest deadline of an open case.
	NextDeadline *time.Time
}

// List is the page.
type List struct {
	Items   []View
	Summary Summary
}

// List returns the caller's letters, newest first.
func (s *Service) List(ctx context.Context, sc scope.Scope, group string) (List, error) {
	if group == "" {
		group = GroupActive
	}
	if group != GroupActive && group != GroupClosed && group != GroupStale && group != GroupAll {
		return List{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	rules := s.rules(ctx, sc)
	law, _ := s.law(ctx, sc)
	var ls []Letter
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ls, err = listLetters(ctx, tx, false)
		return err
	}); err != nil {
		return List{}, err
	}
	out := List{Items: []View{}}
	staleCases := map[uuid.UUID]bool{}
	for _, v := range views(law, rules, ls, s.today()) {
		if v.Status == StatusStale {
			staleCases[v.CaseID] = true
		}
		if v.active() && v.Latest {
			out.Summary.Open++
			if court(v.Stage) {
				out.Summary.Court++
			}
			if v.Total != nil {
				out.Summary.OpenTotal = out.Summary.OpenTotal.Add(*v.Total)
			}
			for _, f := range v.Eval.Findings {
				switch f.Code {
				case FPaidBefore:
					out.Summary.PaidBefore++
				case FTimeBarred:
					out.Summary.TimeBarred++
				}
			}
			if dl := v.Eval.Deadline; dl != nil && (out.Summary.NextDeadline == nil || dl.Before(*out.Summary.NextDeadline)) {
				out.Summary.NextDeadline = dl
			}
		}
		switch {
		case group == GroupActive && !v.active():
		case group == GroupClosed && (v.active() || v.Status == StatusDismissed || v.Status == StatusStale):
		case group == GroupStale && v.Status != StatusStale:
		default:
			out.Items = append(out.Items, v)
		}
	}
	out.Summary.Stale = len(staleCases)
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if !a.day().Equal(b.day()) {
			return a.day().After(b.day())
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	return out, nil
}

// Get returns one letter of the caller's.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (View, error) {
	rules := s.rules(ctx, sc)
	law, _ := s.law(ctx, sc)
	var ls []Letter
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ls, err = listLetters(ctx, tx, false)
		return err
	}); err != nil {
		return View{}, err
	}
	for _, v := range views(law, rules, ls, s.today()) {
		if v.ID == id {
			return v, nil
		}
	}
	return View{}, ErrNotFound
}

// Input is a letter entered or corrected by hand.
type Input struct {
	Stage          string
	Level          int
	Title          string
	Creditor       string
	Collector      string
	Reference      string
	InvoiceRefs    []string
	CustomerRefs   []string
	IBAN           string
	LetterDate     *time.Time
	ReceivedOn     *time.Time
	ClaimDate      *time.Time
	DueDate        *time.Time
	PayBy          *time.Time
	Principal      *decimal.Decimal
	Interest       *decimal.Decimal
	InterestRate   *decimal.Decimal
	DunningFees    *decimal.Decimal
	CollectionFees *decimal.Decimal
	OtherFees      *decimal.Decimal
	Total          *decimal.Decimal
	FlatFee40      bool
	PublicLaw      bool
	Note           string
}

var ibanRe = regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{13,32}$`)

func (in Input) validate() error {
	bad := !validStage(in.Stage) || in.Level < 0 || in.Level > 9 || len([]rune(in.Title)) > 200 ||
		len([]rune(in.Creditor)) > 200 || len([]rune(in.Collector)) > 200 || len([]rune(in.Reference)) > 80 ||
		len(in.InvoiceRefs) > 8 || len(in.CustomerRefs) > 8 || len([]rune(in.Note)) > 1000 ||
		(in.IBAN != "" && !ibanRe.MatchString(in.IBAN))
	for _, p := range []*decimal.Decimal{in.Principal, in.Interest, in.DunningFees, in.CollectionFees, in.OtherFees, in.Total} {
		bad = bad || (p != nil && (p.IsNegative() || p.GreaterThan(decimal.NewFromInt(100_000_000))))
	}
	if in.InterestRate != nil && (in.InterestRate.IsNegative() || !in.InterestRate.LessThan(decimal.NewFromInt(100))) {
		bad = true
	}
	for _, r := range append(slices.Clone(in.InvoiceRefs), in.CustomerRefs...) {
		bad = bad || len(r) > 40 || strings.TrimSpace(r) == ""
	}
	if bad {
		return fmt.Errorf("%w: letter", ErrInvalid)
	}
	return nil
}

func (in Input) apply(l *Letter) {
	l.Stage, l.Level, l.Title, l.Creditor, l.Collector = in.Stage, in.Level, strings.TrimSpace(in.Title),
		strings.TrimSpace(in.Creditor), strings.TrimSpace(in.Collector)
	l.Reference, l.IBAN = normRef(in.Reference), strings.ToUpper(strings.ReplaceAll(in.IBAN, " ", ""))
	l.InvoiceRefs, l.CustomerRefs = normRefs(in.InvoiceRefs), normRefs(in.CustomerRefs)
	l.LetterDate, l.ReceivedOn, l.ClaimDate, l.DueDate, l.PayBy = civilPtr(in.LetterDate), civilPtr(in.ReceivedOn),
		civilPtr(in.ClaimDate), civilPtr(in.DueDate), civilPtr(in.PayBy)
	l.Principal, l.Interest, l.InterestRate, l.DunningFees, l.CollectionFees, l.OtherFees, l.Total = in.Principal,
		in.Interest, in.InterestRate, in.DunningFees, in.CollectionFees, in.OtherFees, in.Total
	l.FlatFee40, l.PublicLaw, l.Note = in.FlatFee40, in.PublicLaw, strings.TrimSpace(in.Note)
}

func normRefs(rs []string) []string {
	out := []string{}
	for _, r := range rs {
		if n := normRef(r); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// Create records a letter by hand (a paper letter not scanned).
func (s *Service) Create(ctx context.Context, sc scope.Scope, in Input) (View, error) {
	if err := in.validate(); err != nil {
		return View{}, err
	}
	l := Letter{Source: SourceManual, Status: StatusOpen, Currency: "EUR", FactsManual: true}
	in.apply(&l)
	l.ReceivedManual = l.ReceivedOn != nil
	if l.ReceivedOn == nil {
		t := s.today()
		l.ReceivedOn = &t
	}
	var id uuid.UUID
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if id, _, err = insertLetter(ctx, tx, sc, l); err != nil {
			return err
		}
		l.ID = id
		if err := s.publish(ctx, tx, sc, l.ID, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	}); err != nil {
		return View{}, err
	}
	return s.Get(ctx, sc, id)
}

// Update corrects what was read: the run no longer overwrites the facts.
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (View, error) {
	if err := in.validate(); err != nil {
		return View{}, err
	}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLetter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		// received_on counts as the service day only when the owner typed it: the form sends the stored
		// day back unchanged (a scan's filing day), which must not move a court deadline later.
		was := l.ReceivedOn
		in.apply(&l)
		switch {
		case l.ReceivedOn == nil:
			l.ReceivedManual = false
		case was == nil || !was.Equal(*l.ReceivedOn):
			l.ReceivedManual = true
		}
		l.FactsManual = true
		if err := saveLetter(ctx, tx, l); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, l.ID, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	}); err != nil {
		return View{}, err
	}
	return s.Get(ctx, sc, id)
}

// Delete removes a letter entered by hand; one read from a document or an email is dismissed
// instead (a tombstone: the run never reads it again).
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var l Letter
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if l, err = getLetter(ctx, tx, id, true); err != nil {
			return err
		}
		if l.Source == SourceManual {
			return deleteLetter(ctx, tx, id)
		}
		l.Status, l.StatusAuto = StatusDismissed, false
		t := s.today()
		l.StatusOn = &t
		if err := saveLetter(ctx, tx, l); err != nil {
			return err
		}
		if err := deleteLinks(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, "user")
	}); err != nil {
		return err
	}
	if l.TaskKey != "" {
		s.closeKeys(ctx, sc, []string{l.TaskKey})
	}
	return s.SyncTasks(ctx, sc)
}

// Status actions.
const (
	ActionPaid    = "paid"
	ActionDispute = "dispute"
	ActionResolve = "resolve"
	ActionDismiss = "dismiss"
	ActionReopen  = "reopen"
	ActionArchive = "archive" // «В архив»: stale by the owner's hand
)

// SetStatus records what the owner did about the letter.
func (s *Service) SetStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, action string, on *time.Time) (View, error) {
	day := s.today()
	if on != nil {
		day = civil(*on)
	}
	status := map[string]string{ActionPaid: StatusPaid, ActionDispute: StatusDisputed, ActionResolve: StatusResolved,
		ActionDismiss: StatusDismissed, ActionReopen: StatusOpen, ActionArchive: StatusStale}[action]
	if status == "" {
		return View{}, fmt.Errorf("%w: action", ErrInvalid)
	}
	var oldKey string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLetter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		oldKey = l.TaskKey
		if status == StatusOpen && l.Status != StatusOpen {
			l.TaskDue = nil // reopened: a new to-do (the old one is done)
		}
		// Reopening keeps the letter open: the run no longer pays or archives it by itself.
		l.KeepOpen = status == StatusOpen
		l.Status, l.StatusAuto, l.StaleReason = status, false, ""
		l.StatusOn = &day
		if status == StatusOpen {
			l.StatusOn = nil
		}
		if status == StatusStale {
			l.StaleReason = StaleManual
		}
		if err := saveLetter(ctx, tx, l); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, "user")
	}); err != nil {
		return View{}, err
	}
	if status != StatusOpen && oldKey != "" {
		s.closeKeys(ctx, sc, []string{oldKey})
	}
	if err := s.SyncTasks(ctx, sc); err != nil {
		return View{}, err
	}
	return s.Get(ctx, sc, id)
}

// PaymentCandidates lists the caller's debits that may have paid the letter (the surest first; with
// the amount of the claim or the letter, to the creditor or the collector).
func (s *Service) PaymentCandidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]finport.Booking, error) {
	v, err := s.Get(ctx, sc, id)
	if err != nil || s.bookings == nil {
		return []finport.Booking{}, err
	}
	since := v.day().AddDate(0, 0, -lookBack)
	if v.ClaimDate != nil && v.ClaimDate.Before(since) {
		since = v.ClaimDate.AddDate(0, 0, -5)
	}
	bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: since})
	if err != nil {
		return nil, err
	}
	amounts := claimAmounts(v.Letter, v.invoice())
	type scored struct {
		b     finport.Booking
		score int
	}
	var out []scored
	for _, b := range bs {
		if !b.Amount.IsNegative() || b.IsTransfer {
			continue
		}
		sc := 0
		if slices.ContainsFunc(amounts, b.Amount.Abs().Equal) {
			sc += 2
		}
		for _, p := range v.parties() {
			if namesMeet(p, b.Name+" "+b.MerchantName+" "+b.Purpose) {
				sc++
			}
		}
		if refIn(append(v.allRefs(), v.CustomerRefs...), b.Purpose) {
			sc += 2
		}
		if sc > 0 {
			out = append(out, scored{b, sc})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].b.BookingDate.After(out[j].b.BookingDate)
	})
	res := make([]finport.Booking, 0, min(len(out), 30))
	for i := 0; i < len(out) && i < 30; i++ {
		res = append(res, out[i].b)
	}
	return res, nil
}

// SetPayment links the booking the owner picked as the claim's payment (kept by the run); with
// txID nil the manual link goes and the run decides again.
func (s *Service) SetPayment(ctx context.Context, sc scope.Scope, id uuid.UUID, txID *uuid.UUID) (View, error) {
	var pick *finport.Booking
	if txID != nil {
		if s.bookings == nil {
			return View{}, fmt.Errorf("%w: no bookings", ErrInvalid)
		}
		bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{})
		if err != nil {
			return View{}, err
		}
		for i := range bs {
			if bs[i].ID == *txID {
				pick = &bs[i]
			}
		}
		if pick == nil || !pick.Amount.IsNegative() {
			return View{}, fmt.Errorf("%w: booking", ErrInvalid)
		}
	}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLetter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if pick == nil {
			if err := setLink(ctx, tx, sc, id, RolePayment, nil); err != nil {
				return err
			}
			setPaymentSnap(&l, Payment{})
		} else {
			if err := setLink(ctx, tx, sc, id, RolePayment, &Link{ToKind: "transaction", ToID: pick.ID, Role: RolePayment,
				Manual: true}); err != nil {
				return err
			}
			setPaymentSnap(&l, Payment{TxID: pick.ID, Date: civil(pick.BookingDate), Amount: pick.Amount.Abs(), Name: pick.Name,
				Account: pick.AccountName, Basis: BasisManual})
		}
		if err := saveLetter(ctx, tx, l); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, id, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	}); err != nil {
		return View{}, err
	}
	return s.Get(ctx, sc, id)
}

// setPaymentSnap records the payment found (a zero Payment clears it).
func setPaymentSnap(l *Letter, p Payment) {
	if p.TxID == uuid.Nil {
		l.Snap.PaymentOn, l.Snap.PaymentAmount, l.Snap.PaymentName, l.Snap.PaymentAccount = nil, nil, "", ""
		l.Snap.PaymentBasis, l.Snap.PaymentCount = "", 0
		return
	}
	d, a := p.Date, p.Amount
	l.Snap.PaymentOn, l.Snap.PaymentAmount, l.Snap.PaymentName, l.Snap.PaymentAccount = &d, &a, p.Name, p.Account
	l.Snap.PaymentBasis, l.Snap.PaymentCount = p.Basis, p.Count
}

// Reply builds a reply letter (nothing is stored or sent).
func (s *Service) Reply(ctx context.Context, sc scope.Scope, id uuid.UUID, in ReplyInput) (Reply, error) {
	v, err := s.Get(ctx, sc, id)
	if err != nil {
		return Reply{}, err
	}
	law, _ := s.law(ctx, sc)
	return buildReply(law, v.Letter, v.Eval, v.Payment, in, s.today())
}

// RequestCheck queues the caller's run now.
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectLetter, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: origin})
}

// ---- to-dos ----

// taskKey is the dedupe key of a letter's seq-th to-do. A new key is made whenever the deadline
// moves or the letter is reopened: the tasks port only creates and closes, and a done key is never
// reopened.
func taskKey(id uuid.UUID, seq int) string { return fmt.Sprintf("dunning.letter:%s:%d", id, seq) }

// staleTaskDays: a letter that has no to-do yet gets none when its deadline passed more than this
// many days ago.
const staleTaskDays = 60

// SyncTasks gives the newest open letter of each case its to-do (due on the deadline) and closes
// the to-dos of the others.
func (s *Service) SyncTasks(ctx context.Context, sc scope.Scope) error {
	if s.tasks == nil {
		return nil
	}
	var ls []Letter
	locale := "en"
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if ls, err = listLetters(ctx, tx, false); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	var closeKeys []string
	today := s.today()
	law, _ := s.law(ctx, sc)
	for _, v := range views(law, s.rules(ctx, sc), ls, today) {
		if !v.active() || !v.Latest {
			if v.TaskKey != "" {
				closeKeys = append(closeKeys, v.TaskKey)
			}
			continue
		}
		due := v.Eval.Deadline
		if v.TaskKey == "" && due != nil && due.Before(today.AddDate(0, 0, -staleTaskDays)) {
			// A letter whose deadline passed long ago (the first run reads three years of mail) stays in
			// the list without a to-do: no wave of overdue pushes on the backfill.
			continue
		}
		if v.TaskKey != "" && v.TaskDue != nil && due != nil && v.TaskDue.Equal(*due) {
			continue // the to-do is there and due on the deadline
		}
		if v.TaskKey != "" {
			s.closeKeys(ctx, sc, []string{v.TaskKey})
		}
		seq := v.TaskSeq + 1
		key := taskKey(v.ID, seq)
		title, notes := taskText(v.Letter, v.Eval, locale)
		if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: due,
			SourceKind: SubjectLetter, SourceID: v.ID, DedupeKey: key, Visibility: scope.Private}); err != nil {
			return err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return saveTask(ctx, tx, v.ID, key, due, seq) }); err != nil {
			return err
		}
	}
	s.closeKeys(ctx, sc, closeKeys)
	return nil
}

func (s *Service) closeKeys(ctx context.Context, sc scope.Scope, keys []string) {
	if s.tasks == nil {
		return
	}
	for _, k := range keys {
		if _, err := s.tasks.CloseTask(ctx, sc, k); err != nil {
			s.logger.WarnContext(ctx, "dunning: closing a to-do failed", "err", err)
		}
	}
}
