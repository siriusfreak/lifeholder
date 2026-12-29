package mail

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

func TestSignalsAreValid(t *testing.T) {
	if err := mailport.CheckSignals(Signals()); err != nil {
		t.Fatal(err)
	}
}

// TestSignalsMatch runs the patterns in PostgreSQL, as the mail module does (sender against the
// lower-cased From, subject and the head of the body case-insensitively), over the example mails
// the mail module's own tests used before the patterns moved here.
func TestSignalsMatch(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	by := map[string]mailport.Signal{}
	for _, s := range Signals() {
		by[s.Key] = s
	}
	cases := []struct {
		signal, from, subject, body string
		want                        bool
	}{
		{"de.elster", "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid 13/456/78901 EStB 2025 vom 10.11.2026", "", true},
		{"de.elster", "benachrichtigung@mail.elster.de", "Neue Nachricht in Mein ELSTER",
			"Ihr Steuerbescheid liegt in Ihrem ELSTER-Postfach zum Abruf bereit.", true},
		{"de.elster", "noreply@elster.de", "Neuer Steuerbescheid", "", true},
		{"de.elster", "noreply@elster.de", "Neue Bescheinigung zum Abruf bereitgestellt", "Ihre Lohnsteuerbescheinigung steht bereit.", false},
		{"de.elster", "phish@elster.de.example.com", "Zum elektronischen Abruf bereitgestellter Bescheid", "", false},
		{"de.dunning", "mahnung@shop-beispiel.de", "1. Mahnung zu Rechnung RE-1", "Bitte zahlen Sie.", true},
		{"de.dunning", "mahnung@shop-beispiel.de", "Ihre Rechnung 4711", "Sehr geehrte Kundin,\nHauptforderung 20,00 €\nMahngebühr 2,50 €", true},
		{"de.dunning", "info@inkasso.example", "Ihr Konto", "Sie haben die 2. Mahnung nicht beachtet.", true},
		{"de.dunning", "shop@example.com", "Ihre Bestellung", "Danke für den Einkauf", false},
		{"de.dunning", "shop@example.com", "Ihre Rechnung", "Mahngebühren fallen nicht an, wenn Sie pünktlich zahlen.", true},
	}
	for _, tc := range cases {
		s := by[tc.signal]
		var got bool
		if err := d.Unscoped(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT ($1 = '' OR lower($2) ~ $1) AND (($3 <> '' AND $4 ~* $3) OR ($5 <> '' AND left($6, 2000) ~* $5))`,
				s.Sender, tc.from, s.Subject, tc.subject, s.Body, tc.body).Scan(&got)
		}); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s from %s %q / %q: %v, want %v", tc.signal, tc.from, tc.subject, tc.body, got, tc.want)
		}
	}
}
