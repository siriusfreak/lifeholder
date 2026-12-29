package pension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	pensionport "github.com/siriusfreak/lifeholder/packs/de/pension/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Document is one of the caller's OWN extracted documents that may be a DRV statement.
type Document struct {
	ID        uuid.UUID
	Title     string
	Date      *time.Time // the extraction's document date
	CreatedAt time.Time
	Text      string
}

// DocumentSource lists the caller's own candidate statements (server adapts documents).
type DocumentSource interface {
	PensionDocuments(ctx context.Context, s scope.Scope) ([]Document, error)
}

// RegisterProduct is a pension policy of the tax insurance register (bAV Direktversicherung /
// Pensionskasse, Riester, Rürup) whose policyholder is the caller.
type RegisterProduct struct {
	Ref      string // the register's id
	Kind     string // ProductBAV | ProductRiester | ProductRuerup
	Name     string
	Provider string
	// Yearly is the latest year's paid or certified amount (nil: unknown).
	Yearly *decimal.Decimal
}

// RegisterSource lists the caller's register policies (server adapts tax).
type RegisterSource interface {
	PensionPolicies(ctx context.Context, s scope.Scope) ([]RegisterProduct, error)
}

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Event kinds and subjects.
const (
	KindUpdated   = "pension.updated"
	SubjectPerson = "pension_person"
)

// KindSpecs declares the module's events (all private).
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectPerson,
		Description: "the person's pension data changed (private; subject is the person)"}}
}

// Errors.
var (
	ErrNotFound = errors.New("pension: not found")
	ErrInvalid  = errors.New("pension: invalid input")
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	docs      DocumentSource
	register  RegisterSource
	kv        payport.KVContributions
	wages     payport.Wages
	salary    payport.Salary
	tasks     Tasks
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectPerson, SubjectID: sc.UserID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Payload: json.RawMessage(nil), Origin: origin})
}

// changed publishes pension.updated and queues the person's run.
func (s *Service) changed(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	if err := s.publish(ctx, tx, sc, "user"); err != nil {
		return err
	}
	return queueCheck(ctx, s.jobs, tx, sc, nil)
}

// RequestCheck queues the person's run («check now»).
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}

// ---- Profile ----

// SaveProfile validates and stores the person's settings.
func (s *Service) SaveProfile(ctx context.Context, sc scope.Scope, p Profile) (Profile, error) {
	p.BirthDate, p.RetirementOn = civilPtr(p.BirthDate), civilPtr(p.RetirementOn)
	if p.ForeignCountries == nil {
		p.ForeignCountries = []string{}
	}
	seen := map[string]bool{}
	countries := []string{}
	for _, c := range p.ForeignCountries {
		c = strings.ToUpper(strings.TrimSpace(c))
		if !isoCode.MatchString(c) || c == "DE" {
			return Profile{}, fmt.Errorf("%w: country", ErrInvalid)
		}
		if !seen[c] {
			seen[c] = true
			countries = append(countries, c)
		}
	}
	p.ForeignCountries = countries
	today := s.today()
	switch {
	case p.TargetMode != "share" && p.TargetMode != "amount",
		!slices.Contains([]string{FutureAuto, FutureStatement, FuturePayroll, FutureManual, FutureNone}, p.FutureMode),
		!p.TargetShare.IsPositive() || p.TargetShare.GreaterThan(d("1.5")),
		p.TargetAmount != nil && (!p.TargetAmount.IsPositive() || p.TargetAmount.GreaterThan(d("100000"))),
		p.FutureEP != nil && (p.FutureEP.IsNegative() || p.FutureEP.GreaterThan(d("3"))),
		p.BirthDate != nil && (p.BirthDate.Before(day(1930, 1, 1)) || p.BirthDate.After(day(2015, 12, 31))),
		p.RetirementOn != nil && (p.RetirementOn.Before(day(1990, 1, 1)) || p.RetirementOn.After(today.AddDate(60, 0, 0))),
		len(countries) > 20:
		return Profile{}, fmt.Errorf("%w: profile", ErrInvalid)
	}
	p.TargetShare = p.TargetShare.Round(3)
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := saveProfile(ctx, tx, sc, p); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	p.Saved = true
	return p, err
}

// ---- Statements ----

// StatementValues are the figures a person enters or corrects (nil keeps / clears per use case).
type StatementValues struct {
	Kind          string
	IssuedOn      time.Time
	Entitlement   *decimal.Decimal
	Projected     *decimal.Decimal
	Disability    *decimal.Decimal
	Entgeltpunkte *decimal.Decimal
	RetirementOn  *time.Time
}

func (v StatementValues) validate(today time.Time) error {
	limit := d("10000")
	for _, a := range []*decimal.Decimal{v.Entitlement, v.Projected, v.Disability} {
		if a != nil && (a.IsNegative() || a.GreaterThan(limit)) {
			return fmt.Errorf("%w: amount", ErrInvalid)
		}
	}
	if v.Kind != KindInfo && v.Kind != KindAuskunft && v.Kind != KindVerlauf || v.IssuedOn.Before(day(1990, 1, 1)) ||
		v.IssuedOn.After(today.AddDate(0, 1, 0)) ||
		v.Entgeltpunkte != nil && (v.Entgeltpunkte.IsNegative() || v.Entgeltpunkte.GreaterThan(d("200"))) {
		return fmt.Errorf("%w: statement", ErrInvalid)
	}
	return nil
}

// AddStatement records a statement by hand.
func (s *Service) AddStatement(ctx context.Context, sc scope.Scope, v StatementValues) (Statement, error) {
	v.IssuedOn, v.RetirementOn = civil(v.IssuedOn), civilPtr(v.RetirementOn)
	if err := v.validate(s.today()); err != nil {
		return Statement{}, err
	}
	var out Statement
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = insertStatement(ctx, tx, sc, Statement{Kind: v.Kind, IssuedOn: v.IssuedOn, Entitlement: v.Entitlement,
			Projected: v.Projected, Disability: v.Disability, Entgeltpunkte: v.Entgeltpunkte, RetirementOn: v.RetirementOn,
			Status: StatusManual, Edited: true}); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// StatementPatch changes a statement; Set* say which nullable figures the patch carries (nil then
// clears it).
type StatementPatch struct {
	IssuedOn                                               *time.Time
	RetirementOn                                           *time.Time
	Entitlement, Projected, Disability, Entgeltpunkte      *decimal.Decimal
	SetEntitlement, SetProjected, SetDisability, SetPoints bool
	Dismissed                                              *bool
}

// UpdateStatement corrects a statement (kept on re-parse) or dismisses / restores it.
func (s *Service) UpdateStatement(ctx context.Context, sc scope.Scope, id uuid.UUID, p StatementPatch) (Statement, error) {
	var out Statement
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := getStatement(ctx, tx, id)
		if err != nil {
			return err
		}
		values := false
		if p.IssuedOn != nil {
			st.IssuedOn, values = civil(*p.IssuedOn), true
		}
		if p.RetirementOn != nil {
			st.RetirementOn, values = civilPtr(p.RetirementOn), true
		}
		set := func(on bool, dst **decimal.Decimal, v *decimal.Decimal) {
			if on {
				*dst, values = v, true
			}
		}
		set(p.SetEntitlement, &st.Entitlement, p.Entitlement)
		set(p.SetProjected, &st.Projected, p.Projected)
		set(p.SetDisability, &st.Disability, p.Disability)
		set(p.SetPoints, &st.Entgeltpunkte, p.Entgeltpunkte)
		if err := (StatementValues{Kind: st.Kind, IssuedOn: st.IssuedOn, Entitlement: st.Entitlement, Projected: st.Projected,
			Disability: st.Disability, Entgeltpunkte: st.Entgeltpunkte}).validate(s.today()); err != nil {
			return err
		}
		if values {
			st.Edited = true
			if st.Status == StatusReview {
				st.Status = StatusParsed
			}
		}
		if p.Dismissed != nil {
			if st.DocumentID == nil {
				return fmt.Errorf("%w: a manual statement is deleted, not dismissed", ErrInvalid)
			}
			switch {
			case *p.Dismissed:
				st.Status = StatusDismissed
			case st.Status == StatusDismissed:
				st.Status = StatusParsed
			}
		}
		if err := updateStatement(ctx, tx, st); err != nil {
			return err
		}
		out = st
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// DeleteStatement removes a manual statement; one read from a document is dismissed.
func (s *Service) DeleteStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := getStatement(ctx, tx, id)
		if err != nil {
			return err
		}
		if st.DocumentID != nil {
			st.Status = StatusDismissed
			err = updateStatement(ctx, tx, st)
		} else {
			err = deleteStatement(ctx, tx, id)
		}
		if err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
}

// ---- Products ----

// ProductValues are a person's product figures.
type ProductValues struct {
	Kind                string
	Name, Provider      string
	MonthlyContribution *decimal.Decimal
	ExpectedMonthly     *decimal.Decimal
	Capital             *decimal.Decimal
	AsOf                *time.Time
}

func validProduct(p Product) error {
	limit := d("1000000")
	for _, a := range []*decimal.Decimal{p.MonthlyContribution, p.ExpectedMonthly, p.Capital} {
		if a != nil && (a.IsNegative() || a.GreaterThan(limit)) {
			return fmt.Errorf("%w: amount", ErrInvalid)
		}
	}
	if !validProductKind(p.Kind) || utf8.RuneCountInString(p.Name) > 120 || utf8.RuneCountInString(p.Provider) > 120 ||
		strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("%w: product", ErrInvalid)
	}
	return nil
}

// AddProduct records a product by hand.
func (s *Service) AddProduct(ctx context.Context, sc scope.Scope, v ProductValues) (Product, error) {
	p := Product{Kind: v.Kind, Name: strings.TrimSpace(v.Name), Provider: strings.TrimSpace(v.Provider), Source: SourceManual,
		MonthlyContribution: v.MonthlyContribution, ExpectedMonthly: v.ExpectedMonthly, Capital: v.Capital,
		AsOf: civilPtr(v.AsOf), Status: "active"}
	if err := validProduct(p); err != nil {
		return Product{}, err
	}
	var out Product
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = insertProduct(ctx, tx, sc, p); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// ProductPatch changes a product; Set* say which nullable figures it carries.
type ProductPatch struct {
	Kind, Name, Provider                      *string
	MonthlyContribution, ExpectedMonthly, Cap *decimal.Decimal
	SetContribution, SetExpected, SetCapital  bool
	AsOf                                      *time.Time
	Dismissed                                 *bool
}

// UpdateProduct edits a product.
func (s *Service) UpdateProduct(ctx context.Context, sc scope.Scope, id uuid.UUID, pt ProductPatch) (Product, error) {
	var out Product
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getProduct(ctx, tx, id)
		if err != nil {
			return err
		}
		if pt.Kind != nil {
			p.Kind = *pt.Kind
		}
		if pt.Name != nil {
			p.Name = strings.TrimSpace(*pt.Name)
		}
		if pt.Provider != nil {
			p.Provider = strings.TrimSpace(*pt.Provider)
		}
		if pt.SetContribution {
			p.MonthlyContribution = pt.MonthlyContribution
		}
		if pt.SetExpected {
			p.ExpectedMonthly = pt.ExpectedMonthly
		}
		if pt.SetCapital {
			p.Capital = pt.Cap
		}
		if pt.AsOf != nil {
			p.AsOf = civilPtr(pt.AsOf)
		}
		if pt.Dismissed != nil {
			p.Status = "active"
			if *pt.Dismissed {
				p.Status = StatusDismissed
			}
		}
		if err := validProduct(p); err != nil {
			return err
		}
		if err := updateProduct(ctx, tx, p); err != nil {
			return err
		}
		out = p
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// DeleteProduct removes a manual product; a detected one is dismissed (it would come back).
func (s *Service) DeleteProduct(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getProduct(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.Source == SourceManual {
			err = deleteProduct(ctx, tx, id)
		} else {
			p.Status = StatusDismissed
			err = updateProduct(ctx, tx, p)
		}
		if err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
}

// PensionContributionMonths implements pension/port.Contributions.
func (s *Service) PensionContributionMonths(ctx context.Context, sc scope.Scope) (pensionport.ContributionMonths, error) {
	f, err := s.loadFacts(ctx, sc)
	if err != nil {
		return pensionport.ContributionMonths{}, err
	}
	g := CheckGaps(f.gapIn)
	return pensionport.ContributionMonths{Contribution: g.ContributionMonths, Waiting: g.WaitingMonths, HasVerlauf: g.HasVerlauf}, nil
}

var _ pensionport.Contributions = (*Service)(nil)
