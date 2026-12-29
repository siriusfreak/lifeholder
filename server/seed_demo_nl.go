package server

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/cases"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The Dutch demo household (NL-0, roadmap §11 "the NL case in the demo seed"): what seed-demo
// writes when the household lives in the Netherlands (HOUSEHOLD_COUNTRY=NL). It has no German
// record: no Lohnsteuerbescheinigung, no tax year, no electricity contract of a Stadtwerk, no
// broker account; only what the Dutch pack serves today:
//   - an ING current account of the first member (its CSV export), visible to the household:
//     salary, rent, groceries, the gym, every month of the year so far; the second member's own ABN
//     AMRO account (its TAB download): salary, groceries, the health insurance;
//   - the provisional assessment of the Belastingdienst as a document, in a tax case whose step is
//     the objection (bezwaar, six weeks from the day after, Algemene termijnenwet);
//   - a gym membership of 2015 with a yearly renewal, which the Wet van Dam makes cancellable any
//     time with a month's notice;
//   - a to-do, and the Dutch task templates of the income tax return and the health-insurance
//     switch switched on (each makes its first to-do).
// Every name, number and address is invented (config.DemoDomain for the members).

// demoIBANNL is the Dutch demo household's joint ING account, demoABNAccount the second member's
// ABN AMRO account number (NL75ABNA0555555555); valid check sums, invented account numbers.
const (
	demoIBANNL     = "NL36INGB0007654321"
	demoABNAccount = "555555555"
)

// demoNLCountry says whether the household being seeded lives in the Netherlands.
func (s *demoSeeder) demoNLCountry(ctx context.Context, owner scope.Scope) (bool, error) {
	me, err := s.identity.Me(ctx, owner)
	if err != nil {
		return false, fmt.Errorf("household: %w", err)
	}
	return strings.EqualFold(me.Household.Settings.Country, "NL"), nil
}

// seedHouseholdNL writes the Dutch demo household.
func (s *demoSeeder) seedHouseholdNL(ctx context.Context, h demoHousehold) error {
	if s.cases == nil {
		return fmt.Errorf("%s: the cases module is missing", s.marker)
	}
	steps := []struct {
		name string
		run  func(context.Context, demoHousehold) error
	}{
		{"bank account", s.seedBookingsNL},
		{"assessment", s.seedAssessmentNL},
		{"contract", s.seedContractNL},
		{"tasks", s.seedTasksNL},
	}
	for _, st := range steps {
		if err := st.run(ctx, h); err != nil {
			return fmt.Errorf("%s: %w", st.name, err)
		}
	}
	return nil
}

// nlMonths are the Dutch month names of the demo's purposes.
var nlMonths = []string{"januari", "februari", "maart", "april", "mei", "juni", "juli", "augustus", "september", "oktober",
	"november", "december"}

// nlBooking is one monthly booking of a demo account: its day of the month, the signed amount in
// cents, the counterparty, its IBAN, and the purpose («%s» is the month).
type nlBooking struct {
	day                 int
	cents               int64
	name, iban, purpose string
}

// eachBooking calls f for every booking from 1 January of the tax year to today, in order.
func (s *demoSeeder) eachBooking(h demoHousehold, monthly []nlBooking, f func(on time.Time, b nlBooking, purpose string)) {
	for d := time.Date(s.year, time.January, 1, 0, 0, 0, 0, time.UTC); !d.After(h.today); d = d.AddDate(0, 0, 1) {
		for _, b := range monthly {
			if d.Day() != b.day {
				continue
			}
			purpose := b.purpose
			if strings.Contains(purpose, "%s") {
				purpose = fmt.Sprintf(purpose, nlMonths[d.Month()-1]+" "+fmt.Sprint(d.Year()))
			}
			f(d, b, purpose)
		}
	}
}

// nlAmount writes cents the Dutch way: «1.250,00», or «-1.250,00» when signed.
func nlAmount(cents int64, signed bool) string {
	neg := signed && cents < 0
	if cents < 0 {
		cents = -cents
	}
	w := strconv.FormatInt(cents/100, 10)
	for i := len(w) - 3; i > 0; i -= 3 {
		w = w[:i] + "." + w[i:]
	}
	out := fmt.Sprintf("%s,%02d", w, cents%100)
	if neg {
		out = "-" + out
	}
	return out
}

// seedBookingsNL imports the first member's ING current account (its CSV export: unsigned amounts
// with «Af Bij», YYYYMMDD days), visible to the household, and the second member's own ABN AMRO
// account (the TAB download: no header, the slash-coded SEPA descriptions), from 1 January of the
// tax year to today.
func (s *demoSeeder) seedBookingsNL(ctx context.Context, h demoHousehold) error {
	joint := []nlBooking{
		{2, -4567, "Albert Heijn 1234", "", ""},
		{25, 315000, "Voorbeeld B.V.", "NL44RABO0123456789", "Salaris %s"},
		{28, -125000, "Woningstichting Voorbeeld", "NL02ABNA0123456789", "Huur %s"},
		{1, -3900, "Sportschool Voorbeeld", "NL91ABNA0417164300", "Contributie %s"},
		{14, -6215, "Jumbo Voorbeeldstad", "", ""},
	}
	var b strings.Builder
	b.WriteString(`"Datum","Naam / Omschrijving","Rekening","Tegenrekening","Code","Af Bij","Bedrag (EUR)","Mutatiesoort","Mededelingen"` + "\n")
	s.eachBooking(h, joint, func(on time.Time, r nlBooking, purpose string) {
		dir, code, kind, notes := "Bij", "OV", "Overschrijving", ""
		switch {
		case r.cents < 0 && r.iban == "":
			dir, code, kind = "Af", "BA", "Betaalautomaat"
			notes = "Pasvolgnr: 001 " + on.Format("02-01-2006") + " 12:00 Transactie: DEMO Term: 0001"
		case r.cents < 0:
			dir, code, kind = "Af", "IC", "Incasso"
			notes = "Naam: " + r.name + " Omschrijving: " + purpose + " IBAN: " + r.iban
		default:
			notes = "Naam: " + r.name + " Omschrijving: " + purpose + " IBAN: " + r.iban
		}
		fmt.Fprintf(&b, `"%s","%s","%s","%s","%s","%s","%s","%s","%s"`+"\n", on.Format("20060102"), r.name, demoIBANNL,
			r.iban, code, dir, nlAmount(r.cents, false), kind, notes)
	})
	imp, _, err := s.finance.Service().Import(ctx, h.owner(), finance.ImportInput{
		Filename: fmt.Sprintf("%s_01-01-%d_%s.csv", demoIBANNL, s.year, h.today.Format("02-01-2006")), Data: []byte(b.String()),
		Visibility: scope.Household})
	if err != nil {
		return fmt.Errorf("import the ING CSV: %w", err)
	}
	s.logf("ING CSV: %d bookings into %s", imp.Imported, imp.AccountName)
	if len(h.members) < 2 {
		return nil
	}

	own := []nlBooking{
		{3, -2895, "Lidl Voorbeeldstad", "", ""},
		{20, 248000, "Voorbeeld Zorg B.V.", "NL20INGB0001234567", "Salaris %s"},
		{27, -13850, "Voorbeeld Zorgverzekeraar", "NL44RABO0123456789", "Premie zorgverzekering %s"},
	}
	b.Reset()
	balance := int64(150000)
	s.eachBooking(h, own, func(on time.Time, r nlBooking, purpose string) {
		before := balance
		balance += r.cents
		var text string
		switch {
		case r.iban == "":
			text = "BEA   NR:DEMO01   " + on.Format("02.01.06") + "/12.00 " + r.name + ",PAS001"
		case r.cents < 0:
			text = "/TRTP/SEPA Incasso algemeen doorlopend/CSID/NL98ZZZ999999999999/NAME/" + r.name + "/MARF/DEMO-1/REMI/" + purpose +
				"/IBAN/" + r.iban + "/BIC/RABONL2U/EREF/NOTPROVIDED"
		default:
			text = "/TRTP/SEPA OVERBOEKING/IBAN/" + r.iban + "/BIC/INGBNL2A/NAME/" + r.name + "/REMI/" + purpose + "/EREF/NOTPROVIDED"
		}
		day := on.Format("20060102")
		fmt.Fprintf(&b, "%s\tEUR\t%s\t%s\t%s\t%s\t%s\t%s\n", demoABNAccount, day, nlAmount(before, true), nlAmount(balance, true), day,
			nlAmount(r.cents, true), text)
	})
	imp, _, err = s.finance.Service().Import(ctx, h.members[1], finance.ImportInput{
		Filename: "TXT" + h.today.Format("060102") + ".TAB", Data: []byte(b.String()), Visibility: scope.Private})
	if err != nil {
		return fmt.Errorf("import the ABN AMRO TAB file: %w", err)
	}
	s.logf("ABN AMRO TAB: %d bookings into %s", imp.Imported, imp.AccountName)
	return nil
}

// seedAssessmentNL uploads the provisional assessment (voorlopige aanslag) of the tax year, dated
// 2 April of the next year when that has passed (else 30 days ago), and opens the tax case whose
// step is the objection.
func (s *demoSeeder) seedAssessmentNL(ctx context.Context, h demoHousehold) error {
	dated := time.Date(s.year+1, time.April, 2, 0, 0, 0, 0, time.UTC)
	if dated.After(h.today) {
		dated = h.rel(-30)
	}
	nl := func(t time.Time) string { return t.Format("02-01-2006") }
	title := fmt.Sprintf("Aanslag inkomstenbelasting %d", s.year)
	doc, _, err := s.docs.Upload(ctx, h.owner(), documents.UploadInput{Filename: "aanslag-inkomstenbelasting.pdf",
		Visibility: scope.Household, Data: demoPDF([]string{"Belastingdienst", title, "Voorlopige aanslag",
			"Aanslagnummer 1234.56.789.H.56", "Dagtekening: " + nl(dated), "Te betalen: 412,00 EUR",
			"Bent u het niet eens met deze aanslag? Dien dan binnen zes weken na de dagtekening bezwaar in."})})
	if err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	if _, err := s.docs.Update(ctx, h.owner(), doc.ID, documents.Patch{Title: &title}); err != nil {
		return fmt.Errorf("title: %w", err)
	}
	kind, vis, caseTitle := cases.KindTax, scope.Household, fmt.Sprintf("Aanslag IB %d", s.year)
	c, err := s.cases.Create(ctx, h.owner(), cases.Input{Title: &caseTitle, Kind: &kind, Visibility: &vis})
	if err != nil {
		return fmt.Errorf("case: %w", err)
	}
	if _, err := s.cases.AddItem(ctx, h.owner(), c.ID, cases.ItemInput{Kind: "document", SubjectID: &doc.ID,
		OccurredOn: &dated}); err != nil {
		return fmt.Errorf("case item: %w", err)
	}
	s.logf("assessment of %d in a tax case (objection from %s)", s.year, dated.Format("2006-01-02"))
	return nil
}

// seedContractNL is the gym membership of 2015: three months' notice and a yearly renewal on
// paper, cancellable any time with a month's notice under the Wet van Dam.
func (s *demoSeeder) seedContractNL(ctx context.Context, h demoHousehold) error {
	sub, err := s.subs.Create(ctx, h.owner(), subscriptions.NewSubscription{Name: "Sportschool Voorbeeld",
		Amount: decimal.RequireFromString("39.00"), Currency: "EUR", Cadence: subscriptions.Monthly, Contract: true,
		Notes: "Demo contract: invented club."})
	if err != nil {
		return err
	}
	start := time.Date(2015, time.March, 1, 0, 0, 0, 0, time.UTC)
	_, err = s.subs.SetTerms(ctx, h.owner(), sub.ID, subscriptions.Terms{Start: &start, MinTermMonths: 12, NoticeValue: 3,
		NoticeUnit: subscriptions.NoticeMonths, RenewalMonths: 12, Consumer: true, Source: "manual"}, nil)
	return err
}

// seedTasksNL is a to-do of the household and two of the Dutch pack's task templates, switched on
// by the first member: the income tax return by 1 May and the health-insurance switch window.
func (s *demoSeeder) seedTasksNL(ctx context.Context, h demoHousehold) error {
	due := func(days int) *time.Time { t := h.rel(days); return &t }
	t := tasks.NewTask{Title: "Fietsenstalling opruimen", Due: due(10), Visibility: scope.Household, Origin: tasks.OriginUser}
	if _, _, err := s.tasks.Create(ctx, h.owner(), t); err != nil {
		return fmt.Errorf("%s: %w", t.Title, err)
	}
	for _, key := range []string{"aangifte_ib", "zorgverzekering_switch"} {
		if _, err := s.tasks.SetTemplate(ctx, h.owner(), key, tasks.TemplateChange{Enabled: true}); err != nil {
			return fmt.Errorf("template %s: %w", key, err)
		}
	}
	return nil
}
