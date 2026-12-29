package mail

import (
	"slices"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

func TestReadPromoSignal(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name, subject, body          string
		ok                           bool
		months                       int
		until, promo, regular, start string
		bonus                        string
		bonusMonths, bonusDays       int
	}{
		{name: "dsl first months then", subject: "Ihre Auftragsbestätigung MagentaZuhause L",
			body: "Vielen Dank für Ihren Auftrag. Ihr Tarif kostet die ersten 6 Monate 19,95 € monatlich, danach 49,95 € monatlich. " +
				"Vertragsbeginn: 01.12.2026. Mindestvertragslaufzeit 24 Monate.",
			ok: true, months: 6, promo: "19.95", regular: "49.95", start: "2026-12-01"},
		{name: "ab dem 13. Monat", subject: "Vertragsbestätigung",
			body: "Ihr Vertrag: In den ersten 12 Monaten zahlen Sie 29,99 €, ab dem 13. Monat 44,99 € im Monat.",
			ok:   true, months: 12, promo: "29.99", regular: "44.99"},
		{name: "aktionspreis bis", subject: "Ihr Aktionspreis endet bald",
			body: "Ihr Aktionspreis von 9,99 € gilt bis zum 31.01.2027. Danach berechnen wir den regulären Preis von 17,99 €.",
			ok:   true, until: "2027-01-31", promo: "9.99", regular: "17.99"},
		{name: "regulär ab date", subject: "Information zu Ihrem Vertrag",
			body: "Ihr Vertrag: ab dem 01.03.2027 gilt der reguläre Grundpreis von 39,99 €. Bis dahin zahlen Sie den Aktionspreis 24,99 €.",
			ok:   true, until: "2027-02-28", promo: "24.99", regular: "39.99"},
		{name: "neukundenbonus energy", subject: "Ihre Vertragsbestätigung Strom",
			body: "Willkommen! Ihr Neukundenbonus in Höhe von 120 € wird nach 12 Monaten Belieferung mit der Jahresabrechnung verrechnet. " +
				"Lieferbeginn: 15.01.2027.",
			ok: true, bonus: "120", bonusMonths: 12, start: "2027-01-15"},
		{name: "sofortbonus days", subject: "Auftragseingang", body: "Ihr Sofortbonus von 50 € wird innerhalb von 60 Tagen ausgezahlt.",
			ok: true, bonus: "50", bonusDays: 60},
		{name: "first months free", subject: "Ihre Bestellung bei Sky",
			body: "Ihr Abo: die ersten 3 Monate kostenlos, danach 15,00 € monatlich.", ok: true, months: 3, promo: "0", regular: "15.00"},
		{name: "english intro", subject: "Your subscription is confirmed",
			body: "Your plan costs €4.99 for the first 6 months, then €11.99 per month.", ok: true, months: 6, promo: "4.99", regular: "11.99"},
		{name: "advert", subject: "Jetzt wechseln und sparen",
			body: "Die ersten 6 Monate nur 19,95 €, danach 49,95 €. Jetzt Angebot sichern! Ihr Tarif wartet.", ok: false},
		{name: "advert neukunden", subject: "Nur für kurze Zeit: 100 € Neukundenbonus",
			body: "Ihr Vorteil: 100 € Neukundenbonus. Angebot gültig bis 30.11.2026.", ok: false},
		{name: "not owned", subject: "Preise im Überblick", body: "Die ersten 6 Monate 19,95 €, danach 49,95 €.", ok: false},
		{name: "minimum term price", subject: "Ihre Vertragszusammenfassung",
			body: "Ihr Tarif: in den ersten 24 Monaten 39,99 € monatlich. Mindestlaufzeit 24 Monate.", ok: false},
		{name: "plain receipt", subject: "Ihre Bestellung", body: "Vielen Dank für Ihre Bestellung über 19,99 €.", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig, ok := ReadPromoSignal(tc.subject, tc.body, at)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (%+v)", ok, tc.ok, sig.Promo)
			}
			if !ok {
				return
			}
			p := sig.Promo
			if sig.Kind != port.SignalPromoEnd || p == nil {
				t.Fatalf("signal %+v", sig)
			}
			str := func(d interface{ StringFixed(int32) string }, isNil bool) string {
				if isNil {
					return ""
				}
				return d.StringFixed(2)
			}
			dt := func(x *time.Time) string {
				if x == nil {
					return ""
				}
				return x.Format(time.DateOnly)
			}
			fixed := func(s string) string {
				if s == "" {
					return ""
				}
				return decFixed(s)
			}
			if p.Months != tc.months || dt(p.Until) != tc.until || dt(p.StartOn) != tc.start {
				t.Errorf("months %d until %q start %q", p.Months, dt(p.Until), dt(p.StartOn))
			}
			if got := str(p.PromoPrice, p.PromoPrice == nil); got != fixed(tc.promo) {
				t.Errorf("promo price %q, want %q", got, tc.promo)
			}
			if got := str(p.RegularPrice, p.RegularPrice == nil); got != fixed(tc.regular) {
				t.Errorf("regular price %q, want %q", got, tc.regular)
			}
			if got := str(p.BonusAmount, p.BonusAmount == nil); got != fixed(tc.bonus) {
				t.Errorf("bonus %q, want %q", got, tc.bonus)
			}
			if p.BonusMonths != tc.bonusMonths || p.BonusDays != tc.bonusDays {
				t.Errorf("bonus after %d months / %d days", p.BonusMonths, p.BonusDays)
			}
		})
	}
}

// A mail can say two things: a confirmation with an introductory price gives both signals; a
// cancellation never gives a promo.
func TestReadSignalsPromoBeside(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	got := ReadSignals("Vertragsbestätigung", "Ihr Tarif: die ersten 6 Monate 19,95 €, danach 49,95 €.", at)
	if len(got) != 2 || got[0].Kind != port.SignalConfirmation || got[1].Kind != port.SignalPromoEnd {
		t.Fatalf("signals %+v", got)
	}
	got = ReadSignals("Kündigungsbestätigung", "Ihr Vertrag mit Aktionspreis bis 31.01.2027 endet zum 31.12.2026.", at)
	if len(got) != 1 || got[0].Kind != port.SignalCancellation {
		t.Fatalf("cancellation %+v", got)
	}
}

// Price adjustments, renewals and Abschlag changes name «regulär»/«Grundpreis»/«Standardpreis ab
// DATE» without any promo: no promo_end (review finding: they were read as a promo that ends).
func TestReadSignalsNoPromoInPriceMails(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ subject, body string }{
		{"Preisanpassung Ihres Stromvertrags", "Kundennummer 123456. Der Grundpreis ab dem 01.01.2027 beträgt 12,50 € im Monat."},
		{"Ihr Vertrag verlängert sich", "Kundennummer 123456. Ihr Vertrag verlängert sich regulär ab dem 01.03.2027 um weitere 12 Monate."},
		{"Neuer Abschlag", "Kundennummer 123456. Ihr Abschlag beträgt ab dem 01.12.2026 regulär 85,00 €."},
		{"Information zu Ihrem Vertrag", "Ihr Vertrag: ab dem 01.02.2027 gilt der neue Standardpreis von 14,99 € statt bisher 12,99 €."},
		{"Wichtige Information zu Ihrem Tarif", "Ihr Tarif: ab dem 01.02.2027 gilt der reguläre Preis von 14,99 € statt bisher 12,99 € (Preiserhöhung)."},
	} {
		for _, g := range ReadSignals(tc.subject, tc.body, at) {
			if g.Kind == port.SignalPromoEnd {
				t.Errorf("%q: promo_end %+v", tc.subject, g.Promo)
			}
		}
	}
	// A real promo in a mail that also announces a price is still read.
	got := ReadSignals("Ihr Aktionspreis endet", "Ihr Aktionspreis von 9,99 € gilt bis zum 31.01.2027, danach 17,99 €.", at)
	if !slices.ContainsFunc(got, func(g port.SubscriptionSignal) bool { return g.Kind == port.SignalPromoEnd }) {
		t.Errorf("promo lost: %+v", got)
	}
}

// Amounts of 1.000 € or more keep their thousands («1.199,00 € statt 1.499,00 €»).
func TestReadPromoThousands(t *testing.T) {
	p, ok := port.ReadPromo("Ihr Vertrag: Aktionspreis für 12 Monate 1.199,00 € statt 1.499,00 € im Jahr.", time.Time{})
	if !ok || p.PromoPrice == nil || p.RegularPrice == nil || p.PromoPrice.StringFixed(2) != "1199.00" || p.RegularPrice.StringFixed(2) != "1499.00" {
		t.Fatalf("promo %+v ok %v", p, ok)
	}
}

func decFixed(s string) string {
	d, ok := parseAmount(s), true
	if d == nil {
		if s == "0" {
			return "0.00"
		}
		ok = false
	}
	if !ok {
		return s
	}
	return d.StringFixed(2)
}
