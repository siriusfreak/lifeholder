package jobs

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Client is what services need from the River client to enqueue jobs inside their transactions.
type Client interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// ErrNotBound is returned by a Deferred inserter used before Bind.
var ErrNotBound = errors.New("jobs: river client not bound yet")

// Deferred breaks the construction cycle between modules and River: the River client needs every
// module's workers before it exists, while module services need an inserter when they are built.
// The composition root hands modules a Deferred, builds the client from the collected workers and
// then calls Bind. Nothing inserts before serving starts, so the window is only a wiring concern.
type Deferred struct {
	client atomic.Pointer[Client]
}

var _ Client = (*Deferred)(nil)

// Bind sets the real client.
func (d *Deferred) Bind(c Client) { d.client.Store(&c) }

func (d *Deferred) get() (Client, error) {
	c := d.client.Load()
	if c == nil {
		return nil, ErrNotBound
	}
	return *c, nil
}

// InsertTx implements Client.
func (d *Deferred) InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	c, err := d.get()
	if err != nil {
		return nil, err
	}
	return c.InsertTx(ctx, tx, args, opts)
}

// InsertManyTx implements Client.
func (d *Deferred) InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	c, err := d.get()
	if err != nil {
		return nil, err
	}
	return c.InsertManyTx(ctx, tx, params)
}
