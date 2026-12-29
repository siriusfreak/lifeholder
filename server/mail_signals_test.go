package server

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// TestMailSignalsFromThePack (roadmap X6): the ELSTER-notice and dunning readers run the signals of
// the household's pack through the composition's resolver, so a German household reads its notices
// and dunning mails as before the patterns moved into packs/de/mail; a spoofed ELSTER sender still
// counts for nothing.
func TestMailSignalsFromThePack(t *testing.T) {
	e := newE2E(t)
	sc := compMember(t, e)
	ml := compModule[*mail.Module](t, e.app.modules.Modules())
	at := time.Now().UTC().Add(-time.Hour)
	var notice, spoofed, dunning uuid.UUID
	if err := e.db.InScope(e.ctx, sc, func(tx pgx.Tx) error {
		var acct uuid.UUID
		if err := tx.QueryRow(e.ctx, `INSERT INTO google_accounts (owner_id, household_id, google_sub, email, refresh_token_sealed)
			VALUES ($1, $2, 'g-signals', 'anna@gmail.test', 'sealed') RETURNING id`, sc.UserID, sc.HouseholdID).Scan(&acct); err != nil {
			return err
		}
		add := func(id, from, subject, body string, verified bool, out *uuid.UUID) error {
			return tx.QueryRow(e.ctx, `INSERT INTO emails (owner_id, household_id, account_id, gmail_id, thread_id, internal_at,
					from_addr, subject, body_text, sender_verified)
				VALUES ($1, $2, $3, $4, $4, $5, $6, $7, $8, $9) RETURNING id`,
				sc.UserID, sc.HouseholdID, acct, id, at, from, subject, body, verified).Scan(out)
		}
		if err := add("5101", "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid EStB 2025", "", true, &notice); err != nil {
			return err
		}
		if err := add("5102", "noreply@elster.de", "Zum elektronischen Abruf bereitgestellter Bescheid EStB 2024", "", false, &spoofed); err != nil {
			return err
		}
		return add("5103", "mahnung@shop-beispiel.de", "1. Mahnung zu Rechnung RE-1", "Bitte zahlen Sie.", false, &dunning)
	}); err != nil {
		t.Fatal(err)
	}
	since := at.Add(-24 * time.Hour)
	notices, err := ml.ElsterMail().ElsterNotices(e.ctx, sc, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(notices) != 1 || notices[0].EmailID != notice {
		t.Errorf("ELSTER notices = %+v, want only %s (not the unverified %s)", notices, notice, spoofed)
	}
	mails, err := ml.DunningMail().DunningMails(e.ctx, sc, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(mails) != 1 || mails[0].EmailID != dunning {
		t.Errorf("dunning mails = %+v, want %s", mails, dunning)
	}
	// The row the sync of the previous release would have written reads the provider's default.
	var provider string
	if err := e.db.InScope(e.ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT provider FROM emails WHERE id = $1`, notice).Scan(&provider)
	}); err != nil || provider != "gmail" {
		t.Errorf("emails.provider = %q, %v; want gmail", provider, err)
	}
}

// TestPackMailSignalsChecked (roadmap X6, final review of wave 6): the start checks the mail
// signals of the enabled packs. The German pack's pass, the Dutch pack contributes none, and a pack
// whose tax-notice signal does not require a verified sender stops the start naming the pack.
func TestPackMailSignalsChecked(t *testing.T) {
	t.Cleanup(region.EnableAll)
	t.Cleanup(func() {
		set, err := pack.Enable([]string{"de"}, pack.Options{})
		if err == nil {
			err = errors.Join(installCatalogs(set), bindCatalogs(set))
		}
		if err != nil {
			t.Error(err)
		}
	})
	for _, id := range []string{"de", "nl"} {
		set, err := pack.Enable([]string{id}, pack.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if err := mail.CheckPackSignals(set); err != nil {
			t.Errorf("pack %s: %v", id, err)
		}
	}
	r := pack.NewRegistry()
	r.Register(signalsPack{})
	set, err := r.Enable([]string{"xs"}, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := mail.CheckPackSignals(set); err == nil || !strings.Contains(err.Error(), "pack xs: mail signals") ||
		!strings.Contains(err.Error(), "xs.notice: a tax notice needs a verified sender") {
		t.Errorf("a pack with an unverified tax-notice signal: %v", err)
	}
}

// signalsPack is a test pack of one region whose tax-notice signal trusts any sender.
type signalsPack struct{}

func (signalsPack) Manifest() pack.Manifest {
	return pack.Manifest{ID: "xs", Country: "XS", Version: "1", Regions: []pack.Region{{Code: "XS", Name: "Test"}},
		Defaults:  pack.Defaults{Region: "XS", TimeZone: "UTC", Currency: "EUR", Locale: "en", AddressFormat: "en", FTSLanguage: "en"},
		Languages: []string{"en"}, LegalTerms: "en", Disclaimer: "pack.xs.disclaimer"}
}

func (signalsPack) Contribute(r *pack.Registrar) error {
	n := region.Neutral()
	r.Region("XS", signalsCalendar{n.Calendar}, n.Rules)
	pack.Provide[mailport.Signals](r, mailport.SignalList{{Purpose: mailport.SignalTaxNotice, Key: "xs.notice",
		Subject: "assessment"}})
	return nil
}

// signalsCalendar is the neutral calendar under the test pack's region code.
type signalsCalendar struct{ region.Calendar }

func (signalsCalendar) Code() string { return "XS" }
