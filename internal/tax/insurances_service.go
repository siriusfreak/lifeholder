package tax

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Use cases of the insurance register (spec §8): the year's overview, manual policies and edits.

// ErrDetectedInsurance: a detected policy cannot be deleted (dismiss it instead).
var ErrDetectedInsurance = errors.New("tax: a detected insurance is dismissed, not deleted")

// InsuranceRow is one policy of the overview.
type InsuranceRow struct {
	InsuranceView
	Candidates []string
	Pool       string
	Kz         string
	FormLine   string
	Explain    string
	Deductible decimal.Decimal
	Effect     *decimal.Decimal
	Estimate   *decimal.Decimal
	Missing    []string
	Evidence   []EvidenceLink
	ItemID     *uuid.UUID
	ItemStatus ItemStatus
}

// VorsorgePerson is one person's Höchstbetrag inputs.
type VorsorgePerson struct {
	UserID                        uuid.UUID
	Basis, Other, Cap, Deductible decimal.Decimal
}

// InsuranceOverview is the Insurances view of a year.
type InsuranceOverview struct {
	Year       int
	Rows       []InsuranceRow
	Assessment Assessment
	Vorsorge   VorsorgeBreakdown
	PerPerson  []VorsorgePerson
}

// InsurancesOverview builds the register view of a year in the caller's scope.
func (s *Service) InsurancesOverview(ctx context.Context, sc scope.Scope, year int) (InsuranceOverview, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return InsuranceOverview{}, err
	}
	rc := NewRuleContext(snap)
	chosen := rc.Result.Chosen(snap.Choice())
	ov := InsuranceOverview{Year: year, Assessment: chosen.Kind, Vorsorge: chosen.Vorsorge}
	for _, p := range rc.Result.Persons {
		ov.PerPerson = append(ov.PerPerson, VorsorgePerson{UserID: p.UserID, Basis: p.VorsBasis, Other: p.VorsOther,
			Cap: p.VorsCap, Deductible: p.SonstigeVors})
	}
	calcs := rc.insuranceCalcs()
	spouseB := map[uuid.UUID]bool{}
	for i, p := range snap.Persons {
		spouseB[p.UserID] = i > 0
	}
	for _, v := range snap.Facts.Insurances {
		calc := calcs[v.ID]
		_, cands := detectInsuranceType(v.Insurer, v.Name)
		row := InsuranceRow{InsuranceView: v, Candidates: cands, Pool: calc.Pool, Kz: calc.Kz, Explain: calc.Explain,
			Deductible: calc.Deductible(), Estimate: calc.Estimate, Missing: calc.Missing}
		if row.Candidates == nil {
			row.Candidates = []string{}
		}
		if len(calc.Missing) == 0 && calc.Def.PerPerson && v.PolicyholderUserID == nil && len(snap.Persons) > 1 {
			row.Missing = []string{"policyholder"}
		}
		row.FormLine = formLine(calc.Kz, calc.Def.PerPerson, calc.Person != nil && spouseB[*calc.Person])
		if v.Status != InsuranceDismissed && len(calc.Parts) > 0 && calc.Pool != PoolNone && calc.Pool != PoolPayroll &&
			calc.Pool != PoolUnknown && calc.Pool != PoolRiester {
			e, _ := rc.insuranceEffect(v.ID, calc)
			row.Effect = &e
		}
		for _, it := range snap.Items {
			if it.InsuranceID != nil && *it.InsuranceID == v.ID && it.Status != ItemRejected {
				row.ItemID, row.ItemStatus = &it.ID, it.Status
				break
			}
		}
		for _, ev := range insuranceEvidence(v) {
			owner := v.OwnerID
			for _, b := range v.Bookings {
				if b.SubjectKind == ev.Kind && b.SubjectID == ev.ID {
					owner = b.OwnerID
				}
			}
			row.Evidence = append(row.Evidence, EvidenceLink{OwnerID: owner, Kind: ev.Kind, ToID: ev.ID, Role: ev.Role})
		}
		ov.Rows = append(ov.Rows, row)
	}
	slices.SortStableFunc(ov.Rows, func(a, b InsuranceRow) int { return poolRank(a.Pool) - poolRank(b.Pool) })
	if s.refs != nil && len(ov.Rows) > 0 {
		err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var links []*EvidenceLink
			for i := range ov.Rows {
				for j := range ov.Rows[i].Evidence {
					links = append(links, &ov.Rows[i].Evidence[j])
				}
			}
			return s.resolveEvidence(ctx, tx, links)
		})
	}
	return ov, err
}

func poolRank(p string) int {
	return slices.Index([]string{PoolUnknown, PoolBasis, PoolSonstige, PoolAltersvorsorge, PoolWK, PoolRiester,
		PoolPayroll, PoolNone}, p)
}

// insuranceRow returns one policy of the year's overview.
func (s *Service) insuranceRow(ctx context.Context, sc scope.Scope, year int, id uuid.UUID) (InsuranceRow, error) {
	ov, err := s.InsurancesOverview(ctx, sc, year)
	if err != nil {
		return InsuranceRow{}, err
	}
	for _, r := range ov.Rows {
		if r.ID == id {
			return r, nil
		}
	}
	return InsuranceRow{}, ErrNotFound
}

// InsuranceSplits are a policy's shares (nil = leave / not known).
type InsuranceSplits struct {
	KfzHaftpflicht, RechtsschutzWork, UnfallWork, PKVBasis *decimal.Decimal
}

func (sp InsuranceSplits) validate() error {
	for _, v := range []*decimal.Decimal{sp.KfzHaftpflicht, sp.RechtsschutzWork, sp.UnfallWork, sp.PKVBasis} {
		if v != nil && (v.IsNegative() || v.GreaterThan(decimal.NewFromInt(1))) {
			return fmt.Errorf("%w: a share is between 0 and 1", ErrInvalid)
		}
	}
	return nil
}

func (sp InsuranceSplits) apply(in *Insurance) {
	set := func(dst **decimal.Decimal, v *decimal.Decimal) {
		if v != nil {
			r := v.Round(4)
			*dst = &r
		}
	}
	set(&in.KfzHaftpflichtShare, sp.KfzHaftpflicht)
	set(&in.RechtsschutzWorkShare, sp.RechtsschutzWork)
	set(&in.UnfallWorkShare, sp.UnfallWork)
	set(&in.PKVBasisShare, sp.PKVBasis)
}

// NewInsurance is a policy added by hand.
type NewInsurance struct {
	Name, Insurer, Type string
	Policyholder        *uuid.UUID
	ContractStart       *time.Time
	Splits              InsuranceSplits
	Year                int
	ManualEUR           *decimal.Decimal
	Visibility          scope.Visibility
}

// InsurancePatch edits a policy; nil fields stay.
type InsurancePatch struct {
	Name, Insurer, Type *string
	Policyholder        *uuid.UUID
	ContractStart       *time.Time
	Splits              InsuranceSplits
	Status              *InsuranceStatus
	Visibility          *scope.Visibility
}

func (s *Service) requireHouseholdMember(ctx context.Context, tx pgx.Tx, user *uuid.UUID) error {
	if user == nil {
		return nil
	}
	ms, err := listMembers(ctx, tx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(ms, func(m member) bool { return m.ID == *user }) {
		return ErrNotAMember
	}
	return nil
}

func validName(s string) bool {
	n := len([]rune(strings.TrimSpace(s)))
	return n >= 1 && n <= 120
}

// CreateInsurance adds a policy by hand (confirmed, typed by the person) and returns it as seen in
// the given year (default: this year).
func (s *Service) CreateInsurance(ctx context.Context, sc scope.Scope, n NewInsurance) (InsuranceRow, error) {
	if n.Year == 0 {
		n.Year = s.clock.Now().Year()
	}
	if _, err := s.system(n.Year); err != nil {
		return InsuranceRow{}, err
	}
	if !validName(n.Name) || !validName(n.Insurer) || !ValidInsuranceType(n.Type) {
		return InsuranceRow{}, fmt.Errorf("%w: name, insurer and type", ErrInvalid)
	}
	if err := n.Splits.validate(); err != nil {
		return InsuranceRow{}, err
	}
	if n.ManualEUR != nil && n.ManualEUR.IsNegative() {
		return InsuranceRow{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	if n.Visibility == "" {
		n.Visibility = scope.Household
	}
	if n.Visibility != scope.Household && n.Visibility != scope.Private {
		return InsuranceRow{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var id uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.requireHouseholdMember(ctx, tx, n.Policyholder); err != nil {
			return err
		}
		holder := n.Policyholder
		if holder == nil {
			holder = &sc.UserID
		}
		in := Insurance{Visibility: n.Visibility, Insurer: strings.TrimSpace(n.Insurer),
			InsurerNorm: insurerNorm(n.Insurer), Name: strings.TrimSpace(n.Name), Type: n.Type, TypeSource: "user",
			PolicyholderUserID: holder, ContractStart: n.ContractStart, Status: InsuranceConfirmed, Origin: "manual"}
		n.Splits.apply(&in)
		var err error
		if id, err = s.insurance.Insert(ctx, tx, sc, in); err != nil {
			return err
		}
		if n.ManualEUR != nil {
			if _, err := s.insurance.UpsertYear(ctx, tx, sc, InsuranceYear{InsuranceID: id, Year: n.Year,
				Visibility: n.Visibility, ManualEUR: n.ManualEUR}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return InsuranceRow{}, err
	}
	return s.afterInsuranceChange(ctx, sc, n.Year, id)
}

// afterInsuranceChange re-evaluates the year (the items follow the register) and returns the row.
func (s *Service) afterInsuranceChange(ctx context.Context, sc scope.Scope, year int, id uuid.UUID) (InsuranceRow, error) {
	if _, err := s.Evaluate(ctx, sc, year, "user"); err != nil {
		return InsuranceRow{}, err
	}
	return s.insuranceRow(ctx, sc, year, id)
}

// UpdateInsurance edits a visible policy (either spouse for a household one); visibility is the
// owner's alone.
func (s *Service) UpdateInsurance(ctx context.Context, sc scope.Scope, id uuid.UUID, year int, p InsurancePatch) (InsuranceRow, error) {
	if _, err := s.system(year); err != nil {
		return InsuranceRow{}, err
	}
	if p.Name != nil && !validName(*p.Name) || p.Insurer != nil && !validName(*p.Insurer) ||
		p.Type != nil && !ValidInsuranceType(*p.Type) {
		return InsuranceRow{}, fmt.Errorf("%w: name, insurer or type", ErrInvalid)
	}
	if p.Status != nil && !slices.Contains([]InsuranceStatus{InsuranceDetected, InsuranceConfirmed, InsuranceDismissed,
		InsuranceEnded}, *p.Status) {
		return InsuranceRow{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	if p.Visibility != nil && *p.Visibility != scope.Household && *p.Visibility != scope.Private {
		return InsuranceRow{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if err := p.Splits.validate(); err != nil {
		return InsuranceRow{}, err
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		in, err := s.insurance.Get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := s.requireHouseholdMember(ctx, tx, p.Policyholder); err != nil {
			return err
		}
		if p.Visibility != nil && *p.Visibility != in.Visibility {
			if in.OwnerID != sc.UserID {
				return ErrForbidden
			}
			if err := s.insurance.SetVisibility(ctx, tx, id, *p.Visibility); err != nil {
				return err
			}
			if err := followInsuranceVisibility(ctx, tx, id, *p.Visibility); err != nil {
				return err
			}
		}
		if p.Name != nil {
			in.Name = strings.TrimSpace(*p.Name)
		}
		if p.Insurer != nil {
			in.Insurer = strings.TrimSpace(*p.Insurer)
		}
		if p.Type != nil && *p.Type != in.Type {
			in.Type, in.TypeSource = *p.Type, "user"
		}
		if p.Policyholder != nil {
			in.PolicyholderUserID = p.Policyholder
		}
		if p.ContractStart != nil {
			in.ContractStart = p.ContractStart
		}
		if p.Status != nil {
			in.Status = *p.Status
		} else if p.Type != nil {
			in.Status = typedStatus(in.Status)
		}
		p.Splits.apply(&in)
		if err := s.insurance.Update(ctx, tx, in); err != nil {
			return err
		}
		_, err = syncInsuranceItems(ctx, tx, nil, &id)
		return err
	})
	if err != nil {
		return InsuranceRow{}, err
	}
	return s.afterInsuranceChange(ctx, sc, year, id)
}

// typedStatus is a policy's status once the person set its type: typing a detected policy reviews
// it (confirmed, its items count); any other status stays.
func typedStatus(st InsuranceStatus) InsuranceStatus {
	if st == InsuranceDetected {
		return InsuranceConfirmed
	}
	return st
}

// followInsuranceDecision follows a decision on a policy's item (the Items view, the item action)
// onto the policy, whose status the items take (itemStatus): confirming a part confirms a detected
// policy, taking a confirmed part back to a suggestion un-confirms it; a rejected part leaves the
// policy as it is, and restoring one (prev rejected, now suggested) only puts that part back under
// the policy, which keeps its status. The policy's other parts follow in the same transaction. A
// policy the caller does not see is left alone.
func (s *Service) followInsuranceDecision(ctx context.Context, tx pgx.Tx, it Item, prev ItemStatus) error {
	if it.InsuranceID == nil || it.Origin != "rule:R036" || it.Status == ItemRejected {
		return nil
	}
	in, err := s.insurance.Get(ctx, tx, *it.InsuranceID, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case it.Status == ItemConfirmed && insuranceItemStatus(in.Status) != ItemConfirmed:
		in.Status = InsuranceConfirmed
	case it.Status == ItemSuggested && prev == ItemConfirmed && insuranceItemStatus(in.Status) == ItemConfirmed:
		in.Status = InsuranceDetected
	case prev == ItemRejected: // a restored part takes the policy's status again
		_, err = syncInsuranceItems(ctx, tx, nil, &in.ID)
		return err
	default:
		return nil
	}
	if err := s.insurance.Update(ctx, tx, in); err != nil {
		return err
	}
	_, err = syncInsuranceItems(ctx, tx, nil, &in.ID)
	return err
}

// InsuranceYearInput is what a person types for a year (nil clears).
type InsuranceYearInput struct {
	ManualEUR, CertifiedEUR, CertifiedBasisEUR *decimal.Decimal
	CertifiedDocumentID                        *uuid.UUID
}

// SetInsuranceYear stores the amounts typed by hand for a year of a visible policy.
func (s *Service) SetInsuranceYear(ctx context.Context, sc scope.Scope, id uuid.UUID, year int, in InsuranceYearInput) (InsuranceRow, error) {
	if _, err := s.system(year); err != nil {
		return InsuranceRow{}, err
	}
	for _, v := range []*decimal.Decimal{in.ManualEUR, in.CertifiedEUR, in.CertifiedBasisEUR} {
		if v != nil && v.IsNegative() {
			return InsuranceRow{}, fmt.Errorf("%w: amounts are not negative", ErrInvalid)
		}
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ins, err := s.insurance.Get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if in.CertifiedDocumentID != nil {
			ok, err := s.insurance.DocumentVisible(ctx, tx, *in.CertifiedDocumentID)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("%w: document", ErrNotFound)
			}
		}
		y, err := s.insurance.FindYear(ctx, tx, id, year)
		if errors.Is(err, ErrNotFound) {
			y, err = s.insurance.UpsertYear(ctx, tx, sc, InsuranceYear{InsuranceID: id, Year: year, Visibility: ins.Visibility})
		}
		if err != nil {
			return err
		}
		if _, err := s.insurance.SetYearManual(ctx, tx, y.ID, roundPtr(in.ManualEUR)); err != nil {
			return err
		}
		_, err = s.insurance.SetYearCertificate(ctx, tx, y.ID, roundPtr(in.CertifiedEUR), roundPtr(in.CertifiedBasisEUR),
			in.CertifiedDocumentID)
		return err
	})
	if err != nil {
		return InsuranceRow{}, err
	}
	return s.afterInsuranceChange(ctx, sc, year, id)
}

func roundPtr(d *decimal.Decimal) *decimal.Decimal {
	if d == nil {
		return nil
	}
	r := d.Round(2)
	return &r
}

// DeleteInsurance removes a policy the caller added by hand; detected ones are dismissed instead.
func (s *Service) DeleteInsurance(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		in, err := s.insurance.Get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if in.Origin != "manual" {
			return ErrDetectedInsurance
		}
		if in.OwnerID != sc.UserID {
			return ErrForbidden
		}
		// Its items count as the policy does (itemStatus): they go with it. The spouse's household
		// ones become suggestions, which her next evaluation prunes.
		if err := dropInsuranceItems(ctx, tx, id); err != nil {
			return err
		}
		return s.insurance.Delete(ctx, tx, id)
	})
}
