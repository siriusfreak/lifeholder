package tasks

import (
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The module's tests run with the German pack's tasks catalogues and levies, read from the pack's
// data folders (a core package never imports a pack; ADR 0004 §6), bound as the composition root
// binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	var s *catalog.Set
	for _, dir := range []string{"tasks", "levies"} {
		l, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/"+dir), "packs/de/data/"+dir+"/")
		if err != nil {
			panic(err)
		}
		s = s.Merge(l)
	}
	return s
}

// nextPrepayment is the next due day of the pack's first prepayment notice (the German
// Einkommensteuer-Vorauszahlung).
func nextPrepayment(cal region.Calendar, today time.Time, years []int) (due, nominal *time.Time) {
	ps := taskLex().prepayments
	if len(ps) == 0 {
		return nil, nil
	}
	return ps[0].next(cal, today, years)
}

// analyzeRundfunk is the levy check of the Rundfunkbeitrag template.
func analyzeRundfunk(bs []fport.Booking, since time.Time) RundfunkFinding {
	tpl, _ := TemplateByKey(TplRundfunkCheck)
	lv, ok := levyOf(tpl)
	if !ok {
		return RundfunkFinding{Since: since}
	}
	return analyzeLevy(lv, bs, since)
}

// appealNone is appealOf's answer for a document that is no notice.
var appealNone *appealRule

// dentalDue is the first due day of the German pack's dental check-up template.
func dentalDue(today time.Time) time.Time {
	tpl, ok := TemplateByKey(TplDentalBonusheft)
	if !ok {
		panic("no dental template")
	}
	return tpl.firstDue(today)
}

// TestGermanTasksCatalogues: the German pack gives the template pack in today's order, the appeal
// and prepayment notices, the German recurrence words and the Rundfunkbeitrag levy.
func TestGermanTasksCatalogues(t *testing.T) {
	var keys []string
	for _, tpl := range Templates() {
		keys = append(keys, tpl.Key)
	}
	if want := []string{TplSmokeAlarms, TplDescaling, TplBikeService, TplElsterCert, TplSchufa, TplRundfunkCheck,
		TplDentalBonusheft}; !slices.Equal(keys, want) {
		t.Errorf("templates %v, want %v", keys, want)
	}
	l := taskLex()
	if l.appeals == nil || len(l.appeals.rules) != 3 || len(l.prepayments) != 1 || len(l.levies) != 1 {
		t.Fatalf("appeals %v, prepayments %d, levies %d", l.appeals, len(l.prepayments), len(l.levies))
	}
	if tpl, _ := TemplateByKey(TplElsterCert); !tpl.NeedsCertDate || tpl.CertLeadDays != 80 {
		t.Errorf("ELSTER %+v", tpl)
	}
	if tpl, _ := TemplateByKey(TplSmokeAlarms); !strings.Contains(tpl.notesIn("en"), "Berlin") {
		t.Errorf("the German smoke alarm notes: %q", tpl.notesIn("en"))
	}
	if recurrenceOf("jährlich nachweisen") != RecurYearly || recurrenceOf("ежемесячно") != RecurMonthly {
		t.Error("recurrence words")
	}
}

// TestNeutralTasks: without a pack a household has the core's chores, no appeal, prepayment or
// levy check, and still reads English and Russian recurrence words.
func TestNeutralTasks(t *testing.T) {
	prev := activeTasks.Load()
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { activeTasks.Store(prev) })
	var keys []string
	for _, tpl := range Templates() {
		keys = append(keys, tpl.Key)
	}
	if !slices.Equal(keys, []string{TplSmokeAlarms, TplDescaling, TplBikeService}) {
		t.Errorf("templates %v", keys)
	}
	if tpl, _ := TemplateByKey(TplSmokeAlarms); strings.Contains(tpl.Title("en", nil), "Rauchmelder") {
		t.Errorf("a German word in the neutral title: %q", tpl.Title("en", nil))
	}
	if _, ok := TemplateByKey(TplRundfunkCheck); ok {
		t.Error("the Rundfunkbeitrag check without the German pack")
	}
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, DocType: "tax_notice", Title: "Einkommensteuerbescheid 2025",
		Issuer: "Finanzamt", Date: day("2026-11-02"), Text: "Rechtsbehelfsbelehrung: Einspruch. Vorauszahlungsbescheid 10.12.2026 10.03.2027"}
	if got := planDocument(d, *day("2026-11-20"), "en", defaultLaw); len(got) != 0 {
		t.Errorf("to-dos without a pack: %+v", got)
	}
	if _, ok := PrepaymentYears(d); ok {
		t.Error("a prepayment notice without a pack")
	}
	if recurrenceOf("every year") != RecurYearly || recurrenceOf("каждый квартал") != RecurQuarterly || recurrenceOf("jährlich") != RecurNone {
		t.Error("core recurrence words")
	}
}

// TestLevies: the check over two levy-like payments keeps each levy to its own debits: two
// accounts paying one levy within its overlap are a double payment, and another levy's debits
// count for neither.
func TestLevies(t *testing.T) {
	r := catalog.NewRegistry()
	r.Declare(leviesKind)
	s, err := r.Load(fstest.MapFS{"levies.yaml": {Data: []byte(`catalog: levies
schema: 1
version: 2026-12-26
source: {label: test}
entries:
  - key: broadcast
    names: [rundfunk]
    reference: '(?i)beitragsnummer\s*(\d{3}\s?\d{3}\s?\d{3})'
    window_days: 400
    overlap_days: 31
    task_key: tpl.broadcast_double
    title: {en: Broadcast fee paid twice}
    notes: {en: '{debits} debits from {accounts} accounts since {since}.{numbers}'}
    numbers_text: {en: ' Numbers: {list}.'}
  - key: waste
    category: housing.waste
    names: [abfallgebühr]
    window_days: 400
    overlap_days: 10
    task_key: tpl.waste_double
    title: {en: Waste fee paid twice}
    notes: {en: '{debits} debits'}
`)}}, "")
	if err != nil {
		t.Fatal(err)
	}
	lv, err := leviesOf(s)
	if err != nil {
		t.Fatal(err)
	}
	since := *day("2025-11-01")
	a, b := uuid.New(), uuid.New()
	pay := func(account uuid.UUID, date, name, purpose string) fport.Booking {
		return fport.Booking{ID: uuid.New(), AccountID: account, Shared: true, BookingDate: *day(date),
			Amount: decimal.RequireFromString("-18.36"), Name: name, Purpose: purpose}
	}
	bs := []fport.Booking{
		pay(a, "2026-01-15", "Rundfunk ARD ZDF", "Beitragsnummer 123 456 789"),
		pay(b, "2026-01-20", "Rundfunk ARD ZDF", "Beitragsnummer 123 456 789"),
		pay(a, "2026-01-16", "Stadt Abfallgebühr", "Q1"),
		{ID: uuid.New(), AccountID: b, Shared: true, BookingDate: *day("2026-03-01"), Amount: decimal.RequireFromString("-40"),
			Name: "Stadtwerke", CategoryKey: "housing.waste"},
	}
	broadcast := analyzeLevy(lv["broadcast"], bs, since)
	if broadcast.Debits != 2 || broadcast.Accounts != 2 || !broadcast.Double || !slices.Equal(broadcast.Numbers, []string{"123456789"}) {
		t.Errorf("broadcast %+v", broadcast)
	}
	waste := analyzeLevy(lv["waste"], bs, since)
	if waste.Debits != 2 || waste.Accounts != 2 || waste.Double { // 44 days apart: more than its overlap
		t.Errorf("waste %+v", waste)
	}
	if got := lv["broadcast"].notesText("en", broadcast); got != "2 debits from 2 accounts since 01.11.2025. Numbers: 123456789." {
		t.Errorf("notes %q", got)
	}
	if got := lv["waste"].notesText("ru", waste); got != "2 debits" {
		t.Errorf("notes %q", got)
	}
	// A template that names a levy no file gives stops the binding.
	bad := fstest.MapFS{"t.yaml": {Data: []byte("catalog: tasks.templates\nschema: 1\nversion: 2026-12-26\nentries:\n" +
		"  - {key: x, every: 1, unit: year, from: due, first_due: {in_days: 1}, levy: none, title: {en: X}, notes: {en: ''}}\n")}}
	r.Declare(templatesKind)
	ts, err := r.Load(bad, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newTaskLexicon(ts); err == nil || !strings.Contains(err.Error(), `levy "none"`) {
		t.Errorf("err = %v", err)
	}
}
