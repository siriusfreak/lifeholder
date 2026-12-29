package server

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// runCommand runs the subcommands every build has (`lifeholder <name>`); ok is false when args
// name none, and main then starts the server.
func runCommand(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) (code int, ok bool) {
	if len(args) == 0 || args[0] != "seed-demo" {
		return 0, false
	}
	switch err := seedDemo(ctx, args[1:], getenv, stdout); {
	case errors.Is(err, flag.ErrHelp):
		return 0, true
	case err != nil:
		fmt.Fprintln(stdout, "seed-demo:", err)
		return 1, true
	}
	return 0, true
}

// seedDemoMarker marks the seed's rows where a provider column wants a name, and its output.
const seedDemoMarker = "seed-demo"

// demoNames are the display names of the demo members, by position in HOUSEHOLD_MEMBERS.
var demoNames = []string{"Anna Beispiel", "Boris Beispiel", "Clara Beispiel"}

// seedDemo creates the synthetic household of a demo installation (AUTH_MODE=demo with
// LIFEHOLDER_DEMO=1): one to three members (--members, default LIFEHOLDER_DEMO_MEMBERS or 2) with
// bank accounts and bookings from the start of the tax year to today, documents, subscriptions,
// an electricity contract, tasks, the tax year and a broker account. It is idempotent: a second
// run finds the household and changes nothing; --reset wipes every member's data first. It runs
// migrations like the server and queues the jobs real use would (categorisation, extraction,
// subscription detection, the tax register), which the server then works through.
func seedDemo(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if !cfg.Demo || cfg.AuthMode != config.AuthDemo {
		return errors.New("refused: seed-demo writes a synthetic household and runs only on a demo installation " +
			"(AUTH_MODE=demo and LIFEHOLDER_DEMO=1)")
	}
	fs := flag.NewFlagSet("seed-demo", flag.ContinueOnError)
	fs.SetOutput(stdout)
	members := fs.Int("members", cfg.DemoMembers, fmt.Sprintf("members of the demo household, 1 to %d (default: LIFEHOLDER_DEMO_MEMBERS or 2)",
		config.MaxDemoMembers))
	reset := fs.Bool("reset", false, "wipe the household's data first and seed it again")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	n := *members
	if n < 1 || n > config.MaxDemoMembers {
		return fmt.Errorf("--members: 1 to %d", config.MaxDemoMembers)
	}
	if n > len(cfg.HouseholdMembers) {
		return fmt.Errorf("--members %d, but HOUSEHOLD_MEMBERS lists %d (leave it unset to get the demo's own members)",
			n, len(cfg.HouseholdMembers))
	}

	a, err := newApp(ctx, getenv, stdout)
	if err != nil {
		return err
	}
	defer a.close(context.WithoutCancel(ctx))
	now := time.Now().In(a.loc)
	s, err := newDemoSeeder(a, stdout, seedDemoMarker, demoTaxYear(now))
	if err != nil {
		return err
	}
	if err := s.onlyInvented(ctx); err != nil {
		return err
	}
	seeded, err := s.demoSeeded(ctx, cfg.HouseholdMembers[0])
	if err != nil {
		return err
	}
	if seeded && !*reset {
		s.logf("the demo household is already there; nothing to do (--reset seeds it again)")
		return nil
	}
	if *reset {
		if err := s.wipe(ctx); err != nil {
			return fmt.Errorf("reset: %w", err)
		}
	}
	h, err := s.household(ctx, cfg.HouseholdMembers[:n], now)
	if err != nil {
		return err
	}
	nl, err := s.demoNLCountry(ctx, h.owner())
	if err != nil {
		return err
	}
	seed := s.seedHousehold
	if nl { // HOUSEHOLD_COUNTRY=NL: the Dutch demo household (seed_demo_nl.go)
		seed = s.seedHouseholdNL
	}
	if err := seed(ctx, h); err != nil {
		return err
	}
	if len(cfg.HouseholdMembers) > n {
		s.logf("HOUSEHOLD_MEMBERS lists %d people; the ones after the first %d have no demo data", len(cfg.HouseholdMembers), n)
	}
	s.logf("done: %d member(s), tax year %d. Start the server and open %s%s", n, s.year, cfg.PublicOrigin, "/auth/demo")
	return nil
}

// demoTaxYear is the last finished year the tax module has parameters for (the earliest one
// before any).
func demoTaxYear(now time.Time) int {
	years := tax.SupportedYears()
	best := years[0]
	for _, y := range years {
		if y < now.Year() {
			best = y
		}
	}
	return best
}

// onlyInvented refuses a database with a real person in it: seed-demo and its --reset are for a
// demo's own database, whose members all have invented addresses (config.DemoDomain). newApp has
// checked it already; --reset empties tables as the schema owner, so once more right before.
func (s *demoSeeder) onlyInvented(ctx context.Context) error { return demoDatabaseOnly(ctx, s.a.pools) }

// demoDatabaseOnly refuses a database with a real person in it, for demo mode (the server and
// seed-demo): every users row must have an invented address (config.DemoDomain), whatever
// HOUSEHOLD_MEMBERS says now.
func demoDatabaseOnly(ctx context.Context, pools *db.Pools) error {
	var emails []string
	err := pools.AsSystem(ctx, "demo: check the members are invented", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT email FROM users`)
		if err != nil {
			return err
		}
		emails, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	for _, e := range emails {
		if _, domain, _ := strings.Cut(e, "@"); !config.DemoDomain(domain) {
			return errors.New("refused: this database has members with real-looking addresses; demo mode " +
				"(AUTH_MODE=demo, seed-demo) runs only on a demo's own database")
		}
	}
	return nil
}

// demoSeeded reports whether the first member's account exists.
func (s *demoSeeder) demoSeeded(ctx context.Context, owner string) (bool, error) {
	var ok bool
	err := s.a.pools.AsSystem(ctx, "seed-demo: find the first member", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, owner).Scan(&ok)
	})
	if err != nil || !ok {
		return false, err
	}
	u, err := s.member(ctx, owner, "")
	if err != nil {
		return false, err
	}
	err = s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE owner_id = lh_user_id() AND iban = ANY($1))`,
			[]string{demoIBANAnna, demoIBANNL}).Scan(&ok)
	})
	return ok, err
}

// users are every member of every household, as scopes.
func (s *demoSeeder) users(ctx context.Context) ([]scope.Scope, error) {
	var out []scope.Scope
	err := s.a.pools.AsSystem(ctx, "seed-demo: list the members", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, household_id FROM users`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (scope.Scope, error) {
			var sc scope.Scope
			return sc, r.Scan(&sc.UserID, &sc.HouseholdID)
		})
		return err
	})
	return out, err
}

// wipe deletes every member's data: each table with an owner, a household or a user (and the
// tables that point at them), the event outbox and River's queued jobs, and the files the
// documents kept. The members and the household stay (identity seeds them); their names and
// settings start over. As the schema owner, in one transaction.
func (s *demoSeeder) wipe(ctx context.Context) error {
	users, err := s.users(ctx)
	if err != nil {
		return err
	}
	var blobs []uuid.UUID
	for _, u := range users {
		if err := s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT blob_key FROM documents WHERE owner_id = lh_user_id() AND blob_key IS NOT NULL`)
			if err != nil {
				return err
			}
			keys, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			blobs = append(blobs, keys...)
			return err
		}); err != nil {
			return err
		}
	}
	conn, err := pgx.Connect(ctx, s.a.cfg.MigrateDatabaseURL)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p') AND NOT c.relispartition
				AND c.relname NOT IN ('users', 'households', 'auth_sessions')
				AND (c.relname IN ('river_job', 'events')
					OR EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
						AND a.attname IN ('owner_id', 'household_id', 'user_id')))`)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		// And whatever points at them, so TRUNCATE needs no CASCADE that could reach the members.
		for {
			rows, err := tx.Query(ctx, `SELECT DISTINCT c.relname FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid
				JOIN pg_class t ON t.oid = k.confrelid JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE k.contype = 'f' AND n.nspname = current_schema() AND NOT c.relispartition
					AND t.relname = ANY($1) AND NOT c.relname = ANY($1)`, tables)
			if err != nil {
				return err
			}
			more, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			if len(more) == 0 {
				break
			}
			for _, m := range more {
				if m == "users" || m == "households" {
					return fmt.Errorf("table %s points at the members' data; not wiping", m)
				}
			}
			tables = append(tables, more...)
		}
		slices.Sort(tables)
		quoted := make([]string, len(tables))
		for i, t := range tables {
			quoted[i] = pgx.Identifier{t}.Sanitize()
		}
		if _, err := tx.Exec(ctx, `TRUNCATE `+strings.Join(quoted, ", ")); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET display_name = ''`)
		s.logf("reset: %d tables emptied", len(tables))
		return err
	})
	if err != nil {
		return err
	}
	for _, k := range blobs {
		_ = s.a.blobs.Delete(ctx, k) // a file already gone is no reason to stop
	}
	return nil
}

// demoHousehold is the household being seeded.
type demoHousehold struct {
	members []scope.Scope
	now     time.Time
	today   time.Time // the household's calendar day, at UTC midnight
}

func (h demoHousehold) owner() scope.Scope { return h.members[0] }

// rel is today plus days, as a date.
func (h demoHousehold) rel(days int) time.Time { return h.today.AddDate(0, 0, days) }

// household names the members and starts the household's records at the tax year.
func (s *demoSeeder) household(ctx context.Context, emails []string, now time.Time) (demoHousehold, error) {
	h := demoHousehold{now: now, today: time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)}
	for i, e := range emails {
		u, err := s.member(ctx, e, demoNames[i])
		if err != nil {
			return h, err
		}
		name := demoNames[i]
		if _, err := s.identity.Update(ctx, u, identity.Patch{DisplayName: &name}); err != nil {
			return h, fmt.Errorf("name %s: %w", e, err)
		}
		h.members = append(h.members, u)
	}
	start := time.Date(s.year, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.identity.UpdateHousehold(ctx, h.owner(), identity.HouseholdPatch{HistoryStart: &start}); err != nil {
		return h, fmt.Errorf("history start: %w", err)
	}
	// Every login's person, as identity's start writes them (--reset emptied them): a tax year is
	// written with its unit since the contract release (T10), and the unit names the persons.
	if err := s.identity.FillPersons(ctx); err != nil {
		return h, fmt.Errorf("persons: %w", err)
	}
	return h, nil
}

// seedHousehold writes everything, member by member.
func (s *demoSeeder) seedHousehold(ctx context.Context, h demoHousehold) error {
	steps := []struct {
		name string
		run  func(context.Context, demoHousehold) error
	}{
		{"tax evidence", s.seedTaxEvidence},
		{"bank accounts", s.seedBookings},
		{"documents", s.seedDocuments},
		{"subscriptions", s.seedSubscriptions},
		{"contract", s.seedContract},
		{"tasks", s.seedTasks},
		{"tax year", s.seedTaxYear},
		{"broker account", s.seedBroker},
	}
	for _, st := range steps {
		if err := st.run(ctx, h); err != nil {
			return fmt.Errorf("%s: %w", st.name, err)
		}
	}
	return nil
}

// seedTaxEvidence is the tax demo of seed-tax-demo for the demo's tax year: the first member's
// purchases, insurance and wage certificate, the second's hosting and insurances.
func (s *demoSeeder) seedTaxEvidence(ctx context.Context, h demoHousehold) error {
	if err := s.taxAnna(ctx, h.owner()); err != nil {
		return err
	}
	if len(h.members) > 1 {
		return s.taxBoris(ctx, h.members[1])
	}
	return nil
}

// ---- bookings ----

// recurring is a booking every month on day (clamped to the month's length); purpose and amount
// may name the month.
type recurring struct {
	day     int
	amount  func(month int) string
	name    string
	purpose string // %02d/%d: month and year
	iban    string
	months  []time.Month // nil: every month
	after   bool         // only after the tax year (the tax evidence has the year's own)
}

func fixed(a string) func(int) string { return func(int) string { return a } }

// varying is a deterministic amount around base (groceries): base plus up to spread euros.
func varying(base, spread float64, seed int) func(int) string {
	return func(month int) string {
		v := base + float64((month*37+seed*11)%int(spread*100))/100
		return "-" + strconv.FormatFloat(v, 'f', 2, 64)
	}
}

var quarterly = []time.Month{time.January, time.April, time.July, time.October}

// statement renders the recurring bookings from January of the tax year up to today.
func (s *demoSeeder) statement(h demoHousehold, items []recurring) []demoBooking {
	var out []demoBooking
	for m := time.Date(s.year, 1, 1, 0, 0, 0, 0, time.UTC); !m.After(h.today); m = m.AddDate(0, 1, 0) {
		last := m.AddDate(0, 1, -1).Day()
		idx := (m.Year()-s.year)*12 + int(m.Month())
		for _, r := range items {
			if r.after && m.Year() == s.year {
				continue
			}
			if r.months != nil && !slices.Contains(r.months, m.Month()) {
				continue
			}
			d := time.Date(m.Year(), m.Month(), min(r.day, last), 0, 0, 0, 0, time.UTC)
			if d.After(h.today) {
				continue
			}
			purpose := r.purpose
			if strings.Contains(purpose, "%") {
				purpose = fmt.Sprintf(purpose, int(m.Month()), m.Year())
			}
			out = append(out, demoBooking{date: d.Format(time.DateOnly), amount: r.amount(idx), name: r.name, purpose: purpose,
				iban: r.iban})
		}
	}
	return out
}

// seedBookings adds the everyday bookings: salaries, rent, energy, groceries, streaming, transfers
// between the members, a savings plan; with one member the rent is hers alone.
func (s *demoSeeder) seedBookings(ctx context.Context, h demoHousehold) error {
	rent := []recurring{
		{day: 3, amount: fixed("-1150.00"), name: "Hausverwaltung Beispiel GmbH", purpose: "Miete %02d/%d Musterstrasse 12, 10115 Berlin",
			iban: germanIBAN("10070000", "0123456700")},
		{day: 12, amount: fixed("-85.00"), name: "Stadtwerke Beispielstadt GmbH", purpose: "Abschlag Strom %02d/%d Kundennr KD-4711-0815"},
		{day: 15, amount: fixed("-55.08"), name: "Rundfunk ARD ZDF DRadio", purpose: "Rundfunkbeitrag Beitragsnr 123456789", months: quarterly},
	}
	anna := []recurring{
		{day: 28, amount: fixed("3412.57"), name: "Beispiel Software GmbH", purpose: "LOHN/GEHALT %02d/%d"},
		{day: 6, amount: fixed("-13.99"), name: "Netflix International B.V.", purpose: "Netflix Monatsabo %02d/%d"},
		{day: 9, amount: varying(48, 40, 1), name: "REWE Markt GmbH", purpose: "REWE SAGT DANKE Beispielstadt"},
		{day: 23, amount: varying(61, 45, 2), name: "REWE Markt GmbH", purpose: "REWE SAGT DANKE Beispielstadt"},
		{day: 16, amount: varying(17, 20, 3), name: "dm-drogerie markt", purpose: "dm-drogerie markt Kartenzahlung"},
		{day: 15, amount: fixed("-150.00"), name: "Trade Republic Bank GmbH", purpose: "Sparplan Depot %02d/%d"},
		{day: 5, amount: fixed("-41.30"), name: "Telekom Deutschland GmbH", purpose: "Festnetz/Internet Rechnung %02d/%d Kundennr 4711",
			iban: "DE70700202700000085209", after: true},
		{day: 1, amount: fixed("-5.50"), name: "Muster Versicherung AG", purpose: "Privathaftpflichtversicherung Beitrag %02d/%d", after: true},
	}
	if len(h.members) == 1 {
		anna = append(anna, rent...)
	} else {
		anna = append(anna, recurring{day: 1, amount: fixed("-1400.00"), name: "Boris Beispiel",
			purpose: "Umbuchung Gemeinschaftskonto %02d/%d", iban: demoIBANJoint})
	}
	if _, err := s.importStatement(ctx, h.owner(), "anna-sparkasse-alltag.xml", demoIBANAnna, "Sparkasse Berlin", scope.Private,
		s.statement(h, anna)); err != nil {
		return err
	}
	if len(h.members) < 2 {
		return nil
	}
	joint := append([]recurring{
		{day: 27, amount: fixed("2980.40"), name: "Muster Logistik AG", purpose: "Gehalt %02d/%d"},
		{day: 1, amount: fixed("1400.00"), name: "Anna Beispiel", purpose: "Umbuchung Gemeinschaftskonto %02d/%d", iban: demoIBANAnna},
		{day: 5, amount: varying(54, 50, 4), name: "EDEKA Beispiel", purpose: "EDEKA Beispielstadt Kartenzahlung"},
		{day: 19, amount: varying(72, 40, 5), name: "EDEKA Beispiel", purpose: "EDEKA Beispielstadt Kartenzahlung"},
		{day: 26, amount: varying(31, 25, 6), name: "Lidl Vertriebs GmbH", purpose: "LIDL Filiale 1234 Kartenzahlung"},
		{day: 17, amount: fixed("-58.00"), name: "DB Vertrieb GmbH", purpose: "Deutschlandticket %02d/%d"},
		{day: 2, amount: fixed("-5.60"), name: "DigitalOcean LLC", purpose: "DigitalOcean Cloud Rechnung R%[2]d%02[1]d Kundennr K0815",
			iban: "DE89370400440532013000", after: true},
		{day: 15, amount: fixed("-24.50"), name: "Beispiel Rechtsschutz Versicherungs-AG",
			purpose: "Rechtsschutzversicherung Beitrag %02d/%d Vertrag 55-123", after: true},
	}, rent...)
	if len(h.members) > 2 {
		joint = append(joint, recurring{day: 20, amount: fixed("350.00"), name: "Clara Beispiel", purpose: "Anteil Miete %02d/%d",
			iban: demoIBANClara})
	}
	if _, err := s.importStatement(ctx, h.members[1], "boris-gemeinschaftskonto-alltag.xml", demoIBANJoint, "Deutsche Bank",
		scope.Household, s.statement(h, joint)); err != nil {
		return err
	}
	if len(h.members) < 3 {
		return nil
	}
	clara := []recurring{
		{day: 30, amount: fixed("1120.00"), name: "Universitaet Beispielstadt", purpose: "Bezuege %02d/%d studentische Hilfskraft"},
		{day: 2, amount: fixed("-11.99"), name: "Spotify AB", purpose: "Spotify Premium %02d/%d"},
		{day: 4, amount: fixed("-14.99"), name: "Beispiel Mobil GmbH", purpose: "Mobilfunk Rechnung %02d/%d Vertrag 0176-555"},
		{day: 8, amount: varying(22, 25, 7), name: "Lidl Vertriebs GmbH", purpose: "LIDL Filiale 2345 Kartenzahlung"},
		{day: 22, amount: varying(26, 20, 8), name: "Lidl Vertriebs GmbH", purpose: "LIDL Filiale 2345 Kartenzahlung"},
		{day: 17, amount: fixed("-58.00"), name: "DB Vertrieb GmbH", purpose: "Deutschlandticket %02d/%d"},
		{day: 20, amount: fixed("-350.00"), name: "Boris Beispiel", purpose: "Anteil Miete %02d/%d", iban: demoIBANJoint},
	}
	_, err := s.importStatement(ctx, h.members[2], "clara-girokonto.xml", demoIBANClara, "Beispielbank", scope.Private,
		s.statement(h, clara))
	return err
}

// ---- documents ----

type demoUpload struct {
	member     int
	visibility scope.Visibility
	file       string
	lines      []string
}

// seedDocuments uploads small PDF letters through the documents pipeline: the server parses them
// and the demo's model reads their text, so their dates, amounts and deadlines come out as from a
// scan (the deadlines become tasks).
func (s *demoSeeder) seedDocuments(ctx context.Context, h demoHousehold) error {
	de := func(t time.Time) string { return t.Format("02.01.2006") }
	ups := []demoUpload{
		{0, scope.Household, "stadtwerke-abrechnung.pdf", []string{"Stadtwerke Beispielstadt GmbH",
			"Musterweg 1, 10115 Berlin", "Jahresabrechnung Strom " + strconv.Itoa(s.year), "Kundennummer KD-4711-0815",
			"Datum: " + de(h.rel(-12)), "Verbrauch: 2.364 kWh", "Gesamtbetrag: 1.118,40 EUR",
			"Bereits gezahlte Abschläge: 1.020,00 EUR", "Nachzahlung 98,40 EUR, zahlbar bis " + de(h.rel(16)) + "."}},
		{0, scope.Household, "mietvertrag.pdf", []string{"Hausverwaltung Beispiel GmbH", "Mietvertrag für Wohnraum",
			"Wohnung Musterstrasse 12, 3. OG links, 10115 Berlin", "Mietbeginn: 01.04.2021, unbefristet",
			"Kaltmiete 950,00 EUR, Vorauszahlung Betriebskosten 200,00 EUR", "Datum: 15.02.2021"}},
		{0, scope.Private, "arztrechnung.pdf", []string{"Praxis Dr. med. Erika Muster", "Rechnung nach GOÄ",
			"Patientin: Anna Beispiel", "Datum: " + de(h.rel(-20)), "Rechnungsbetrag: 86,43 EUR",
			"Bitte überweisen Sie den Betrag bis zum " + de(h.rel(9)) + "."}},
		{0, scope.Household, "hausrat-versicherungsschein.pdf", []string{"Beispiel Versicherung AG", "Versicherungsschein Hausratversicherung",
			"Versicherungsnummer HR-2020-778899", "Versicherungssumme 65.000,00 EUR", "Jahresbeitrag: 96,00 EUR",
			"Datum: " + de(time.Date(s.year, 3, 1, 0, 0, 0, 0, time.UTC))}},
	}
	if len(h.members) > 1 {
		ups = append(ups, demoUpload{1, scope.Household, "kfz-beitragsrechnung.pdf", []string{"Muster Autoversicherung AG",
			"Beitragsrechnung Kfz-Haftpflicht und Teilkasko", "Kennzeichen B-AB 1234", "Datum: " + de(h.rel(-5)),
			"Jahresbeitrag: 540,00 EUR", "Fällig am " + de(h.rel(25))}})
	}
	if len(h.members) > 2 {
		ups = append(ups, demoUpload{2, scope.Private, "immatrikulation.pdf", []string{"Universität Beispielstadt",
			"Immatrikulationsbescheinigung", "Clara Beispiel, Matrikelnummer 1234567", "Studiengang: Informatik (B.Sc.)",
			"Datum: " + de(h.rel(-40))}})
	}
	for _, u := range ups {
		if _, _, err := s.docs.Upload(ctx, h.members[u.member], documents.UploadInput{Filename: u.file, Visibility: u.visibility,
			Data: demoPDF(u.lines)}); err != nil {
			return fmt.Errorf("%s: %w", u.file, err)
		}
	}
	s.logf("documents: %d uploaded (the server extracts them)", len(ups))
	return nil
}

// ---- subscriptions and the contract ----

// seedSubscriptions adds subscriptions no bank booking shows (the detector finds the others in
// the bookings once the server runs): a card-paid cloud plan, a yearly club membership kept as a
// contract, the household's contents insurance.
func (s *demoSeeder) seedSubscriptions(ctx context.Context, h demoHousehold) error {
	next := func(month time.Month) *time.Time {
		t := time.Date(h.today.Year(), month, 1, 0, 0, 0, 0, time.UTC)
		if !t.After(h.today) {
			t = t.AddDate(1, 0, 0)
		}
		return &t
	}
	nextMonth := time.Date(h.today.Year(), h.today.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	for _, n := range []struct {
		member int
		sub    subscriptions.NewSubscription
	}{
		{0, subscriptions.NewSubscription{Name: "Cloud-Speicher 200 GB", Amount: decimal.RequireFromString("2.99"),
			Cadence: subscriptions.Monthly, NextOn: &nextMonth, Notes: "Paid by card."}},
		{0, subscriptions.NewSubscription{Name: "Automobilclub Mitgliedschaft", Amount: decimal.RequireFromString("94.00"),
			Cadence: subscriptions.Yearly, NextOn: next(time.March), Contract: true, Notes: "Cancellable three months before renewal."}},
		{0, subscriptions.NewSubscription{Name: "Hausratversicherung Beispiel Versicherung", Amount: decimal.RequireFromString("96.00"),
			Cadence: subscriptions.Yearly, NextOn: next(time.March), Shared: true, Contract: true}},
	} {
		if _, err := s.subs.Create(ctx, h.members[n.member], n.sub); err != nil {
			return fmt.Errorf("%s: %w", n.sub.Name, err)
		}
	}
	return nil
}

// seedContract adds the household's electricity contract with two meter readings.
func (s *demoSeeder) seedContract(ctx context.Context, h demoHousehold) error {
	payer := h.members[min(1, len(h.members)-1)] // the joint account pays it
	d := func(y int, m time.Month, day int) *time.Time {
		t := time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
		return &t
	}
	dec := func(v string) *decimal.Decimal { x := decimal.RequireFromString(v); return &x }
	month, shared := 1, true
	c, err := s.utils.Create(ctx, payer, utilities.Input{Kind: utilities.KindElectricity, Provider: "Stadtwerke Beispielstadt",
		Payee: "Stadtwerke Beispielstadt GmbH", CustomerNumber: "KD-4711-0815", MeterNumber: "Z-0042-1337",
		UnitPriceCt: dec("32.90"), BasePriceYear: dec("142.80"), Abschlag: dec("85.00"), PeriodStart: d(s.year, time.January, 1),
		ContractNumber: "SW-2024-55123", MinTermUntil: d(h.today.Year()+1, time.December, 31),
		Notice: utilities.Notice{Value: &month, Unit: "month"}, Reminders: true, Shared: &shared,
		Notes: "Demo contract: invented supplier and numbers."})
	if err != nil {
		return err
	}
	for _, r := range []struct {
		on    time.Time
		value string
	}{{*d(s.year, time.January, 2), "12034"}, {h.rel(-14), strconv.Itoa(12034 + 2364*int(h.rel(-14).Sub(*d(s.year, time.January, 2)).Hours()/24)/365)}} {
		if _, err := s.utils.AddReading(ctx, payer, c.ID, utilities.ReadingInput{ReadOn: r.on, Value: decimal.RequireFromString(r.value)}); err != nil {
			return fmt.Errorf("reading: %w", err)
		}
	}
	return nil
}

// ---- tasks ----

func (s *demoSeeder) seedTasks(ctx context.Context, h demoHousehold) error {
	due := func(days int) *time.Time { t := h.rel(days); return &t }
	firstOfNext := time.Date(h.today.Year(), h.today.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	type task struct {
		member int
		t      tasks.NewTask
	}
	list := []task{
		{0, tasks.NewTask{Title: fmt.Sprintf("Finish the %d tax return", s.year), Due: due(30), Priority: tasks.PriorityHigh,
			Visibility: scope.Household, Notes: "Taxes → " + strconv.Itoa(s.year) + " lists what is still missing."}},
		{0, tasks.NewTask{Title: "Note the electricity meter reading", Due: &firstOfNext, Visibility: scope.Household,
			RecurEvery: 1, RecurUnit: tasks.UnitMonth}},
		{0, tasks.NewTask{Title: "Compare car insurance offers before the renewal", Due: due(45)}},
		{0, tasks.NewTask{Title: "File the doctor's invoice for the health insurer", Due: due(7)}},
	}
	if len(h.members) > 1 {
		list = append(list, task{0, tasks.NewTask{Title: "Tidy up the bicycle cellar", Due: due(10), Visibility: scope.Household,
			Assign: tasks.AssignMember, AssignMemberID: h.members[1].UserID}})
	}
	if len(h.members) > 2 {
		list = append(list, task{2, tasks.NewTask{Title: "Renew the identity card", Due: due(120)}})
	}
	for _, t := range list {
		t.t.Origin = tasks.OriginUser
		if _, _, err := s.tasks.Create(ctx, h.members[t.member], t.t); err != nil {
			return fmt.Errorf("%q: %w", t.t.Title, err)
		}
	}
	return nil
}

// ---- the tax year ----

// seedTaxYear fills in the persons and a few manual items and queues the purchase register. Two
// or more members file jointly (the tax module reads the second member as the spouse; a third has
// no tax data of her own yet).
func (s *demoSeeder) seedTaxYear(ctx context.Context, h demoHousehold) error {
	svc := s.tax.Service()
	owner := h.owner()
	if len(h.members) > 1 {
		joint := tax.ChoiceJoint
		if _, err := svc.UpdateYear(ctx, owner, s.year, tax.YearPatch{Assessment: &joint}); err != nil {
			return err
		}
	}
	none, auto, employed := tax.ChurchNone, tax.CommuteAuto, true
	state := "BE"
	classes := []string{"I"}
	if len(h.members) > 1 {
		classes = []string{"IV", "IV"}
	}
	for i, class := range classes {
		km := decimal.NewFromInt([]int64{14, 22}[i])
		if _, err := svc.UpdatePerson(ctx, owner, s.year, h.members[i].UserID, tax.PersonPatch{TaxClass: &class, Church: &none,
			State: &state, CommuteKm: &km, CommuteMode: &auto, Employed: &employed}); err != nil {
			return fmt.Errorf("person %d: %w", i+1, err)
		}
	}
	paid := time.Date(s.year, time.November, 12, 0, 0, 0, 0, time.UTC)
	items := []struct {
		member int
		item   tax.NewItem
	}{
		{0, tax.NewItem{Category: tax.CatSpende, Description: "Spende Tafel Beispielstadt e.V.", Amount: decimal.NewFromInt(150),
			PaidOn: &paid, PersonUserID: &owner.UserID}},
	}
	if len(h.members) > 1 {
		boris := h.members[1].UserID
		items = append(items, struct {
			member int
			item   tax.NewItem
		}{1, tax.NewItem{Category: tax.CatGewerkschaft, Description: "Gewerkschaftsbeitrag " + strconv.Itoa(s.year),
			Amount: decimal.NewFromInt(216), PersonUserID: &boris}})
	}
	for _, it := range items {
		if _, err := svc.CreateItem(ctx, h.members[it.member], s.year, it.item); err != nil {
			return fmt.Errorf("%s: %w", it.item.Description, err)
		}
	}
	for _, u := range h.members[:min(2, len(h.members))] {
		for _, y := range []int{s.year, s.year + 1} {
			if _, ok := tax.ParamsFor(y); !ok {
				continue
			}
			if err := svc.StartPurchaseBackfill(ctx, u, y, true); err != nil {
				return fmt.Errorf("purchase register %d: %w", y, err)
			}
		}
	}
	return nil
}

// ---- the broker account ----

// seedBroker imports a Trade Republic export of the first member: a monthly ETF savings plan
// (the bank account's «Sparplan Depot» transfers) and one purchase of a second fund.
func (s *demoSeeder) seedBroker(ctx context.Context, h demoHousehold) error {
	var b strings.Builder
	b.WriteString(`"datetime","date","account_type","category","type","asset_class","name","symbol","shares","price","amount","fee","tax","currency","original_amount","original_currency","fx_rate","description","transaction_id"` + "\n")
	n := 0
	row := func(d time.Time, typ, name, isin string, shares, price decimal.Decimal, amount, desc string) {
		n++
		fmt.Fprintf(&b, `"%sT09:00:00.000Z","%s","DEFAULT","TRADING","%s","ETF","%s","%s","%s","%s","%s","0.00","0.00","EUR","","","","%s","demo-%04d"`+"\n",
			d.Format(time.DateOnly), d.Format(time.DateOnly), typ, name, isin, shares.StringFixed(6), price.StringFixed(2), amount, desc, n)
	}
	i := 0
	for m := time.Date(s.year, 1, 15, 0, 0, 0, 0, time.UTC); !m.After(h.today); m = m.AddDate(0, 1, 0) {
		price := decimal.NewFromFloat(118.40 + float64(i)*1.35 + float64((i*7)%5)*0.8).Round(2)
		row(m, "SAVINGS_PLAN", "Vanguard FTSE All-World UCITS ETF", "IE00BK5BQT80", decimal.NewFromInt(150).Div(price), price,
			"-150.00", "Sparplan")
		i++
	}
	emDay := time.Date(s.year, 5, 6, 0, 0, 0, 0, time.UTC)
	emPrice := decimal.RequireFromString("33.12")
	row(emDay, "BUY", "iShares Core MSCI EM IMI UCITS ETF", "IE00BKM4GZ66", decimal.NewFromInt(2000).Div(emPrice), emPrice,
		"-2000.00", "Kauf")
	imp, err := s.invest.ImportTRCSV(ctx, h.owner(), invest.ImportFile{Filename: "trade-republic-export.csv", Data: []byte(b.String())})
	if err != nil {
		return err
	}
	s.logf("broker: Trade Republic export imported (%s)", imp.Status)
	return nil
}
