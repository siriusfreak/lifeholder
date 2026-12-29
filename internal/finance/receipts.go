package finance

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Receipts ↔ transactions (the «Чеки и счета» tab). The matcher's verdict per receipt lives in
// finance_receipt_matches and its links in evidence_links (mail_extraction or document →
// transaction), both in the RECEIPT OWNER's scope with the receipt's visibility — a link is
// household only when its booking is shared too (a link with a private end is private): the
// spouse sees a shared account's booking but never a link to — or a count of — the owner's
// private receipts. Matching runs per member, over their own mail receipts and documents
// (docmatch.go) and every transaction they see.

// TaskCreator is the tasks port finance uses for «pay this invoice» to-dos (tasks/port.Creator and
// tasks/port.Closer: a to-do is closed once its invoice is paid).
type TaskCreator interface {
	tasksport.Creator
	tasksport.Closer
}

// Task states of an invoice's «pay by» to-do (finance_receipt_matches.task_state).
const (
	taskOpen   = "open"
	taskClosed = "closed"
)

// PaidMethod is how a receipt was paid when no bank transaction shows it.
type PaidMethod string

// Paid methods.
const (
	PaidCash  PaidMethod = "cash"
	PaidCard  PaidMethod = "card"
	PaidOther PaidMethod = "other"
)

// Valid reports whether m is a known method.
func (m PaidMethod) Valid() bool { return m == PaidCash || m == PaidCard || m == PaidOther }

// TxRef is the short form of a transaction shown next to a receipt.
type TxRef struct {
	ID          uuid.UUID
	BookingDate time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	AccountName string
	Role        string
	Confidence  float64
	// Shared: the booking is household-visible.
	Shared bool
}

// Receipt is one receipt, invoice or order with its payment status, as the viewer may see it.
type Receipt struct {
	mailport.Payable
	// Source is mail or document; DocumentSource the document's origin (drive, upload, gmail).
	Source         string
	DocumentSource string
	Status         string
	Manual         bool
	PaidMethod     PaidMethod
	Reason         string
	Confidence     *float64
	DueOn          *time.Time
	Links          []TxRef
	Candidates     []TxRef
}

// ReceiptFilter narrows the list.
type ReceiptFilter struct {
	Scope    ListScope
	From, To *time.Time
	Status   string
	Kind     string
	// Source narrows to mail or document receipts ("" = both).
	Source string
	Query  string
	IDs    []uuid.UUID
}

// ReceiptCounts are the list's totals per status (before the status filter).
type ReceiptCounts struct {
	Matched, Unmatched, PaidOther, Awaiting int
}

// ReceiptList is the filtered list plus counts.
type ReceiptList struct {
	Items  []Receipt
	Counts ReceiptCounts
	// Truncated: more items matched than the list returns.
	Truncated bool
}

// maxReceiptList bounds one list response; the counts still cover everything.
const maxReceiptList = 1000

// ReceiptService holds the matching use cases.
type ReceiptService struct {
	db     DB
	pub    events.Publisher
	jobs   Inserter
	src    mailport.Payables
	docs   DocumentPayables
	tasks  TaskCreator
	clock  clock.Clock
	loc    *time.Location
	logger *slog.Logger
}

// NewReceiptService builds the service. src nil turns the feature off (empty lists); tasks may be
// nil (no invoice to-dos).
func NewReceiptService(db DB, pub events.Publisher, ins Inserter, src mailport.Payables, tasks TaskCreator, c clock.Clock,
	loc *time.Location, logger *slog.Logger) *ReceiptService {
	if loc == nil {
		loc = time.UTC
	}
	return &ReceiptService{db: db, pub: pub, jobs: ins, src: src, tasks: tasks, clock: c, loc: loc, logger: logger}
}

// today is the household's calendar day.
func (r *ReceiptService) today() time.Time {
	n := r.clock.Now().In(r.loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// docDate is the payable's effective day: the stated date, the day the email arrived, else the day
// it was extracted.
func docDate(p mailport.Payable) time.Time {
	if d := p.Date(); d != nil {
		return *d
	}
	c := p.CreatedAt.UTC()
	return time.Date(c.Year(), c.Month(), c.Day(), 0, 0, 0, 0, time.UTC)
}

// ---- storage ----

type matchRow struct {
	ExtractionID uuid.UUID
	Source       string
	Kind         string
	Visibility   scope.Visibility
	OwnerID      uuid.UUID
	Status       string
	Manual       bool
	PaidMethod   PaidMethod
	Reason       string
	Confidence   *float64
	Candidates   []matchCandidate
	DueOn        *time.Time
	TaskState    string
}

func loadMatchRows(ctx context.Context, tx pgx.Tx, ownOnly bool, ids []uuid.UUID) (map[uuid.UUID]matchRow, error) {
	var idArg any
	if ids != nil {
		idArg = ids
	}
	rows, err := tx.Query(ctx, `SELECT extraction_id, source, kind, visibility, owner_id, status, manual, COALESCE(paid_method, ''),
		COALESCE(reason, ''), confidence::float8, candidates, due_on, COALESCE(task_state, '') FROM finance_receipt_matches
		WHERE (NOT $1 OR owner_id = lh_user_id()) AND ($2::uuid[] IS NULL OR extraction_id = ANY($2))`, ownOnly, idArg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]matchRow{}
	for rows.Next() {
		var m matchRow
		var vis, method string
		var cands []byte
		if err := rows.Scan(&m.ExtractionID, &m.Source, &m.Kind, &vis, &m.OwnerID, &m.Status, &m.Manual, &method, &m.Reason,
			&m.Confidence, &cands, &m.DueOn, &m.TaskState); err != nil {
			return nil, err
		}
		m.Visibility, m.PaidMethod = scope.Visibility(vis), PaidMethod(method)
		if err := json.Unmarshal(cands, &m.Candidates); err != nil {
			return nil, err
		}
		out[m.ExtractionID] = m
	}
	return out, rows.Err()
}

type storedLink struct {
	FromKind   string
	From       uuid.UUID
	To         uuid.UUID
	Role       string
	Confidence float64
	Visibility scope.Visibility
}

// loadLinks reads receipt → transaction links (of mail extractions and documents) visible to the
// caller (ownOnly: the caller's own). from / to narrow by receipt or transaction ids.
func loadLinks(ctx context.Context, tx pgx.Tx, ownOnly bool, from, to []uuid.UUID) ([]storedLink, error) {
	var fromArg, toArg any
	if from != nil {
		fromArg = from
	}
	if to != nil {
		toArg = to
	}
	rows, err := tx.Query(ctx, `SELECT from_kind, from_id, to_id, role, COALESCE(confidence, 0)::float8, visibility FROM evidence_links
		WHERE from_kind IN ('mail_extraction', 'document') AND to_kind = 'transaction' AND role IN ('payment', 'refund')
		  AND (NOT $1 OR owner_id = lh_user_id())
		  AND ($2::uuid[] IS NULL OR from_id = ANY($2)) AND ($3::uuid[] IS NULL OR to_id = ANY($3))
		ORDER BY from_id, role, to_id`, ownOnly, fromArg, toArg)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (storedLink, error) {
		var l storedLink
		var vis string
		err := r.Scan(&l.FromKind, &l.From, &l.To, &l.Role, &l.Confidence, &vis)
		l.Visibility = scope.Visibility(vis)
		return l, err
	})
}

func upsertMatchRow(ctx context.Context, tx pgx.Tx, sc scope.Scope, m matchRow, at time.Time) error {
	cands := m.Candidates
	if cands == nil {
		cands = []matchCandidate{}
	}
	raw, err := json.Marshal(cands)
	if err != nil {
		return err
	}
	source := m.Source
	if source == "" {
		source = SourceMail
	}
	_, err = tx.Exec(ctx, `INSERT INTO finance_receipt_matches (owner_id, household_id, visibility, extraction_id, kind,
			status, manual, paid_method, reason, confidence, candidates, due_on, checked_at, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (owner_id, extraction_id) DO UPDATE SET visibility = EXCLUDED.visibility, kind = EXCLUDED.kind,
			status = EXCLUDED.status, manual = EXCLUDED.manual, paid_method = EXCLUDED.paid_method, reason = EXCLUDED.reason,
			confidence = EXCLUDED.confidence, candidates = EXCLUDED.candidates, due_on = EXCLUDED.due_on,
			checked_at = EXCLUDED.checked_at`,
		sc.UserID, sc.HouseholdID, string(m.Visibility), m.ExtractionID, m.Kind, m.Status, m.Manual,
		nullable(string(m.PaidMethod)), nullable(m.Reason), m.Confidence, raw, m.DueOn, at, source)
	return err
}

// replaceLinks swaps the caller's links of one receipt (kind: mail_extraction or document) for
// links, each stored with its own visibility (linkVisibility).
func replaceLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, id uuid.UUID, links []matchLink) error {
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = $2
		AND from_id = $1 AND to_kind = 'transaction' AND role IN ('payment', 'refund')`, id, kind); err != nil {
		return err
	}
	for _, l := range links {
		vis := l.Visibility
		if vis == "" {
			vis = scope.Private
		}
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id,
				to_kind, to_id, role, confidence) VALUES ($1, $2, $3, $4, $5, 'transaction', $6, $7, $8)
			ON CONFLICT DO NOTHING`, sc.UserID, sc.HouseholdID, string(vis), kind, id, l.TxID, l.Role, l.Confidence); err != nil {
			return err
		}
	}
	return nil
}

// linkVisibility: a link is household only when the receipt and the booking both are.
func linkVisibility(receipt scope.Visibility, txShared bool) scope.Visibility {
	if receipt == scope.Household && txShared {
		return scope.Household
	}
	return scope.Private
}

// withVisibility sets each link's visibility from the receipt's and its booking's.
func withVisibility(links []matchLink, receipt scope.Visibility, shared map[uuid.UUID]bool) []matchLink {
	out := make([]matchLink, len(links))
	for i, l := range links {
		l.Visibility = linkVisibility(receipt, shared[l.TxID])
		out[i] = l
	}
	return out
}

// deleteMatch drops the caller's verdict and links of one receipt (of either source).
func deleteMatch(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind IN ('mail_extraction', 'document')
		AND from_id = $1 AND to_kind = 'transaction' AND role IN ('payment', 'refund')`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM finance_receipt_matches WHERE owner_id = lh_user_id() AND extraction_id = $1`, id)
	return err
}

// matchTxs loads every transaction the caller sees that could pay something (internal transfers
// excluded). A code text («Kartenzahlung …1234») is no name.
func matchTxs(ctx context.Context, tx pgx.Tx) ([]matchTx, error) {
	rows, err := tx.Query(ctx, `SELECT t.id, t.booking_date, t.value_date, t.amount::text, t.currency,
		CASE WHEN t.display_name_source IN ('counterparty', 'iban', 'party') THEN t.display_name ELSE t.counterparty END,
		t.merchant_name, t.purpose, COALESCE(upper(replace(t.counterparty_iban, ' ', '')), ''),
		COALESCE(t.end_to_end_id, '') || ' ' || COALESCE(t.mandate_ref, ''), t.visibility = 'household' AND t.hidden_by IS NULL,
		a.kind, a.name,
		COALESCE(upper(t.bank_tx_code), '')
		FROM transactions t JOIN accounts a ON a.id = t.account_id WHERE NOT t.is_transfer ORDER BY t.booking_date, t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []matchTx
	for rows.Next() {
		var t matchTx
		var amount, refs, accKind, accName, code string
		if err := rows.Scan(&t.ID, &t.Date, &t.Value, &amount, &t.Currency, &t.Name, &t.Merchant, &t.Purpose, &t.IBAN,
			&refs, &t.Shared, &accKind, &accName, &code); err != nil {
			return nil, err
		}
		if t.Amount, err = parseDecimal(amount); err != nil {
			return nil, err
		}
		if t.Value != nil && t.Value.Equal(t.Date) {
			t.Value = nil
		}
		t.RefText = foldRef(t.Purpose + " " + refs)
		t.Cards = txCards(t.Purpose+" "+t.Name, accKind, accName)
		t.Cash = accKind == string(KindCash)
		// A card purchase: on a card account, by its transaction code (Klarna's CARD_TRANSACTION,
		// ISO PMNT-CCRD-…), or a masked card in a checking account's purpose. A pay-later account's
		// balance movements are no card purchases.
		t.Card = accKind == string(KindCard) || strings.Contains(code, "CARD") || strings.Contains(code, "CCRD") ||
			cardInText.MatchString(t.Purpose)
		out = append(out, t)
	}
	return out, rows.Err()
}

// txRefs loads the short form of the transactions the caller sees among ids.
func txRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]TxRef, error) {
	out := map[uuid.UUID]TxRef{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT t.id, t.booking_date, t.amount::text, t.currency,
		COALESCE(NULLIF(t.merchant_name, ''), NULLIF(t.display_name, ''), NULLIF(t.counterparty, ''), left(t.purpose, 60)), a.name,
		t.visibility = 'household' AND t.hidden_by IS NULL
		FROM transactions t JOIN accounts a ON a.id = t.account_id WHERE t.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r TxRef
		var amount string
		if err := rows.Scan(&r.ID, &r.BookingDate, &amount, &r.Currency, &r.Name, &r.AccountName, &r.Shared); err != nil {
			return nil, err
		}
		if r.Amount, err = parseDecimal(amount); err != nil {
			return nil, err
		}
		out[r.ID] = r
	}
	return out, rows.Err()
}

// lockMatching serialises matching runs, manual changes and visibility changes (mail's share hook)
// of one member's receipts. A run reads the extractions only once it holds the lock, so a share or
// unshare either lands before the read or waits and then rewrites what the run stored.
func lockMatching(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('finance.receipts:' || $1::text, 0))`, user)
	return err
}

// lockMatchingTx takes the caller's matching lock inside another module's transaction (the share
// hooks of mail and documents).
func lockMatchingTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('finance.receipts:' || lh_user_id()::text, 0))`)
	return err
}

// ---- matching ----

// Match runs the matcher over sc's own receipts, invoices and orders against every transaction sc
// sees, stores what changed (verdicts, links, events) and creates «pay by» to-dos for invoices
// awaiting payment. Rows set by a person are left alone. It returns how many verdicts changed.
func (r *ReceiptService) Match(ctx context.Context, sc scope.Scope) (int, error) {
	n, _, err := r.match(ctx, sc)
	return n, err
}

// match is Match, also returning the database time the run started (see NewerInput).
func (r *ReceiptService) match(ctx context.Context, sc scope.Scope) (int, time.Time, error) {
	var start time.Time
	if r.src == nil {
		return 0, start, nil
	}
	if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&start)
	}); err != nil {
		return 0, start, err
	}
	changed := 0
	var awaiting []mailport.Payable
	var locale string
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := lockMatching(ctx, tx, sc.UserID); err != nil {
			return err
		}
		// Read under the lock: the visibility stored with verdicts and links is the receipt's
		// current one (mail's and documents' share hooks take the same lock).
		docs, err := r.ownPayables(ctx, sc, true)
		if err != nil {
			return err
		}
		byID := make(map[uuid.UUID]rcItem, len(docs))
		for _, p := range docs {
			byID[p.ID] = p
		}
		if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale); err != nil {
			return err
		}
		txs, err := matchTxs(ctx, tx)
		if err != nil {
			return err
		}
		shared := make(map[uuid.UUID]bool, len(txs))
		for _, t := range txs {
			shared[t.ID] = t.Shared
		}
		existing, err := loadMatchRows(ctx, tx, true, nil)
		if err != nil {
			return err
		}
		// Receipt photos taken with cash entries become manual matches once extracted (cash.go).
		claimed, err := applyCashClaims(ctx, tx, sc, byID, existing, shared, r.clock.Now())
		if err != nil {
			return err
		}
		for _, p := range claimed {
			changed++
			if err := r.publish(ctx, tx, sc, p.Source, p.ID, p.Visibility, ReceiptMatched); err != nil {
				return err
			}
		}
		links, err := loadLinks(ctx, tx, true, nil, nil)
		if err != nil {
			return err
		}
		aliases, err := loadLearnedAliases(ctx, tx)
		if err != nil {
			return err
		}
		linksOf := map[uuid.UUID][]matchLink{}
		kindOf := map[uuid.UUID]string{}
		for _, l := range links {
			linksOf[l.From] = append(linksOf[l.From], matchLink{TxID: l.To, Role: l.Role, Confidence: l.Confidence,
				Visibility: l.Visibility})
			kindOf[l.From] = l.FromKind
		}
		// Links or verdicts of a manual decision whose visibility drifted from the receipt's and
		// its bookings' (e.g. an older run stored a stale one, or an account was shared) follow it,
		// like the share hooks would.
		for _, p := range docs {
			m, ok := existing[p.ID]
			if !ok || !m.Manual {
				continue
			}
			want := withVisibility(linksOf[p.ID], p.Visibility, shared)
			if m.Visibility != p.Visibility || !linksEqual(linksOf[p.ID], want) {
				if err := setDerivedVisibility(ctx, tx, fromKind(p.Source), p.ID, p.Visibility); err != nil {
					return err
				}
				linksOf[p.ID] = want
			}
		}
		accounts, err := pairAccounts(ctx, tx)
		if err != nil {
			return err
		}
		// Bookings of a connected PayPal wallet or card account carry the real merchant; the bank
		// side of such payments is a transfer (pairing.go) and out of the candidates.
		in := matchInput{Today: r.today(), Claimed: map[uuid.UUID]map[string]bool{}, Hints: map[uuid.UUID]string{},
			Connected: connectedPayment(accounts), Aliases: aliases}
		docAt := map[uuid.UUID]int{}
		for _, p := range docs {
			if m, ok := existing[p.ID]; ok && m.Manual {
				// A person decided; a manual match whose transactions all disappeared is reopened.
				gone := m.Status == ReceiptMatched && len(linksOf[p.ID]) > 0
				for _, l := range linksOf[p.ID] {
					if _, visible := shared[l.TxID]; visible {
						gone = false
						if in.Claimed[l.TxID] == nil {
							in.Claimed[l.TxID] = map[string]bool{}
						}
						in.Claimed[l.TxID][p.Kind] = true
					}
				}
				if !gone {
					continue
				}
			}
			if p.Source == SourceDocument && p.PaymentHint != "" {
				in.Hints[p.ID] = p.PaymentHint
			}
			docAt[p.ID] = len(in.Docs)
			in.Docs = append(in.Docs, docOf(p))
		}
		in.Txs = txs
		results := matchPayables(in)
		// The payment method, the card and «paid already» only matter for a mail receipt nobody
		// could match surely: read them from those mails only (a body scan), then decide again.
		var needHints []uuid.UUID
		for _, res := range results {
			if byID[res.DocID].Source == SourceMail && (res.Status == ReceiptUnmatched || res.Status == ReceiptAwaiting) {
				needHints = append(needHints, res.DocID)
			}
		}
		if len(needHints) > 0 {
			hinted, err := r.src.Payables(ctx, sc, mailport.PayableFilter{OwnOnly: true, IDs: needHints, WithHints: true})
			if err != nil {
				return err
			}
			again := false
			for _, p := range hinted {
				i, ok := docAt[p.ID]
				if !ok {
					continue
				}
				if p.PaymentHint != "" {
					in.Hints[p.ID] = p.PaymentHint
					again = true
				}
				if p.CardLast4 != "" || p.PaidStated {
					in.Docs[i].CardLast4, in.Docs[i].PaidStated = p.CardLast4, p.PaidStated
					again = true
				}
			}
			if again {
				results = matchPayables(in)
			}
		}
		now := r.clock.Now()
		for _, res := range results {
			p := byID[res.DocID]
			kind := fromKind(p.Source)
			row := matchRow{ExtractionID: p.ID, Source: p.Source, Kind: p.Kind, Visibility: p.Visibility, Status: res.Status,
				Reason: res.Reason, Candidates: res.Candidates, DueOn: p.DueOn}
			if res.Status == ReceiptMatched {
				c := res.Confidence
				row.Confidence = &c
			}
			want := withVisibility(res.Links, p.Visibility, shared)
			old, had := existing[p.ID]
			sameRow := had && !old.Manual && old.Status == row.Status && old.Reason == row.Reason && old.Source == row.Source &&
				old.Visibility == row.Visibility && slices.Equal(old.Candidates, row.Candidates) && sameDate(old.DueOn, row.DueOn) &&
				floatPtrEq(old.Confidence, row.Confidence)
			sameLinks := linksEqual(linksOf[p.ID], want) && (len(want) == 0 || kindOf[p.ID] == kind)
			// «Pay by» to-dos: mail invoices not due yet, and ones just overdue (a run after the due
			// date must not skip them); never for a direct debit, which pays itself, nor for a
			// document (the tasks module plans those from the document's deadline). Once per invoice:
			// a to-do the owner deleted stays deleted.
			recentlyDue := row.Reason == ReasonUnpaidInvoice && p.DueOn != nil && !p.DueOn.Before(in.Today.AddDate(0, 0, -14))
			if p.Source == SourceMail && (row.Status == ReceiptAwaiting || recentlyDue) && p.DueOn != nil &&
				in.Hints[p.ID] != mailport.HintDebit && old.TaskState == "" {
				awaiting = append(awaiting, p.Payable)
			}
			if sameRow && sameLinks {
				continue
			}
			if err := upsertMatchRow(ctx, tx, sc, row, now); err != nil {
				return err
			}
			if !sameLinks {
				if err := replaceLinks(ctx, tx, sc, kind, p.ID, want); err != nil {
					return err
				}
			}
			if !had || old.Status != row.Status || !sameLinks {
				changed++
				if err := r.publish(ctx, tx, sc, p.Source, p.ID, p.Visibility, row.Status); err != nil {
					return err
				}
			}
		}
		// Verdicts and links of receipts that are gone (deleted, lost their total, or a document
		// that turned out to be a mail receipt's attachment) go too, a person's decisions
		// included: nothing is left to show them on.
		gone := map[uuid.UUID]bool{}
		for id := range existing {
			if _, ok := byID[id]; !ok {
				gone[id] = true
			}
		}
		for id := range linksOf {
			if _, ok := byID[id]; !ok {
				gone[id] = true
			}
		}
		for id := range gone {
			if err := deleteMatch(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, start, err
	}
	if err := r.invoiceTasks(ctx, sc, locale, awaiting); err != nil {
		return changed, start, err
	}
	if err := r.closeInvoiceTasks(ctx, sc); err != nil {
		return changed, start, err
	}
	return changed, start, nil
}

// docOf is a payable as the matcher sees it.
func docOf(p rcItem) matchDoc {
	d := matchDoc{ID: p.ID, Kind: p.Kind, Merchant: p.Merchant, Total: p.Total, Currency: p.Currency, Date: docDate(p.Payable),
		Due: p.DueOn, Items: itemAmounts(p.Items), IBANs: p.IBANs, CardLast4: p.CardLast4, PaidStated: p.PaidStated,
		Source: p.Source, Shared: p.Visibility == scope.Household}
	for _, ref := range p.Refs {
		if f := foldRef(ref); usableRef(f) && !slices.Contains(d.Refs, f) {
			d.Refs = append(d.Refs, f)
		}
	}
	for _, ref := range p.AccountRefs {
		if f := foldRef(ref); usableRef(f) && !slices.Contains(d.Refs, f) && !slices.Contains(d.AccountRefs, f) {
			d.AccountRefs = append(d.AccountRefs, f)
		}
	}
	return d
}

// NewerInput reports whether bookings or receipts arrived since a run started: their events
// collapsed into the running job (River keeps one job per member), so the job runs once more.
func (r *ReceiptService) NewerInput(ctx context.Context, sc scope.Scope, since time.Time) (bool, error) {
	if r.src == nil || since.IsZero() {
		return false, nil
	}
	var newer bool
	var verdicts []uuid.UUID
	if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// New bookings; an account shared, unshared or renamed meanwhile (its bookings appeared or
		// went: a request for this run was dropped as a duplicate of the running job); a non-manual
		// link to a booking the member no longer sees.
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transactions WHERE created_at > $1)
			OR EXISTS (SELECT 1 FROM accounts WHERE updated_at > $1)
			OR EXISTS (SELECT 1 FROM evidence_links l JOIN finance_receipt_matches m
				ON m.owner_id = l.owner_id AND m.extraction_id = l.from_id AND NOT m.manual
				WHERE l.owner_id = lh_user_id() AND l.from_kind IN ('mail_extraction', 'document') AND l.to_kind = 'transaction'
				  AND NOT EXISTS (SELECT 1 FROM transactions t WHERE t.id = l.to_id))`, since).Scan(&newer); err != nil || newer {
			return err
		}
		return tx.QueryRow(ctx, `SELECT COALESCE(array_agg(extraction_id), '{}') FROM finance_receipt_matches
			WHERE owner_id = lh_user_id()`).Scan(&verdicts)
	}); err != nil || newer {
		return newer, err
	}
	docs, err := r.ownPayables(ctx, sc, false)
	if err != nil {
		return false, err
	}
	// A receipt or document that arrived meanwhile, or one without a verdict (its decision was
	// reset to automatic, or a document was extracted, while the job ran).
	for _, p := range docs {
		if p.CreatedAt.After(since) || !slices.Contains(verdicts, p.ID) {
			return true, nil
		}
	}
	return false, nil
}

func itemAmounts(items []mailport.PayableItem) []decimal.Decimal {
	var out []decimal.Decimal
	for _, it := range items {
		if it.Amount != nil && it.Amount.Sign() != 0 {
			out = append(out, it.Amount.Abs())
		}
	}
	return out
}

func sameDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Format(time.DateOnly) == b.Format(time.DateOnly)
}

func floatPtrEq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return round3(*a) == round3(*b)
}

func linksEqual(a, b []matchLink) bool {
	key := func(ls []matchLink) []string {
		out := make([]string, len(ls))
		for i, l := range ls {
			out[i] = fmt.Sprintf("%s|%s|%.3f|%s", l.TxID, l.Role, l.Confidence, l.Visibility)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(key(a), key(b))
}

func (r *ReceiptService) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, source string, id uuid.UUID, vis scope.Visibility,
	status string) error {
	kind, subject := KindReceiptMatched, SubjectExtraction
	if source == SourceDocument {
		kind, subject = KindDocumentMatched, SubjectDocument
	}
	return r.pub.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subject, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: "system",
		Payload: json.RawMessage(`{"status":"` + status + `"}`)})
}

// invoiceTasks creates «Оплатить <merchant> до <date>» for invoices awaiting payment, once per
// invoice: task_state remembers it was issued (a to-do the owner deleted is not re-created) and the
// dedupe key covers a run that failed before recording it. Direct debits pay themselves.
//
// The to-do is always private: its title and notes carry the merchant and amount of a mail
// extraction, and a task does not follow the extraction when it is unshared later (§9.11). The
// owner may share the to-do themselves.
func (r *ReceiptService) invoiceTasks(ctx context.Context, sc scope.Scope, locale string, invoices []mailport.Payable) error {
	if r.tasks == nil {
		return nil
	}
	for _, p := range invoices {
		title, notes := invoiceTaskText(locale, p)
		due := *p.DueOn
		if _, _, err := r.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
			SourceKind: SubjectExtraction, SourceID: p.ID, DedupeKey: invoiceTaskKey(p.ID),
			Visibility: scope.Private}); err != nil {
			return err
		}
		if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE finance_receipt_matches SET task_state = 'open'
				WHERE owner_id = lh_user_id() AND extraction_id = $1 AND task_state IS NULL`, p.ID)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func invoiceTaskKey(id uuid.UUID) string { return "finance.invoice:" + id.String() }

// closeInvoiceTasks marks the open «pay by» to-dos of invoices now paid (matched or paid otherwise)
// as done, once: a to-do the owner reopened afterwards stays open.
func (r *ReceiptService) closeInvoiceTasks(ctx context.Context, sc scope.Scope) error {
	if r.tasks == nil {
		return nil
	}
	var ids []uuid.UUID
	if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COALESCE(array_agg(extraction_id), '{}') FROM finance_receipt_matches
			WHERE owner_id = lh_user_id() AND task_state = 'open' AND status IN ('matched', 'paid_other')`).Scan(&ids)
	}); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := r.tasks.CloseTask(ctx, sc, invoiceTaskKey(id)); err != nil {
			return err
		}
		if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE finance_receipt_matches SET task_state = 'closed'
				WHERE owner_id = lh_user_id() AND extraction_id = $1 AND task_state = 'open'`, id)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func invoiceTaskText(locale string, p mailport.Payable) (string, string) {
	merchant := strings.TrimSpace(p.Merchant)
	if merchant == "" {
		merchant = "?"
	}
	merchant = truncate(merchant, 120)
	amount := p.Total.StringFixed(2) + " " + p.Currency
	if locale != "ru" {
		return fmt.Sprintf("Pay %s by %s", merchant, p.DueOn.Format("02.01.2006")),
			"Invoice over " + amount + " from mail; no payment in the bank yet. Money → Receipts & invoices."
	}
	amount = strings.Replace(amount, ".", ",", 1) // Russian writes a decimal comma: «123,45 EUR»
	return fmt.Sprintf("Оплатить %s до %s", merchant, p.DueOn.Format("02.01.2006")),
		"Счёт на " + amount + " из почты; оплаты в банке пока нет. Деньги → Чеки и счета."
}

// ---- reading ----

// List returns the receipts, invoices and orders visible to sc with their payment status: mail
// receipts, and documents the owner's matching took as receipts (those with a verdict sc sees).
func (r *ReceiptService) List(ctx context.Context, sc scope.Scope, f ReceiptFilter) (ReceiptList, error) {
	if !f.Scope.Valid() || (f.Status != "" && !validStatus(f.Status)) ||
		(f.Kind != "" && f.Kind != mailport.PayableReceipt && f.Kind != mailport.PayableInvoice && f.Kind != mailport.PayableOrder) ||
		(f.Source != "" && f.Source != SourceMail && f.Source != SourceDocument) {
		return ReceiptList{}, fmt.Errorf("%w: filter", ErrInvalid)
	}
	if r.src == nil {
		return ReceiptList{}, nil
	}
	var docs []rcItem
	if f.Source != SourceDocument {
		pf := mailport.PayableFilter{OwnOnly: f.Scope == ListMine, IDs: f.IDs}
		if f.Kind != "" {
			pf.Kinds = []string{f.Kind}
		}
		mail, err := r.src.Payables(ctx, sc, pf)
		if err != nil {
			return ReceiptList{}, err
		}
		docs = fromMail(mail)
	}
	if f.Source != SourceMail && r.docs != nil {
		var ids []uuid.UUID
		if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(array_agg(extraction_id), '{}') FROM finance_receipt_matches
				WHERE source = 'document' AND (NOT $1 OR owner_id = lh_user_id())`, f.Scope == ListMine).Scan(&ids)
		}); err != nil {
			return ReceiptList{}, err
		}
		if f.IDs != nil {
			ids = slices.DeleteFunc(ids, func(id uuid.UUID) bool { return !slices.Contains(f.IDs, id) })
		}
		if ids == nil {
			ids = []uuid.UUID{}
		}
		more, err := r.documentPayables(ctx, sc, DocumentFilter{OwnOnly: f.Scope == ListMine, IDs: ids})
		if err != nil {
			return ReceiptList{}, err
		}
		for _, p := range more {
			if f.Kind == "" || p.Kind == f.Kind {
				docs = append(docs, p)
			}
		}
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	kept := docs[:0]
	for _, p := range docs {
		d := docDate(p.Payable)
		switch {
		case f.Scope == ListHousehold && p.Visibility != scope.Household, !matchable(p),
			f.From != nil && d.Before(*f.From), f.To != nil && d.After(*f.To),
			q != "" && !payableMatches(p.Payable, q):
			continue
		}
		kept = append(kept, p)
	}
	items, err := r.decorate(ctx, sc, kept)
	if err != nil {
		return ReceiptList{}, err
	}
	var out ReceiptList
	for _, it := range items {
		// A copy of an unmatched receipt is listed once (its main receipt): it shows only when
		// asked for by id or search.
		if it.Status == ReceiptUnmatched && it.Reason == ReasonDuplicate && f.IDs == nil && q == "" {
			continue
		}
		switch it.Status {
		case ReceiptMatched:
			out.Counts.Matched++
		case ReceiptPaidOther:
			out.Counts.PaidOther++
		case ReceiptAwaiting:
			out.Counts.Awaiting++
		default:
			out.Counts.Unmatched++
		}
		if f.Status != "" && it.Status != f.Status {
			continue
		}
		if len(out.Items) == maxReceiptList {
			out.Truncated = true
			continue
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func validStatus(s string) bool {
	return s == ReceiptMatched || s == ReceiptUnmatched || s == ReceiptPaidOther || s == ReceiptAwaiting
}

func payableMatches(p mailport.Payable, q string) bool {
	if strings.Contains(strings.ToLower(p.Merchant), q) || strings.Contains(strings.ToLower(p.OrderRef), q) {
		return true
	}
	for _, d := range p.Documents {
		if strings.Contains(strings.ToLower(d.Filename), q) {
			return true
		}
	}
	for _, it := range p.Items {
		if strings.Contains(strings.ToLower(it.Desc), q) {
			return true
		}
	}
	return false
}

// decorate adds the verdict, links and candidates the caller may see, newest first.
func (r *ReceiptService) decorate(ctx context.Context, sc scope.Scope, docs []rcItem) ([]Receipt, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(docs))
	for i, p := range docs {
		ids[i] = p.ID
	}
	out := make([]Receipt, len(docs))
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := loadMatchRows(ctx, tx, false, ids)
		if err != nil {
			return err
		}
		links, err := loadLinks(ctx, tx, false, ids, nil)
		if err != nil {
			return err
		}
		var txIDs []uuid.UUID
		for _, l := range links {
			txIDs = append(txIDs, l.To)
		}
		for _, m := range rows {
			for _, c := range m.Candidates {
				txIDs = append(txIDs, c.TxID)
			}
		}
		refs, err := txRefs(ctx, tx, txIDs)
		if err != nil {
			return err
		}
		linksOf := map[uuid.UUID][]storedLink{}
		for _, l := range links {
			linksOf[l.From] = append(linksOf[l.From], l)
		}
		for i, p := range docs {
			rc := Receipt{Payable: p.Payable, Source: p.Source, DocumentSource: p.DocSource, Status: ReceiptUnmatched, DueOn: p.DueOn}
			// The verdict is the owner's: a row of the other member is only visible when shared, and
			// it must belong to the payable's owner (never a stray row about someone else's id).
			if m, ok := rows[p.ID]; ok && m.OwnerID == p.OwnerID {
				rc.Status, rc.Manual, rc.PaidMethod, rc.Reason, rc.Confidence = m.Status, m.Manual, m.PaidMethod, m.Reason, m.Confidence
				if rc.DueOn == nil {
					rc.DueOn = m.DueOn
				}
				for _, c := range m.Candidates {
					if t, ok := refs[c.TxID]; ok {
						t.Confidence = c.Confidence
						rc.Candidates = append(rc.Candidates, t)
					}
				}
			}
			for _, l := range linksOf[p.ID] {
				if t, ok := refs[l.To]; ok {
					t.Role, t.Confidence = l.Role, l.Confidence
					rc.Links = append(rc.Links, t)
				}
			}
			out[i] = rc
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b Receipt) int {
		if c := docDate(b.Payable).Compare(docDate(a.Payable)); c != 0 {
			return c
		}
		return cmp.Compare(b.ID.String(), a.ID.String())
	})
	return out, nil
}

// Get returns one receipt visible to sc.
func (r *ReceiptService) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receipt, error) {
	if r.src == nil {
		return Receipt{}, ErrNotFound
	}
	docs, err := r.payablesByID(ctx, sc, []uuid.UUID{id})
	if err != nil {
		return Receipt{}, err
	}
	if len(docs) == 0 {
		return Receipt{}, ErrNotFound
	}
	items, err := r.decorate(ctx, sc, docs)
	if err != nil {
		return Receipt{}, err
	}
	return items[0], nil
}

// ForTransaction returns the receipts and documents sc sees linked to one transaction (the
// drawer's «Чек»).
func (r *ReceiptService) ForTransaction(ctx context.Context, sc scope.Scope, txID uuid.UUID) ([]Receipt, error) {
	if r.src == nil {
		return nil, nil
	}
	var ids []uuid.UUID
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getTransaction(ctx, tx, txID); err != nil {
			return err
		}
		links, err := loadLinks(ctx, tx, false, nil, []uuid.UUID{txID})
		for _, l := range links {
			if !slices.Contains(ids, l.From) {
				ids = append(ids, l.From)
			}
		}
		return err
	})
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	docs, err := r.payablesByID(ctx, sc, ids)
	if err != nil {
		return nil, err
	}
	return r.decorate(ctx, sc, docs)
}

// Candidates lists transactions a person may pick for one of their own receipts: the matcher's
// candidates first, then everything near the date ordered by how well amount and merchant fit.
func (r *ReceiptService) Candidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]TxRef, error) {
	p, err := r.ownPayable(ctx, sc, id)
	if err != nil {
		return nil, err
	}
	d := docOf(p)
	from, to := window(d)
	from, to = from.AddDate(0, 0, -10), to.AddDate(0, 0, 30)
	var out []TxRef
	err = r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		txs, err := matchTxs(ctx, tx)
		if err != nil {
			return err
		}
		aliases, err := loadLearnedAliases(ctx, tx)
		if err != nil {
			return err
		}
		type cand struct {
			id    uuid.UUID
			score float64
		}
		var cs []cand
		for _, t := range txs {
			if t.Amount.Sign() >= 0 || !txInWindow(&t, from, to) {
				continue
			}
			sim, _ := txSimWith(d, t, aliases)
			if refHit(d, &t) || accountHit(d, &t) {
				sim = 1
			}
			diff := t.Amount.Abs().Sub(p.Total).Abs()
			amountScore := 0.0
			if p.Total.Sign() > 0 {
				rel, _ := diff.Div(p.Total).Float64()
				amountScore = max(0, 1-rel*5)
			}
			if amountScore == 0 && sim < strongMerch {
				continue
			}
			days := txDays(&t, d.Date)
			cs = append(cs, cand{t.ID, 0.5*amountScore + 0.4*sim + 0.1*max(0, 1-days/30)})
		}
		slices.SortStableFunc(cs, func(a, b cand) int { return cmp.Compare(b.score, a.score) })
		if len(cs) > 20 {
			cs = cs[:20]
		}
		ids := make([]uuid.UUID, len(cs))
		for i, c := range cs {
			ids[i] = c.id
		}
		refs, err := txRefs(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, c := range cs {
			if t, ok := refs[c.id]; ok {
				t.Confidence = round3(c.score)
				out = append(out, t)
			}
		}
		return nil
	})
	return out, err
}

// ownPayable loads one of sc's own payables (mail receipt or document): ErrNotFound when
// invisible, ErrForbidden when it is the other member's (shared) one — verdicts live in the
// owner's scope.
func (r *ReceiptService) ownPayable(ctx context.Context, sc scope.Scope, id uuid.UUID) (rcItem, error) {
	if r.src == nil {
		return rcItem{}, ErrNotFound
	}
	docs, err := r.payablesByID(ctx, sc, []uuid.UUID{id})
	if err != nil {
		return rcItem{}, err
	}
	if len(docs) == 0 {
		return rcItem{}, ErrNotFound
	}
	if docs[0].OwnerID != sc.UserID {
		return rcItem{}, ErrForbidden
	}
	return docs[0], nil
}

// ---- manual decisions ----

// MatchManually links one of sc's receipts to transactions sc picked (all must be visible to sc).
func (r *ReceiptService) MatchManually(ctx context.Context, sc scope.Scope, id uuid.UUID, txIDs []uuid.UUID) (Receipt, error) {
	if len(txIDs) == 0 || len(txIDs) > 5 {
		return Receipt{}, fmt.Errorf("%w: pick 1 to 5 transactions", ErrInvalid)
	}
	p, err := r.ownPayable(ctx, sc, id)
	if err != nil {
		return Receipt{}, err
	}
	err = r.db.InScope(ctx, sc, func(tx pgx.Tx) error { return r.matchManuallyTx(ctx, tx, sc, p, txIDs) })
	if err != nil {
		return Receipt{}, err
	}
	if err := r.closeInvoiceTasks(ctx, sc); err != nil {
		return Receipt{}, err
	}
	return r.Get(ctx, sc, id)
}

// matchManuallyTx is MatchManually's write inside tx (the receipt_resolve action runs it in the
// proposal's transaction).
func (r *ReceiptService) matchManuallyTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, p rcItem, txIDs []uuid.UUID) error {
	return r.matchManuallyOpt(ctx, tx, sc, p, txIDs, true)
}

// matchManuallyOpt is matchManuallyTx; learn false leaves the merchant's aliases alone (a receipt
// matched to a payment intermediary's lump debit teaches nothing about the merchant's name).
func (r *ReceiptService) matchManuallyOpt(ctx context.Context, tx pgx.Tx, sc scope.Scope, p rcItem, txIDs []uuid.UUID, learn bool) error {
	return func() error {
		if err := lockMatching(ctx, tx, sc.UserID); err != nil {
			return err
		}
		refs, err := txRefs(ctx, tx, txIDs)
		if err != nil {
			return err
		}
		links := make([]matchLink, 0, len(txIDs))
		var picked []matchTx
		for _, t := range txIDs {
			ref, ok := refs[t]
			if !ok {
				return ErrNotFound
			}
			if !slices.ContainsFunc(links, func(l matchLink) bool { return l.TxID == t }) {
				links = append(links, matchLink{TxID: t, Role: RolePayment, Confidence: 1,
					Visibility: linkVisibility(p.Visibility, ref.Shared)})
				picked = append(picked, matchTx{ID: t, Name: ref.Name})
			}
		}
		one := 1.0
		if err := upsertMatchRow(ctx, tx, sc, matchRow{ExtractionID: p.ID, Source: p.Source, Kind: p.Kind, Visibility: p.Visibility,
			Status: ReceiptMatched, Manual: true, Confidence: &one, DueOn: p.DueOn}, r.clock.Now()); err != nil {
			return err
		}
		if err := replaceLinks(ctx, tx, sc, fromKind(p.Source), p.ID, links); err != nil {
			return err
		}
		// The bookings' names teach the matcher this merchant's aliases.
		if learn {
			if err := learnAliases(ctx, tx, sc, p.Merchant, p.Total, picked); err != nil {
				return err
			}
		}
		return r.publish(ctx, tx, sc, p.Source, p.ID, p.Visibility, ReceiptMatched)
	}()
}

// MarkPaidOther records that one of sc's receipts was paid outside the connected accounts.
func (r *ReceiptService) MarkPaidOther(ctx context.Context, sc scope.Scope, id uuid.UUID, method PaidMethod) (Receipt, error) {
	if !method.Valid() {
		return Receipt{}, fmt.Errorf("%w: method", ErrInvalid)
	}
	p, err := r.ownPayable(ctx, sc, id)
	if err != nil {
		return Receipt{}, err
	}
	err = r.db.InScope(ctx, sc, func(tx pgx.Tx) error { return r.markPaidOtherTx(ctx, tx, sc, p, method) })
	if err != nil {
		return Receipt{}, err
	}
	if err := r.closeInvoiceTasks(ctx, sc); err != nil {
		return Receipt{}, err
	}
	return r.Get(ctx, sc, id)
}

// markPaidOtherTx is MarkPaidOther's write inside tx.
func (r *ReceiptService) markPaidOtherTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, p rcItem, method PaidMethod) error {
	if err := lockMatching(ctx, tx, sc.UserID); err != nil {
		return err
	}
	if err := upsertMatchRow(ctx, tx, sc, matchRow{ExtractionID: p.ID, Source: p.Source, Kind: p.Kind, Visibility: p.Visibility,
		Status: ReceiptPaidOther, Manual: true, PaidMethod: method, DueOn: p.DueOn}, r.clock.Now()); err != nil {
		return err
	}
	if err := replaceLinks(ctx, tx, sc, fromKind(p.Source), p.ID, nil); err != nil {
		return err
	}
	return r.publish(ctx, tx, sc, p.Source, p.ID, p.Visibility, ReceiptPaidOther)
}

// Unlink undoes a decision on one of sc's receipts. A match (automatic or manual) is removed and
// stays removed: the matcher will not link it again. «Paid otherwise» or a removed match goes back
// to automatic matching.
func (r *ReceiptService) Unlink(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receipt, error) {
	p, err := r.ownPayable(ctx, sc, id)
	if err != nil {
		return Receipt{}, err
	}
	err = r.db.InScope(ctx, sc, func(tx pgx.Tx) error { return r.unlinkTx(ctx, tx, sc, p) })
	if err != nil {
		return Receipt{}, err
	}
	return r.Get(ctx, sc, id)
}

// unlinkTx is Unlink's write inside tx.
func (r *ReceiptService) unlinkTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, p rcItem) error {
	return func() error {
		if err := lockMatching(ctx, tx, sc.UserID); err != nil {
			return err
		}
		rows, err := loadMatchRows(ctx, tx, true, []uuid.UUID{p.ID})
		if err != nil {
			return err
		}
		m, had := rows[p.ID]
		if !had || m.Status != ReceiptMatched {
			// Back to automatic: forget the decision and let the matcher look again.
			if err := deleteMatch(ctx, tx, p.ID); err != nil {
				return err
			}
			if _, err := r.jobs.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(sc)}, nil); err != nil {
				return err
			}
			return r.publish(ctx, tx, sc, p.Source, p.ID, p.Visibility, ReceiptUnmatched)
		}
		if m.Manual {
			// Undoing a person's match forgets the aliases it taught.
			links, err := loadLinks(ctx, tx, true, []uuid.UUID{p.ID}, nil)
			if err != nil {
				return err
			}
			var ids []uuid.UUID
			for _, l := range links {
				ids = append(ids, l.To)
			}
			refs, err := txRefs(ctx, tx, ids)
			if err != nil {
				return err
			}
			var names []string
			for _, t := range refs {
				names = append(names, t.Name)
			}
			if err := forgetAliases(ctx, tx, p.Merchant, names); err != nil {
				return err
			}
		}
		if err := upsertMatchRow(ctx, tx, sc, matchRow{ExtractionID: p.ID, Source: p.Source, Kind: p.Kind, Visibility: p.Visibility,
			Status: ReceiptUnmatched, Manual: true, Reason: ReasonUnlinked, Candidates: m.Candidates, DueOn: p.DueOn},
			r.clock.Now()); err != nil {
			return err
		}
		if err := replaceLinks(ctx, tx, sc, fromKind(p.Source), p.ID, nil); err != nil {
			return err
		}
		return r.publish(ctx, tx, sc, p.Source, p.ID, p.Visibility, ReceiptUnmatched)
	}()
}

// ---- derived rows ----

// ReceiptDerived keeps the verdicts and links of a mail extraction at its visibility: main adds it
// to mail.Deps.ExtractionDerived, so sharing or unsharing a receipt carries them along in the same
// transaction (§9.1). The caller is the extraction's owner (mail checks), and only their rows move.
type ReceiptDerived struct{}

// SetExtractionVisibility implements mail.ExtractionDerived. It takes the owner's matching lock
// first, so a matching run that read the old visibility either finished before (and its rows are
// rewritten here) or reads the new one after this transaction commits.
func (ReceiptDerived) SetExtractionVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	if !v.Valid() {
		return fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if err := lockMatchingTx(ctx, tx); err != nil {
		return err
	}
	return setDerivedVisibility(ctx, tx, SubjectExtraction, id, v)
}

// setDerivedVisibility sets the caller's verdict of one receipt (kind: mail_extraction or
// document) to v and its links to v where their booking is shared, private elsewhere.
func setDerivedVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) error {
	if _, err := tx.Exec(ctx, `UPDATE finance_receipt_matches SET visibility = $2
		WHERE owner_id = lh_user_id() AND extraction_id = $1 AND visibility <> $2`, id, string(v)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE evidence_links l SET visibility = w.vis
		FROM (SELECT l2.id, CASE WHEN $2 = 'household' AND EXISTS (SELECT 1 FROM transactions t
				WHERE t.id = l2.to_id AND t.visibility = 'household' AND t.hidden_by IS NULL) THEN 'household' ELSE 'private' END AS vis
			FROM evidence_links l2 WHERE l2.owner_id = lh_user_id() AND l2.from_kind = $3 AND l2.from_id = $1
			  AND l2.to_kind = 'transaction' AND l2.role IN ('payment', 'refund')) w
		WHERE l.id = w.id AND l.visibility <> w.vis`, id, string(v), kind)
	return err
}

// receiptLinks is the Derived of transactions for receipt links: sharing or unsharing an account
// moves the caller's links to its bookings (household only where the receipt is shared too), and
// deleting it drops them. The spouse's own links follow in their next matching run, which the
// account event queues.
type receiptLinks struct{}

func (receiptLinks) SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error {
	if subjectKind != SubjectTransaction || len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE evidence_links l SET visibility = w.vis
		FROM (SELECT l2.id, CASE WHEN $2 = 'household' AND EXISTS (SELECT 1 FROM finance_receipt_matches m
				WHERE m.owner_id = l2.owner_id AND m.extraction_id = l2.from_id AND m.visibility = 'household')
				THEN 'household' ELSE 'private' END AS vis
			FROM evidence_links l2 WHERE l2.owner_id = lh_user_id() AND l2.from_kind IN ('mail_extraction', 'document')
			  AND l2.to_kind = 'transaction' AND l2.to_id = ANY($1) AND l2.role IN ('payment', 'refund')) w
		WHERE l.id = w.id AND l.visibility <> w.vis`, ids, string(v))
	return err
}

func (receiptLinks) DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error {
	if subjectKind != SubjectTransaction || len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind IN ('mail_extraction', 'document')
		AND to_kind = 'transaction' AND to_id = ANY($1)`, ids)
	return err
}
