package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/investtax"
	noticeport "github.com/siriusfreak/lifeholder/internal/taxbescheid/port"
	extrasport "github.com/siriusfreak/lifeholder/internal/taxextras/port"
	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	tripsport "github.com/siriusfreak/lifeholder/internal/taxtrips/port"
	unterhaltport "github.com/siriusfreak/lifeholder/internal/taxunterhalt/port"
	workroom "github.com/siriusfreak/lifeholder/internal/taxworkroom/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Event kinds this module publishes (ids and enums only).
const (
	KindFindingCreated   = "tax.finding_created"
	KindYearEvaluated    = "tax.year_evaluated"
	KindYearUpdated      = "tax.year_updated"
	KindItemChanged      = "tax.item_changed"
	KindDeadlineUpcoming = "tax.deadline_upcoming"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindFindingCreated, SubjectKind: SubjectFinding, Description: "a tax rule produced a new finding (hint, missing evidence, deadline)"},
		{Kind: KindYearEvaluated, SubjectKind: SubjectYear, Description: "the rules ran over a tax year"},
		{Kind: KindYearUpdated, SubjectKind: SubjectYear, Description: "tax year or person settings changed"},
		{Kind: KindItemChanged, SubjectKind: SubjectItem, Description: "a tax item was added, confirmed, rejected or edited"},
		{Kind: KindDeadlineUpcoming, SubjectKind: SubjectYear, Description: "a filing deadline is within 60 days; payload {deadline_kind, due}"},
		{Kind: KindPurchasesBackfill, SubjectKind: SubjectYear, Description: "the owner confirmed the purchase register backfill estimate (private); payload {year}"},
		{Kind: KindPurchasesProgress, SubjectKind: SubjectYear, Description: "purchase register backfill progress (private to the owner); payload {year, done, total}"},
	}
}

// DeadlineWindow is how far ahead a deadline is announced to the tasks module.
const DeadlineWindow = 60 * 24 * time.Hour

// Service holds the tax use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	sources   Sources
	clock     clock.Clock
	logger    *slog.Logger
	// Purchase register (PurchaseOptions): job inserts, the LLM layer and its budget.
	jobs      JobClient
	extractor Extractor
	classify  ClassifyConfig
	spend     SpendMeter
	// Evidence titles and links (refs registry) and the owner's receipt sharing (mail).
	refs   RefResolver
	sharer ExtractionShare
	// nkTasks: the §556 BGB / Bescheinigung to-dos of the Nebenkosten track (nebenkosten_service.go).
	nkTasks NKTaskCreator
	// unterhaltTasks opens the owner's private Unterhalt/Spenden to-dos (§9.35); nil = none.
	unterhaltTasks UnterhaltTasks
	// bonus reads the caller's Krankenkasse bonus payouts (health/port, late-bound; medical.go).
	bonus BonusSource
	// equityBasis reads the RSU tranches for R133 (invest/port, late-bound; rules_rsu.go).
	equityBasis EquityBasisSource
	// Steuerbescheid check (§9.37): the notice documents, bank bookings and to-dos it reads.
	bescheid BescheidDeps
	// filed reads the bookings and documents behind a filed year's items (filed_guard.go, §9.56).
	filed FiledEvidence
	// elster reads the owner's ELSTER notice mails (mail/port, §9.64; elster.go); elsterLoc is the
	// household's zone for the mail's day.
	elster    ElsterMailSource
	elsterLoc *time.Location
	// loc is the household's zone (WithLocation; UTC when unset): the day a deadline is counted from.
	loc *time.Location
	// multiUnit: the contract release dropped UNIQUE (owner_id, year) of tax years (Module.Start,
	// units.go); several units per household year stay off until then.
	multiUnit bool
	// regions resolves the household's calendar and deadline rules (WithRegions; nil = the
	// installation default, region.go).
	regions region.Resolver
	// housing reads the tenancies and statements for the Arbeitszimmer (rent module, late-bound; §9.74).
	housing HousingSource
	// workroom stores the Arbeitszimmer setups (taxworkroom, §9.74; nil = none).
	workroom workroom.Store
	// notices stores the Steuerbescheide (taxbescheid, §9.37; nil = none).
	notices noticeport.Store
	// unterhalt stores the Unterhalt register and the donation candidates (taxunterhalt, §9.35; nil = none).
	unterhalt unterhaltport.Store
	// trips stores the trips register (taxtrips, §9.38; nil = none).
	trips tripsport.Store
	// insurance stores the insurance register (taxinsurance, §9.73; nil = none).
	insurance insport.Store
	// extras stores the Nebenkosten statements and the care entries (taxextras, §9.34/§9.36; nil = none).
	extras extrasport.Store
	// purchases stores the purchase register (taxpurchases, §9.70; nil = none).
	purchases purport.Store
	// contributed are the fact providers of UseFactSources, capitalTax the capital-tax ledgers of
	// UseCapitalTax (facts.go).
	contributed taxsys.FactSources
	capitalTax  investtax.Ledgers
	// unitNeedsFor replaces the system's fact needs when asking which unit facts a year needs (tests
	// of a system that needs one; unit_facts.go).
	unitNeedsFor func(year int) []taxsys.FactRequest
}

// PurchaseOptions wires the purchase register's jobs and LLM layer into the service.
type PurchaseOptions struct {
	Jobs      JobClient
	Extractor Extractor // nil = deterministic rules only
	Classify  ClassifyConfig
	Spend     SpendMeter
}

// WithPurchases sets the purchase register's dependencies.
func (s *Service) WithPurchases(o PurchaseOptions) *Service {
	s.jobs, s.extractor, s.classify, s.spend = o.Jobs, o.Extractor, o.Classify.withDefaults(), o.Spend
	return s
}

// NewService builds the service.
func NewService(db DB, pub events.Publisher, src Sources, c clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: db, publisher: pub, sources: src, clock: c, logger: logger, classify: ClassifyConfig{}.withDefaults()}
}

// system is the tax system that computes year for the caller's household (ADR 0006 §2): the
// German one for every household while it is the only one. A year it has no parameters for is
// ErrUnsupported.
func (s *Service) system(year int) (taxsys.System, error) {
	sys := deSystem{}
	if _, ok := taxsys.YearOf(sys, year); !ok {
		return nil, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	return sys, nil
}

// publish records an event owned by the actor: a change to a co-owned shared row is published by
// whoever made it (the events INSERT policy), with the row's visibility.
func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind, subjectKind string, id uuid.UUID,
	v scope.Visibility, origin string, payload []byte) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subjectKind, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: v, Origin: origin, Payload: payload})
}

func defaultYear(year int, sc scope.Scope) Year {
	return Year{Year: year, HouseholdID: sc.HouseholdID, Visibility: scope.Household, Status: StatusOpen, Assessment: ChoiceAuto}
}

// ListYears returns the supported years, each with its stored settings or the defaults. A year
// stored for another tax system (by a newer release) is left out.
func (s *Service) ListYears(ctx context.Context, sc scope.Scope) ([]Year, error) {
	var stored []Year
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		stored, err = listYears(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []Year
	for _, yp := range (deSystem{}).Years() {
		y := yp.Year
		yr := defaultYear(y, sc)
		for _, st := range stored {
			if st.Year == y {
				yr = st
				break
			}
		}
		if unsupportedJurisdiction(yr) != nil {
			continue
		}
		out = append(out, yr)
	}
	slices.Reverse(out)
	return out, nil
}

// YearPatch changes a year's settings; nil fields stay.
type YearPatch struct {
	Status      *YearStatus
	Assessment  *AssessmentChoice
	WithAdvisor *bool
}

// UpdateYear changes the shared year settings (creating the year on first use).
func (s *Service) UpdateYear(ctx context.Context, sc scope.Scope, year int, p YearPatch) (Year, error) {
	if _, err := s.system(year); err != nil {
		return Year{}, err
	}
	if (p.Status != nil && !p.Status.Valid()) || (p.Assessment != nil && !p.Assessment.Valid()) {
		return Year{}, fmt.Errorf("%w: status or assessment", ErrInvalid)
	}
	var out Year
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, _, err := ensureYear(ctx, tx, sc, year); err != nil {
			return err
		}
		y, err := findYear(ctx, tx, year, true)
		if err != nil {
			return err
		}
		if err := unsupportedJurisdiction(y); err != nil {
			return err
		}
		if p.Status != nil {
			y.Status = *p.Status
		}
		// The settings go through the German settings codec (the assessment and advisor columns).
		if err := applyDESettings(&y, p.settings()); err != nil {
			return err
		}
		if err := updateYear(ctx, tx, y); err != nil {
			return err
		}
		if out, err = getYearByID(ctx, tx, y.ID); err != nil {
			return err
		}
		if err := queueEvaluation(ctx, s.jobs, tx, sc, out, 0, s.clock.Now(), true); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindYearUpdated, SubjectYear, y.ID, y.Visibility, "user", nil)
	})
	return out, err
}

// settings is the patch as settings keys of the German system.
func (p YearPatch) settings() json.RawMessage {
	obj := map[string]any{}
	if p.Assessment != nil {
		obj[deSettingAssessment] = string(*p.Assessment)
	}
	if p.WithAdvisor != nil {
		obj[deSettingWithAdvisor] = *p.WithAdvisor
	}
	b, _ := json.Marshal(obj)
	return b
}

// UpdatePerson stores a household member's settings for a year. Either spouse may fill in both.
func (s *Service) UpdatePerson(ctx context.Context, sc scope.Scope, year int, user uuid.UUID, p PersonPatch) (Person, error) {
	if _, err := s.system(year); err != nil {
		return Person{}, err
	}
	if err := p.validate(); err != nil {
		return Person{}, err
	}
	var out Person
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.updatePersonTx(ctx, tx, sc, year, user, p)
		return err
	})
	return out, err
}

// updatePersonTx is UpdatePerson in a transaction (also the tax.person_commute action's core).
func (s *Service) updatePersonTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, user uuid.UUID, p PersonPatch) (Person, error) {
	y, _, err := ensureYear(ctx, tx, sc, year)
	if err != nil {
		return Person{}, err
	}
	persons, err := listPersons(ctx, tx, y.ID)
	if err != nil {
		return Person{}, err
	}
	i := slices.IndexFunc(persons, func(x Person) bool { return x.UserID == user })
	if i < 0 {
		return Person{}, ErrNotAMember
	}
	cur := persons[i]
	if p.TaxClass != nil {
		cur.TaxClass = *p.TaxClass
	}
	if p.Church != nil {
		cur.Church = *p.Church
	}
	if p.State != nil {
		cur.State = *p.State
	}
	if p.CommuteKm != nil {
		cur.CommuteKm = *p.CommuteKm
	}
	if p.CommuteMode != nil {
		cur.CommuteMode = *p.CommuteMode
	}
	if p.Employed != nil {
		cur.Employed = *p.Employed
	}
	if err := upsertPerson(ctx, tx, sc, y.ID, cur); err != nil {
		return Person{}, err
	}
	persons, err = listPersons(ctx, tx, y.ID)
	if err != nil {
		return Person{}, err
	}
	out := persons[slices.IndexFunc(persons, func(x Person) bool { return x.UserID == user })]
	if err := queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), true); err != nil {
		return Person{}, err
	}
	return out, s.publish(ctx, tx, sc, KindYearUpdated, SubjectYear, y.ID, y.Visibility, "user", nil)
}

func (p PersonPatch) validate() error {
	switch {
	case p.TaxClass != nil && *p.TaxClass != "" && !slices.Contains(TaxClasses, *p.TaxClass):
		return fmt.Errorf("%w: tax class", ErrInvalid)
	case p.Church != nil && !p.Church.Valid():
		return fmt.Errorf("%w: church", ErrInvalid)
	case p.State != nil && *p.State != "" && !slices.Contains(States, *p.State):
		return fmt.Errorf("%w: state", ErrInvalid)
	case p.CommuteKm != nil && (p.CommuteKm.IsNegative() || p.CommuteKm.GreaterThan(decimal.NewFromInt(1000))):
		return fmt.Errorf("%w: commute km", ErrInvalid)
	case p.CommuteMode != nil && !p.CommuteMode.Valid():
		return fmt.Errorf("%w: commute mode", ErrInvalid)
	}
	return nil
}

// Snapshot loads a year as the caller sees it, with the sources asked in the caller's scope. A
// year nobody has touched yet is the default year with the household members as persons.
func (s *Service) Snapshot(ctx context.Context, sc scope.Scope, year int) (Snapshot, error) {
	sys, err := s.system(year)
	if err != nil {
		return Snapshot{}, err
	}
	p, _ := ParamsFor(year) // the German snapshot of a German year
	snap := Snapshot{Params: p, Today: s.clock.Now(), Viewer: sc.UserID, DeadlineRules: s.DeadlineRules(ctx, sc)}
	// The other modules' facts, exactly those the system needs (facts.go), are read while the
	// register is: neither needs the other.
	var gathered Facts
	var wg sync.WaitGroup
	wg.Go(func() { gathered = s.gatherFacts(ctx, sc, sys, year) })
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, year, false)
		switch {
		case err == nil:
			snap.Year = y
		case errors.Is(err, ErrNotFound):
			snap.Year = defaultYear(year, sc)
		default:
			return err
		}
		if err := unsupportedJurisdiction(snap.Year); err != nil {
			return err
		}
		if snap.Persons, err = listPersons(ctx, tx, snap.Year.ID); err != nil {
			return err
		}
		unit, err := yearUnit(ctx, tx, year, snap.Persons) // who files together (units.go)
		if err != nil {
			return err
		}
		snap.Unit = &unit
		if snap.Year.ID != uuid.Nil {
			if snap.Items, err = listItems(ctx, tx, snap.Year.ID); err != nil {
				return err
			}
		}
		// The register is tax's own: read in the same snapshot, the year with its neighbours (a
		// line's tax year may be its delivery year; a refund lands a year later).
		if snap.Facts.Purchases, err = s.purchases.ListPurchases(ctx, tx, PurchaseQuery{FromYear: year - 1, ToYear: year + 1,
			WithDetail: true}); err != nil {
			return err
		}
		if snap.Facts.Assets, err = s.purchases.ListAssets(ctx, tx, year); err != nil {
			return err
		}
		if snap.Facts.Insurances, err = s.loadInsuranceViews(ctx, tx, year); err != nil {
			return err
		}
		if snap.Facts.Medical.Care, err = s.listCare(ctx, tx, year); err != nil {
			return err
		}
		if snap.Facts.Nebenkosten, err = s.listNKStatements(ctx, tx); err != nil { // §9.34
			return err
		}
		if snap.Notices, err = s.listNotices(ctx, tx, year); err != nil {
			return err
		}
		if snap.Facts.Trips, err = s.tripFacts(ctx, tx, year); err != nil {
			return err
		}
		if snap.Facts.Arbeitszimmer, err = s.getAZSetup(ctx, tx, year); err != nil { // §9.74
			return err
		}
		snap.Facts.Unterhalt, err = s.unterhaltFacts(ctx, tx, year)
		return err
	})
	wg.Wait()
	if err != nil {
		return Snapshot{}, err
	}
	reg := snap.Facts
	followInsuranceStatus(snap.Items, reg.Insurances) // a policy's items count as the policy does
	snap.Facts = gathered
	snap.Facts.Capital = SplitWithheld(snap.Persons, snap.Facts.Capital) // Kz 280/281/282 apart
	snap.Facts.Purchases, snap.Facts.Assets, snap.Facts.Insurances = reg.Purchases, reg.Assets, reg.Insurances
	s.attachNebenkosten(ctx, sc, &snap, reg.Nebenkosten)
	snap.Facts.Unterhalt = reg.Unterhalt
	snap.Facts.Medical = MedicalFacts{Care: reg.Medical.Care} // credits and bonus: medicalFacts (Evaluate, medical view)
	snap.Facts.Trips = reg.Trips
	s.attachMoves(ctx, sc, &snap)
	s.attachArbeitszimmer(ctx, sc, &snap, reg.Arbeitszimmer)
	s.attachCommute(ctx, sc, &snap) // pass charges and moves (R010)
	for _, r := range []struct {
		name SourceName
		kind taxsys.FactKind
		n    int
	}{{SrcPurchases, taxsys.FactPurchases, len(reg.Purchases)}, {SrcInsurances, taxsys.FactInsurances, len(reg.Insurances)}} {
		st := SourceStatus{Name: r.name, Key: string(r.kind), State: SourceEmpty}
		if r.n > 0 {
			st.State, st.Count = SourceOK, r.n
		}
		snap.Facts.Status = append(snap.Facts.Status, st)
	}
	return snap, nil
}

// Overview is the year summary of Tax.dc.html.
type Overview struct {
	Snapshot
	Result    Result
	Chosen    Variant
	Deadlines []Deadline
	Sheet     Sheet
	Findings  []Finding
	Locale    Locale
}

// Overview computes the summary, the sheet progress and the open findings of a year.
func (s *Service) Overview(ctx context.Context, sc scope.Scope, year int) (Overview, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return Overview{}, err
	}
	sys, err := s.system(year)
	if err != nil {
		return Overview{}, err
	}
	rc := NewRuleContext(snap)
	ov := Overview{Snapshot: snap, Result: rc.Result, Chosen: rc.Result.Chosen(snap.Choice()),
		Deadlines: listedDeadlines(sys.Deadlines(year, deSettings(snap.Year), snap.deadlineRules()))}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if ov.Locale, err = callerLocale(ctx, tx); err != nil {
			return err
		}
		if snap.Year.ID != uuid.Nil {
			ov.Findings, err = listFindings(ctx, tx, snap.Year.ID, []FindingStatus{FindingOpen})
		}
		return err
	})
	if err != nil {
		return Overview{}, err
	}
	ov.Sheet = BuildSheet(rc, openByForm(ov.Findings))
	return ov, nil
}

func openByForm(fs []Finding) map[FormKey]int {
	out := map[FormKey]int{}
	for _, f := range fs {
		if f.Status != FindingOpen || f.Severity == SevInfo {
			continue
		}
		k := FormKey{Form: f.Form}
		if f.PersonUserID != nil {
			k.Person = *f.PersonUserID
		}
		out[k]++
	}
	return out
}

// Findings lists a year's findings (open only unless all) and the caller's locale for the texts.
func (s *Service) Findings(ctx context.Context, sc scope.Scope, year int, all bool) ([]Finding, Locale, error) {
	if _, err := s.system(year); err != nil {
		return nil, "", err
	}
	var out []Finding
	var loc Locale
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if loc, err = callerLocale(ctx, tx); err != nil {
			return err
		}
		y, err := findYear(ctx, tx, year, false)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var st []FindingStatus
		if !all {
			st = []FindingStatus{FindingOpen}
		}
		out, err = listFindings(ctx, tx, y.ID, st)
		return err
	})
	return out, loc, err
}

// SetFindingStatus dismisses or re-opens a finding.
func (s *Service) SetFindingStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, st FindingStatus) (Finding, Locale, error) {
	if st != FindingOpen && st != FindingDismissed {
		return Finding{}, "", fmt.Errorf("%w: status", ErrInvalid)
	}
	var out Finding
	var loc Locale
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		f, err := getFinding(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := setFindingStatus(ctx, tx, f.ID, st); err != nil {
			return err
		}
		f.Status = st
		out = f
		loc, err = callerLocale(ctx, tx)
		return err
	})
	return out, loc, err
}

// Items lists a year's items with evidence.
func (s *Service) Items(ctx context.Context, sc scope.Scope, year int) ([]Item, error) {
	if _, err := s.system(year); err != nil {
		return nil, err
	}
	var out []Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, year, false)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if out, err = listItems(ctx, tx, y.ID); err != nil {
			return err
		}
		return s.resolveItems(ctx, tx, out)
	})
	return out, err
}

func validateItem(c Category, person *uuid.UUID, amount decimal.Decimal, share, labour *decimal.Decimal, desc string) error {
	switch {
	case !c.Valid():
		return fmt.Errorf("%w: category", ErrInvalid)
	case c.PerPerson() && person == nil:
		return fmt.Errorf("%w: this category belongs to a person", ErrInvalid)
	case amount.IsNegative() || amount.GreaterThan(decimal.NewFromInt(1_000_000)):
		return fmt.Errorf("%w: amount", ErrInvalid)
	case share != nil && (share.IsNegative() || share.GreaterThan(decimal.NewFromInt(1))):
		return fmt.Errorf("%w: deductible share", ErrInvalid)
	case labour != nil && (labour.IsNegative() || labour.GreaterThan(amount)):
		return fmt.Errorf("%w: labour amount", ErrInvalid)
	case labour != nil && !c.Is35a():
		return fmt.Errorf("%w: labour amount only for §35a", ErrInvalid)
	}
	if l := len([]rune(strings.TrimSpace(desc))); l == 0 || l > 300 {
		return fmt.Errorf("%w: description", ErrInvalid)
	}
	return nil
}

// CreateItem adds a manual item (confirmed: a person entered it).
func (s *Service) CreateItem(ctx context.Context, sc scope.Scope, year int, in NewItem) (Item, error) {
	if _, err := s.system(year); err != nil {
		return Item{}, err
	}
	if err := validateItem(in.Category, in.PersonUserID, in.Amount, in.DeductibleShare, in.LabourAmount, in.Description); err != nil {
		return Item{}, err
	}
	if in.Visibility == "" {
		in.Visibility = scope.Household
	}
	if !in.Visibility.Valid() {
		return Item{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	share := decimal.NewFromInt(1)
	if in.DeductibleShare != nil {
		share = *in.DeductibleShare
	}
	var out Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, sc, year)
		if err != nil {
			return err
		}
		if in.PersonUserID != nil {
			if err := s.requireMember(ctx, tx, y.ID, *in.PersonUserID); err != nil {
				return err
			}
		}
		id, _, err := insertItem(ctx, tx, newItemRow{scope: sc, visibility: in.Visibility, yearID: y.ID, person: in.PersonUserID,
			category: in.Category, desc: strings.TrimSpace(in.Description), amount: in.Amount, share: share,
			labour: in.LabourAmount, paidOn: in.PaidOn, status: ItemConfirmed, origin: "manual"})
		if err != nil {
			return err
		}
		if out, err = getItem(ctx, tx, id, false); err != nil {
			return err
		}
		items := []Item{out}
		if err := s.resolveItems(ctx, tx, items); err != nil {
			return err
		}
		out = items[0]
		if err := queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), true); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, out.ID, out.Visibility, "user", nil)
	})
	return out, err
}

func (s *Service) requireMember(ctx context.Context, tx pgx.Tx, yearID, user uuid.UUID) error {
	persons, err := listPersons(ctx, tx, yearID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(persons, func(p Person) bool { return p.UserID == user }) {
		return ErrNotAMember
	}
	return nil
}

// UpdateItem confirms, rejects or edits an item. Household items are co-owned; only the owner
// may change visibility.
func (s *Service) UpdateItem(ctx context.Context, sc scope.Scope, id uuid.UUID, p ItemPatch) (Item, error) {
	if p.Status != nil && !p.Status.Valid() {
		return Item{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	if p.Visibility != nil && !p.Visibility.Valid() {
		return Item{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var out Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = s.updateItemTx(ctx, tx, sc, id, p); err != nil {
			return err
		}
		return s.queueEvaluateYearID(ctx, tx, sc, out.YearID)
	})
	return out, err
}

// queueEvaluateYearID is queueEvaluation for a year known by id (an item's).
func (s *Service) queueEvaluateYearID(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) error {
	y, err := getYearByID(ctx, tx, id)
	if err != nil {
		return err
	}
	return queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), true)
}

// updateItemTx is UpdateItem inside the caller's transaction (also the item decision action,
// tools_items.go).
func (s *Service) updateItemTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, p ItemPatch) (Item, error) {
	var out Item
	err := func() error {
		it, err := getItem(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if p.Visibility != nil && *p.Visibility != it.Visibility && it.OwnerID != sc.UserID {
			return ErrForbidden
		}
		prev := it.Status // the decision's starting point (followItemDecision)
		if p.Status != nil {
			it.Status = *p.Status
		}
		if p.Description != nil {
			it.Description = strings.TrimSpace(*p.Description)
		}
		if p.Amount != nil {
			it.Amount = *p.Amount
		}
		if p.DeductibleShare != nil {
			it.DeductibleShare = *p.DeductibleShare
		}
		if p.LabourAmount != nil {
			it.LabourAmount = p.LabourAmount
		}
		visChanged := p.Visibility != nil && *p.Visibility != it.Visibility
		if p.Visibility != nil {
			it.Visibility = *p.Visibility
		}
		amount := it.Amount
		if it.Adjustment {
			amount = amount.Abs() // a correction (a reimbursement) may be negative
		}
		if err := validateItem(it.Category, it.PersonUserID, amount, &it.DeductibleShare, it.LabourAmount, it.Description); err != nil {
			return err
		}
		if err := updateItem(ctx, tx, it); err != nil {
			return err
		}
		if visChanged {
			if err := setItemEvidenceVisibility(ctx, tx, it.ID, it.Visibility); err != nil {
				return err
			}
		}
		if p.Status != nil {
			if err := s.followItemDecision(ctx, tx, sc, it, prev); err != nil {
				return err
			}
		}
		if out, err = getItem(ctx, tx, id, false); err != nil {
			return err
		}
		items := []Item{out}
		if err := s.resolveItems(ctx, tx, items); err != nil {
			return err
		}
		out = items[0]
		return s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, out.ID, out.Visibility, "user", nil)
	}()
	return out, err
}

// Sheet builds the filling sheet of a year.
func (s *Service) Sheet(ctx context.Context, sc scope.Scope, year int) (Sheet, []Person, error) {
	ov, err := s.Overview(ctx, sc, year)
	if err != nil {
		return Sheet{}, nil, err
	}
	return ov.Sheet, ov.Persons, nil
}

// EvalResult counts what an evaluation changed.
type EvalResult struct {
	Created   int
	Updated   int
	Resolved  int
	Suggested int
}

// Evaluate runs the rules over a year in the caller's scope: it stores findings (publishing
// tax.finding_created for new ones), suggests items with evidence links, resolves the caller's
// findings that no longer apply and announces deadlines that are near. origin is "user" or "system".
func (s *Service) Evaluate(ctx context.Context, sc scope.Scope, year int, origin string) (EvalResult, error) {
	return s.evaluate(ctx, sc, year, origin, false)
}

// evaluate is Evaluate; again marks the one rerun after a run stored new confirmed items (a
// confirmed policy's first item): the findings of the first run were computed without them.
func (s *Service) evaluate(ctx context.Context, sc scope.Scope, year int, origin string, again bool) (EvalResult, error) {
	sys, err := s.system(year)
	if err != nil {
		return EvalResult{}, err
	}
	params, _ := taxsys.YearOf(sys, year)
	// The time the evaluation starts reading: a change after it leaves the findings stale (§9.88).
	started := s.clock.Now()
	var yearID uuid.UUID
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, sc, year)
		if err == nil {
			err = unsupportedJurisdiction(y)
		}
		if err == nil { // the unit the year computes now (units.go)
			_, err = ensureYearUnit(ctx, tx, sc, y)
		}
		yearID = y.ID
		return err
	}); err != nil {
		return EvalResult{}, err
	}
	// Two evaluations of the same member and year can overlap (a follow-up rerun is queued while
	// the run it follows works; the page's «evaluate» beside a job): each stamps its start before
	// reading, and the write below skips when a later one has started, so an older read never
	// commits over newer findings (§9.88).
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return markStarted(ctx, tx, sc, yearID, started) }); err != nil {
		return EvalResult{}, err
	}
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return EvalResult{}, err
	}
	snap.Facts.Medical = s.medicalFacts(ctx, sc, year, snap.Facts.Medical.Care)
	snap.Facts.RSU = s.rsuFacts(ctx, sc, year) // R133
	// Only an open year announces its prepayment dates (announceDeadlines).
	if snap.Year.Status == StatusOpen {
		snap.Facts.SharedPrepayment = s.sharedPrepayment(ctx, sc, year)
	}
	ss := sysSnapshot(snap)
	ev, err := sys.Evaluate(ctx, ss)
	if err != nil {
		return EvalResult{}, err
	}
	// The other members' shared aggregates the system needs (unit_facts.go): core:PRIV01 for each
	// one the caller cannot read. Nothing is read when the system needs none (every German year).
	unitFacts, err := s.readUnitFactsState(ctx, sc, sys, year, yearID)
	if err != nil {
		return EvalResult{}, err
	}
	// The engine's own findings on the parameters (facts_params.go) come after the system's.
	pin := paramsInput{Year: year, Params: params, Supported: sys.Years(), Total: paramsTotal(ev, ss.Year.Settings),
		Shared: ss.Shared, Today: snap.Today}
	systemDrafts := draftsFromSys(ev.Drafts)
	now := s.clock.Now()
	var res EvalResult
	superseded := false
	newConfirmed := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		newConfirmed = 0
		y, err := findYear(ctx, tx, year, true)
		if err != nil {
			return err
		}
		// Under the year lock, which every evaluation's write takes: a later start stamped before
		// this point is seen here, and one stamped after it writes after this commits.
		if superseded, err = supersededSince(ctx, tx, y.ID, started); err != nil || superseded {
			return err
		}
		// The policies' items take their policy's status (the snapshot read them so already).
		if _, err := syncInsuranceItems(ctx, tx, &y.ID, nil); err != nil {
			return err
		}
		// The version the year's last evaluation recorded, under the lock (another may have run since
		// the snapshot was read), and the findings the viewer sees.
		pin.StoredVersion = y.ParamsVersion
		if pin.Findings, err = listFindings(ctx, tx, y.ID, nil); err != nil {
			return err
		}
		drafts := append(slices.Clip(systemDrafts), paramsDrafts(pin)...)
		drafts = append(drafts, unitFacts.drafts(year)...)
		seen := []uuid.UUID{}
		var keys []string
		for _, d := range drafts {
			n, c, err := s.suggest(ctx, tx, sc, y.ID, d, &keys)
			if err != nil {
				return err
			}
			res.Suggested += n
			newConfirmed += c
			f, created, err := upsertFinding(ctx, tx, sc, y.ID, d, now)
			if err != nil {
				return err
			}
			if f.ID == uuid.Nil {
				continue
			}
			seen = append(seen, f.ID)
			if !created {
				res.Updated++
				continue
			}
			res.Created++
			if err := s.publish(ctx, tx, sc, KindFindingCreated, SubjectFinding, f.ID, f.Visibility, origin,
				fmt.Appendf(nil, `{"rule_id":%q,"severity":%q,"tax_year_id":%q}`, PublicRuleID(f.RuleID), f.Severity, y.ID)); err != nil {
				return err
			}
		}
		if res.Resolved, err = resolveStale(ctx, tx, y.ID, seen); err != nil {
			return err
		}
		if _, err := pruneSuggestions(ctx, tx, y.ID, registerOrigins, keys); err != nil {
			return err
		}
		announced, err := s.announceDeadlines(ctx, tx, sc, sys, y, ev.Wanted, now, origin, snap.deadlineRules())
		if err != nil {
			return err
		}
		if err := markEvaluated(ctx, tx, y.ID, now, announced, params); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindYearEvaluated, SubjectYear, y.ID, y.Visibility, origin, nil)
	})
	if err != nil || superseded {
		return res, err
	}
	// In a transaction of its own, after the findings are written: the write above locks the year
	// and then items, a decision locks items and then this row; one transaction for both could deadlock.
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return markFresh(ctx, tx, sc, yearID, started) })
	if err == nil && newConfirmed > 0 && !again {
		r2, err := s.evaluate(ctx, sc, year, origin, true)
		r2.Created, r2.Suggested = r2.Created+res.Created, r2.Suggested+res.Suggested
		return r2, err
	}
	return res, err
}

// FindingsFreshness is the caller's evaluation state of a year (§9.88): the year's last
// evaluation (anyone's), when the caller's own last started, and when the inputs last changed.
func (s *Service) FindingsFreshness(ctx context.Context, sc scope.Scope, year int) (Year, Freshness, error) {
	var y Year
	var f Freshness
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		y, err = findYear(ctx, tx, year, false)
		if errors.Is(err, ErrNotFound) {
			y = defaultYear(year, sc)
			return nil
		}
		if err != nil {
			return err
		}
		f, err = getFreshness(ctx, tx, y.ID)
		return err
	})
	return y, f, err
}

// suggest stores a draft's item suggestions with their evidence; it returns how many were new.
// Register drafts (Sync) update their stored item while it is still suggested (an asset's yearly
// item always); keys records the register keys drafted, for pruning. It returns how many were new
// and how many of those were stored confirmed.
func (s *Service) suggest(ctx context.Context, tx pgx.Tx, sc scope.Scope, yearID uuid.UUID, d Draft, keys *[]string) (int, int, error) {
	n, confirmed := 0, 0
	for _, it := range d.Suggest {
		vis := scope.Household
		if it.Private {
			vis = scope.Private
		}
		status := it.Status
		if status == "" {
			status = ItemSuggested
		}
		origin := "rule:" + d.RuleID
		row := Item{Visibility: vis, PersonUserID: it.Person, Category: it.Category, Description: it.Description,
			Amount: it.Amount, DeductibleShare: decimal.NewFromInt(1), LabourAmount: it.Labour, PaidOn: it.PaidOn,
			Status: status, Origin: origin, OriginKey: it.OriginKey, PurchaseLineID: it.PurchaseLineID, AssetID: it.AssetID,
			InsuranceID: it.InsuranceID,
			Kz:          it.Kz, Adjustment: it.Adjustment, DedupeKey: it.DedupeKey}
		if it.Labour != nil && it.Labour.GreaterThan(it.Amount) {
			row.LabourAmount = &row.Amount
		}
		if it.Sync {
			*keys = append(*keys, it.OriginKey)
			cur, err := itemByOrigin(ctx, tx, yearID, origin, it.OriginKey)
			switch {
			case err == nil:
				if cur.Status == ItemSuggested || (status == ItemConfirmed && cur.Status == ItemConfirmed) ||
					it.InsuranceID != nil && cur.Status != ItemRejected {
					row.ID, row.Status, row.Visibility = cur.ID, cur.Status, cur.Visibility
					if it.InsuranceID != nil {
						row.Status = status // a policy's part follows the policy (itemStatus)
					}
					// A source gone private takes the caller's still-suggested household item with
					// it (the spouse must not keep seeing it); a confirmed one is the owner's call,
					// except a policy's part, whose status is the policy's (itemStatus).
					narrow := vis == scope.Private && cur.Visibility == scope.Household &&
						(cur.Status == ItemSuggested || it.InsuranceID != nil) && cur.OwnerID == sc.UserID
					if narrow {
						row.Visibility = scope.Private
					}
					if !sameItem(cur, row) {
						if err := rewriteItem(ctx, tx, row); err != nil {
							return n, confirmed, err
						}
					}
					if narrow {
						if err := setItemEvidenceVisibility(ctx, tx, cur.ID, scope.Private); err != nil {
							return n, confirmed, err
						}
					}
				}
				continue
			case !isNotFound(err):
				return n, confirmed, err
			}
		}
		id, created, err := newRegisterItem(ctx, tx, sc, yearID, row)
		if err != nil {
			return n, confirmed, err
		}
		if !created {
			continue
		}
		n++
		if status == ItemConfirmed {
			confirmed++
		}
		for _, ev := range it.Evidence {
			role := ev.Role
			if role == "" {
				role = "evidence"
			}
			if _, _, err := insertEvidence(ctx, tx, sc, vis, id, EvidenceKey{Kind: ev.Kind, ID: ev.ID}, role); err != nil {
				return n, confirmed, err
			}
		}
	}
	return n, confirmed, nil
}

// announceDeadlines publishes tax.deadline_upcoming once per deadline the evaluation wants
// (taxsys.Wanted) when it is within its window, for the tasks module to turn into a to-do. It
// returns the updated announced list. A deadline that only a private finding calls for (R021 over
// private broker data) is announced privately and remembered on the caller's findings of its rule,
// never in the household's list. Besides the year's deadlines it announces the voluntary return of
// earlier years not filed (pendingDeadlines, deadlines_more.go). rules are the household's deadline
// rules, resolved with the snapshot before the transaction.
func (s *Service) announceDeadlines(ctx context.Context, tx pgx.Tx, sc scope.Scope, sys taxsys.System, y Year,
	wanted []taxsys.Wanted, now time.Time, origin string, rules region.DeadlineRules) ([]string, error) {
	announced := slices.Clone(y.Announced)
	if y.Status != StatusOpen {
		return announced, nil
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	pending, err := s.pendingDeadlines(ctx, tx, sys, y, wanted, today, rules)
	if err != nil {
		return nil, err
	}
	for _, d := range pending {
		if slices.Contains(announced, d.Key) || d.Due.Before(today) || d.Due.Sub(today) > d.Window {
			continue
		}
		payload := fmt.Appendf(nil, `{"deadline_kind":%q,"due":%q,"year":%d`, d.Kind, d.Due.Format("2006-01-02"), d.Year)
		for _, f := range d.Figures {
			payload = fmt.Appendf(payload, `,%q:%d`, f.Key, f.Value)
		}
		payload = append(payload, '}')
		switch {
		case d.Want:
			if err := s.publish(ctx, tx, sc, KindDeadlineUpcoming, SubjectYear, y.ID, y.Visibility, origin, payload); err != nil {
				return nil, err
			}
			announced = append(announced, d.Key)
		case d.Private:
			// Derived from data the spouse may not see: the member's own reminder, once.
			first, err := markPrivateDeadlineAnnounced(ctx, tx, y.ID, d.Rule)
			if err != nil {
				return nil, err
			}
			if first {
				if err := s.publish(ctx, tx, sc, KindDeadlineUpcoming, SubjectYear, y.ID, scope.Private, origin, payload); err != nil {
					return nil, err
				}
			}
		}
	}
	return announced, nil
}

// WithLocation sets the household's zone (the day tax_bescheid counts the Einspruch from).
func (s *Service) WithLocation(loc *time.Location) *Service {
	s.loc = loc
	return s
}

func (s *Service) location() *time.Location {
	if s.loc == nil {
		return time.UTC
	}
	return s.loc
}
