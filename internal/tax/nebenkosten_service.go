package tax

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	extrasport "github.com/siriusfreak/lifeholder/internal/taxextras/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Storage, refresh and use cases of the Nebenkosten track (ARCHITECTURE.md §9.34). The refresh runs
// per owner over the owner's own statement documents (documents port), in the owner's scope: a row
// has its document's visibility, so a private statement, its findings and its suggested items stay
// the owner's; only the owner moves an amount into the joint return (confirming the suggested item
// and making it household).

// NKDocument is one of the caller's own statement documents (documents port).
type NKDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	IssuedOn   *time.Time
	CreatedAt  time.Time
	Text       string
	Items      []NKItem
}

// NebenkostenSource reads statement documents and the payment method documents state (documents
// port). Both calls run in the caller's scope.
type NebenkostenSource interface {
	// OwnStatementDocuments lists the caller's own extracted Neben-/Betriebs-/Heizkostenabrechnungen.
	OwnStatementDocuments(ctx context.Context, s scope.Scope) ([]NKDocument, error)
	// PaymentHints returns, for the visible documents among ids, how their text says they were paid
	// (cash, transfer, card, …; documents without a statement are left out).
	PaymentHints(ctx context.Context, s scope.Scope, ids []uuid.UUID) (map[uuid.UUID]string, error)
}

// NKTaskCreator creates the §556 / Bescheinigung to-dos (the tasks port).
type NKTaskCreator = tasksport.Creator

// WithNebenkostenTasks wires the tasks port (optional: nil = no to-dos, findings only).
func (s *Service) WithNebenkostenTasks(t NKTaskCreator) *Service {
	s.nkTasks = t
	return s
}

// nkParserVersion is stored on every row; a new parser re-parses on the next refresh.
const nkParserVersion = extrasport.NKParserVersion

// WithExtras wires taxextras's store of the Nebenkosten statements and the care entries (nil:
// none).
func (s *Service) WithExtras(e extrasport.Store) *Service {
	s.extras = e
	return s
}

// listNKStatements returns the statements the caller sees, oldest first (none when taxextras is
// not wired).
func (s *Service) listNKStatements(ctx context.Context, tx pgx.Tx) ([]NKStatement, error) {
	if s.extras == nil {
		return nil, nil
	}
	rows, err := s.extras.ListStatements(ctx, tx)
	return nkStatements(rows), err
}

func nkStatements(rows []extrasport.NKStatement) []NKStatement {
	if rows == nil {
		return nil
	}
	out := make([]NKStatement, len(rows))
	for i, r := range rows {
		out[i] = NKStatement(r)
	}
	return out
}

func (s *Service) getNKStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) (NKStatement, error) {
	st, err := s.extras.GetStatement(ctx, tx, id)
	return NKStatement(st), err
}

// upsertNK stores a parsed document for its owner; the person's choices (allocation, Zugang) stay.
// changed reports an insert or a change of what the rules read.
func (s *Service) upsertNK(ctx context.Context, tx pgx.Tx, sc scope.Scope, d NKDocument, p NKParsed) (bool, error) {
	return s.extras.UpsertStatement(ctx, tx, sc, extrasport.NKUpsert{ID: d.ID, Visibility: d.Visibility, Title: d.Title,
		Issuer: d.Issuer, IssuedOn: d.IssuedOn, CreatedAt: d.CreatedAt}, p)
}

// nkItemKeyPrefix is the origin key prefix of a statement's suggested items.
func nkItemKeyPrefix(doc uuid.UUID) string { return "nk:" + doc.String() + ":" }

// nkItemKey is a statement's suggested item of a class (one per tax year: items belong to a year).
func nkItemKey(doc uuid.UUID, c NKClass) string { return nkItemKeyPrefix(doc) + string(c) }

// NebenkostenDerived keeps tax_nebenkosten in step with its document (documents.Derived): a share
// or unshare moves the row, and a document going private takes its unconfirmed household
// suggestions out of the joint return. Deleting the document removes the row (FK); the suggestions
// go with it here.
type NebenkostenDerived struct {
	// NK is taxextras's store (main sets it).
	NK extrasport.Store
}

// SetSubjectVisibility implements documents.Derived.
func (d NebenkostenDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != memberDocument {
		return nil
	}
	if err := d.NK.SetStatementVisibility(ctx, tx, id, v); err != nil {
		return err
	}
	if v != scope.Household {
		// The household findings built from it (title, period, amounts) leave at once, not with
		// the next evaluation; that evaluation writes them again, private.
		if err := dropNKFindings(ctx, tx, id, scope.Household); err != nil {
			return err
		}
	}
	if v == scope.Household {
		return dropNKSuggestions(ctx, tx, []uuid.UUID{id}, scope.Private)
	}
	return dropNKSuggestions(ctx, tx, []uuid.UUID{id}, scope.Household)
}

// DeleteSubject implements documents.Derived.
func (d NebenkostenDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != memberDocument {
		return nil
	}
	if err := d.NK.DeleteStatement(ctx, tx, id); err != nil {
		return err
	}
	if err := dropNKFindings(ctx, tx, id, ""); err != nil {
		return err
	}
	return dropNKSuggestions(ctx, tx, []uuid.UUID{id}, "")
}

// RefreshNebenkosten re-reads the caller's own statements: parses new and changed ones, drops rows
// whose document is no longer a statement, queues the evaluation of the years that changed and
// creates the to-dos (§556 Abs. 3 BGB, Bescheinigung). It returns whether anything changed.
func (s *Service) RefreshNebenkosten(ctx context.Context, sc scope.Scope) (bool, error) {
	if s.sources.Nebenkosten == nil {
		return false, nil
	}
	docs, err := s.sources.Nebenkosten.OwnStatementDocuments(ctx, sc)
	if err != nil {
		return false, err
	}
	changed := false
	var stored []NKStatement
	var loc Locale
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		changed = false
		var err error
		if loc, err = callerLocale(ctx, tx); err != nil {
			return err
		}
		before, err := s.listNKStatements(ctx, tx)
		if err != nil {
			return err
		}
		years := map[int]bool{}
		keep := make([]uuid.UUID, 0, len(docs))
		for _, d := range docs {
			if d.OwnerID != sc.UserID {
				continue
			}
			keep = append(keep, d.ID)
			c, err := s.upsertNK(ctx, tx, sc, d, ParseStatement(d.Text, d.Items))
			if err != nil {
				return err
			}
			changed = changed || c
		}
		gone, err := s.extras.PruneStatements(ctx, tx, keep)
		if err != nil {
			return err
		}
		if len(gone) > 0 {
			changed = true
			if err := dropNKSuggestions(ctx, tx, gone, ""); err != nil {
				return err
			}
		}
		if stored, err = s.listNKStatements(ctx, tx); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		for _, st := range append(before, stored...) {
			if st.OwnerID != sc.UserID {
				continue
			}
			for _, y := range st.Years() {
				years[y] = true
			}
			if y := st.IssueYear(); y > 0 {
				years[y] = true // R082/R083 live in the statement's year
			}
		}
		ys := make([]int, 0, len(years))
		for y := range years {
			ys = append(ys, y)
		}
		slices.Sort(ys)
		for _, y := range ys {
			if err := s.queueEvaluate(ctx, tx, sc, y); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if s.nkTasks != nil {
		today := s.clock.Now()
		for _, st := range stored {
			if st.OwnerID != sc.UserID {
				continue
			}
			for _, t := range nkTasks(st, loc, today) {
				if _, _, err := s.nkTasks.CreateTask(ctx, sc, t); err != nil {
					return changed, err
				}
			}
		}
	}
	return changed, nil
}

// refreshNebenkostenQuiet is the purchase refresh's hook: a failing statement pass is logged, never
// fatal for the register.
func (s *Service) refreshNebenkostenQuiet(ctx context.Context, sc scope.Scope) {
	if _, err := s.RefreshNebenkosten(ctx, sc); err != nil && !errors.Is(err, context.Canceled) && s.logger != nil {
		s.logger.WarnContext(ctx, "tax: nebenkosten refresh failed", "error", err)
	}
}

// nkRecent: to-dos are only made for statements of the last two years (not for an archive upload).
const nkRecent = 2 * 366 * 24 * time.Hour

// nkTasks plans a statement's to-dos (dedupe keys per document; the tasks port is idempotent and
// keeps a deleted to-do deleted). Each has the statement's visibility when created; the keys start
// with tasksport.FollowDocumentPrefix, so tasks.DocumentDerived moves them private with the
// document and dismisses them when it is deleted (the port never updates an existing to-do).
func nkTasks(st NKStatement, loc Locale, now time.Time) []tasksport.NewTask {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	z := st.Zugang()
	if z == nil || today.Sub(*z) > nkRecent {
		return nil
	}
	p, _ := NebenkostenParamsFor(st.IssueYear())
	vis := st.Visibility
	params := map[string]string{"period": st.PeriodLabel(), "landlord": st.Landlord}
	var out []tasksport.NewTask
	mk := func(key, kind string, due *time.Time) {
		title, notes := nkTaskText(kind, params, loc)
		out = append(out, tasksport.NewTask{Title: title, Notes: notes, Due: due, SourceKind: memberDocument,
			SourceID: st.DocumentID, DedupeKey: tasksport.FollowDocumentPrefix + key + ":" + st.DocumentID.String(),
			Visibility: vis})
	}
	if od := st.ObjectionDue(p); od != nil && !od.Before(today) {
		due := od.AddDate(0, 0, -int(p.TaskLeadDays.Value.IntPart()))
		if due.Before(today) {
			due = *od
		}
		params["deadline"] = od.Format(time.DateOnly)
		mk("tax.nk.objection", "objection", &due)
	}
	if l := st.Lateness(p); l != NKOnTime && st.Nachzahlung().IsPositive() {
		params["amount_eur"] = money(st.Nachzahlung())
		if d := st.AbrechnungDue(p); d != nil {
			params["date"] = d.Format(time.DateOnly)
		}
		mk("tax.nk.late", string(l), nil)
	}
	if st.NeedsCertificate() {
		mk("tax.nk.certificate", "certificate", nil)
	}
	return out
}

// --- use cases ---

// NKView is a statement with what the UI shows: deadlines, lateness, per-year shares.
type NKView struct {
	NKStatement
	AbrechnungDue *time.Time
	ObjectionDue  *time.Time
	Lateness      NKLateness
	Years         []NKYearView
	Mine          bool
}

// NKYearView is a statement's share of one tax year.
type NKYearView struct {
	Year    int
	Labour  map[NKClass]decimal.Decimal
	Unknown map[NKClass]decimal.Decimal
	// Credit is 20 % of the labour (before the caps), whole euros.
	Credit decimal.Decimal
}

func nkView(st NKStatement, viewer uuid.UUID) NKView {
	p, _ := NebenkostenParamsFor(st.IssueYear())
	v := NKView{NKStatement: st, AbrechnungDue: st.AbrechnungDue(p), ObjectionDue: st.ObjectionDue(p),
		Lateness: st.Lateness(p), Mine: st.OwnerID == viewer}
	for _, y := range st.Years() {
		sh := st.Share(y)
		rate := decimal.RequireFromString("0.20")
		if pp, ok := ParamsFor(y); ok {
			rate = pp.Rate35a.Value
		}
		lab := sh.Labour[NKHaushaltsnah].Add(sh.Labour[NKHandwerker])
		v.Years = append(v.Years, NKYearView{Year: y, Labour: sh.Labour, Unknown: sh.Unknown, Credit: lab.Mul(rate).Round(0)})
	}
	return v
}

// ListNebenkosten returns the statements the caller sees (their own and shared ones).
func (s *Service) ListNebenkosten(ctx context.Context, sc scope.Scope) ([]NKView, error) {
	var out []NKView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sts, err := s.listNKStatements(ctx, tx)
		if err != nil {
			return err
		}
		for _, st := range sts {
			out = append(out, nkView(st, sc.UserID))
		}
		return nil
	})
	return out, err
}

// ErrNKConfirmed: the change would move a statement's items to other years while some are confirmed
// (409 nk_items_confirmed; the owner rejects them first).
var ErrNKConfirmed = errors.New("tax: the statement's items are confirmed")

// NKPatch is what the owner may change: the Rn. 47/48 allocation and the actual Zugang.
type NKPatch struct {
	Allocation     *NKAllocation
	ReceivedManual *time.Time
	ClearReceived  bool
}

// UpdateNebenkosten changes the owner's statement and queues the evaluation of the years affected
// before and after. The spouse cannot change it (ErrForbidden), even a shared one.
func (s *Service) UpdateNebenkosten(ctx context.Context, sc scope.Scope, id uuid.UUID, p NKPatch) (NKView, error) {
	if p.Allocation != nil && *p.Allocation != NKAllocAbrechnung && *p.Allocation != NKAllocVorauszahlung {
		return NKView{}, fmt.Errorf("%w: allocation", ErrInvalid)
	}
	if p.ReceivedManual != nil {
		if p.ReceivedManual.Year() < 2000 || p.ReceivedManual.After(s.clock.Now().AddDate(0, 0, 1)) {
			return NKView{}, fmt.Errorf("%w: received_on", ErrInvalid)
		}
	}
	var out NKView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := s.getNKStatement(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.OwnerID != sc.UserID {
			return ErrForbidden
		}
		next := cur
		if p.Allocation != nil {
			next.Allocation = *p.Allocation
		}
		switch {
		case p.ClearReceived:
			next.ReceivedManual = nil
		case p.ReceivedManual != nil:
			d := time.Date(p.ReceivedManual.Year(), p.ReceivedManual.Month(), p.ReceivedManual.Day(), 0, 0, 0, 0, time.UTC)
			next.ReceivedManual = &d
		}
		if !slices.Equal(cur.Years(), next.Years()) || cur.IssueYear() != next.IssueYear() {
			// The items move to other years: confirmed ones would stay in their year and the new
			// year would get the same labour again (claimed twice).
			confirmed, err := hasConfirmedNKItem(ctx, tx, cur.DocumentID)
			if err != nil {
				return err
			}
			if confirmed {
				return ErrNKConfirmed
			}
		}
		if err := s.extras.SetAllocation(ctx, tx, id, next.Allocation, next.ReceivedManual); err != nil {
			return err
		}
		years := append(cur.Years(), next.Years()...)
		years = append(years, cur.IssueYear(), next.IssueYear())
		slices.Sort(years)
		for _, y := range slices.Compact(years) {
			if err := s.queueEvaluate(ctx, tx, sc, y); err != nil {
				return err
			}
		}
		st, err := s.getNKStatement(ctx, tx, id)
		out = nkView(st, sc.UserID)
		return err
	})
	if err != nil {
		return NKView{}, err
	}
	if s.nkTasks != nil {
		var loc Locale = LocaleEN
		_ = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			l, err := callerLocale(ctx, tx)
			loc = l
			return err
		})
		for _, t := range nkTasks(out.NKStatement, loc, s.clock.Now()) {
			if _, _, err := s.nkTasks.CreateTask(ctx, sc, t); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// NKLetter is the request to the landlord for the §35a Bescheinigung: the German letter to send,
// and what it says in the reader's language.
type NKLetter struct {
	Subject     string
	Body        string // German, ready to send
	Explanation string // ru or en: what the letter asks for and why
}

// NebenkostenLetter builds the Bescheinigung request for a statement the caller sees.
func (s *Service) NebenkostenLetter(ctx context.Context, sc scope.Scope, id uuid.UUID) (NKLetter, error) {
	var out NKLetter
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := s.getNKStatement(ctx, tx, id)
		if err != nil {
			return err
		}
		loc, err := callerLocale(ctx, tx)
		if err != nil {
			return err
		}
		out = nkLetter(st, loc)
		return nil
	})
	return out, err
}

// attachNebenkosten adds the statements and the payment hints of §35a evidence documents to a
// snapshot (the hook in Service.Snapshot). The hints come from the documents port in the caller's
// scope; a failure leaves them out (R084 then says nothing).
func (s *Service) attachNebenkosten(ctx context.Context, sc scope.Scope, snap *Snapshot, sts []NKStatement) {
	snap.Facts.Nebenkosten = sts
	if s.sources.Nebenkosten == nil {
		return
	}
	var ids []uuid.UUID
	for _, it := range snap.Items {
		if !it.Category.Is35a() || it.Status == ItemRejected {
			continue
		}
		for _, ev := range it.Evidence {
			if ev.Kind == "document" && !slices.Contains(ids, ev.ToID) {
				ids = append(ids, ev.ToID)
			}
		}
	}
	for _, d := range snap.Facts.Documents {
		if d.DocType == "invoice_service" && !slices.Contains(ids, d.ID) {
			ids = append(ids, d.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	hints, err := s.sources.Nebenkosten.PaymentHints(ctx, sc, ids)
	if err != nil {
		if s.logger != nil && !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "tax: payment hints failed", "error", err)
		}
		return
	}
	snap.Facts.PaymentHints = hints
}
