package mail

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestReadApplicationSignal(t *testing.T) {
	tests := map[string]string{
		"Deine Bewerbung wurde erfolgreich versendet":                     port.ApplicationSent,
		"Eingangsbestätigung Ihrer Bewerbung als Senior Engineer (m/w/d)": port.ApplicationSent,
		"Vielen Dank für Ihre Bewerbung bei ACME":                         port.ApplicationSent,
		"Your application was sent to Contoso":                            port.ApplicationSent,
		"Thank you for applying to Initech":                               port.ApplicationSent,
		"We have received your application":                               port.ApplicationSent,
		"Einladung zum Vorstellungsgespräch":                              port.ApplicationInterview,
		"Interview invitation: Backend Developer":                         port.ApplicationInterview,
		"Neue Jobs für dich: Software Engineer in Berlin":                 "",
		"Job alert: 12 new jobs":                                          "",
		"Leider müssen wir Ihnen eine Absage zu Ihrer Bewerbung erteilen": "",
		"Unfortunately we are not moving forward with your application":   "",
		"Interview mit unserem CEO im Newsletter":                         "",
		"Ihre Bestellung bei Amazon":                                      "",
		"Ihre Bewerbung für Wohnung Nr. 1 2 3 ab 01.03.2025":              "",
		"Bewerbung für die Wohnung in der Musterstraße 1":                 "",
		"Ihre Bewerbung um das Apartment in Mitte":                        "",
		"Re: Your application for Backend Engineer at Contoso":            "",
		"AW: Ihre Bewerbung als Entwickler":                               "",
		"WG: Vielen Dank für Ihre Bewerbung":                              "",
		"Your Application for Senior Backend Engineer at Contoso":         port.ApplicationSent,
	}
	for subject, want := range tests {
		got, ok := ReadApplicationSignal(subject)
		if got != want || ok != (want != "") {
			t.Errorf("%q = %q %v, want %q", subject, got, ok, want)
		}
	}
}

// The scan reads the caller's own mailbox only and returns ids, days, kinds and domains.
func TestApplicationSignalsOwnMailboxOnly(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	add := func(s scope.Scope, subject, from string, at time.Time) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			if id, err = seedEmail(ctx, tx, s, scope.Private); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE emails SET subject = $2, from_addr = $3, internal_at = $4 WHERE id = $1`, id, subject, from, at)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	at := time.Date(2025, 3, 3, 9, 0, 0, 0, time.UTC)
	mine := add(h.A, "Deine Bewerbung wurde versendet", "noreply@mail.stepstone.de", at)
	add(h.A, "Neue Jobs für dich", "jobs@stepstone.de", at)
	add(h.A, "Eingangsbestätigung Ihrer Bewerbung", "jobs@acme.de", time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC))
	add(h.B, "Vielen Dank für Ihre Bewerbung", "hr@other.de", at)
	// A letting portal's confirmation is a tenancy application, not a job one.
	add(h.A, "Danke für Ihre Bewerbung – Jetzt Chancen erhöhen!", "info@example-wohnen.de", at)
	add(h.A, "Ihre Bewerbung wird berücksichtigt!", "noreply@immo-portal.de", at)
	// A portal resending the same confirmation within a month is one application.
	add(h.A, "Deine Bewerbung wurde versendet", "noreply@mail.stepstone.de", at.Add(time.Hour))
	r := ApplicationReader{db: d}
	got, err := r.ApplicationSignals(ctx, h.A, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].EmailID != mine || got[0].Kind != port.ApplicationSent || got[0].Domain != "stepstone.de" {
		t.Errorf("A's signals = %+v", got)
	}
}
