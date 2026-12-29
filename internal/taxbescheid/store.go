package taxbescheid

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxbescheid/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Storage of tax_notices / tax_notice_payments (migration 20261220040000). Every statement runs in
// the caller's scope: RLS decides which notices and payments are visible.

// Store is the SQL of the notices (port.Store).
type Store struct{}

var _ port.Store = Store{}

type prepaymentJSON struct {
	Due    string `json:"due"`
	Amount string `json:"amount"`
}

func figuresJSON(f map[string][]decimal.Decimal) ([]byte, error) {
	m := make(map[string][]string, len(f))
	for k, vs := range f {
		s := make([]string, len(vs))
		for i, v := range vs {
			s[i] = v.String()
		}
		m[k] = s
	}
	return json.Marshal(m)
}

func parseFigures(b []byte) map[string][]decimal.Decimal {
	var m map[string][]string
	out := map[string][]decimal.Decimal{}
	if json.Unmarshal(b, &m) != nil {
		return out
	}
	for k, vs := range m {
		for _, s := range vs {
			if v, err := decimal.NewFromString(s); err == nil {
				out[k] = append(out[k], v)
			}
		}
	}
	return out
}

func prepaymentsJSON(ps []port.Prepayment) ([]byte, error) {
	out := make([]prepaymentJSON, len(ps))
	for i, p := range ps {
		out[i] = prepaymentJSON{Due: p.Due.Format("2006-01-02"), Amount: p.Amount.String()}
	}
	return json.Marshal(out)
}

func parsePrepayments(b []byte) []port.Prepayment {
	var in []prepaymentJSON
	if json.Unmarshal(b, &in) != nil {
		return nil
	}
	var out []port.Prepayment
	for _, p := range in {
		due, err := time.Parse("2006-01-02", p.Due)
		amt, err2 := decimal.NewFromString(p.Amount)
		if err == nil && err2 == nil {
			out = append(out, port.Prepayment{Due: due, Amount: amt})
		}
	}
	return out
}

// Upsert stores the caller's notice of a document; it returns the row id.
func (Store) Upsert(ctx context.Context, tx pgx.Tx, sc scope.Scope, n port.TaxNotice) (uuid.UUID, error) {
	figs, err := figuresJSON(n.Figures)
	if err != nil {
		return uuid.Nil, err
	}
	pps, err := prepaymentsJSON(n.Prepayments)
	if err != nil {
		return uuid.Nil, err
	}
	var year *int
	if n.TaxYear > 0 {
		year = &n.TaxYear
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO tax_notices (owner_id, household_id, visibility, document_id, kind, tax_year, title,
			issued_on, bekanntgabe, appeal_until, amended, joint, figures, refund, provisional, provisions, review_reserve,
			deviation, deviation_text, prepayments, finanzamt, steuernummer, parser_version, from_mail)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24)
		ON CONFLICT (owner_id, document_id) DO UPDATE SET visibility = EXCLUDED.visibility, kind = EXCLUDED.kind,
			tax_year = EXCLUDED.tax_year, title = EXCLUDED.title, issued_on = EXCLUDED.issued_on,
			bekanntgabe = EXCLUDED.bekanntgabe, appeal_until = EXCLUDED.appeal_until, amended = EXCLUDED.amended,
			joint = EXCLUDED.joint, figures = EXCLUDED.figures, refund = EXCLUDED.refund,
			provisional = EXCLUDED.provisional, provisions = EXCLUDED.provisions,
			review_reserve = EXCLUDED.review_reserve, deviation = EXCLUDED.deviation,
			deviation_text = EXCLUDED.deviation_text, prepayments = EXCLUDED.prepayments,
			finanzamt = EXCLUDED.finanzamt, steuernummer = EXCLUDED.steuernummer, parser_version = EXCLUDED.parser_version,
			from_mail = EXCLUDED.from_mail
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(n.Visibility), n.DocumentID, string(n.Kind), year, n.Title,
		n.IssuedOn, n.Bekanntgabe, n.AppealUntil, n.Amended, n.Joint, figs, n.Refund, n.Provisional, n.Provisions,
		n.ReviewReserve, n.Deviation, n.DeviationText, pps, n.Finanzamt, n.Steuernummer, n.ParserVersion, n.FromMail).Scan(&id)
	return id, err
}

// DeleteExcept drops the caller's notices whose document is no longer a notice (or gone).
func (Store) DeleteExcept(ctx context.Context, tx pgx.Tx, keep []uuid.UUID) (int64, error) {
	if keep == nil {
		keep = []uuid.UUID{}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM tax_notices WHERE owner_id = lh_user_id() AND NOT (document_id = ANY($1))`, keep)
	return tag.RowsAffected(), err
}

// ReplacePayments rewrites the caller's payment rows of a notice and the evidence links of its
// document to the matched bookings. A row (and link) is household-visible only when the notice is
// and its booking is on a shared account (sharedTx).
func (Store) ReplacePayments(ctx context.Context, tx pgx.Tx, sc scope.Scope, n port.TaxNotice, ps []port.NoticePayment, sharedTx map[uuid.UUID]bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM tax_notice_payments WHERE owner_id = lh_user_id() AND notice_id = $1`, n.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'document'
		AND from_id = $1 AND to_kind = 'transaction' AND role IN ($2, $3)`, n.DocumentID, port.RoleSettlement, port.RolePrepayment); err != nil {
		return err
	}
	for _, p := range ps {
		vis := scope.Private
		if p.TransactionID != nil && n.Visibility == scope.Household && sharedTx[*p.TransactionID] {
			vis = scope.Household
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tax_notice_payments (owner_id, household_id, visibility, notice_id, kind, due,
				expected, status, transaction_id, paid, paid_on)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (owner_id, notice_id, kind, due) DO NOTHING`,
			sc.UserID, sc.HouseholdID, string(vis), n.ID, p.Kind, p.Due, p.Expected, string(p.Status), p.TransactionID,
			p.Paid, p.PaidOn); err != nil {
			return err
		}
		if p.TransactionID == nil {
			continue
		}
		role := port.RolePrepayment
		if p.Kind == port.PaySettlement {
			role = port.RoleSettlement
		}
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id,
				to_kind, to_id, role) VALUES ($1, $2, $3, 'document', $4, 'transaction', $5, $6)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO NOTHING`,
			sc.UserID, sc.HouseholdID, string(vis), n.DocumentID, *p.TransactionID, role); err != nil {
			return err
		}
	}
	return nil
}

const noticeColumns = `id, owner_id, visibility, document_id, kind, COALESCE(tax_year, 0), title, issued_on, bekanntgabe,
	appeal_until, amended, joint, figures, refund, provisional, provisions, review_reserve, deviation, deviation_text,
	prepayments, finanzamt, steuernummer, parser_version, from_mail, updated_at, created_at`

func scanNotice(row pgx.Row) (port.TaxNotice, error) {
	var n port.TaxNotice
	var vis, kind string
	var figs, pps []byte
	err := row.Scan(&n.ID, &n.OwnerID, &vis, &n.DocumentID, &kind, &n.TaxYear, &n.Title, &n.IssuedOn, &n.Bekanntgabe,
		&n.AppealUntil, &n.Amended, &n.Joint, &figs, &n.Refund, &n.Provisional, &n.Provisions, &n.ReviewReserve,
		&n.Deviation, &n.DeviationText, &pps, &n.Finanzamt, &n.Steuernummer, &n.ParserVersion, &n.FromMail, &n.UpdatedAt, &n.CreatedAt)
	n.Visibility, n.Kind = scope.Visibility(vis), port.NoticeKind(kind)
	n.Figures, n.Prepayments = parseFigures(figs), parsePrepayments(pps)
	return n, err
}

// List returns the notices the caller sees: of one tax year (an assessment of the year, or
// a notice setting prepayments due in it), or all (year 0), with their visible payment rows.
func (Store) List(ctx context.Context, tx pgx.Tx, year int) ([]port.TaxNotice, error) {
	rows, err := tx.Query(ctx, `SELECT `+noticeColumns+` FROM tax_notices n
		WHERE $1 = 0 OR n.tax_year = $1
		   OR EXISTS (SELECT 1 FROM jsonb_array_elements(n.prepayments) e WHERE left(e->>'due', 4) = $2)
		ORDER BY issued_on NULLS LAST, created_at, id`, year, strconv.Itoa(year))
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.TaxNotice, error) { return scanNotice(r) })
	if err != nil || len(out) == 0 {
		return out, err
	}
	ids := make([]uuid.UUID, len(out))
	index := map[uuid.UUID]int{}
	for i, n := range out {
		ids[i], index[n.ID] = n.ID, i
	}
	prows, err := tx.Query(ctx, `SELECT id, notice_id, owner_id, visibility, kind, due, expected, status, transaction_id, paid, paid_on
		FROM tax_notice_payments WHERE notice_id = ANY($1) ORDER BY due, kind`, ids)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var p port.NoticePayment
		var vis, st string
		if err := prows.Scan(&p.ID, &p.NoticeID, &p.OwnerID, &vis, &p.Kind, &p.Due, &p.Expected, &st, &p.TransactionID,
			&p.Paid, &p.PaidOn); err != nil {
			return nil, err
		}
		p.Visibility, p.Status = scope.Visibility(vis), port.PaymentStatus(st)
		i := index[p.NoticeID]
		out[i].Payments = append(out[i].Payments, p)
	}
	return out, prows.Err()
}

// Get returns one visible notice with its payments.
func (s Store) Get(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.TaxNotice, error) {
	all, err := s.List(ctx, tx, 0)
	if err != nil {
		return port.TaxNotice{}, err
	}
	for _, n := range all {
		if n.ID == id {
			return n, nil
		}
	}
	return port.TaxNotice{}, taxport.ErrNotFound
}

// setNoticeVisibility makes the caller's notices of a document follow it; going private takes
// their payment rows and links private in the same transaction (sharing waits for the refresh,
// which re-checks each booking).
func setNoticeVisibility(ctx context.Context, tx pgx.Tx, docID uuid.UUID, v scope.Visibility) error {
	if _, err := tx.Exec(ctx, `UPDATE tax_notices SET visibility = $2 WHERE owner_id = lh_user_id() AND document_id = $1
		AND visibility <> $2`, docID, string(v)); err != nil {
		return err
	}
	if v != scope.Private {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE tax_notice_payments p SET visibility = 'private' FROM tax_notices n
		WHERE p.notice_id = n.id AND n.document_id = $1 AND p.owner_id = lh_user_id() AND p.visibility <> 'private'`, docID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = 'private' WHERE owner_id = lh_user_id()
		AND from_kind = 'document' AND from_id = $1 AND role IN ($2, $3) AND visibility <> 'private'`,
		docID, port.RoleSettlement, port.RolePrepayment)
	return err
}

// HasOwn reports whether the caller has a notice of their own.
func (Store) HasOwn(ctx context.Context, tx pgx.Tx) (bool, error) {
	var any bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_notices WHERE owner_id = lh_user_id())`).Scan(&any)
	return any, err
}

// PaymentOwners are the owners of the payment rows matched to a booking that the caller sees.
func (Store) PaymentOwners(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT owner_id FROM tax_notice_payments WHERE transaction_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}
