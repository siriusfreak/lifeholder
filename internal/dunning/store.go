package dunning

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const cols = `id, owner_id, source, source_id, COALESCE(source_key, ''), stage, level, title, creditor, collector, reference,
	invoice_refs, customer_refs, iban, letter_date, received_on, claim_date, due_date, pay_by, principal, interest,
	interest_rate, dunning_fees, collection_fees, other_fees, total, flat_fee_40, public_law, currency, facts_manual,
	status, status_on, status_auto, note, payment_on, payment_amount, payment_name, payment_account, invoice_title,
	invoice_date, invoice_total, contract_name, received_manual, task_key, task_due, task_seq, created_at, updated_at,
	keep_open, stale_reason, payment_basis, payment_count`

func scanLetter(row pgx.Row) (Letter, error) {
	var l Letter
	err := row.Scan(&l.ID, &l.OwnerID, &l.Source, &l.SourceID, &l.SourceKey, &l.Stage, &l.Level, &l.Title, &l.Creditor,
		&l.Collector, &l.Reference, &l.InvoiceRefs, &l.CustomerRefs, &l.IBAN, &l.LetterDate, &l.ReceivedOn, &l.ClaimDate,
		&l.DueDate, &l.PayBy, &l.Principal, &l.Interest, &l.InterestRate, &l.DunningFees, &l.CollectionFees, &l.OtherFees,
		&l.Total, &l.FlatFee40, &l.PublicLaw, &l.Currency, &l.FactsManual, &l.Status, &l.StatusOn, &l.StatusAuto, &l.Note,
		&l.Snap.PaymentOn, &l.Snap.PaymentAmount, &l.Snap.PaymentName, &l.Snap.PaymentAccount, &l.Snap.InvoiceTitle,
		&l.Snap.InvoiceDate, &l.Snap.InvoiceTotal, &l.Snap.ContractName, &l.ReceivedManual, &l.TaskKey, &l.TaskDue, &l.TaskSeq,
		&l.CreatedAt, &l.UpdatedAt, &l.KeepOpen, &l.StaleReason, &l.Snap.PaymentBasis, &l.Snap.PaymentCount)
	for _, p := range []**time.Time{&l.LetterDate, &l.ReceivedOn, &l.ClaimDate, &l.DueDate, &l.PayBy, &l.StatusOn,
		&l.Snap.PaymentOn, &l.Snap.InvoiceDate, &l.TaskDue} {
		*p = civilPtr(*p)
	}
	return l, err
}

// listLetters reads the caller's letters (RLS: only the owner's own exist for them) with links.
func listLetters(ctx context.Context, tx pgx.Tx, forUpdate bool) ([]Letter, error) {
	q := `SELECT ` + cols + ` FROM dunning_letters WHERE owner_id = lh_user_id() ORDER BY created_at, id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Letter, error) { return scanLetter(r) })
	if err != nil || len(out) == 0 {
		return out, err
	}
	ids := make([]uuid.UUID, len(out))
	for i, l := range out {
		ids[i] = l.ID
	}
	links, err := linksOf(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Links = links[out[i].ID]
	}
	return out, nil
}

func getLetter(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Letter, error) {
	q := `SELECT ` + cols + ` FROM dunning_letters WHERE id = $1 AND owner_id = lh_user_id()`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	l, err := scanLetter(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	links, err := linksOf(ctx, tx, []uuid.UUID{id})
	l.Links = links[id]
	return l, err
}

func linksOf(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]Link, error) {
	out := map[uuid.UUID][]Link{}
	rows, err := tx.Query(ctx, `SELECT from_id, to_kind, to_id, role, manual FROM evidence_links
		WHERE owner_id = lh_user_id() AND from_kind = 'dunning_letter' AND from_id = ANY($1)
		ORDER BY created_at, id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var from uuid.UUID
		var l Link
		if err := rows.Scan(&from, &l.ToKind, &l.ToID, &l.Role, &l.Manual); err != nil {
			return nil, err
		}
		out[from] = append(out[from], l)
	}
	return out, rows.Err()
}

// setLink makes the caller's link of role on letter id exactly to (nil: none); always private.
func setLink(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, role string, to *Link) error {
	if to == nil {
		_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'dunning_letter'
			AND from_id = $1 AND role = $2`, id, role)
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'dunning_letter'
		AND from_id = $1 AND role = $2 AND NOT (to_kind = $3 AND to_id = $4)`, id, role, to.ToKind, to.ToID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
			to_id, role, confidence, manual) VALUES ($1, $2, 'private', 'dunning_letter', $3, $4, $5, $6, 1, $7)
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role)
		DO UPDATE SET visibility = 'private', manual = EXCLUDED.manual`,
		sc.UserID, sc.HouseholdID, id, to.ToKind, to.ToID, role, to.Manual)
	return err
}

func deleteLinks(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'dunning_letter' AND from_id = $1`, id)
	return err
}

// invoicePayments reads the payment links finance's receipt matching made for these invoices
// (document | mail_extraction → transaction, role payment) that the caller sees.
func invoicePayments(ctx context.Context, tx pgx.Tx, invs []Invoice) (map[uuid.UUID][]uuid.UUID, error) {
	out := map[uuid.UUID][]uuid.UUID{}
	if len(invs) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(invs))
	for i, x := range invs {
		ids[i] = x.ID
	}
	rows, err := tx.Query(ctx, `SELECT from_id, to_id FROM evidence_links
		WHERE from_kind IN ('document', 'mail_extraction') AND from_id = ANY($1) AND to_kind = 'transaction' AND role = 'payment'
		ORDER BY created_at, id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var from, to uuid.UUID
		if err := rows.Scan(&from, &to); err != nil {
			return nil, err
		}
		out[from] = append(out[from], to)
	}
	return out, rows.Err()
}

func decStr(p *decimal.Decimal) any {
	if p == nil {
		return nil
	}
	return p.StringFixed(2)
}

func rateStr(p *decimal.Decimal) any {
	if p == nil {
		return nil
	}
	return p.StringFixed(3)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// insertLetter stores l for the caller; with a source key an existing row (a dismissed tombstone
// too) wins and created is false.
func insertLetter(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Letter) (uuid.UUID, bool, error) {
	var key any
	if l.SourceKey != "" {
		key = l.SourceKey
	}
	if l.Currency == "" {
		l.Currency = "EUR"
	}
	if l.Status == "" {
		l.Status = StatusOpen
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO dunning_letters (owner_id, household_id, source, source_id, source_key, stage, level,
			title, creditor, collector, reference, invoice_refs, customer_refs, iban, letter_date, received_on, claim_date,
			due_date, pay_by, principal, interest, interest_rate, dunning_fees, collection_fees, other_fees, total, flat_fee_40,
			public_law, currency, facts_manual, status, note, received_manual)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24,
			$25, $26, $27, $28, $29, $30, $31, $32, $33)
		ON CONFLICT (owner_id, source_key) WHERE source_key IS NOT NULL DO NOTHING
		RETURNING id`,
		sc.UserID, sc.HouseholdID, l.Source, l.SourceID, key, l.Stage, l.Level, l.Title, l.Creditor, l.Collector, l.Reference,
		nonNil(l.InvoiceRefs), nonNil(l.CustomerRefs), l.IBAN, l.LetterDate, l.ReceivedOn, l.ClaimDate, l.DueDate, l.PayBy,
		decStr(l.Principal), decStr(l.Interest), rateStr(l.InterestRate), decStr(l.DunningFees), decStr(l.CollectionFees),
		decStr(l.OtherFees), decStr(l.Total), l.FlatFee40, l.PublicLaw, l.Currency, l.FactsManual, l.Status, l.Note, l.ReceivedManual).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM dunning_letters WHERE owner_id = lh_user_id() AND source_key = $1`, l.SourceKey).Scan(&id)
		return id, false, err
	}
	return id, err == nil, err
}

// saveLetter writes every editable column of l (the caller's own row).
func saveLetter(ctx context.Context, tx pgx.Tx, l Letter) error {
	_, err := tx.Exec(ctx, `UPDATE dunning_letters SET stage = $2, level = $3, title = $4, creditor = $5, collector = $6,
			reference = $7, invoice_refs = $8, customer_refs = $9, iban = $10, letter_date = $11, received_on = $12,
			claim_date = $13, due_date = $14, pay_by = $15, principal = $16, interest = $17, interest_rate = $18,
			dunning_fees = $19, collection_fees = $20, other_fees = $21, total = $22, flat_fee_40 = $23, public_law = $24,
			facts_manual = $25, status = $26, status_on = $27, status_auto = $28, note = $29, payment_on = $30,
			payment_amount = $31, payment_name = $32, payment_account = $33, invoice_title = $34, invoice_date = $35,
			invoice_total = $36, contract_name = $37, received_manual = $38, task_due = $39, keep_open = $40,
			stale_reason = $41, payment_basis = $42, payment_count = $43
		WHERE id = $1 AND owner_id = lh_user_id()`,
		l.ID, l.Stage, l.Level, l.Title, l.Creditor, l.Collector, l.Reference, nonNil(l.InvoiceRefs), nonNil(l.CustomerRefs),
		l.IBAN, l.LetterDate, l.ReceivedOn, l.ClaimDate, l.DueDate, l.PayBy, decStr(l.Principal), decStr(l.Interest),
		rateStr(l.InterestRate), decStr(l.DunningFees), decStr(l.CollectionFees), decStr(l.OtherFees), decStr(l.Total),
		l.FlatFee40, l.PublicLaw, l.FactsManual, l.Status, l.StatusOn, l.StatusAuto, l.Note, l.Snap.PaymentOn,
		decStr(l.Snap.PaymentAmount), clip(l.Snap.PaymentName), clip(l.Snap.PaymentAccount), clip(l.Snap.InvoiceTitle),
		l.Snap.InvoiceDate, decStr(l.Snap.InvoiceTotal), clip(l.Snap.ContractName), l.ReceivedManual, l.TaskDue, l.KeepOpen,
		l.StaleReason, l.Snap.PaymentBasis, min(max(l.Snap.PaymentCount, 0), 999))
	return err
}

// saveTask records the letter's current to-do (the caller's own row).
func saveTask(ctx context.Context, tx pgx.Tx, id uuid.UUID, key string, due *time.Time, seq int) error {
	_, err := tx.Exec(ctx, `UPDATE dunning_letters SET task_key = $2, task_due = $3, task_seq = $4
		WHERE id = $1 AND owner_id = lh_user_id()`, id, key, due, seq)
	return err
}

// clip keeps a snapshot text within its column.
func clip(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
}

func deleteLetter(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if err := deleteLinks(ctx, tx, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM dunning_letters WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}
