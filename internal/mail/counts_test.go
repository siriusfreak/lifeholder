package mail

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// The inbox counters are COUNTs over everything that matches, never the length of a list page:
// with more mail to sort than one page holds, the "Разобрать" counter still says how much there is.
func TestCountsExceedPageSize(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	acc := f.mustLink(t, a, "sub-a", port.CapGmail)
	const triage, personal, done = DefaultLimit*2 + 7, 5, 3
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO emails (owner_id, household_id, account_id, gmail_id, thread_id, internal_at, subject, kind, done_at)
			SELECT $1, $2, $3, to_hex(1000 + n), to_hex(1000 + n), now() - n * interval '1 minute', 'Bestellung ' || n,
				CASE WHEN n < $4::int THEN 'order' WHEN n < $4::int + $5::int THEN 'personal' ELSE 'receipt' END,
				CASE WHEN n >= $4::int + $5::int THEN now() END
			FROM generate_series(0, $4::int + $5::int + $6::int - 1) AS n`,
			a.UserID, a.HouseholdID, acc.ID, triage, personal, done)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := f.svc.ListEmails(ctx, a, ViewTriage, "", time.Time{}, 0)
	if err != nil || len(page.Items) != DefaultLimit || page.NextCursor == "" {
		t.Fatalf("first page: %d items, cursor %q, %v", len(page.Items), page.NextCursor, err)
	}
	c, err := f.svc.Counts(ctx, a)
	if err != nil || c.Triage != triage {
		t.Fatalf("counts %+v, want triage %d (page size %d): %v", c, triage, DefaultLimit, err)
	}
	// Paging through the triage view finds exactly as many as the counter says.
	n, cursor := 0, ""
	for {
		p, err := f.svc.ListEmails(ctx, a, ViewTriage, cursor, time.Time{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		n += len(p.Items)
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if n != c.Triage {
		t.Fatalf("paged %d, counter %d", n, c.Triage)
	}
	// §9.11: the spouse's counter never includes the owner's mail.
	if cb, err := f.svc.Counts(ctx, b); err != nil || cb.Triage != 0 {
		t.Fatalf("spouse counts %+v %v", cb, err)
	}
}
