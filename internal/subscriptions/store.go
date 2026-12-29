package subscriptions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. RLS decides what is visible; owner predicates appear only where
// the intent is "mine".

const subColumns = `s.id, s.owner_id, s.household_id, s.visibility, s.status, s.origin, COALESCE(s.detect_key, ''), s.name,
	s.name_manual, s.merchant, COALESCE(s.creditor_id, ''), COALESCE(s.mandate_ref, ''), s.category, s.category_manual,
	s.account_id, s.amount::text, s.currency, s.amount_manual, s.cadence, s.cadence_manual, s.variable,
	COALESCE(s.confidence, 0)::float8, s.first_charge, s.last_charge, s.next_charge, s.contract_start, s.contract_end,
	COALESCE(s.min_term_months, 0), COALESCE(s.notice_value, 0), COALESCE(s.notice_unit, ''), s.notice_month_end,
	COALESCE(s.renewal_months, 0), s.consumer_rules, COALESCE(s.terms_source, ''), s.terms_document_id, s.cancel_by,
	s.term_end, s.cancel_anytime, s.reminder_days, s.calendar_reminder, s.reminded_for, s.calendar_proposed_for,
	s.calendar_proposal_id,
	COALESCE(s.tax_kind, ''), s.work_share::text, s.notes, s.cancelled_on, s.created_at, s.updated_at,
	COALESCE(NULLIF(btrim(u.display_name), ''), NULLIF(split_part(u.email, '@', 1), ''), ''),
	(SELECT count(*) FROM subscription_events e WHERE e.subscription_id = s.id AND e.status = 'open')::int,
	COALESCE((SELECT g.sender FROM subscription_signals g WHERE g.subscription_id = s.id AND g.kind = 'receipt'
		AND g.sender <> '' AND s.detect_key ~ '^[ph]\|via:' ORDER BY g.received_on DESC LIMIT 1),
		(SELECT m.name FROM subscriptions m WHERE m.merged_into = s.id AND m.origin <> 'bank'
			AND s.detect_key ~ '^[ph]\|via:[a-z]+$' ORDER BY m.merged_at, m.id LIMIT 1), ''),
	s.merged_into, s.merged_manual, s.kept_apart,
	(SELECT count(*) FROM subscriptions m WHERE m.merged_into = s.id)::int,
	` + productColumn + `,
	s.contract, COALESCE(s.contract_number, ''), COALESCE(s.customer_number, ''), COALESCE(s.provider_address, ''),
	s.cancel_sent_on, COALESCE(s.cancel_sent_via, ''), s.cancel_effective, s.cancel_confirmed_on, s.cancel_chased_for,
	(SELECT count(DISTINCT l.from_id) FROM evidence_links l JOIN documents d ON d.id = l.from_id
		WHERE l.to_kind = 'subscription' AND l.to_id = s.id AND l.from_kind = 'document' AND l.role = 'contract')::int,
	(SELECT count(*) FROM subscription_terms_suggestions g WHERE g.subscription_id = s.id AND g.status = 'pending'
		AND g.owner_id = lh_user_id())::int,
	(SELECT count(*) FROM subscription_pool_members p WHERE p.subscription_id = s.id)::int`

// productColumn is the product (creator, app) the caller's own receipts name for a subscription or a
// duplicate merged into it: never another member's, whatever the receipt's visibility, so the
// spouse sees a shared platform subscription by its neutral name (names.go).
const productColumn = `COALESCE((SELECT g.subject FROM subscription_signals g WHERE g.kind = 'receipt' AND g.subject <> ''
		AND g.owner_id = lh_user_id()
		AND (g.subscription_id = s.id OR g.subscription_id IN (SELECT m.id FROM subscriptions m WHERE m.merged_into = s.id))
		ORDER BY g.received_on DESC, g.id LIMIT 1), '')`

const subFrom = ` FROM subscriptions s LEFT JOIN users u ON u.id = s.owner_id`

func scanSub(row pgx.Row) (Subscription, error) {
	var s Subscription
	var vis, status, origin, cat, cadence, unit, taxKind, amount string
	var workShare *string
	err := row.Scan(&s.ID, &s.OwnerID, &s.HouseholdID, &vis, &status, &origin, &s.DetectKey, &s.Name, &s.NameManual,
		&s.Merchant, &s.CreditorID, &s.MandateRef, &cat, &s.CatManual, &s.AccountID, &amount, &s.Currency, &s.AmountMan,
		&cadence, &s.CadenceMan, &s.Variable, &s.Confidence, &s.FirstCharge, &s.LastCharge, &s.NextCharge,
		&s.Terms.Start, &s.Terms.End, &s.Terms.MinTermMonths, &s.Terms.NoticeValue, &unit, &s.Terms.NoticeMonthEnd,
		&s.Terms.RenewalMonths, &s.Terms.Consumer, &s.Terms.Source, &s.TermsDocID, &s.CancelBy, &s.TermEnd, &s.AnyTime,
		&s.ReminderDays, &s.CalendarReminder, &s.RemindedFor, &s.CalendarFor, &s.CalendarProposal, &taxKind, &workShare, &s.Notes,
		&s.CancelledOn, &s.CreatedAt, &s.UpdatedAt, &s.OwnerName, &s.OpenEvents, &s.ViaMerchant,
		&s.MergedInto, &s.MergedManual, &s.KeptApart, &s.MergedCount, &s.Product,
		&s.Contract, &s.ContractNumber, &s.CustomerNumber, &s.ProviderAddress, &s.CancelSentOn, &s.CancelSentVia,
		&s.CancelEffective, &s.CancelConfirmedOn, &s.CancelChasedFor, &s.ContractDocs, &s.PendingTerms, &s.PoolMembers)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	s.Visibility, s.Status, s.Origin = scope.Visibility(vis), Status(status), Origin(origin)
	s.Category, s.Cadence, s.Terms.NoticeUnit, s.TaxKind = Category(cat), Cadence(cadence), NoticeUnit(unit), TaxKind(taxKind)
	if s.Amount, err = decimal.NewFromString(amount); err != nil {
		return Subscription{}, err
	}
	if workShare != nil {
		w, err := decimal.NewFromString(*workShare)
		if err != nil {
			return Subscription{}, err
		}
		s.WorkShare = &w
	}
	return s, nil
}

// listSubs returns every visible subscription (mineOnly: the caller's own), without the
// duplicates merged into another one.
func listSubs(ctx context.Context, tx pgx.Tx, mineOnly bool) ([]Subscription, error) {
	rows, err := tx.Query(ctx, `SELECT `+subColumns+subFrom+` WHERE (NOT $1 OR s.owner_id = lh_user_id())
		AND s.merged_into IS NULL ORDER BY s.status = 'ignored', s.name, s.id`, mineOnly)
	if err != nil {
		return nil, err
	}
	return collectSubs(rows)
}

// mergedSubs returns the visible subscriptions merged into id, directly or through another
// merged one.
func mergedSubs(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]Subscription, error) {
	rows, err := tx.Query(ctx, mergeTree+`SELECT `+subColumns+subFrom+` WHERE s.id IN (SELECT id FROM tree) AND s.id <> $1
		ORDER BY s.merged_at, s.name, s.id`, id)
	if err != nil {
		return nil, err
	}
	return collectSubs(rows)
}

// mergeTree is the CTE of a subscription ($1) and the visible ones merged into it (RLS applies to
// every step, so the spouse never walks through the owner's private duplicates).
const mergeTree = `WITH RECURSIVE tree(id) AS (SELECT $1::uuid UNION
	SELECT m.id FROM subscriptions m JOIN tree ON m.merged_into = tree.id) `

func collectSubs(rows pgx.Rows) ([]Subscription, error) {
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		s, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func getSub(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Subscription, error) {
	q := `SELECT ` + subColumns + subFrom + ` WHERE s.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF s`
	}
	return scanSub(tx.QueryRow(ctx, q, id))
}

// listCharges returns a subscription's charges the caller sees, with those of the duplicates
// merged into it: their bank charges (charges are the truth), and their mail receipts only from
// before the bank shows the payments (a mail duplicate's receipts of the same months would count
// each payment twice; older receipts are the months the bank account was not connected yet).
// RLS keeps a member's private charges theirs, so the owner's detail and tax count the private
// PayPal months of a series merged into a shared one, and the spouse never sees them.
func listCharges(ctx context.Context, tx pgx.Tx, subID uuid.UUID) ([]Charge, error) {
	return queryCharges(ctx, tx, subID, false)
}

// listHouseholdCharges is listCharges for what the household sees of a shared subscription
// (its alerts): a merged duplicate's private charges never feed them.
func listHouseholdCharges(ctx context.Context, tx pgx.Tx, subID uuid.UUID) ([]Charge, error) {
	return queryCharges(ctx, tx, subID, true)
}

func queryCharges(ctx context.Context, tx pgx.Tx, subID uuid.UUID, household bool) ([]Charge, error) {
	rows, err := tx.Query(ctx, mergeTree+`, cut AS (
			SELECT min(b.charged_on) - 3 AS before FROM subscription_charges b
			WHERE b.subscription_id = $1 OR (b.source = 'bank' AND b.subscription_id IN (SELECT id FROM tree)))
		SELECT c.id, c.source, c.transaction_id, c.extraction_id, c.charged_on, c.amount::text, c.currency, c.visibility
		FROM subscription_charges c
		WHERE c.subscription_id = $1 OR (c.subscription_id IN (SELECT id FROM tree)
			AND (NOT $2 OR c.visibility = 'household' OR NOT EXISTS (SELECT 1 FROM subscriptions r WHERE r.id = $1 AND r.visibility = 'household'))
			AND ((c.source = 'bank'
					AND NOT EXISTS (SELECT 1 FROM subscription_charges o WHERE o.subscription_id = $1 AND o.transaction_id = c.transaction_id))
				OR (c.source = 'mail' AND c.charged_on < (SELECT before FROM cut))))
		ORDER BY c.charged_on, c.id`, subID, household)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Charge, error) {
		var c Charge
		var amount, vis string
		if err := r.Scan(&c.ID, &c.Source, &c.TransactionID, &c.ExtractionID, &c.ChargedOn, &amount, &c.Currency, &vis); err != nil {
			return c, err
		}
		c.Visibility = scope.Visibility(vis)
		var err error
		c.Amount, err = decimal.NewFromString(amount)
		return c, err
	})
}

func optAmount(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func listEvents(ctx context.Context, tx pgx.Tx, subID *uuid.UUID, openOnly bool) ([]Event, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, subscription_id, kind, on_date, old_amount::text, new_amount::text,
			source, status FROM subscription_events
		WHERE ($1::uuid IS NULL OR subscription_id = $1) AND (NOT $2 OR status = 'open')
		ORDER BY on_date DESC, id LIMIT 500`, subID, openOnly)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		var vis string
		var old, nw *string
		if err := r.Scan(&e.ID, &e.OwnerID, &vis, &e.SubscriptionID, &e.Kind, &e.On, &old, &nw, &e.Source, &e.Status); err != nil {
			return e, err
		}
		e.Visibility = scope.Visibility(vis)
		var err error
		if e.OldAmount, err = optAmount(old); err != nil {
			return e, err
		}
		e.NewAmount, err = optAmount(nw)
		return e, err
	})
}

const signalColumns = `id, owner_id, visibility, subscription_id, source, source_id, kind, sender, subject, received_on,
	amount::text, effective_on, dismissed, manual`

func scanSignal(r pgx.CollectableRow) (Signal, error) {
	var g Signal
	var vis string
	var amount *string
	if err := r.Scan(&g.ID, &g.OwnerID, &vis, &g.SubscriptionID, &g.Source, &g.SourceID, &g.Kind, &g.Sender, &g.Subject,
		&g.ReceivedOn, &amount, &g.EffectiveOn, &g.Dismissed, &g.Manual); err != nil {
		return g, err
	}
	g.Visibility = scope.Visibility(vis)
	var err error
	g.Amount, err = optAmount(amount)
	return g, err
}

func listSignals(ctx context.Context, tx pgx.Tx, subID *uuid.UUID, unlinkedOnly bool) ([]Signal, error) {
	rows, err := tx.Query(ctx, `WITH RECURSIVE tree(id) AS (SELECT $1::uuid WHERE $1::uuid IS NOT NULL UNION
			SELECT m.id FROM subscriptions m JOIN tree ON m.merged_into = tree.id)
		SELECT `+signalColumns+` FROM subscription_signals
		WHERE ($1::uuid IS NULL OR subscription_id IN (SELECT id FROM tree))
		  AND (NOT $2 OR (subscription_id IS NULL AND NOT dismissed AND owner_id = lh_user_id() AND kind <> 'receipt'))
		ORDER BY received_on DESC, id LIMIT 200`, subID, unlinkedOnly)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSignal)
}

func listDocuments(ctx context.Context, tx pgx.Tx, subID uuid.UUID) ([]LinkedDocument, error) {
	// Links in evidence_links (document → subscription). A document linked to the subscription and
	// to a duplicate merged into it is listed once per link owner.
	rows, err := tx.Query(ctx, mergeTree+`SELECT document_id, title, doc_type, role, visibility, mine, manual FROM (
			SELECT DISTINCT ON (l.from_id, l.owner_id) l.from_id AS document_id, COALESCE(d.title, '') AS title,
				COALESCE(d.doc_type, '') AS doc_type, l.role, l.visibility, l.owner_id = lh_user_id() AS mine, l.manual,
				l.created_at, l.id
			FROM evidence_links l JOIN documents d ON d.id = l.from_id
			WHERE l.from_kind = 'document' AND l.to_kind = 'subscription' AND l.to_id IN (SELECT id FROM tree)
			ORDER BY l.from_id, l.owner_id, l.to_id = $1 DESC, l.created_at, l.id) x
		ORDER BY created_at, id`, subID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LinkedDocument, error) {
		var l LinkedDocument
		var vis string
		err := r.Scan(&l.DocumentID, &l.Title, &l.DocType, &l.Role, &vis, &l.Mine, &l.Manual)
		l.Visibility = scope.Visibility(vis)
		return l, err
	})
}

func nullDate(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format(time.DateOnly)
}

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullUUID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

type readerLocaleKey struct{}

// withReaderLocale: the language the reader's UI shows now (?lang=), for the names built for them;
// it wins over the stored one, which a language switch updates only best effort.
func withReaderLocale(ctx context.Context, lang string) context.Context {
	if lang != "ru" && lang != "en" {
		return ctx
	}
	return context.WithValue(ctx, readerLocaleKey{}, lang)
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	if l, ok := ctx.Value(readerLocaleKey{}).(string); ok && l != "" {
		return l, nil
	}
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if errors.Is(err, pgx.ErrNoRows) {
		return "en", nil
	}
	return l, err
}
