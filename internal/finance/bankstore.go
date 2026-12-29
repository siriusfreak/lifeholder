package finance

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- link attempts ----

const attemptColumns = `id, owner_id, aspsp_name, aspsp_country, status, error, tries, valid_until, connection_id, created_at`

func scanAttempt(row pgx.Row) (LinkAttempt, error) {
	var a LinkAttempt
	var status string
	var errCode *string
	err := row.Scan(&a.ID, &a.OwnerID, &a.BankName, &a.Country, &status, &errCode, &a.Tries, &a.ValidUntil, &a.ConnectionID,
		&a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return LinkAttempt{}, ErrNotFound
	}
	a.Status, a.Error = LinkStatus(status), deref(errCode)
	return a, err
}

type newAttempt struct {
	bank, country   string
	stateHash       []byte
	authorizationID string
	validUntil      time.Time
	tries           int
	retryOf         *uuid.UUID
	at              time.Time
}

func insertAttempt(ctx context.Context, tx pgx.Tx, sc scope.Scope, n newAttempt) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO bank_link_attempts (owner_id, household_id, provider, aspsp_name, aspsp_country,
		state_hash, authorization_id, valid_until, tries, retry_of, created_at)
		VALUES ($1, $2, 'enablebanking', $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
		sc.UserID, sc.HouseholdID, n.bank, n.country, n.stateHash, nullable(n.authorizationID), n.validUntil,
		n.tries, n.retryOf, n.at).Scan(&id)
	return id, err
}

func getAttempt(ctx context.Context, tx pgx.Tx, id uuid.UUID) (LinkAttempt, error) {
	return scanAttempt(tx.QueryRow(ctx, `SELECT `+attemptColumns+` FROM bank_link_attempts WHERE id = $1`, id))
}

// attemptByState finds the caller's attempt for a callback; RLS makes another member's state
// unknown.
func attemptByState(ctx context.Context, tx pgx.Tx, hash []byte) (LinkAttempt, error) {
	return scanAttempt(tx.QueryRow(ctx, `SELECT `+attemptColumns+` FROM bank_link_attempts WHERE state_hash = $1 FOR UPDATE`, hash))
}

func authorizeAttempt(ctx context.Context, tx pgx.Tx, id uuid.UUID, sealedCode string) error {
	_, err := tx.Exec(ctx, `UPDATE bank_link_attempts SET status = 'authorized', code_sealed = $2 WHERE id = $1`, id, sealedCode)
	return err
}

func failAttempt(ctx context.Context, tx pgx.Tx, id uuid.UUID, code string) error {
	_, err := tx.Exec(ctx, `UPDATE bank_link_attempts SET status = 'failed', error = $2, code_sealed = NULL WHERE id = $1`, id, code)
	return err
}

func completeAttempt(ctx context.Context, tx pgx.Tx, id, connID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE bank_link_attempts SET status = 'completed', connection_id = $2, code_sealed = NULL, error = NULL
		WHERE id = $1`, id, connID)
	return err
}

// sealedCode returns the attempt and its sealed code, locked.
func sealedCode(ctx context.Context, tx pgx.Tx, id uuid.UUID) (LinkAttempt, string, error) {
	var a LinkAttempt
	var status string
	var errCode, code *string
	err := tx.QueryRow(ctx, `SELECT `+attemptColumns+`, code_sealed FROM bank_link_attempts WHERE id = $1 FOR UPDATE`, id).
		Scan(&a.ID, &a.OwnerID, &a.BankName, &a.Country, &status, &errCode, &a.Tries, &a.ValidUntil, &a.ConnectionID,
			&a.CreatedAt, &code)
	if errors.Is(err, pgx.ErrNoRows) {
		return LinkAttempt{}, "", ErrNotFound
	}
	a.Status, a.Error = LinkStatus(status), deref(errCode)
	return a, deref(code), err
}

// openAttempts are the caller's recent attempts that did not end in a connection.
func openAttempts(ctx context.Context, tx pgx.Tx, since time.Time) ([]LinkAttempt, error) {
	rows, err := tx.Query(ctx, `SELECT `+attemptColumns+` FROM bank_link_attempts
		WHERE owner_id = lh_user_id() AND status <> 'completed' AND created_at >= $1 ORDER BY created_at DESC, id LIMIT 10`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LinkAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- connections ----

func insertConnection(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, bank, country, sealedSession string,
	validUntil, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO bank_connections (id, owner_id, household_id, provider, aspsp_name, aspsp_country,
		session_sealed, valid_until, created_at) VALUES ($1, $2, $3, 'enablebanking', $4, $5, $6, $7, $8)`,
		id, sc.UserID, sc.HouseholdID, bank, country, sealedSession, validUntil, at)
	return err
}

type connectionRow struct {
	Connection
	sealedSession    string
	expiryNotifiedAt *time.Time
}

const connectionColumns = `c.id, c.owner_id, c.aspsp_name, c.aspsp_country, c.status, c.valid_until, c.created_at,
	c.session_sealed, c.expiry_notified_at,
	ARRAY(SELECT a.name FROM accounts a WHERE a.connection_id = c.id ORDER BY a.name),
	(SELECT max(a.last_synced_at) FROM accounts a WHERE a.connection_id = c.id)`

func scanConnection(row pgx.Row) (connectionRow, error) {
	var c connectionRow
	var status string
	err := row.Scan(&c.ID, &c.OwnerID, &c.BankName, &c.Country, &status, &c.ValidUntil, &c.CreatedAt, &c.sealedSession,
		&c.expiryNotifiedAt, &c.Accounts, &c.LastSyncedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return connectionRow{}, ErrNotFound
	}
	c.Status = ConnectionStatus(status)
	return c, err
}

func getConnection(ctx context.Context, tx pgx.Tx, id uuid.UUID) (connectionRow, error) {
	return scanConnection(tx.QueryRow(ctx, `SELECT `+connectionColumns+` FROM bank_connections c WHERE c.id = $1 FOR UPDATE`, id))
}

func ownConnections(ctx context.Context, tx pgx.Tx) ([]connectionRow, error) {
	return queryConnections(ctx, tx, `SELECT `+connectionColumns+` FROM bank_connections c
		WHERE c.owner_id = lh_user_id() AND c.status NOT IN ('revoked', 'replaced') ORDER BY c.created_at DESC, c.id`)
}

func setConnectionStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, st ConnectionStatus) error {
	_, err := tx.Exec(ctx, `UPDATE bank_connections SET status = $2 WHERE id = $1`, id, string(st))
	return err
}

// replaceableOnLink are the caller's other live (active, expired or error) connections to the bank
// of a just completed link (keep) that no account points to any more: the new session took over all
// their accounts (or they had none left), e.g. a re-login or the renewal of an expired consent. A
// connection that still owns other accounts (partial overlap) stays.
func replaceableOnLink(ctx context.Context, tx pgx.Tx, keep uuid.UUID, bank, country string) ([]connectionRow, error) {
	return queryConnections(ctx, tx, `SELECT `+connectionColumns+` FROM bank_connections c
		WHERE c.owner_id = lh_user_id() AND c.status IN ('active', 'expired', 'error') AND c.id <> $1 AND c.aspsp_name = $2
		AND c.aspsp_country = $3 AND NOT EXISTS (SELECT 1 FROM accounts a WHERE a.connection_id = c.id)
		ORDER BY c.created_at, c.id FOR UPDATE OF c`, keep, bank, country)
}

// orphanConnections are the caller's live (active, expired or error) connections created before
// olderThan that no account points to while a newer active connection to the same bank exists:
// leftovers of a re-login or renewal before replacing was automatic, or of a link whose
// replacement step failed.
func orphanConnections(ctx context.Context, tx pgx.Tx, olderThan time.Time) ([]connectionRow, error) {
	return queryConnections(ctx, tx, `SELECT `+connectionColumns+` FROM bank_connections c
		WHERE c.owner_id = lh_user_id() AND c.status IN ('active', 'expired', 'error') AND c.created_at < $1
		AND NOT EXISTS (SELECT 1 FROM accounts a WHERE a.connection_id = c.id)
		AND EXISTS (SELECT 1 FROM bank_connections n WHERE n.owner_id = c.owner_id AND n.status = 'active'
			AND n.aspsp_name = c.aspsp_name AND n.aspsp_country = c.aspsp_country
			AND (n.created_at, n.id) > (c.created_at, c.id))
		ORDER BY c.created_at, c.id FOR UPDATE OF c`, olderThan)
}

func queryConnections(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]connectionRow, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []connectionRow
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func markExpiryNotified(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE bank_connections SET expiry_notified_at = $2 WHERE id = $1`, id, at)
	return err
}

// syncableAccounts are the caller's accounts behind an active bank connection.
func syncableAccounts(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT a.id FROM accounts a JOIN bank_connections c ON c.id = a.connection_id
		WHERE a.owner_id = lh_user_id() AND c.status = 'active' ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}
