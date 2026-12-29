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

// The ELSTER scan (§9.64) reads the caller's own mailbox only (§9.11): mail from elster.de that
// says a Bescheid lies in the postbox; Bescheinigung notices, other senders and the spouse's mail
// never count, nor mail whose elster.de From Gmail did not verify.
func TestElsterNoticesOwnMailboxOnly(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	add := func(s scope.Scope, from, subject, body string, at time.Time, verified ...bool) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			if id, err = seedEmail(ctx, tx, s, scope.Private); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE emails SET subject = $2, body_text = $3, internal_at = $4, from_addr = $5,
				sender_verified = $6 WHERE id = $1`, id, subject, body, at, from, len(verified) == 0 || verified[0])
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	at := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	bySubject := add(h.A, "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid 13/456/78901 EStB 2025 vom 10.11.2026", "", at)
	byBody := add(h.A, "benachrichtigung@mail.elster.de", "Neue Nachricht in Mein ELSTER",
		"Ihr Steuerbescheid liegt in Ihrem ELSTER-Postfach zum Abruf bereit.", at)
	add(h.A, "noreply@elster.de", "Neue Bescheinigung zum Abruf bereitgestellt", "Ihre Lohnsteuerbescheinigung steht bereit.", at)
	add(h.A, "phish@elster.de.example.com", "Zum elektronischen Abruf bereitgestellter Bescheid", "", at)
	add(h.A, "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid", "", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	// Regression (review): a spoofed elster.de From without DMARC pass counts for nothing.
	add(h.A, "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid EStB 2024", "", at, false)
	add(h.B, "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid EStB 2025", "", at)
	r := ElsterReader{db: d, signals: fixedSignals(testTaxNotice)}
	got, err := r.ElsterNotices(ctx, h.A, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, m := range got {
		ids[m.EmailID] = true
	}
	if len(got) != 2 || !ids[bySubject] || !ids[byBody] {
		t.Errorf("A's notices = %+v", got)
	}
	if got, _ := r.ElsterNotices(ctx, h.B, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); len(got) != 1 {
		t.Errorf("B's = %+v", got)
	}
}
