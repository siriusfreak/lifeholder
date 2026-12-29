package mail

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestReadSignal(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name, subject, body string
		kind, amount, date  string // "" = none
		ok                  bool
	}{
		{"price change de", "Preisanpassung für Ihr Abo", "Ab dem 01.01.2027 ändert sich der Preis von 9,99 € auf 12,99 € im Monat.",
			port.SignalPriceChange, "12.99", "2027-01-01", true},
		{"price change en", "Important update", "Your price is changing: from December 5, 2026 your new price will be €13.99 per month.",
			port.SignalPriceChange, "13.99", "2026-12-05", true},
		{"trial end", "Dein Probemonat endet bald", "Dein kostenloser Probemonat endet am 24. November 2026. Danach 7,99 € monatlich.",
			port.SignalTrialEnd, "7.99", "2026-11-24", true},
		{"cancellation", "Kündigungsbestätigung", "Wir bestätigen die Kündigung zum 31.12.2026. Ihr Beitrag 29,90 €.",
			port.SignalCancellation, "", "2026-12-31", true},
		{"renewal", "Your plan renews on 2027-01-15", "Your Premium plan renews automatically.", port.SignalRenewal, "", "2027-01-15", true},
		{"confirmation", "Willkommen bei Spotify Premium", "Danke für dein Abo.", port.SignalConfirmation, "", "", true},
		{"old date ignored", "Preiserhöhung", "Seit dem 01.01.2020 gilt der Preis 5,00 €.", port.SignalPriceChange, "5.00", "", true},
		{"plain newsletter", "Neue Rezepte der Woche", "Probieren Sie unseren Kuchen!", "", "", "", false},
		{"trial advert", "Starte jetzt deinen Probemonat bei Audible", "Angebot gültig bis 15.12.2026. Danach 9,95 € monatlich.",
			"", "", "", false},
		{"trial advert en", "Start your free trial today", "Try Premium free for 30 days. Offer ends December 15, 2026.",
			"", "", "", false},
		{"trial mention without an end", "Ihr Probeabo", "Vielen Dank, dass Sie unser Probeabo nutzen. Viel Spaß beim Lesen!",
			"", "", "", false},
		{"trial ends en", "Your free trial ends soon", "Your free trial ends on December 3, 2026. Then €9.99/month.",
			port.SignalTrialEnd, "9.99", "2026-12-03", true},
		{"order", "Ihre Bestellung", "Vielen Dank für Ihren Einkauf von 19,99 €.", "", "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig, ok := ReadSignal(tc.subject, tc.body, at)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			if sig.Kind != tc.kind {
				t.Errorf("kind = %q, want %q", sig.Kind, tc.kind)
			}
			amount := ""
			if sig.Amount != nil {
				amount = sig.Amount.StringFixed(2)
			}
			if amount != tc.amount {
				t.Errorf("amount = %q, want %q", amount, tc.amount)
			}
			date := ""
			if sig.EffectiveOn != nil {
				date = sig.EffectiveOn.Format(time.DateOnly)
			}
			if date != tc.date {
				t.Errorf("date = %q, want %q", date, tc.date)
			}
		})
	}
}

func TestSenderDomain(t *testing.T) {
	for in, want := range map[string]string{"info@news.netflix.com": "netflix.com", "x@telekom.de": "telekom.de", "nobody": ""} {
		if got := senderDomain(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// Signals and email texts are the mailbox owner's only: the spouse gets nothing, not even for a
// receipt of that email the owner shared.
func TestSubscriptionSignalsPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	var email uuid.UUID
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		var err error
		if email, err = seedEmail(ctx, tx, A, scope.Private); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE emails SET subject = 'Preisanpassung Ihres Abos', from_name = 'Netflix',
			from_addr = 'info@mailer.netflix.com', body_text = 'Ab 01.12.2026 neuer Preis: 13,99 €', internal_at = '2026-11-01T08:00:00Z'
			WHERE id = $1`, email); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO mail_extractions (owner_id, household_id, visibility, email_id, kind, merchant, total, currency)
			VALUES ($1, $2, 'household', $3, 'receipt', 'Netflix', 13.99, 'EUR')`, A.UserID, A.HouseholdID, email); err != nil {
			return err
		}
		// A newsletter that talks about a trial ending is an advert, not the reader's trial.
		promo, err := seedEmail(ctx, tx, A, scope.Private)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE emails SET kind = 'newsletter', subject = 'Dein Probemonat endet bald', from_name = 'Audible',
			from_addr = 'news@audible.de', body_text = 'Dein Probemonat endet am 15.12.2026.', internal_at = '2026-10-01T08:00:00Z'
			WHERE id = $1`, promo)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewSubscriptionReader(f.db)
	sigs, err := r.SubscriptionSignals(ctx, A, port.SignalFilter{Since: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil || len(sigs) != 1 {
		t.Fatalf("owner: %+v %v", sigs, err)
	}
	s := sigs[0]
	if s.EmailID != email || s.Kind != port.SignalPriceChange || s.Sender != "Netflix" || s.SenderDomain != "netflix.com" ||
		s.Merchant != "Netflix" || s.Amount == nil || s.Amount.StringFixed(2) != "13.99" || s.EffectiveOn == nil {
		t.Fatalf("signal: %+v", s)
	}
	if later, _ := r.SubscriptionSignals(ctx, A, port.SignalFilter{Since: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)}); len(later) != 0 {
		t.Fatalf("since ignored: %+v", later)
	}
	if got, err := r.SubscriptionSignals(ctx, B, port.SignalFilter{}); err != nil || len(got) != 0 {
		t.Fatalf("spouse sees signals: %+v %v", got, err)
	}
	if txt, err := r.EmailText(ctx, A, email); err != nil || txt.Subject != "Preisanpassung Ihres Abos" {
		t.Fatalf("owner text: %+v %v", txt, err)
	}
	if _, err := r.EmailText(ctx, B, email); !errors.Is(err, port.ErrEmailNotFound) {
		t.Fatalf("spouse reads the email: %v", err)
	}
}
