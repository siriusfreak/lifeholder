package tasks

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// donationTaskKey matches the tax module's Zuwendungsbestätigung to-do of a booking
// (tax.unterhalt:<year>:<transaction>:zuwendungsbestaetigung, §9.35): its title names the payee and
// the amount.
const donationTaskKey = `dedupe_key LIKE ANY (SELECT 'tax.unterhalt:%:' || i::text || ':zuwendungsbestaetigung' FROM unnest($1::uuid[]) AS i)`

// TransactionDerived implements finance.Derived for to-dos other modules build from a booking
// (§9.1): main adds it to finance's Derived. An account made private takes their open to-dos
// private at once (the other members no longer see them); a deleted account's open to-dos are dismissed.
type TransactionDerived struct{}

// SetSubjectsVisibility implements finance.Derived (subjectKind "transaction").
func (TransactionDerived) SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error {
	if subjectKind != "transaction" || v != scope.Private || len(ids) == 0 {
		return nil
	}
	// A private to-do has no assignee (tasks_assignee_check), so no rotation or turn order either.
	_, err := tx.Exec(ctx, `UPDATE tasks SET visibility = 'private', assignee_id = NULL, rotation = 'none',
			rotation_members = NULL
		WHERE owner_id = lh_user_id() AND origin = 'module' AND visibility <> 'private' AND `+donationTaskKey, ids)
	return err
}

// DeleteSubjects implements finance.Derived.
func (TransactionDerived) DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error {
	if subjectKind != "transaction" || len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE tasks SET status = 'dismissed', completed_at = now()
		WHERE owner_id = lh_user_id() AND origin = 'module' AND status = 'open' AND `+donationTaskKey, ids)
	return err
}
