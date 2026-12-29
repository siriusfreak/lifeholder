package rent

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// sampleStatement is a German Betriebskostenabrechnung the German law reads (its parser's tests are
// packs/de/regimes/rent).
const sampleStatement = `Betriebskostenabrechnung 2024
Abrechnungszeitraum 01.01.2024 - 31.12.2024
Ihre Wohnfläche: 70,00 m²
Kostenart              Gesamtkosten   Schlüssel        Ihr Anteil
Grundsteuer            12.345,67 €    70/1.500 m²      288,00 €
Wasserversorgung        4.000,00 €    Personen          210,00 €
Entwässerung Schmutzwasser 3.000,00 € 70/1.500 m²      150,00 €
Müllbeseitigung BSR     2.500,00 €    70/1.500 m²      180,00 €
Hausreinigung           3.100,00 €    70/1.500 m²      160,00 €
Gartenpflege            1.000,00 €    70/1.500 m²       90,00 €
Kabelfernsehen          2.200,00 €    Wohneinheiten     96,00 €
Verwaltungskosten       1.800,00 €    Wohneinheiten     60,00 €
Gebäudeversicherung     5.000,00 €    70/1.500 m²      240,00 €
Heizkosten nach Wohnfläche 30.000,00 € 70/1.500 m²   1.400,00 €
Summe                                                 2.874,00 €
Vorauszahlungen                                       2.640,00 €
Nachzahlung                                             234,00 €
`

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func booking(d string, amount string, iban, cat string, shared bool) finport.Booking {
	return finport.Booking{ID: uuid.New(), BookingDate: day(d), Amount: decimal.RequireFromString(amount), Currency: "EUR",
		CounterpartyIBAN: iban, CategoryKey: cat, Name: "Hausverwaltung Muster GmbH", Shared: shared}
}

func TestRentMonth(t *testing.T) {
	if got := rentMonth(day("2026-02-26")); !got.Equal(day("2026-03-01")) {
		t.Errorf("a payment in the last week pays the next month: %s", got)
	}
}

func TestSeries(t *testing.T) {
	const iban = "DE89370400440532013000"
	var bs []finport.Booking
	for m := 1; m <= 12; m++ {
		amt := "-1000.00"
		switch {
		case m == 6:
			amt = "-1250.00" // a one-off back payment
		case m >= 9:
			amt = "-1080.00"
		}
		bs = append(bs, booking(time.Date(2025, time.Month(m), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -3).Format(time.DateOnly),
			amt, iban, rentCategory, true))
	}
	bs = append(bs, booking("2025-05-10", "-50.00", "DE02120300000000202051", "shopping", true)) // not rent
	bs = append(bs, booking("2025-05-10", "-15.00", iban, "", false))                            // to the known IBAN: counted
	ss := BuildSeries(bs, map[string]bool{iban: true})
	se := ss[iban]
	if len(ss) != 1 || se == nil || len(se.Points) != 12 || se.Shared {
		t.Fatalf("series %+v", ss)
	}
	if !se.Points[0].Month.Equal(day("2025-01-01")) || !se.Points[4].Amount.Equal(decimal.NewFromInt(1015)) {
		t.Errorf("points %+v", se.Points)
	}
	if len(se.Steps) != 1 || !se.Steps[0].From.Equal(day("2025-09-01")) || !se.Steps[0].Old.Equal(decimal.NewFromInt(1000)) {
		t.Errorf("steps %+v", se.Steps)
	}
	if !se.Active(day("2025-12-20")) || se.Active(day("2026-03-20")) {
		t.Error("active")
	}
	if !namesMatch("Muster Immobilien GmbH", se.Name) || namesMatch("Berlin Wohnen GmbH", se.Name) {
		t.Error("names")
	}
}
