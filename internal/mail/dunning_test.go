package mail

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The dunning scan reads the caller's own mailbox only (§9.11), preselects by subject or body,
// leaves newsletters and offers out and names the documents made from the attachments.
func TestDunningMailsOwnMailboxOnly(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	add := func(s scope.Scope, subject, body, kind string, at time.Time) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			if id, err = seedEmail(ctx, tx, s, scope.Private); err != nil {
				return err
			}
			var k any
			if kind != "" {
				k = kind
			}
			_, err = tx.Exec(ctx, `UPDATE emails SET subject = $2, body_text = $3, kind = $4, internal_at = $5,
				from_addr = 'mahnung@shop-beispiel.de', from_name = '' WHERE id = $1`, id, subject, body, k, at)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	at := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	bySubject := add(h.A, "1. Mahnung zu Rechnung RE-1", "Bitte zahlen Sie.", "", at)
	byBody := add(h.A, "Ihre Rechnung 4711", "Sehr geehrte Kundin,\nHauptforderung 20,00 €\nMahngebühr 2,50 €", "invoice", at)
	add(h.A, "Mahnung vermeiden: unser Newsletter", "", "newsletter", at)
	add(h.A, "Ihre Bestellung", "Danke für den Einkauf", "", at)
	add(h.A, "2. Mahnung", "", "", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	add(h.B, "Letzte Mahnung", "", "", at)
	// The owner's own sent reply («Widerspruch gegen Ihre Mahnung») is not a letter to them.
	sent := add(h.A, "Widerspruch gegen Ihre Mahnung", "", "", at)
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE emails e SET from_addr = g.email FROM google_accounts g WHERE g.id = e.account_id AND e.id = $1`, sent)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r := DunningReader{db: d, signals: fixedSignals(testDunning)}
	got, err := r.DunningMails(ctx, h.A, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, m := range got {
		ids[m.EmailID] = true
		if m.FromName != "shop-beispiel.de" {
			t.Errorf("sender %q", m.FromName)
		}
	}
	if len(got) != 2 || !ids[bySubject] || !ids[byBody] {
		t.Errorf("A's dunning mails = %+v", got)
	}
	if got, _ := r.DunningMails(ctx, h.B, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)); len(got) != 1 {
		t.Errorf("B's = %+v", got)
	}
}
