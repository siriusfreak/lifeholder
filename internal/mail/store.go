package mail

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// All functions here run inside a transaction opened with db.InScope; RLS limits every statement
// to rows the scope may see, the explicit owner predicates make intent visible.

// ---- google_accounts ----

const accountColumns = `id, owner_id, household_id, google_sub, email, scopes, refresh_token_sealed, status,
	COALESCE(history_id::text, ''), last_seen_at, backfill_status, COALESCE(backfill_cursor, ''), backfill_after,
	backfill_count, last_sync_at, COALESCE(last_error, ''), created_at, updated_at`

func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	var status, history string
	err := row.Scan(&a.ID, &a.OwnerID, &a.HouseholdID, &a.GoogleSub, &a.Email, &a.Scopes, &a.SealedRefresh, &status,
		&history, &a.LastSeenAt, &a.BackfillStatus, &a.BackfillCursor, &a.BackfillAfter, &a.BackfillCount,
		&a.LastSyncAt, &a.LastError, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	a.Status = AccountStatus(status)
	if history != "" {
		if a.HistoryID, err = strconv.ParseUint(history, 10, 64); err != nil {
			return Account{}, fmt.Errorf("mail: history id: %w", err)
		}
	}
	return a, nil
}

// ownAccount returns the caller's linked account, locked when forUpdate.
func ownAccount(ctx context.Context, tx pgx.Tx, forUpdate bool) (Account, error) {
	q := `SELECT ` + accountColumns + ` FROM google_accounts WHERE owner_id = lh_user_id()`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanAccount(tx.QueryRow(ctx, q))
}

func accountByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Account, error) {
	q := `SELECT ` + accountColumns + ` FROM google_accounts WHERE id = $1 AND owner_id = lh_user_id()`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanAccount(tx.QueryRow(ctx, q, id))
}

// insertAccount creates the caller's account row. A unique violation on google_sub means the
// Google account is linked to someone else (whose row this scope cannot read).
func insertAccount(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID, sub, email string, scopes []string, sealed string) error {
	_, err := tx.Exec(ctx, `INSERT INTO google_accounts (id, owner_id, household_id, google_sub, email, scopes, refresh_token_sealed)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, s.UserID, s.HouseholdID, sub, email, scopes, sealed)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "google_accounts_google_sub_key" {
		return ErrLinkedToOther
	}
	return err
}

func relinkAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, email string, scopes []string, sealed string) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET email = $2, scopes = $3, refresh_token_sealed = $4,
		status = 'active', last_error = NULL WHERE id = $1`, id, email, scopes, sealed)
	return err
}

// markNeedsReauth flips an active account; reports whether it changed.
func markNeedsReauth(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE google_accounts SET status = 'needs_reauth', last_error = 'invalid_grant'
		WHERE id = $1 AND status = 'active'`, id)
	return tag.RowsAffected() == 1, err
}

func setRefreshToken(ctx context.Context, tx pgx.Tx, id uuid.UUID, sealed string) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET refresh_token_sealed = $2 WHERE id = $1`, id, sealed)
	return err
}

func startBackfill(ctx context.Context, tx pgx.Tx, id uuid.UUID, historyID uint64, after time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET history_id = $2::numeric, backfill_status = 'running',
		backfill_after = $3, backfill_cursor = NULL, backfill_count = 0, last_sync_at = now(), last_error = NULL
		WHERE id = $1`, id, strconv.FormatUint(historyID, 10), after)
	return err
}

// restartBackfill runs the backfill again from after (the "load data since" date moved earlier);
// the history id and the stored count stay.
func restartBackfill(ctx context.Context, tx pgx.Tx, id uuid.UUID, after time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET backfill_status = 'running', backfill_after = $2,
		backfill_cursor = NULL WHERE id = $1`, id, after)
	return err
}

// rebaseBackfill restarts a running backfill from to, if its bound is still from (the page that
// noticed the later date is the only one doing it); reports whether it did.
func rebaseBackfill(ctx context.Context, tx pgx.Tx, id uuid.UUID, from, to time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE google_accounts SET backfill_after = $3, backfill_cursor = NULL
		WHERE id = $1 AND backfill_status = 'running' AND backfill_after = $2`, id, from, to)
	return tag.RowsAffected() == 1, err
}

// advanceBackfill moves the cursor from prev to cursor for the run whose bound is after; reports
// false (and changes nothing) when the backfill was restarted since or another page already moved
// the cursor from prev: of two chains on one cursor only one goes on.
func advanceBackfill(ctx context.Context, tx pgx.Tx, id uuid.UUID, after time.Time, prev, cursor string, stored int) (bool, error) {
	status := BackfillRunning
	var cur *string
	if cursor == "" {
		status = BackfillDone
	} else {
		cur = &cursor
	}
	tag, err := tx.Exec(ctx, `UPDATE google_accounts SET backfill_cursor = $2, backfill_status = $3,
		backfill_count = backfill_count + $4
		WHERE id = $1 AND backfill_status = 'running' AND backfill_after = $5 AND COALESCE(backfill_cursor, '') = $6`,
		id, cur, status, stored, after, prev)
	return tag.RowsAffected() == 1, err
}

func setSynced(ctx context.Context, tx pgx.Tx, id uuid.UUID, historyID uint64) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET history_id = $2::numeric, last_sync_at = now(), last_error = NULL
		WHERE id = $1`, id, strconv.FormatUint(historyID, 10))
	return err
}

func setSyncError(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET last_error = left($2, 200) WHERE id = $1`, id, msg)
	return err
}

func bumpLastSeen(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE google_accounts SET last_seen_at = GREATEST(COALESCE(last_seen_at, $2), $2) WHERE id = $1`, id, at)
	return err
}

// deleteAccount removes the caller's account; emails and attachments cascade. It returns the blob
// keys and email ids to purge.
func deleteAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID) (blobs, emails []uuid.UUID, err error) {
	rows, err := tx.Query(ctx, `SELECT id, raw_blob_key FROM emails WHERE account_id = $1 AND owner_id = lh_user_id()`, id)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var eid uuid.UUID
		var key *uuid.UUID
		if err := rows.Scan(&eid, &key); err != nil {
			rows.Close()
			return nil, nil, err
		}
		emails = append(emails, eid)
		if key != nil {
			blobs = append(blobs, *key)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM google_accounts WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err != nil {
		return nil, nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, nil, ErrNotFound
	}
	return blobs, emails, nil
}

// ---- emails ----

const emailColumns = `e.id, e.owner_id, e.household_id, e.account_id, a.email, e.gmail_id, e.thread_id, e.internal_at,
	e.from_addr, e.from_name, e.to_addrs, e.subject, e.snippet, e.labels, e.list_unsubscribe, e.sender_verified,
	e.raw_blob_key, e.size_bytes, e.kind, e.classified_by, e.classified_at, e.llm_provider, e.llm_model, e.done_at, e.created_at`

func scanEmail(row pgx.Row, withBody bool) (Email, error) {
	var e Email
	var kind, by *string
	dest := []any{&e.ID, &e.OwnerID, &e.HouseholdID, &e.AccountID, &e.AccountEmail, &e.GmailID, &e.ThreadID, &e.InternalAt,
		&e.FromAddr, &e.FromName, &e.ToAddrs, &e.Subject, &e.Snippet, &e.Labels, &e.ListUnsubscribe, &e.SenderVerified,
		&e.RawBlobKey, &e.SizeBytes, &kind, &by, &e.ClassifiedAt, &e.LLMProvider, &e.LLMModel, &e.DoneAt, &e.CreatedAt}
	if withBody {
		dest = append(dest, &e.BodyText)
	}
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Email{}, ErrNotFound
		}
		return Email{}, err
	}
	if kind != nil {
		k := Kind(*kind)
		e.Kind = &k
	}
	if by != nil {
		b := ClassifiedBy(*by)
		e.ClassifiedBy = &b
	}
	return e, nil
}

func getEmail(ctx context.Context, tx pgx.Tx, id uuid.UUID, withBody bool) (Email, error) {
	cols := emailColumns
	if withBody {
		cols += `, e.body_text`
	}
	return scanEmail(tx.QueryRow(ctx, `SELECT `+cols+` FROM emails e JOIN google_accounts a ON a.id = e.account_id
		WHERE e.id = $1 AND e.owner_id = lh_user_id()`, id), withBody)
}

// newEmail is the row ingest inserts.
type newEmail struct {
	scope           scope.Scope
	provider        string // emails.provider: the mailbox plugin's id
	accountID       uuid.UUID
	gmailID         string
	threadID        string
	internalAt      time.Time
	fromAddr        string
	fromName        string
	toAddrs         string
	subject         string
	snippet         string
	body            string
	labels          []string
	listUnsubscribe bool
	senderVerified  bool
	rawBlobKey      *uuid.UUID
	size            int
}

// insertEmail inserts the row; created is false when the message was stored before.
func insertEmail(ctx context.Context, tx pgx.Tx, n newEmail) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO emails (owner_id, household_id, account_id, gmail_id, thread_id, internal_at,
			from_addr, from_name, to_addrs, subject, snippet, body_text, labels, list_unsubscribe, sender_verified,
			raw_blob_key, size_bytes, nested_version, provider)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		ON CONFLICT (account_id, gmail_id) DO NOTHING RETURNING id`,
		n.scope.UserID, n.scope.HouseholdID, n.accountID, n.gmailID, n.threadID, n.internalAt, n.fromAddr, n.fromName,
		n.toAddrs, n.subject, n.snippet, n.body, n.labels, n.listUnsubscribe, n.senderVerified, n.rawBlobKey,
		n.size, NestedParseVersion, cmp.Or(n.provider, DefaultMailProvider)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

// knownGmailIDs returns which of ids are already stored for the account.
func knownGmailIDs(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, ids []string) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT gmail_id FROM emails WHERE account_id = $1 AND gmail_id = ANY($2)`, accountID, ids)
	if err != nil {
		return nil, err
	}
	known, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(known))
	for _, k := range known {
		out[k] = true
	}
	return out, nil
}

// insertAttachment stores one attachment row; messagePath is the inner message it belongs to (""
// = the outer mail, §9.85).
func insertAttachment(ctx context.Context, tx pgx.Tx, s scope.Scope, emailID uuid.UUID, messagePath string, a parsedAttachment) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO email_attachments (owner_id, household_id, email_id, message_path, part_index,
			filename, mime_type, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (email_id, message_path, part_index) DO UPDATE SET filename = EXCLUDED.filename
		RETURNING id`, s.UserID, s.HouseholdID, emailID, messagePath, a.Index, a.Filename, truncateRunes(a.MIMEType, 100),
		len(a.Data)).Scan(&id)
	return id, err
}

const attachmentColumns = `id, email_id, message_path, part_index, filename, mime_type, size_bytes, document_id`

func scanAttachment(r pgx.Row) (Attachment, error) {
	var a Attachment
	err := r.Scan(&a.ID, &a.EmailID, &a.MessagePath, &a.PartIndex, &a.Filename, &a.MIMEType, &a.SizeBytes, &a.DocumentID)
	return a, err
}

func listAttachments(ctx context.Context, tx pgx.Tx, emailID uuid.UUID) ([]Attachment, error) {
	rows, err := tx.Query(ctx, `SELECT `+attachmentColumns+` FROM email_attachments
		WHERE email_id = $1 AND owner_id = lh_user_id() ORDER BY message_path, part_index`, emailID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Attachment, error) { return scanAttachment(r) })
}

func getAttachment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Attachment, error) {
	a, err := scanAttachment(tx.QueryRow(ctx, `SELECT `+attachmentColumns+` FROM email_attachments
		WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	return a, err
}

// upsertPart stores one inner message of an email (§9.85).
func upsertPart(ctx context.Context, tx pgx.Tx, s scope.Scope, emailID uuid.UUID, m innerMessage) error {
	var sent *time.Time
	if !m.Date.IsZero() {
		sent = &m.Date
	}
	_, err := tx.Exec(ctx, `INSERT INTO email_parts (owner_id, household_id, email_id, path, format, from_addr, from_name,
			subject, sent_at, body_text)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (email_id, path) DO UPDATE SET format = EXCLUDED.format, from_addr = EXCLUDED.from_addr,
			from_name = EXCLUDED.from_name, subject = EXCLUDED.subject, sent_at = EXCLUDED.sent_at, body_text = EXCLUDED.body_text`,
		s.UserID, s.HouseholdID, emailID, m.Path, m.Format, truncateRunes(m.FromAddr, 320), truncateRunes(m.FromName, 300),
		truncateRunes(m.Subject, maxSubjectRunes), sent, m.Text)
	return err
}

// listParts returns the inner messages of one of the caller's own emails, in path order. Only the
// mailbox owner reads them (owner_id = lh_user_id() on top of RLS, §9.11).
func listParts(ctx context.Context, tx pgx.Tx, emailID uuid.UUID) ([]Part, error) {
	rows, err := tx.Query(ctx, `SELECT path, format, from_addr, from_name, subject, sent_at, body_text
		FROM email_parts WHERE email_id = $1 AND owner_id = lh_user_id() ORDER BY string_to_array(path, '/')::int[]`, emailID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Part, error) {
		var p Part
		err := r.Scan(&p.Path, &p.Format, &p.FromAddr, &p.FromName, &p.Subject, &p.SentAt, &p.BodyText)
		return p, err
	})
}

func setAttachmentDocument(ctx context.Context, tx pgx.Tx, id, documentID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE email_attachments SET document_id = $2 WHERE id = $1`, id, documentID)
	return err
}

// storeClassification records the kind (and the validated LLM answer, if any).
func storeClassification(ctx context.Context, tx pgx.Tx, id uuid.UUID, kind Kind, by ClassifiedBy, extracted json.RawMessage, provider, model string) error {
	var prov, mod *string
	if provider != "" {
		prov = &provider
	}
	if model != "" {
		mod = &model
	}
	var ex any
	if len(extracted) > 0 {
		ex = extracted
	}
	_, err := tx.Exec(ctx, `UPDATE emails SET kind = $2, classified_by = $3, classified_at = now(), extracted = $4,
		llm_provider = $5, llm_model = $6 WHERE id = $1`, id, string(kind), string(by), ex, prov, mod)
	return err
}

func setDone(ctx context.Context, tx pgx.Tx, id uuid.UUID, done bool) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE emails SET done_at = CASE WHEN $2 THEN COALESCE(done_at, now()) END
		WHERE id = $1 AND owner_id = lh_user_id()`, id, done)
	return tag.RowsAffected() == 1, err
}

func setLabels(ctx context.Context, tx pgx.Tx, id uuid.UUID, labels []string) error {
	_, err := tx.Exec(ctx, `UPDATE emails SET labels = $2 WHERE id = $1`, id, labels)
	return err
}

// emailCursor is the keyset position of a list page.
type emailCursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"i"`
}

func (c emailCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (*emailCursor, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c emailCursor
	if err := json.Unmarshal(b, &c); err != nil || c.ID == uuid.Nil {
		return nil, ErrBadCursor
	}
	return &c, nil
}

// triageKinds are the kinds that need a look; personal mail is not the inbox's business.
var triageKinds = []string{string(KindReceipt), string(KindOrder), string(KindShipping), string(KindOffer),
	string(KindDiscount), string(KindInvoice), string(KindNewsletter), string(KindBank), string(KindPayslipNotice)}

// zoneName is the zone the inbox's days and months are counted in: the household's (HOUSEHOLD_TZ),
// so a mail at 00:30 on the 1st belongs to the new month as the browser shows it, not to the
// previous one as UTC would. nil = UTC.
func zoneName(loc *time.Location) string {
	if loc == nil {
		return "UTC"
	}
	return loc.String()
}

// emailViewCond narrows emails to a view; the owner predicate is always there (mail is private to
// its owner, §9.11, on top of RLS).
func emailViewCond(view View, args []any) (string, []any) {
	q := ` WHERE e.owner_id = lh_user_id()`
	if view == ViewTriage {
		args = append(args, triageKinds)
		q += fmt.Sprintf(` AND e.done_at IS NULL AND e.kind = ANY($%d)`, len(args))
	}
	return q, args
}

// dateOnly is before as the SQL date parameter ("" = no bound).
func dateOnly(before time.Time) string {
	if before.IsZero() {
		return ""
	}
	return before.Format(time.DateOnly)
}

// listEmails returns one page; before (zero = none) keeps mails of days before that day only, which
// is how the month jumper starts the list at the end of a month (emails_owner_internal_idx serves
// both the bound and the order).
func listEmails(ctx context.Context, tx pgx.Tx, view View, after *emailCursor, before time.Time, zone string, limit int) ([]Email, error) {
	cond, args := emailViewCond(view, nil)
	q := `SELECT ` + emailColumns + ` FROM emails e JOIN google_accounts a ON a.id = e.account_id` + cond
	if b := dateOnly(before); b != "" {
		args = append(args, b, zone)
		q += fmt.Sprintf(` AND e.internal_at < ($%d::date::timestamp AT TIME ZONE $%d)`, len(args)-1, len(args))
	}
	if after != nil {
		args = append(args, after.At, after.ID)
		q += fmt.Sprintf(` AND (e.internal_at, e.id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	q += fmt.Sprintf(` ORDER BY e.internal_at DESC, e.id DESC LIMIT $%d`, len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Email, error) { return scanEmail(r, false) })
}

// MonthCount is how many rows of a list fall in one month (YYYY-MM, household zone).
type MonthCount struct {
	Month string
	Count int
}

// maxMonths bounds the month lists: fifty years of mail.
const maxMonths = 600

func collectMonths(rows pgx.Rows) ([]MonthCount, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (MonthCount, error) {
		var m MonthCount
		err := r.Scan(&m.Month, &m.Count)
		return m, err
	})
}

// emailMonths counts the caller's own emails of a view per month, newest first.
func emailMonths(ctx context.Context, tx pgx.Tx, view View, zone string) ([]MonthCount, error) {
	cond, args := emailViewCond(view, nil)
	args = append(args, zone, maxMonths)
	rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT to_char(e.internal_at AT TIME ZONE $%d, 'YYYY-MM') AS m, count(*) FROM emails e`,
		len(args)-1)+cond+fmt.Sprintf(` GROUP BY m ORDER BY m DESC LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, err
	}
	return collectMonths(rows)
}

// Counts per inbox section for the caller.
type Counts struct {
	Triage   int
	Receipts int
	Orders   int
	Offers   int
	Invoices int
}

func countEmails(ctx context.Context, tx pgx.Tx, today time.Time) (Counts, error) {
	var c Counts
	err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM emails WHERE owner_id = lh_user_id() AND done_at IS NULL AND kind = ANY($1)),
			(SELECT count(*) FROM mail_extractions WHERE kind = 'receipt'),
			(SELECT count(*) FROM mail_extractions WHERE kind = 'order'),
			(SELECT count(*) FROM mail_extractions WHERE kind = 'offer' AND (valid_until IS NULL OR valid_until >= $2)),
			(SELECT count(*) FROM mail_extractions WHERE kind = 'invoice')`, triageKinds, today).
		Scan(&c.Triage, &c.Receipts, &c.Orders, &c.Offers, &c.Invoices)
	return c, err
}

// ---- mail_extractions ----

const extractionColumns = `x.id, x.owner_id, x.household_id, x.visibility, x.email_id, x.kind, x.merchant, x.total::text,
	x.currency, x.occurred_on, x.order_ref, x.items, x.discount_code, x.discount_text, x.valid_until, x.llm_provider,
	x.llm_model, x.created_at, x.updated_at, u.display_name,
	e.id, e.subject, e.from_name, e.from_addr, e.internal_at,
	(SELECT coalesce(jsonb_agg(jsonb_build_object('id', a.document_id, 'filename', a.filename) ORDER BY a.part_index), '[]')
		FROM email_attachments a WHERE a.email_id = e.id AND a.document_id IS NOT NULL)`

// extractionFrom joins the email: RLS hides the spouse's email, so Source stays nil for them, and
// with it the documents made from its attachments (email_attachments is owner-only too, §9.11).
const extractionFrom = ` FROM mail_extractions x JOIN users u ON u.id = x.owner_id LEFT JOIN emails e ON e.id = x.email_id`

func scanExtraction(row pgx.Row) (Extraction, error) {
	var x Extraction
	var vis, kind string
	var items []byte
	var srcID *uuid.UUID
	var subject, fromName, fromAddr *string
	var at *time.Time
	var docs []byte
	err := row.Scan(&x.ID, &x.OwnerID, &x.HouseholdID, &vis, &x.EmailID, &kind, &x.Merchant, &x.Total, &x.Currency,
		&x.OccurredOn, &x.OrderRef, &items, &x.DiscountCode, &x.DiscountText, &x.ValidUntil, &x.LLMProvider, &x.LLMModel,
		&x.CreatedAt, &x.UpdatedAt, &x.OwnerName, &srcID, &subject, &fromName, &fromAddr, &at, &docs)
	if errors.Is(err, pgx.ErrNoRows) {
		return Extraction{}, ErrNotFound
	}
	if err != nil {
		return Extraction{}, err
	}
	x.Visibility, x.Kind = scope.Visibility(vis), ExtractionKind(kind)
	if err := json.Unmarshal(items, &x.Items); err != nil {
		return Extraction{}, err
	}
	if srcID != nil && subject != nil && at != nil {
		x.Source = &EmailSource{EmailID: *srcID, Subject: *subject, FromName: deref(fromName), FromAddr: deref(fromAddr), InternalAt: *at}
		if err := json.Unmarshal(docs, &x.Source.Documents); err != nil {
			return Extraction{}, err
		}
	}
	return x, nil
}

func getExtraction(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Extraction, error) {
	return scanExtraction(tx.QueryRow(ctx, `SELECT `+extractionColumns+extractionFrom+` WHERE x.id = $1`, id))
}

func extractionsOfEmail(ctx context.Context, tx pgx.Tx, emailID uuid.UUID) ([]Extraction, error) {
	rows, err := tx.Query(ctx, `SELECT `+extractionColumns+extractionFrom+` WHERE x.email_id = $1 ORDER BY x.kind`, emailID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Extraction, error) { return scanExtraction(r) })
}

// extractionsOfEmails loads the extractions of a page of emails in one query.
func extractionsOfEmails(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]Extraction, error) {
	rows, err := tx.Query(ctx, `SELECT `+extractionColumns+extractionFrom+` WHERE x.email_id = ANY($1) ORDER BY x.kind`, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Extraction, error) { return scanExtraction(r) })
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Extraction{}
	for _, x := range list {
		out[*x.EmailID] = append(out[*x.EmailID], x)
	}
	return out, nil
}

// extractionListedAt orders the lists of receipts, orders, offers and invoices: by the date each
// row shows (the document's date), newest first, so a backfilled January invoice does not sit above
// this week's. An extraction without a date takes the time its mail came, as the row shows it (a
// backfilled undated receipt of last spring sits in last spring, not under today), or, for whoever
// may not see the mail (RLS hides the spouse's email, so e is NULL for them), the moment it was
// found. listedAt is the same value in Go, for the page cursor.
const extractionListedAt = `COALESCE(x.occurred_on::timestamp AT TIME ZONE 'UTC', e.internal_at, x.created_at)`

// extractionListedDay is the day a row is listed under, in the household zone (parameter zoneArg):
// what the month jumper's bound and the month counts use. For a zone ahead of UTC (Berlin),
// ordering by extractionListedAt never puts a later day below an earlier one.
func extractionListedDay(zoneArg int) string {
	return fmt.Sprintf(`COALESCE(x.occurred_on, (COALESCE(e.internal_at, x.created_at) AT TIME ZONE $%d)::date)`, zoneArg)
}

func (x Extraction) listedAt() time.Time {
	if x.OccurredOn != nil {
		y, m, d := x.OccurredOn.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	if x.Source != nil {
		return x.Source.InternalAt
	}
	return x.CreatedAt
}

// ExtractionFilter selects one page of extractions.
type ExtractionFilter struct {
	Kind   ExtractionKind // "" = any
	Scope  ListScope
	Query  string    // matches merchant, order ref or items (agent tool)
	Before time.Time // zero = none; rows listed on days before this one (month jumper)
	Zone   string    // the household zone Before and month counts are read in (set by Service)
	Cursor string
	Limit  int
}

// extractionCond is the WHERE of an extraction list and of its month counts. Visibility is RLS's
// (own rows plus those shared with the household); the scope only narrows it.
func extractionCond(f ExtractionFilter, args []any) (string, []any) {
	q := ` WHERE true`
	add := func(cond string, v any) {
		args = append(args, v)
		q += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.Kind != "" {
		add(`x.kind = $%d`, string(f.Kind))
	}
	switch f.Scope {
	case ListMine:
		q += ` AND x.owner_id = lh_user_id()`
	case ListHousehold:
		q += ` AND x.visibility = 'household'`
	}
	if f.Query != "" {
		add(`(x.merchant ILIKE '%%' || $%[1]d || '%%' OR x.order_ref ILIKE '%%' || $%[1]d || '%%' OR x.items::text ILIKE '%%' || $%[1]d || '%%')`, f.Query)
	}
	if b := dateOnly(f.Before); b != "" {
		args = append(args, f.Zone)
		add(extractionListedDay(len(args))+` < $%d::date`, b)
	}
	return q, args
}

// extractionMonths counts the extractions of a list per month, newest first.
func extractionMonths(ctx context.Context, tx pgx.Tx, f ExtractionFilter) ([]MonthCount, error) {
	cond, args := extractionCond(f, nil)
	args = append(args, f.Zone, maxMonths)
	// cond is already formatted (a search's ILIKE carries literal %): it is not passed through Sprintf again.
	rows, err := tx.Query(ctx, `SELECT to_char(`+extractionListedDay(len(args)-1)+`, 'YYYY-MM') AS m, count(*)
		FROM mail_extractions x LEFT JOIN emails e ON e.id = x.email_id`+cond+
		fmt.Sprintf(` GROUP BY m ORDER BY m DESC LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, err
	}
	return collectMonths(rows)
}

func listExtractions(ctx context.Context, tx pgx.Tx, f ExtractionFilter, after *emailCursor) ([]Extraction, error) {
	cond, args := extractionCond(f, nil)
	q := `SELECT ` + extractionColumns + extractionFrom + cond
	if after != nil {
		args = append(args, after.At, after.ID)
		q += fmt.Sprintf(` AND (`+extractionListedAt+`, x.id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	args = append(args, f.Limit+1)
	q += fmt.Sprintf(` ORDER BY `+extractionListedAt+` DESC, x.id DESC LIMIT $%d`, len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Extraction, error) { return scanExtraction(r) })
}

// newExtraction is one entity the classifier found.
type newExtraction struct {
	kind         ExtractionKind
	merchant     string
	total        *string
	currency     *string
	occurredOn   *time.Time
	orderRef     string
	items        []Item
	discountCode string
	discountText string
	validUntil   *time.Time
	provider     string
	model        string
}

// upsertExtraction stores one entity per (email, kind); a re-run refreshes the facts but keeps
// the owner's sharing decision.
func upsertExtraction(ctx context.Context, tx pgx.Tx, s scope.Scope, emailID uuid.UUID, n newExtraction) (uuid.UUID, scope.Visibility, error) {
	items := n.items
	if items == nil {
		items = []Item{}
	}
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return uuid.Nil, "", err
	}
	var id uuid.UUID
	var vis string
	err = tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant, total, currency,
			occurred_on, order_ref, items, discount_code, discount_text, valid_until, llm_provider, llm_model)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, ''), NULLIF($15, ''))
		ON CONFLICT (email_id, kind) DO UPDATE SET merchant = EXCLUDED.merchant, total = EXCLUDED.total,
			currency = EXCLUDED.currency, occurred_on = EXCLUDED.occurred_on, order_ref = EXCLUDED.order_ref,
			items = EXCLUDED.items, discount_code = EXCLUDED.discount_code, discount_text = EXCLUDED.discount_text,
			valid_until = EXCLUDED.valid_until, llm_provider = EXCLUDED.llm_provider, llm_model = EXCLUDED.llm_model
		RETURNING id, visibility`,
		s.UserID, s.HouseholdID, emailID, string(n.kind), n.merchant, n.total, n.currency, n.occurredOn, n.orderRef,
		itemsJSON, n.discountCode, n.discountText, n.validUntil, n.provider, n.model).Scan(&id, &vis)
	return id, scope.Visibility(vis), err
}

func setExtractionVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	_, err := tx.Exec(ctx, `UPDATE mail_extractions SET visibility = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, string(v))
	return err
}

// actionsOfEmail lists Gmail mutations proposed for an email (newest first).
func actionsOfEmail(ctx context.Context, tx pgx.Tx, emailID uuid.UUID) ([]ActionRef, error) {
	rows, err := tx.Query(ctx, `SELECT id, action_kind, status, params, created_at FROM proposed_actions
		WHERE owner_id = lh_user_id() AND action_kind = ANY($1) AND params->>'email_id' = $2
		ORDER BY created_at DESC LIMIT 20`, []string{ActionLabel, ActionArchive}, emailID.String())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ActionRef, error) {
		var a ActionRef
		err := r.Scan(&a.ID, &a.Kind, &a.Status, &a.Params, &a.CreatedAt)
		return a, err
	})
}

// ownerPrefs are the mailbox owner's settings the classifier honours.
type ownerPrefs struct {
	locale      string
	llmFallback bool
}

// loadOwnerPrefs falls back to English and no fallback provider on error: the privacy-safe defaults.
func loadOwnerPrefs(ctx context.Context, tx pgx.Tx, owner uuid.UUID) ownerPrefs {
	var p ownerPrefs
	if err := tx.QueryRow(ctx, `SELECT locale, llm_fallback_private FROM users WHERE id = $1`, owner).Scan(&p.locale, &p.llmFallback); err != nil {
		return ownerPrefs{locale: "en"}
	}
	return p
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
