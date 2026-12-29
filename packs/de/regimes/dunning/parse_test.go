package dunning

import (
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	deregion "github.com/siriusfreak/lifeholder/packs/de/region"
)

// The tests moved here from internal/dunning (pure_test.go, K9b).

// deBE is the German default region the checks were written for.
var deBE = deregion.Berlin()

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *time.Time {
	t := day(s)
	return &t
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decp(s string) *decimal.Decimal {
	d := dec(s)
	return &d
}

// eval is Evaluate with each letter's Day as the register computes it (its date, else the day
// it arrived).
func eval(in CheckInput) Evaluation {
	in.Letter = withDay(in.Letter)
	for i := range in.Earlier {
		in.Earlier[i] = withDay(in.Earlier[i])
	}
	return Evaluate(in)
}

// reply is buildReply with the letter's Day.
func reply(l Letter, ev Evaluation, p *Payment, in ReplyInput, today time.Time) (Reply, error) {
	return buildReply(withDay(l), ev, p, in, today)
}

func withDay(l Letter) Letter {
	switch {
	case l.LetterDate != nil:
		l.Day = *l.LetterDate
	case l.ReceivedOn != nil:
		l.Day = *l.ReceivedOn
	}
	return l
}

// letterOf is the letter the register records from facts f.
func letterOf(f Facts) Letter {
	return Letter{Stage: f.Stage, Level: f.Level, Creditor: f.Creditor, Collector: f.Collector, Reference: f.Reference,
		InvoiceRefs: f.InvoiceRefs, CustomerRefs: f.CustomerRefs, LetterDate: f.LetterDate, ClaimDate: f.ClaimDate,
		DueDate: f.DueDate, PayBy: f.PayBy, Principal: f.Principal, Interest: f.Interest, InterestRate: f.InterestRate,
		DunningFees: f.DunningFees, CollectionFees: f.CollectionFees, OtherFees: f.OtherFees, Total: f.Total,
		FlatFee40: f.FlatFee40, PublicLaw: f.PublicLaw}
}

// inkassoText is an Inkasso letter as a scan's transcription reads (names are made up).
const inkassoText = `Musterinkasso GmbH · Postfach 1234 · 20095 Hamburg
Hamburg, den 03.11.2026
Unser Aktenzeichen: IK-2026-778812
Zahlungsaufforderung
Sehr geehrter Herr Beispiel,
unsere Mandantin, die Fernsprech Nordwest GmbH, hat uns mit dem Einzug ihrer Forderung beauftragt.
Forderungsgrund: Rechnung Nr. 4711-2023-99 vom 15.03.2023, Mobilfunkvertrag
Kundennummer: 553311229
Hauptforderung 89,90 €
Mahngebühren 5,00 €
Zinsen 5,12 % seit 15.04.2023 12,34 €
Inkassokosten (Geschäftsgebühr 1,3) 76,05 €
Auslagenpauschale 15,21 €
Gesamtforderung 198,50 €
Bitte überweisen Sie den Gesamtbetrag bis zum 17.11.2026 auf das Konto IBAN DE89 3704 0044 0532 0130 00.
Aufsichtsbehörde: Amtsgericht Hamburg`

func TestClassify(t *testing.T) {
	cases := []struct {
		subject, text string
		stage         string
		level         int
		ok            bool
	}{
		{"", inkassoText, StageInkasso, 0, true},
		{"1. Mahnung – Rechnung RE-2026-0042", "Leider haben wir noch keinen Zahlungseingang festgestellt.", StageMahnung, 1, true},
		{"Letzte Mahnung", "Rechnungsbetrag 49,99 €", StageMahnung, 3, true},
		{"Zahlungserinnerung zu Ihrer Rechnung", "Rechnungsbetrag 49,99 €", StageReminder, 0, true},
		{"Payment reminder: invoice INV-889", "Your invoice is overdue.", StageReminder, 0, true},
		{"Mahnbescheid", "Amtsgericht Hagen\nZentrales Mahngericht Hagen\nAntragsgegner: Max Beispiel\nGeschäftsnummer 26-1234567-0-1",
			StageCourtOrder, 0, true},
		{"Vollstreckungsbescheid", "Amtsgericht Hagen\nAntragsgegner: Max Beispiel", StageEnforcementOrder, 0, true},
		// An Inkasso letter threatening a Mahnbescheid is no court order.
		{"Letzte Mahnung vor gerichtlichem Mahnverfahren", "Musterinkasso GmbH\nWir werden einen Mahnbescheid beantragen.\nHauptforderung 20,00 €",
			StageInkasso, 0, true},
		{"Kanzlei Recht & Partner: offene Forderung", "Rechtsanwälte Recht & Partner\nnamens und in Vollmacht unserer Mandantin fordern wir Sie zur Zahlung auf.\nletzte Mahnung",
			StageLawyer, 0, true},
		{"Erinnerung: Ihr Warenkorb wartet", "Jetzt bestellen", "", 0, false},
		{"Ihr Newsletter: Mahnung vermeiden mit Tipps", "", "", 0, false},
		{"Ihre Rechnung ist da", "Rechnungsbetrag 12,00 € wird abgebucht.", "", 0, false},
	}
	for _, c := range cases {
		stage, level, ok := Classify(c.subject, c.text)
		if stage != c.stage || level != c.level || ok != c.ok {
			t.Errorf("%q: got %s/%d/%t, want %s/%d/%t", c.subject, stage, level, ok, c.stage, c.level, c.ok)
		}
	}
}

func TestParseInkasso(t *testing.T) {
	f := Parse(ReadInput{Text: inkassoText, Issuer: "Musterinkasso GmbH"})
	if f.Stage != StageInkasso || f.Collector != "Musterinkasso GmbH" || f.Creditor != "Fernsprech Nordwest GmbH" {
		t.Fatalf("parties %+v", f)
	}
	if f.Reference != "IK-2026-778812" || !slices.Equal(f.InvoiceRefs, []string{"4711-2023-99"}) ||
		!slices.Equal(f.CustomerRefs, []string{"553311229"}) || f.IBAN != "DE89370400440532013000" {
		t.Errorf("refs %q %v %v %q", f.Reference, f.InvoiceRefs, f.CustomerRefs, f.IBAN)
	}
	if f.LetterDate == nil || date(*f.LetterDate) != "2026-11-03" || f.ClaimDate == nil || date(*f.ClaimDate) != "2023-03-15" ||
		f.PayBy == nil || date(*f.PayBy) != "2026-11-17" {
		t.Errorf("dates %v %v %v", f.LetterDate, f.ClaimDate, f.PayBy)
	}
	want := map[string]*decimal.Decimal{"89.9": f.Principal, "5": f.DunningFees, "12.34": f.Interest, "91.26": f.CollectionFees,
		"198.5": f.Total, "5.12": f.InterestRate}
	for w, got := range want {
		if got == nil || !got.Equal(dec(w)) {
			t.Errorf("amount %s: got %v", w, got)
		}
	}
	if f.FlatFee40 || f.PublicLaw {
		t.Errorf("flags %+v", f)
	}
}

func TestParseVariants(t *testing.T) {
	// A shop's 2. Mahnung by mail: the issuer is the creditor, the total is principal plus fee.
	f := Parse(ReadInput{Subject: "2. Mahnung Rechnung RE-2026-0042", Issuer: "Shop Beispiel",
		Text:     "Rechnungsdatum: 01.09.2026\nOffener Betrag: 49,99 EUR\nMahngebühr: 2,50 EUR\nBitte zahlen Sie innerhalb von 7 Tagen.",
		Received: dp("2026-11-10")})
	if f.Stage != StageMahnung || f.Level != 2 || f.Creditor != "Shop Beispiel" || f.Collector != "" ||
		!f.Principal.Equal(dec("49.99")) || !f.DunningFees.Equal(dec("2.5")) || !f.Total.Equal(dec("52.49")) ||
		f.PayBy == nil || date(*f.PayBy) != "2026-11-17" || f.ClaimDate == nil || date(*f.ClaimDate) != "2026-09-01" ||
		!slices.Equal(f.InvoiceRefs, []string{"RE-2026-0042"}) {
		t.Errorf("shop %+v (pay by %v)", f, f.PayBy)
	}
	// The § 288 Abs. 5 flat fee and a public creditor.
	f = Parse(ReadInput{Subject: "Mahnung", Issuer: "Beispiel AG", Text: "Hauptforderung 100,00 €\nVerzugspauschale gem. § 288 Abs. 5 BGB 40,00 €"})
	if !f.FlatFee40 || f.OtherFees == nil || !f.OtherFees.Equal(dec("40")) {
		t.Errorf("flat fee %+v", f)
	}
	f = Parse(ReadInput{Subject: "Zahlungserinnerung", Issuer: "ARD ZDF Deutschlandradio Beitragsservice", Text: "Rundfunkbeitrag offen 55,08 €"})
	if !f.PublicLaw {
		t.Errorf("public %+v", f)
	}
	// English amounts and a «davon» line that is already in the total of the costs.
	f = Parse(ReadInput{Subject: "Inkasso", Issuer: "Collect Co", Text: "Outstanding amount 1,234.50 EUR\nInkassokosten 120,00 €\n" +
		"davon Auslagenpauschale 20,00 €\nTotal due 1,354.50 EUR"})
	if !f.Principal.Equal(dec("1234.5")) || !f.CollectionFees.Equal(dec("120")) || !f.Total.Equal(dec("1354.5")) {
		t.Errorf("english %+v", f)
	}
}

// TestClaimDateNotContract: § 13a RDG makes an Inkasso letter name the contract date; the claim
// arises with the invoice (§ 199 Abs. 1 BGB), so a 2019 contract never makes a 2026 invoice
// time-barred.
func TestClaimDateNotContract(t *testing.T) {
	f := Parse(ReadInput{Subject: "Inkasso", Issuer: "Musterinkasso GmbH", Date: dp("2026-11-02"),
		Text: "Im Auftrag von Fernsprech Nordwest GmbH\nForderungsgrund: Mobilfunkvertrag vom 12.03.2019, " +
			"Rechnung vom 05.08.2026, zahlbar bis 19.08.2026\nHauptforderung 89,90 €\nInkassokosten 60,00 €"})
	if f.ClaimDate == nil || date(*f.ClaimDate) != "2026-08-05" || f.DueDate == nil || date(*f.DueDate) != "2026-08-19" {
		t.Fatalf("claim %v due %v", f.ClaimDate, f.DueDate)
	}
	only := Parse(ReadInput{Subject: "Inkasso", Issuer: "Musterinkasso GmbH", Date: dp("2026-11-02"),
		Text: "Forderungsgrund: Mobilfunkvertrag vom 12.03.2019\nHauptforderung 89,90 €"})
	if only.ClaimDate != nil {
		t.Errorf("a contract date read as the claim's day: %v", only.ClaimDate)
	}
	l := Letter{Stage: StageInkasso, LetterDate: dp("2026-11-02"), ClaimDate: f.ClaimDate, DueDate: f.DueDate,
		Principal: decp("89.90")}
	ev := eval(CheckInput{Letter: l, Today: day("2026-11-21")})
	if slices.Contains(codes(ev), FTimeBarred) || ev.LimitationEnd == nil || date(*ev.LimitationEnd) != "2029-12-31" {
		t.Errorf("verjährung %v %v", codes(ev), ev.LimitationEnd)
	}
	// Of several invoice dates the newest counts (safe side); a due day in the next year moves the end.
	g := Parse(ReadInput{Subject: "Mahnung", Issuer: "Laden", Date: dp("2026-03-01"),
		Text: "Rechnung vom 10.12.2025 und Rechnung vom 02.01.2026\nfällig am 15.01.2026\nBetrag 20,00 €"})
	if g.ClaimDate == nil || date(*g.ClaimDate) != "2026-01-02" {
		t.Errorf("newest invoice %v", g.ClaimDate)
	}
	l2 := Letter{Stage: StageMahnung, LetterDate: dp("2026-03-01"), ClaimDate: dp("2025-12-10"),
		DueDate: dp("2026-01-09")}
	if ev := eval(CheckInput{Letter: l2, Today: day("2026-11-21")}); date(*ev.LimitationEnd) != "2029-12-31" {
		t.Errorf("due day in the next year %v", ev.LimitationEnd)
	}
}
