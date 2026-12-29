package inventory

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Suggestion is a value read from a policy's or a contract's document.
type Suggestion struct {
	Field      string // insured_sum | living_area_m2
	Value      decimal.Decimal
	DocumentID uuid.UUID
	Source     string
}

// PolicyView is a Hausrat policy as the page lists it.
type PolicyView struct {
	Policy
	Linked bool
}

// HausratView is the household check as the caller sees it.
type HausratView struct {
	Settings    HausratSettings
	Totals      Totals
	Assessment  Assessment
	Policies    []PolicyView
	Suggestions []Suggestion
}

// totals reads the sums the check compares, in the caller's scope.
func totals(ctx context.Context, tx pgx.Tx) (Totals, error) {
	var t Totals
	var err error
	if t.ItemsCount, t.HouseholdTotal, t.HouseholdValuables, err = householdTotals(ctx, tx); err != nil {
		return t, err
	}
	if t.SharedPrivateMembers, t.SharedPrivateTotal, t.SharedPrivateValuables, t.OwnSharePrivate, err = sharedPrivate(ctx, tx); err != nil {
		return t, err
	}
	t.OwnPrivateCount, t.OwnPrivateTotal, _, err = ownPrivateTotals(ctx, tx)
	return t, err
}

// Hausrat returns the household's check with the policies and the suggestions read from documents.
func (s *Service) Hausrat(ctx context.Context, sc scope.Scope) (HausratView, error) {
	var v HausratView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if v.Settings, err = getHausrat(ctx, tx, false); err != nil {
			return err
		}
		v.Totals, err = totals(ctx, tx)
		return err
	})
	if err != nil {
		return v, err
	}
	v.Assessment = s.check(ctx, sc).Assess(v.Settings, v.Totals)
	v.Policies, v.Suggestions = s.policies(ctx, sc, v.Settings)
	return v, nil
}

// maxSuggestionDocs bounds the documents read per page view.
const maxSuggestionDocs = 6

// policies lists the Hausrat policies and reads the sum and the area from their documents and from
// the rent contracts' (the caller's own extracted documents only). A source that fails is logged
// and left out: the check works without it.
func (s *Service) policies(ctx context.Context, sc scope.Scope, set HausratSettings) ([]PolicyView, []Suggestion) {
	views := []PolicyView{}
	sugg := []Suggestion{}
	if s.src.Policies == nil {
		return views, sugg
	}
	ps, err := s.src.Policies.HausratPolicies(ctx, sc)
	if err != nil {
		s.logger.WarnContext(ctx, "inventory: hausrat policies", "err", err)
	}
	contracts := map[uuid.UUID]bool{}
	for _, p := range ps {
		if p.Kind == "contract" {
			contracts[p.ID] = true
		}
	}
	type docRef struct {
		id     uuid.UUID
		source string
		sum    bool
	}
	var docs []docRef
	for _, p := range ps {
		if p.Kind == "insurance" && p.SubscriptionID != nil && contracts[*p.SubscriptionID] {
			continue // the same policy as its contract
		}
		linked := (set.ContractID != nil && *set.ContractID == p.ID) || (set.InsuranceID != nil && *set.InsuranceID == p.ID)
		views = append(views, PolicyView{Policy: p, Linked: linked})
		for _, d := range p.DocumentIDs {
			docs = append(docs, docRef{id: d, source: p.Name, sum: true})
		}
	}
	if rents, err := s.src.Policies.RentContracts(ctx, sc); err != nil {
		s.logger.WarnContext(ctx, "inventory: rent contracts", "err", err)
	} else {
		for _, r := range rents {
			for _, d := range r.DocumentIDs {
				docs = append(docs, docRef{id: d, source: r.Name})
			}
		}
	}
	law, ok := s.contentsLaw(ctx, sc)
	if s.src.Texts == nil || !ok {
		return views, sugg
	}
	seen := map[string]bool{}
	add := func(field string, v *decimal.Decimal, d docRef, cur *decimal.Decimal) {
		if v == nil || (cur != nil && cur.Equal(*v)) {
			return
		}
		k := field + ":" + v.String()
		if seen[k] {
			return
		}
		seen[k] = true
		sugg = append(sugg, Suggestion{Field: field, Value: *v, DocumentID: d.id, Source: d.source})
	}
	read := map[uuid.UUID]bool{}
	for _, d := range docs {
		if read[d.id] || len(read) >= maxSuggestionDocs {
			continue
		}
		read[d.id] = true
		text, err := s.src.Texts.DocumentText(ctx, sc, d.id)
		if err != nil || text == "" {
			continue // the spouse's document, or not extracted yet
		}
		if d.sum {
			add("insured_sum", law.ReadInsuredSum(text), d, set.InsuredSum)
		}
		add("living_area_m2", law.ReadLivingArea(text), d, set.LivingArea)
	}
	return views, sugg
}

// HausratInput is the household's policy data as a member saves it.
type HausratInput struct {
	InsuredSum      *decimal.Decimal
	SumDocumentID   *uuid.UUID
	LivingArea      *decimal.Decimal
	AreaDocumentID  *uuid.UUID
	PerM2           *decimal.Decimal
	Verzicht        bool
	ValuablesCapPct *decimal.Decimal
	ContractID      *uuid.UUID
	InsuranceID     *uuid.UUID
}

func inRange(field string, v *decimal.Decimal, lo, hi int64) error {
	if v != nil && (v.LessThan(decimal.NewFromInt(lo)) || v.GreaterThan(decimal.NewFromInt(hi))) {
		return fmt.Errorf("%w: %s out of range", ErrInvalid, field)
	}
	return nil
}

func (in HausratInput) settings() (HausratSettings, error) {
	s := defaultSettings()
	if err := inRange("insured_sum", in.InsuredSum, 1, 10_000_000); err != nil {
		return s, err
	}
	if err := inRange("living_area_m2", in.LivingArea, 5, 2000); err != nil {
		return s, err
	}
	if err := inRange("per_m2", in.PerM2, 100, 5000); err != nil {
		return s, err
	}
	if err := inRange("valuables_cap_pct", in.ValuablesCapPct, 1, 100); err != nil {
		return s, err
	}
	if in.InsuredSum != nil {
		s.InsuredSum = ptr(in.InsuredSum.Round(2))
		s.SumDocumentID = in.SumDocumentID
	}
	if in.LivingArea != nil {
		s.LivingArea = ptr(in.LivingArea.Round(1))
		s.AreaDocumentID = in.AreaDocumentID
	}
	if in.PerM2 != nil {
		s.PerM2 = in.PerM2.Round(2)
	}
	if in.ValuablesCapPct != nil {
		s.ValuablesCapPct = in.ValuablesCapPct.Round(2)
	}
	s.Verzicht, s.ContractID, s.InsuranceID = in.Verzicht, in.ContractID, in.InsuranceID
	return s, nil
}

// SaveHausrat saves the household's policy data (either member) and re-runs the check.
func (s *Service) SaveHausrat(ctx context.Context, sc scope.Scope, in HausratInput) (HausratView, error) {
	set, err := in.settings()
	if err != nil {
		return HausratView{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, d := range []*uuid.UUID{set.SumDocumentID, set.AreaDocumentID} {
			if d == nil {
				continue
			}
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM documents WHERE id = $1`, *d).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("%w: document", ErrInvalid)
			}
		}
		if err := upsertHausrat(ctx, tx, sc, set); err != nil {
			return err
		}
		stored, err := getHausrat(ctx, tx, false)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindHausratChanged, SubjectHausrat, stored.ID, scope.Household)
	})
	if err != nil {
		return HausratView{}, err
	}
	if err := s.afterHausrat(ctx, sc); err != nil {
		return HausratView{}, err
	}
	return s.Hausrat(ctx, sc)
}

// SetPrivateShare opts the caller's private items into the household check as amounts (or out).
func (s *Service) SetPrivateShare(ctx context.Context, sc scope.Scope, share bool) (HausratView, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := setOwnShare(ctx, tx, sc, share); err != nil {
			return err
		}
		set, err := getHausrat(ctx, tx, false)
		if err != nil {
			return err
		}
		id := set.ID
		if !set.Configured {
			id = sc.HouseholdID
		}
		return s.publish(ctx, tx, sc, KindHausratChanged, SubjectHausrat, id, scope.Household)
	})
	if err != nil {
		return HausratView{}, err
	}
	if err := s.afterHausrat(ctx, sc); err != nil {
		return HausratView{}, err
	}
	return s.Hausrat(ctx, sc)
}

// afterHausrat runs the to-do sync now when the caller holds it, else queues the holder's check.
func (s *Service) afterHausrat(ctx context.Context, sc scope.Scope) error {
	var owner uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		set, err := getHausrat(ctx, tx, false)
		if err != nil || !set.Configured {
			return err
		}
		owner = set.OwnerID
		if owner != sc.UserID {
			return s.queueHausratCheck(ctx, tx, sc)
		}
		return nil
	})
	if err != nil || owner != sc.UserID {
		return err
	}
	_, err = s.syncHausratTask(ctx, sc)
	return err
}

// syncHausratTask opens, replaces or closes the household's Hausrat to-do. It runs only in the scope
// of the settings' owner (the to-do's owner; tasks dedupe per owner). changed says whether the to-do
// changed.
func (s *Service) syncHausratTask(ctx context.Context, sc scope.Scope) (bool, error) {
	if s.tasks == nil {
		return false, nil
	}
	var set HausratSettings
	var t Totals
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if set, err = getHausrat(ctx, tx, false); err != nil || !set.Configured || set.OwnerID != sc.UserID {
			return err
		}
		if t, err = totals(ctx, tx); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil || !set.Configured || set.OwnerID != sc.UserID {
		return false, err
	}
	check := s.check(ctx, sc)
	a := check.Assess(set, t)
	want := taskKey(set, a)
	if want == set.TaskKey {
		return false, nil
	}
	if set.TaskKey != "" {
		if _, err := s.tasks.CloseTask(ctx, sc, set.TaskKey); err != nil {
			return false, err
		}
	}
	if want != "" {
		title, notes := check.TaskText(set, t, a, locale)
		due := s.today().AddDate(0, 0, 30)
		if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
			SourceKind: SubjectHausrat, SourceID: set.ID, DedupeKey: want, Visibility: scope.Household}); err != nil {
			return false, err
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return setTaskKey(ctx, tx, set.ID, want) })
	return true, err
}
