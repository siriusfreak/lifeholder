package mail

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The receipt and invoice lists show each row's document date, so they are sorted by it: a
// backfilled old invoice found today comes after this month's, not first. Undated ones sit where
// their mail came. Paging keeps that order.
func TestListExtractionsByDocumentDate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	day := func(s string) *time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return &d
	}
	type row struct {
		name    string
		on      *time.Time
		foundAt string
	}
	rows := []row{
		{"old-found-today", day("2025-01-02"), "2026-11-20T10:00:00Z"},
		{"recent-found-earlier", day("2026-11-10"), "2026-11-11T10:00:00Z"},
		{"older-found-today", day("2025-01-01"), "2026-11-20T11:00:00Z"},
		{"undated", nil, "2026-06-01T10:00:00Z"},
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		for _, r := range rows {
			email, err := seedEmail(ctx, tx, a, "private")
			if err != nil {
				return err
			}
			id, _, err := upsertExtraction(ctx, tx, a, email, newExtraction{kind: ExtractInvoice, merchant: r.name, occurredOn: r.on})
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE mail_extractions SET created_at = $2 WHERE id = $1`, id, r.foundAt); err != nil {
				return err
			}
			// The mail came when the extraction was found: an undated row is listed by its mail.
			if _, err := tx.Exec(ctx, `UPDATE emails SET internal_at = $2 WHERE id = $1`, email, r.foundAt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var got []string
	cursor := ""
	seen := map[uuid.UUID]bool{}
	for range 4 {
		page, err := f.svc.ListExtractions(ctx, a, ExtractionFilter{Kind: ExtractInvoice, Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range page.Items {
			if seen[x.ID] {
				t.Fatalf("%s listed twice", x.Merchant)
			}
			seen[x.ID] = true
			got = append(got, x.Merchant)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	want := []string{"recent-found-earlier", "undated", "old-found-today", "older-found-today"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
