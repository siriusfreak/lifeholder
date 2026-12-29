package events

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// Channel is the LISTEN/NOTIFY channel for change notices.
const Channel = "lh_events"

// Publisher is how modules emit events (§9.7).
type Publisher interface {
	Publish(ctx context.Context, tx pgx.Tx, e Event) error
}

// Inserter is satisfied by *river.Client[pgx.Tx].
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Outbox implements Publisher. Everything happens in the caller's transaction: the event row, the
// dispatch job and the notification all become visible on commit or not at all.
type Outbox struct {
	catalog *Catalog
	jobs    Inserter
	clock   clock.Clock
}

var _ Publisher = (*Outbox)(nil)

// NewOutbox returns a publisher. catalog may be nil to accept any well-formed kind.
func NewOutbox(catalog *Catalog, jobs Inserter, c clock.Clock) *Outbox {
	return &Outbox{catalog: catalog, jobs: jobs, clock: c}
}

// Publish inserts e, enqueues its dispatch and notifies listeners. tx must be a scoped
// transaction (db.InScope) or a system one; the events INSERT policy checks the owner.
func (o *Outbox) Publish(ctx context.Context, tx pgx.Tx, e Event) error {
	if e.ID == uuid.Nil {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		e.ID = id
	}
	if e.CorrelationID == uuid.Nil {
		e.CorrelationID = e.ID
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = o.clock.Now()
	}
	if err := e.validate(o.catalog); err != nil {
		return err
	}
	payload := e.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	var causation *uuid.UUID
	if e.CausationID != uuid.Nil {
		causation = &e.CausationID
	}
	_, err := tx.Exec(ctx, `INSERT INTO events
		(id, kind, subject_kind, subject_id, owner_id, household_id, visibility, payload, causation_id, correlation_id, depth, origin, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		e.ID, e.Kind, e.SubjectKind, e.SubjectID, e.OwnerID, e.HouseholdID, string(e.Visibility), payload,
		causation, e.CorrelationID, e.Depth, e.Origin, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("events: insert: %w", err)
	}
	if _, err := o.jobs.InsertTx(ctx, tx, DispatchArgs{
		ScopedArgs: jobs.ScopedArgs{UserID: e.OwnerID, HouseholdID: e.HouseholdID},
		EventID:    e.ID,
	}, nil); err != nil {
		return fmt.Errorf("events: enqueue dispatch: %w", err)
	}
	msg, err := json.Marshal(wire{ID: e.ID, Kind: e.Kind, SubjectKind: e.SubjectKind, SubjectID: e.SubjectID,
		OwnerID: e.OwnerID, HouseholdID: e.HouseholdID, Visibility: e.Visibility})
	if err != nil {
		return err
	}
	// pg_notify inside the transaction is delivered on commit only.
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, string(msg)); err != nil {
		return fmt.Errorf("events: notify: %w", err)
	}
	return nil
}
