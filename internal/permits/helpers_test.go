package permits

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	payde "github.com/siriusfreak/lifeholder/internal/payroll/port/de"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	_ "github.com/siriusfreak/lifeholder/internal/platform/region/de"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	depermits "github.com/siriusfreak/lifeholder/packs/de/regimes/permits"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}

func (r *recordingInserter) checks() []CheckArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []CheckArgs
	for _, a := range r.args {
		if c, ok := a.(CheckArgs); ok {
			out = append(out, c)
		}
	}
	return out
}

// fakeTasks dedupes by key per owner like the tasks module (a closed to-do keeps its key).
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	owner  map[string]uuid.UUID
	closed map[string]bool
}

func d(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }

func dp(y int, m time.Month, dd int) *time.Time { t := d(y, m, dd); return &t }

// bundle is a scan of identity documents the German law reads (its parser's tests are
// packs/de/regimes/permits).
const bundle = `Page 1: PASSPORT / PASSAPORTE. Surname: MUSTERFRAU. Given names: ERIKA. Date of issue 02.09.2021
Date of expiry: 01.09.2031. P<BRAMUSTERFRAU<<ERIKA<<<<<<<<<<<<<<<<<<<<<<<<<<
Page 2: AUFENTHALTSTITEL X00000002. Namen/Surnames Vornamen/Forenames: MUSTERFRAU Erika. Geschlecht/Sex: F.
Staatsangehörigkeit/Nationality: BRA. Art des Titels/Type of permit: AUFENTHALTSERLAUBNIS. Karte gültig bis/Card expiry: 15 08 2026.
Anmerkungen/Remarks: 30 ABS. 1 S. 1 NR. 3A AUFENTHG PASS(ERSATZ) 999 BIS 01 09 2031.
Page 3: 1. Anmerkungen/Remarks: TITEL GÜLTIG BIS 15 08 2026 ERWERBSTÄTIGKEIT ERLAUBT.
Page 4: Europäische Krankenversicherungskarte. 3. Name: MUSTERFRAU. 4. Vornamen: ERIKA. 5. Geburtsdatum: 23/11/1991. 9. Ablaufdatum: 30/04/2028
Page 6: AUFENTHALTSTITEL X00000003. Namen/Surnames Vornamen/Forenames: MUSTERMANN Max. Geschlecht/Sex: M.
Art des Titels/Type of permit: NIEDERLASSUNGSERLAUBNIS. Karte gültig bis/Card expiry: 21 08 2033. Anmerkungen/Remarks: 18C ABS. 2 S. 1 AUFENTHG.
Page 7: 1. Anmerkungen/Remarks: TITEL UNBEFRISTET GÜLTIG SIEHE ZUSATZBLATT.
Page 8: 3. Name: MUSTERMANN. 4. Vornamen: MAX. 5. Geburtsdatum: 12/06/1988. 9. Ablaufdatum: 31/01/2028`

// de is the German residence law in a Berlin household.
var de = legal{law: depermits.Law{}, region: "DE-BE"}

func doc(h uuid.UUID, k Kind, issued, end *time.Time, basis string) Document {
	d := Document{ID: uuid.New(), HolderID: &h, Kind: k, IssuedOn: issued, LegalBasis: basis, Status: StatusConfirmed}
	switch {
	case k.Settled():
		d.Unlimited, d.ExpiresOn = true, end
	case k.Residence():
		d.ExpiresOn, d.TitleValidUntil = end, end
	default:
		d.ExpiresOn = end
	}
	return d
}

func ev(ref, summary, location string, start time.Time, days int) CalendarEvent {
	return CalendarEvent{Ref: ref, Summary: summary, Location: location, Start: start, End: start.AddDate(0, 0, days)}
}

const eatSettlement = `NAMEN Vornamen/SURNAMES Forenames: MUSTERMANN Max. GESCHLECHT/SEX: M. STAATSANGEHÖRIGKEIT/NATIONALITY: IND.
KARTE GÜLTIG BIS/CARD EXPIRY: 21 08 2033. ART DES TITELS/TYPE OF PERMIT: NIEDERLASSUNGS-ERLAUBNIS. ANMERKUNGEN/REMARKS: 18C ABS. 2 S. 1 AUFENTHG.
Page 2 (back): 1. ANMERKUNGEN/REMARKS: TITEL UNBEFRISTET GÜLTIG. 2. AUSSTELLUNGSDATUM-BEHÖRDE/DATE OF ISSUE - AUTHORITY 12 11 2024 - Ausländerbehörde`

func months(from time.Time, n int) []time.Time {
	var out []time.Time
	for i := range n {
		out = append(out, residencelaw.AddMonths(time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC), i))
	}
	return out
}

func newFakeTasks() *fakeTasks {
	return &fakeTasks{tasks: map[string]tasksport.NewTask{}, owner: map[string]uuid.UUID{}, closed: map[string]bool{}}
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	_, existed := f.tasks[k]
	if !existed {
		f.tasks[k] = t
		f.owner[k] = s.UserID
	}
	return uuid.New(), !existed, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, s scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	_, ok := f.tasks[k]
	if ok && !f.closed[k] {
		f.closed[k] = true
		return true, nil
	}
	return false, nil
}

// open lists the owner's open to-dos by key.
func (f *fakeTasks) open(s scope.Scope) map[string]tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]tasksport.NewTask{}
	for k, t := range f.tasks {
		if f.owner[k] == s.UserID && !f.closed[k] {
			out[t.DedupeKey] = t
		}
	}
	return out
}

// made counts the owner's to-dos ever made (open or closed) whose key starts with prefix.
func (f *fakeTasks) made(s scope.Scope, prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for k, t := range f.tasks {
		if f.owner[k] == s.UserID && strings.HasPrefix(t.DedupeKey, prefix) {
			n++
		}
	}
	return n
}

type fakeRV struct {
	mu sync.Mutex
	by map[uuid.UUID][]time.Time
}

func (f *fakeRV) KVContributions(_ context.Context, s scope.Scope, year int) ([]payport.KVContribution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []payport.KVContribution
	for _, m := range f.by[s.UserID] {
		if m.Year() == year {
			// The employee RV share as payroll fills it: a figure, read through payroll/port/de.
			out = append(out, payport.KVContribution{Period: m, Figures: map[string]decimal.Decimal{payde.KeyRV: decimal.NewFromInt(500)}})
		}
	}
	return out, nil
}

type fakeCalendar struct {
	mu sync.Mutex
	by map[uuid.UUID][]CalendarEvent
}

func (f *fakeCalendar) CalendarEvents(_ context.Context, s scope.Scope, from, to time.Time) ([]CalendarEvent, error) {
	// The same limit as calendar.Service.Events.
	if !to.After(from) || to.Sub(from) > 3*366*24*time.Hour {
		return nil, errors.New("calendar: invalid input: event range")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []CalendarEvent
	for _, e := range f.by[s.UserID] {
		if !e.Start.Before(from) && e.Start.Before(to) {
			out = append(out, e)
		}
	}
	return out, nil
}

type fakeDocs struct {
	mu sync.Mutex
	by map[uuid.UUID][]SourceDocument
}

func (f *fakeDocs) IdentityDocuments(_ context.Context, s scope.Scope) ([]SourceDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.by[s.UserID], nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	rv    *fakeRV
	cal   *fakeCalendar
	docs  *fakeDocs
	clock *clock.Fake
	svc   *Service
}

// newFixture builds the module with the German residence law; region/de makes region.Default()
// DE-BE (Berlin's office). opts change its deps.
func newFixture(t *testing.T, now time.Time, opts ...func(*Deps)) *fixture {
	t.Helper()
	db := dbtest.New(t)
	f := &fixture{db: db, hh: db.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(),
		rv: &fakeRV{by: map[uuid.UUID][]time.Time{}}, cal: &fakeCalendar{by: map[uuid.UUID][]CalendarEvent{}},
		docs: &fakeDocs{by: map[uuid.UUID][]SourceDocument{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{DB: db, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Documents: f.docs,
		Calendar: f.cal, RV: f.rv, Tasks: f.tasks, Law: regimes.Fixed[residencelaw.Law](depermits.Law{}), Clock: f.clock,
		Location: time.UTC, Logger: discard}
	for _, o := range opts {
		o(&deps)
	}
	m, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

// seedDocument inserts a documents row for s (the FK target of permit_documents.document_id).
func (f *fixture) seedDocument(t *testing.T, s scope.Scope) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, title, source)
			VALUES ($1, $2, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), 'application/pdf', 10, 'scan', 'upload')
			RETURNING id`, s.UserID, s.HouseholdID).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
