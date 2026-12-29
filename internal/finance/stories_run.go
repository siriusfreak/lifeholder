package finance

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The stories run: one member's, in their scope, a full and idempotent recompute (like the
// pairing, after which it runs: on imports, account changes and the daily upkeep, which is also
// the backfill after a deploy). It links the member's own bookings (never another member's: a
// story stays on one side of the household boundary), keeps the links made by hand, rewrites the
// member's story links and story membership, categorises reimbursements and P2P reversals the
// pipeline guessed (a person's category always wins), and keeps a to-do for a refund that is
// overdue (owner-only, through the tasks port), closing it once the refund arrived.

// StoryResult counts what a stories run changed.
type StoryResult struct {
	Links       int
	Members     int
	Categorized int
	Tasks       int
}

// storyWorld is what the run and the reads load in the caller's scope.
type storyWorldDB struct {
	txs      map[uuid.UUID]storyTx // visible bookings that are not transfers between own accounts
	own      []storyTx             // the caller's own ones, date order
	links    []storyLinkRow        // visible story links
	marks    []storyMark           // the caller's marks
	people   map[string]string     // the caller's names of IBANs
	rejected map[pairKey]bool      // the caller's «not one story»
}

type storyLinkRow struct {
	storyLink
	ID    uuid.UUID
	Owner uuid.UUID
}

// storyEmployerCTEs are what tells an employer's credit (storyTx.Employer), from the caller's own
// bookings only: emp, the IBANs their payslip-linked credits came from; paid, whether they have any
// payslip link; sal, for a caller without payslips, their credits categorised as salary that this
// run can never recategorise (set by hand, or worded as pay), so that the signal does not hang on
// what the run itself writes and two runs agree. A signal is shared when the other member already
// sees it: a household-visible payslip-linked credit whose link is household-visible too or that is
// visibly categorised as salary (that reveals nothing of the private payslip), or a shared sal credit.
// MATERIALIZED: each is read once per booking; inlined, Postgres re-ran its scan of the household's
// links or bookings for every row (quadratic, and a plan estimate that switched JIT on).
var storyEmployerCTEs = `WITH emp AS MATERIALIZED (
	SELECT s.owner_id, upper(replace(s.counterparty_iban, ' ', '')) AS iban,
		bool_or(s.visibility = 'household' AND s.hidden_by IS NULL
			AND (e.visibility = 'household' OR s.category_key = 'income.salary')) AS shared
	FROM transactions s JOIN evidence_links e ON e.to_kind = 'transaction' AND e.to_id = s.id AND e.role = 'salary'
	WHERE s.owner_id = lh_user_id() AND s.amount > 0 AND COALESCE(s.counterparty_iban, '') <> ''
	GROUP BY 1, 2
), paid AS MATERIALIZED (
	SELECT DISTINCT s.owner_id FROM transactions s
	JOIN evidence_links e ON e.to_kind = 'transaction' AND e.to_id = s.id AND e.role = 'salary'
	WHERE s.owner_id = lh_user_id()
), sal AS MATERIALIZED (
	SELECT s.id, s.owner_id, upper(replace(s.counterparty_iban, ' ', '')) AS iban,
		(s.visibility = 'household' AND s.hidden_by IS NULL) AS shared
	FROM transactions s
	WHERE s.owner_id = lh_user_id() AND s.amount > 0 AND NOT s.is_transfer AND s.category_key = 'income.salary'
		AND (s.category_source IN ('user', 'user_rule') OR (s.category_source IN ('rule', 'merchant', 'knn', 'llm')
			AND ` + port.PayWordedSQL("s.purpose") + `))
		AND COALESCE(s.counterparty_iban, '') <> ''
) `

// storyTxColumns selects a storyTx (t: transactions, a: accounts; after storyEmployerCTEs): after
// the salary link and the own-account flag, whether the counterparty is the employer's IBAN, then
// whether payroll linked the booking as a payout's payback. A shared booking is the employer's only by
// a shared signal, and repays a payout only by a shared link: a private payslip must not shape what
// the other member sees of it. A booking hidden from some members is shared with nobody (hide.go).
const storyTxColumns = `t.id, t.owner_id, t.account_id, a.name, t.source, t.visibility = 'household' AND t.hidden_by IS NULL,
	t.booking_date, t.amount::text,
	t.currency, t.counterparty, COALESCE(t.display_name, ''), t.purpose, COALESCE(t.counterparty_iban, ''),
	COALESCE(t.creditor_id, ''), COALESCE(t.bank_tx_code, ''), COALESCE(t.mcc, ''), t.merchant_name, t.merchant_key,
	COALESCE(t.category_key, ''), COALESCE(t.category_source, ''),
	EXISTS (SELECT 1 FROM evidence_links e WHERE e.to_kind = 'transaction' AND e.to_id = t.id AND e.role = 'salary'),
	EXISTS (SELECT 1 FROM accounts o WHERE o.iban IS NOT NULL AND o.iban <> ''
		AND upper(replace(o.iban, ' ', '')) = upper(replace(t.counterparty_iban, ' ', ''))),
	COALESCE(t.counterparty_iban, '') <> '' AND (
		EXISTS (SELECT 1 FROM emp WHERE emp.owner_id = t.owner_id
			AND emp.iban = upper(replace(t.counterparty_iban, ' ', '')) AND (t.visibility <> 'household' OR t.hidden_by IS NOT NULL OR emp.shared))
		OR (NOT EXISTS (SELECT 1 FROM paid WHERE paid.owner_id = t.owner_id)
			AND EXISTS (SELECT 1 FROM sal WHERE sal.owner_id = t.owner_id AND sal.id <> t.id
				AND sal.iban = upper(replace(t.counterparty_iban, ' ', '')) AND (t.visibility <> 'household' OR t.hidden_by IS NOT NULL OR sal.shared)))),
	EXISTS (SELECT 1 FROM evidence_links e WHERE e.from_kind = 'payslip' AND e.to_kind = 'transaction'
		AND e.to_id = t.id AND e.role = '` + port.RoleRepaysPayout + `' AND e.owner_id = t.owner_id
		AND (t.visibility <> 'household' OR t.hidden_by IS NOT NULL OR e.visibility = 'household'))`

func scanStoryTx(r pgx.Row) (storyTx, error) {
	var t storyTx
	var amount string
	var src string
	var employer, linked bool
	if err := r.Scan(&t.ID, &t.OwnerID, &t.AccountID, &t.AccountName, &src, &t.Shared, &t.Date, &amount, &t.Currency, &t.Counterparty,
		&t.Display, &t.Purpose, &t.IBAN, &t.CreditorID, &t.BankCode, &t.MCC, &t.Merchant, &t.MerchantKey, &t.Category,
		&t.CatSource, &t.Salary, &t.Own, &employer, &linked); err != nil {
		return t, err
	}
	t.IBAN, t.Source = NormalizeIBAN(t.IBAN), TxSource(src)
	var err error
	if t.Amount, err = parseDecimal(amount); err != nil {
		return t, err
	}
	t.Employer = employer && t.credit() && !t.Salary
	// The payback of a negative payout: payroll linked it to the payslip, or (no link the caller may
	// use: no payslip in view, or a shared debit of a private payslip) it goes to the employer and says
	// it pays the tax on shares back.
	t.RepaysPayout = t.debit() && (linked || employer && port.EquityTaxWorded(t.Counterparty+" "+t.Purpose))
	return t, nil
}

// loadStoryTxs reads visible bookings that are not transfers between own accounts: the caller's
// own (ids nil) or the given ones.
func loadStoryTxs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]storyTx, error) {
	q := storyEmployerCTEs + `SELECT ` + storyTxColumns + ` FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE NOT t.is_transfer AND `
	var args []any
	if ids == nil {
		q += `t.owner_id = lh_user_id()`
	} else {
		q += `t.id = ANY($1)`
		args = append(args, ids)
	}
	rows, err := tx.Query(ctx, q+` ORDER BY t.booking_date, t.id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (storyTx, error) { return scanStoryTx(r) })
}

// visibleStoryLinks are the story links the caller sees (own and the household's), optionally
// only those touching ids.
func visibleStoryLinks(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]storyLinkRow, error) {
	q := `SELECT id, owner_id, from_id, to_id, role, COALESCE(confidence, 0)::float8, manual, visibility = 'household'
		FROM evidence_links WHERE from_kind = 'transaction' AND to_kind = 'transaction' AND role = ANY($1)`
	args := []any{storyRoles}
	if ids != nil {
		q += ` AND (from_id = ANY($2) OR to_id = ANY($2))`
		args = append(args, ids)
	}
	rows, err := tx.Query(ctx, q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (storyLinkRow, error) {
		var l storyLinkRow
		err := r.Scan(&l.ID, &l.Owner, &l.From, &l.To, &l.Role, &l.Confidence, &l.Manual, &l.Shared)
		return l, err
	})
}

func ownStoryMarks(ctx context.Context, tx pgx.Tx) ([]storyMark, error) {
	rows, err := tx.Query(ctx, `SELECT tx_id, kind, COALESCE(amount, 0)::text, counterparty, note, created_at,
			resolved_at IS NOT NULL
		FROM finance_story_marks WHERE owner_id = lh_user_id() ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (storyMark, error) {
		var m storyMark
		var amount string
		if err := r.Scan(&m.TxID, &m.Kind, &amount, &m.Counterparty, &m.Note, &m.Created, &m.Resolved); err != nil {
			return m, err
		}
		var err error
		m.Amount, err = parseDecimal(amount)
		return m, err
	})
}

func ownPeople(ctx context.Context, tx pgx.Tx) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT iban, name FROM finance_people WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var iban, name string
		if err := rows.Scan(&iban, &name); err != nil {
			return nil, err
		}
		out[iban] = name
	}
	return out, rows.Err()
}

func storyRejections(ctx context.Context, tx pgx.Tx) (map[pairKey]bool, error) {
	rows, err := tx.Query(ctx, `SELECT a_id, b_id FROM finance_link_rejections WHERE owner_id = lh_user_id() AND kind = 'story'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[pairKey]bool{}
	for rows.Next() {
		var a, b uuid.UUID
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[keyOf(a, b)] = true
	}
	return out, rows.Err()
}

// loadStoryWorld reads the caller's own bookings and everything about their stories.
func loadStoryWorld(ctx context.Context, tx pgx.Tx) (storyWorldDB, error) {
	w := storyWorldDB{txs: map[uuid.UUID]storyTx{}}
	var err error
	if w.own, err = loadStoryTxs(ctx, tx, nil); err != nil {
		return w, err
	}
	for _, t := range w.own {
		w.txs[t.ID] = t
	}
	if w.links, err = visibleStoryLinks(ctx, tx, nil); err != nil {
		return w, err
	}
	if w.marks, err = ownStoryMarks(ctx, tx); err != nil {
		return w, err
	}
	if w.people, err = ownPeople(ctx, tx); err != nil {
		return w, err
	}
	w.rejected, err = storyRejections(ctx, tx)
	return w, err
}

// storyTaskWork is what the run asks of the tasks port once its transaction committed.
type storyTaskWork struct {
	create []storyTaskNew
	close  []storyTaskKey
}

type storyTaskNew struct {
	storyID uuid.UUID
	key     string
	task    tasksport.NewTask
}

type storyTaskKey struct {
	storyID uuid.UUID
	key     string
}

// storyTaskDedupe is the to-do's dedupe key: one per story and expectation (its kind and since),
// so a later expectation of the same story gets a to-do of its own once the earlier one closed.
func storyTaskDedupe(storyID uuid.UUID, e StoryExpectation) string {
	return "finance.story:" + storyID.String() + ":" + e.Kind + ":" + e.Since.Format(time.DateOnly)
}

// RunStories runs the stories matcher for the caller.
func (s *Service) RunStories(ctx context.Context, sc scope.Scope) (StoryResult, error) {
	var res StoryResult
	var work storyTaskWork
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		res, work, err = s.storiesTx(ctx, tx, sc)
		return err
	})
	if err != nil {
		return res, err
	}
	n, err := s.syncStoryTasks(ctx, sc, work)
	res.Tasks = n
	return res, err
}

// storiesTx is one member's run inside their scope.
func (s *Service) storiesTx(ctx context.Context, tx pgx.Tx, sc scope.Scope) (StoryResult, storyTaskWork, error) {
	var res StoryResult
	var work storyTaskWork
	w, err := loadStoryWorld(ctx, tx)
	if err != nil {
		return res, work, err
	}
	var fixed []storyLink
	for _, l := range w.links {
		_, okA := w.txs[l.From]
		_, okB := w.txs[l.To]
		if l.Owner == sc.UserID && l.Manual && okA && okB && !w.rejected[l.key()] {
			fixed = append(fixed, l.storyLink)
		}
	}
	auto, _ := findStoryLinks(storyInput{Txs: w.own, Fixed: fixed, Rejected: w.rejected})
	want := append(fixed, auto...)
	for i := range want {
		want[i].Shared = w.txs[want[i].From].Shared && w.txs[want[i].To].Shared
	}
	if res.Links, err = syncStoryLinks(ctx, tx, sc, w.links, want); err != nil {
		return res, work, err
	}

	// Membership: one row per booking of a story, the story keyed by its anchor (or first booking).
	var alone []uuid.UUID
	for _, m := range w.marks {
		if m.Kind != markTask && !m.Resolved {
			alone = append(alone, m.TxID)
		}
	}
	// anchor is the purchase the booking nets against (net = purchase). A story of one booking
	// exists only because of the owner's private mark: its row is private (the other member learns
	// nothing of the mark) and it counts as it is.
	type member struct {
		story, anchor uuid.UUID
		net           string
		shared        bool
	}
	members := map[uuid.UUID]member{}
	today := calDay(s.clock.Now())
	var stories []Story
	for _, ids := range storyComponents(want, alone, w.txs) {
		st := deriveStory(ids, want, w.marks, w.txs, w.people, sc.UserID, today)
		stories = append(stories, st)
		for _, m := range st.Members {
			members[m.ID] = member{story: st.ID, anchor: m.netTo, net: m.net, shared: st.Shared}
		}
	}
	rows, err := tx.Query(ctx, `SELECT id, tx_id, story_id, COALESCE(anchor_tx_id, '00000000-0000-0000-0000-000000000000'),
			net, visibility = 'household' FROM finance_story_members WHERE owner_id = lh_user_id()`)
	if err != nil {
		return res, work, err
	}
	type haveRow struct {
		id, tx uuid.UUID
		m      member
	}
	have, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (haveRow, error) {
		var h haveRow
		err := r.Scan(&h.id, &h.tx, &h.m.story, &h.m.anchor, &h.m.net, &h.m.shared)
		return h, err
	})
	if err != nil {
		return res, work, err
	}
	seen := map[uuid.UUID]bool{}
	for _, h := range have {
		m, ok := members[h.tx]
		switch {
		case !ok:
			if _, err := tx.Exec(ctx, `DELETE FROM finance_story_members WHERE id = $1`, h.id); err != nil {
				return res, work, err
			}
			res.Members++
		case m != h.m:
			if _, err := tx.Exec(ctx, `UPDATE finance_story_members SET story_id = $2, anchor_tx_id = $3, net = $4,
				visibility = $5 WHERE id = $1`, h.id, m.story, nullUUID(m.anchor), m.net, string(visOf(m.shared))); err != nil {
				return res, work, err
			}
			res.Members++
		}
		seen[h.tx] = true
	}
	for id, m := range members {
		if seen[id] {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO finance_story_members (owner_id, household_id, visibility, tx_id, story_id,
				anchor_tx_id, net) VALUES ($1, $2, $3, $4, $5, $6, $7)`, sc.UserID, sc.HouseholdID, string(visOf(m.shared)), id,
			m.story, nullUUID(m.anchor), m.net); err != nil {
			return res, work, err
		}
		res.Members++
	}

	if res.Categorized, err = s.storyCategories(ctx, tx, sc, w, want); err != nil {
		return res, work, err
	}
	work = storyTasksPlan(stories, w.marks, w.txs, today, storyLocale(ctx, tx))
	return res, work, nil
}

func nullUUID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

// syncStoryLinks makes the caller's story links in evidence_links match want.
func syncStoryLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, have []storyLinkRow, want []storyLink) (int, error) {
	type k struct {
		from, to uuid.UUID
		role     string
	}
	wantBy := map[k]storyLink{}
	for _, l := range want {
		wantBy[k{l.From, l.To, l.Role}] = l
	}
	n := 0
	seen := map[k]bool{}
	for _, h := range have {
		if h.Owner != sc.UserID {
			continue
		}
		key := k{h.From, h.To, h.Role}
		w, ok := wantBy[key]
		if !ok || seen[key] {
			if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE id = $1`, h.ID); err != nil {
				return n, err
			}
			n++
			continue
		}
		seen[key] = true
		conf := round3(w.Confidence)
		if w.Manual {
			conf = 1
		}
		if w.Shared != h.Shared || w.Manual != h.Manual || conf != round3(h.Confidence) {
			if _, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = $2, confidence = $3, manual = $4 WHERE id = $1`,
				h.ID, string(visOf(w.Shared)), conf, w.Manual); err != nil {
				return n, err
			}
			n++
		}
	}
	for key, w := range wantBy {
		if seen[key] {
			continue
		}
		conf := round3(w.Confidence)
		if w.Manual {
			conf = 1
		}
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
				to_id, role, confidence, manual) VALUES ($1, $2, $3, 'transaction', $4, 'transaction', $5, $6, $7, $8)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO UPDATE
			SET visibility = EXCLUDED.visibility, confidence = EXCLUDED.confidence, manual = EXCLUDED.manual`,
			sc.UserID, sc.HouseholdID, string(visOf(w.Shared)), w.From, w.To, w.Role, conf, w.Manual); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// storyCategories gives a person's or the employer's reimbursement income.reimbursement (and an
// employer's credit that says it pays back expenses, linked or not: it is no salary), the
// transfers of a P2P reversal or loan transfers.people, and a debit paying back a payslip's
// negative payout taxes.equity_wage_tax, unless a person (or their rule, or the pairing) decided;
// bookings the run categorised before and that no longer are in such a link go back to the
// categoriser.
func (s *Service) storyCategories(ctx context.Context, tx pgx.Tx, sc scope.Scope, w storyWorldDB, links []storyLink) (int, error) {
	// A shared booking takes a category from a shared link only: one from a link with a private
	// end would tell the other member that a matching private booking exists.
	may := func(l storyLink, id uuid.UUID) bool { return l.Shared || !w.txs[id].Shared }
	want := map[uuid.UUID]string{}
	for _, l := range links {
		if cr := w.txs[l.To]; l.Role == RoleReimbursedBy && (cr.isP2P() || cr.employerReimbursable()) && may(l, l.To) {
			want[l.To] = catReimbursement
		}
	}
	// An employer's credit worded as expenses is no salary even without its purchase (a shared one is
	// the employer's only by shared signals, storyTxColumns).
	for _, t := range w.own {
		if t.employerReimbursable() && port.EmployerExpenseWorded(t.Purpose) {
			want[t.ID] = catReimbursement
		}
	}
	for _, l := range links {
		if l.Role != RoleReturnedTo {
			continue
		}
		for _, id := range []uuid.UUID{l.From, l.To} {
			if _, ok := want[id]; !ok && w.txs[id].isP2P() && may(l, id) {
				want[id] = catP2P
			}
		}
	}
	// A debit that pays the employer back a payslip's negative payout (payroll's repays_payout link)
	// is the vest's wage tax the cash pay did not cover: no salary, no reimbursement, whatever story
	// it is in.
	for _, t := range w.own {
		if t.RepaysPayout {
			want[t.ID] = catEquityWageTax
		}
	}
	now := s.clock.Now()
	n, reset := 0, false
	for _, t := range w.own {
		cat, ok := want[t.ID]
		switch {
		case ok && t.Category != cat && (t.CatSource == "" || t.CatSource == string(SourceStory) ||
			t.CatSource == string(SourceHardRule) || t.CatSource == string(SourceMerchant) || t.CatSource == string(SourceKNN) ||
			t.CatSource == string(SourceLLM)):
			ct, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = 'story', category_confidence = 0.9,
				category_rule_id = NULL, category_model = NULL, suggested_category = NULL, needs_review = false,
				tax_tag = CASE WHEN tax_tag_manual THEN tax_tag END, categorized_at = $3
				WHERE id = $1 AND owner_id = lh_user_id() AND pre_pair IS NULL AND NOT is_transfer
					AND NOT EXISTS (SELECT 1 FROM finance_merchant_noauto n WHERE n.owner_id = lh_user_id()
						AND ((n.field = 'merchant' AND lower(n.value) = lower(transactions.merchant_key))
							OR (n.field = 'counterparty' AND lower(n.value) = lower(transactions.counterparty))))`,
				t.ID, cat, now) // §9.66: never guess for the person's listed merchants
			if err != nil {
				return n, err
			}
			if ct.RowsAffected() == 0 {
				continue
			}
			n++
			vis := scope.Private
			if t.Shared {
				vis = scope.Household
			}
			if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: t.ID, owner: sc.UserID, hh: sc.HouseholdID, vis: vis},
				KindTxCategorized, "system", map[string]any{"category": cat, "source": string(SourceStory)}); err != nil {
				return n, err
			}
		case !ok && t.CatSource == string(SourceStory):
			if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = NULL, category_source = NULL,
				category_confidence = NULL, categorized_at = NULL, tax_tag = CASE WHEN tax_tag_manual THEN tax_tag END
				WHERE id = $1 AND owner_id = lh_user_id() AND category_source = 'story'`, t.ID); err != nil {
				return n, err
			}
			n++
			reset = true
		}
	}
	if reset {
		if _, err := s.jobs.InsertTx(ctx, tx, CategorizeArgs{ScopedArgs: jobs.Scoped(sc)}, nil); err != nil {
			return n, err
		}
	}
	return n, nil
}

// storyTasksPlan decides which to-dos to create (a refund or a person's debt overdue: one open
// to-do per story, and none again for an expectation whose to-do was already closed) and which
// to close (nothing is waited for any more).
func storyTasksPlan(stories []Story, marks []storyMark, txs map[uuid.UUID]storyTx, today time.Time, locale string) storyTaskWork {
	var work storyTaskWork
	taskOf := map[uuid.UUID]storyMark{}
	for _, m := range marks {
		if m.Kind == markTask {
			taskOf[m.TxID] = m
		}
	}
	due := map[uuid.UUID]bool{}
	for _, st := range stories {
		if st.Status != StoryOpen {
			continue
		}
		for _, e := range st.Expectations {
			if !e.Overdue || e.Kind == ExpectShare {
				continue
			}
			due[st.ID] = true
			key := storyTaskDedupe(st.ID, e)
			if m, ok := taskOf[st.ID]; ok && (!m.Resolved || m.Note == key) {
				break
			}
			if _, ok := txs[st.ID]; !ok {
				break
			}
			title, notes := storyTaskText(e, st, locale)
			d := today
			work.create = append(work.create, storyTaskNew{storyID: st.ID, key: key,
				task: tasksport.NewTask{Title: title, Notes: notes, Due: &d, SourceKind: SubjectTransaction, SourceID: st.ID,
					DedupeKey: key, Visibility: scope.Private}})
			break
		}
	}
	for id, m := range taskOf {
		if !m.Resolved && !due[id] {
			work.close = append(work.close, storyTaskKey{storyID: id, key: m.Note})
		}
	}
	return work
}

// storyLocale is the UI language of the member the run is for: en unless the stored one is ru.
func storyLocale(ctx context.Context, tx pgx.Tx) string {
	var l string
	if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l); err != nil || l != "ru" {
		return "en"
	}
	return "ru"
}

// storyTaskText is the to-do's title and notes in locale (Russian amounts with a decimal comma).
func storyTaskText(e StoryExpectation, st Story, locale string) (string, string) {
	who := truncate(firstNonEmpty(e.Counterparty, st.Title, "?"), 80)
	if locale != "ru" {
		amount := "€" + e.Amount.StringFixed(2)
		if e.Kind == ExpectOwed {
			return fmt.Sprintf("Remind %s: owes %s", who, amount),
				"Story «" + truncate(st.Title, 80) + "»: the money has not arrived yet. Money → Stories."
		}
		return fmt.Sprintf("Check the refund of %s from %s", amount, who),
			"Story «" + truncate(st.Title, 80) + "»: refund expected since " + e.Since.Format("02.01.2006") + ". Money → Stories."
	}
	amount := strings.Replace(e.Amount.StringFixed(2), ".", ",", 1) + " €"
	if e.Kind == ExpectOwed {
		return fmt.Sprintf("Напомнить: %s — долг %s", who, amount),
			"История «" + truncate(st.Title, 80) + "»: деньги пока не пришли. Деньги → Истории."
	}
	return fmt.Sprintf("Проверить возврат %s от %s", amount, who),
		"История «" + truncate(st.Title, 80) + "»: ждём возврат с " + e.Since.Format("02.01.2006") + ". Деньги → Истории."
}

// syncStoryTasks creates and closes the to-dos the run planned (after its transaction committed:
// the tasks port runs its own).
func (s *Service) syncStoryTasks(ctx context.Context, sc scope.Scope, work storyTaskWork) (int, error) {
	if s.cfg.StoryTasks == nil {
		return 0, nil
	}
	n := 0
	for _, c := range work.create {
		if _, _, err := s.cfg.StoryTasks.CreateTask(ctx, sc, c.task); err != nil {
			return n, err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO finance_story_marks (owner_id, household_id, tx_id, kind, note)
				VALUES ($1, $2, $3, 'task', $4) ON CONFLICT (owner_id, tx_id, kind) DO UPDATE
					SET note = EXCLUDED.note, resolved_at = NULL`,
				sc.UserID, sc.HouseholdID, c.storyID, c.key)
			return err
		}); err != nil {
			return n, err
		}
		n++
	}
	for _, c := range work.close {
		if _, err := s.cfg.StoryTasks.CloseTask(ctx, sc, c.key); err != nil {
			return n, err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE finance_story_marks SET resolved_at = now()
				WHERE owner_id = lh_user_id() AND tx_id = $1 AND kind = 'task' AND resolved_at IS NULL`, c.storyID)
			return err
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// StoryArgs runs the stories matcher for one member, in their scope. Idempotent (a full
// recompute); queued after every pairing run, so imports, account changes and the daily upkeep
// (the backfill after a deploy) reach it.
type StoryArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (StoryArgs) Kind() string { return "finance.stories" }

// InsertOpts implements river.JobArgsWithInsertOpts: one queued or running run per member.
func (StoryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// StoryWorker runs StoryArgs.
type StoryWorker struct {
	river.WorkerDefaults[StoryArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *StoryWorker) Timeout(*river.Job[StoryArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *StoryWorker) Work(ctx context.Context, job *river.Job[StoryArgs]) error {
	if _, err := w.svc.RunStories(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("stories run failed", err)
	}
	return nil
}

// queueStories enqueues the caller's stories run (after a pairing run).
func (s *Service) queueStories(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := s.jobs.InsertTx(ctx, tx, StoryArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		return err
	})
}

// payrollSalaryChecked is payroll's event of a payslip's salary match changing, the debit that pays
// back a negative payout (its repays_payout link) included: the stories run categorises by those
// links and tells the employer's credits by the salary links, so it runs again for the payslip's
// owner (their own bookings only, like every stories run).
const payrollSalaryChecked = "payroll.salary_checked"

// StoryHandler queues the owner's stories run after payroll's salary matching changed something.
type StoryHandler struct {
	db  ModuleDB
	ins JobClient
}

// Name implements events.Handler.
func (h *StoryHandler) Name() string { return "finance.stories" }

// HandleEvent implements events.Handler.
func (h *StoryHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if e.Kind != payrollSalaryChecked || e.OwnerID == uuid.Nil {
		return nil
	}
	sc := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := h.ins.InsertTx(ctx, tx, StoryArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		return err
	})
}
