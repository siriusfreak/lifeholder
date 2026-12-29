package jobs_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

type countingClient struct{ one, many int }

func (c *countingClient) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	c.one++
	return &rivertype.JobInsertResult{}, nil
}

func (c *countingClient) InsertManyTx(context.Context, pgx.Tx, []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	c.many++
	return nil, nil
}

type noArgs struct{}

func (noArgs) Kind() string { return "test.none" }

func TestDeferredForwardsAfterBind(t *testing.T) {
	var d jobs.Deferred
	ctx := context.Background()
	if _, err := d.InsertTx(ctx, nil, noArgs{}, nil); !errors.Is(err, jobs.ErrNotBound) {
		t.Fatalf("before bind: %v", err)
	}
	if _, err := d.InsertManyTx(ctx, nil, nil); !errors.Is(err, jobs.ErrNotBound) {
		t.Fatalf("before bind: %v", err)
	}
	c := &countingClient{}
	d.Bind(c)
	if _, err := d.InsertTx(ctx, nil, noArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.InsertManyTx(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if c.one != 1 || c.many != 1 {
		t.Fatalf("forwarded %d/%d", c.one, c.many)
	}
}
