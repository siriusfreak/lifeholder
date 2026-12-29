package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A login's birth date (owner decision 23, roadmap T8): only that person sets it; another member proposes it
// in a plan (KindBirthDate) the person approves, as a relationship that binds them (owner decision 21). A tax
// system may read the date (age-related allowances) for the person's own assessment, so it is the person's to
// stand behind. The database's guard (migration 20270204160100) refuses any other change of a login's birth
// date. The birth date of a person without a login stays any member's, as the rest of such a person is.

// KindBirthDate is the action kind of another member's birth date, which that member approves.
const KindBirthDate = "identity.birth_date"

// PersonResult is what UpdatePerson did: Me after a change written at once, or the plan that waits for the
// member whose birth date it sets.
type PersonResult struct {
	Me   Me
	Plan *actions.Planned
}

// birthDatePlan is the params of a birth date change: the person, the date ("" clears it) and the member it
// binds (the person's login).
type birthDatePlan struct {
	PersonID  uuid.UUID `json:"person_id"`
	BirthDate *string   `json:"birth_date"`
	Approver  uuid.UUID `json:"approver"`
}

// birthDateText is a date as a plan stores it, nil for none.
func birthDateText(d *time.Time) *string {
	if d == nil {
		return nil
	}
	s := d.Format(time.DateOnly)
	return &s
}

// proposeBirthDate makes the plan of a birth date for another member's person (the caller approves it with the
// call) and answers Me with it.
func (s *Service) proposeBirthDate(ctx context.Context, sc scope.Scope, p birthDatePlan) (PersonResult, error) {
	planner := s.plannerNow()
	if planner == nil {
		return PersonResult{}, ErrPlannerMissing
	}
	params, err := json.Marshal(p)
	if err != nil {
		return PersonResult{}, err
	}
	planned, err := planner.Plan(ctx, sc, actions.NewProposal{Kind: KindBirthDate, Params: params, Origin: actions.OriginUser})
	if err != nil {
		return PersonResult{}, err
	}
	if planned.Risk != actions.RiskC3 || !planned.Shared {
		return PersonResult{}, fmt.Errorf("identity: a birth date plan is %s, shared=%v", planned.Risk, planned.Shared)
	}
	if planned.Proposal, err = planner.Approve(ctx, sc, planned.ID); err != nil {
		return PersonResult{}, fmt.Errorf("identity: approve the birth date plan %s: %w", planned.ID, err)
	}
	s.logger.InfoContext(ctx, "identity: birth date change planned", "household_id", sc.HouseholdID, "proposal_id", planned.ID)
	me, err := s.Me(ctx, sc)
	if err != nil {
		return PersonResult{}, err
	}
	return PersonResult{Me: me, Plan: &planned}, nil
}

// BirthDateAction writes another member's birth date once that member approved it (KindBirthDate). Plans of it
// come from UpdatePerson only.
type BirthDateAction struct{ svc *Service }

var (
	_ actions.Action      = BirthDateAction{}
	_ actions.Differ      = BirthDateAction{}
	_ actions.DiffSpecer  = BirthDateAction{}
	_ actions.DryRunner   = BirthDateAction{}
	_ actions.RiskClasser = BirthDateAction{}
)

// Kind implements actions.Action.
func (BirthDateAction) Kind() string { return KindBirthDate }

// BaseRisk implements actions.RiskClasser: it binds another member (a tax system may read it).
func (BirthDateAction) BaseRisk() actions.Risk { return actions.RiskC3 }

// DryRunSafe implements actions.DryRunner.
func (BirthDateAction) DryRunSafe() {}

// External says to the rule engine that household rules may not use it.
func (BirthDateAction) External() bool { return true }

var birthDatePlanSchema = json.RawMessage(`{"type":"object","additionalProperties":false,
	"required":["person_id","birth_date","approver"],
	"properties":{"person_id":{"type":"string","format":"uuid"},
	"birth_date":{"type":["string","null"],"pattern":"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
	"approver":{"type":"string","format":"uuid"}}}`)

// ParamsSchema implements actions.Action.
func (BirthDateAction) ParamsSchema() json.RawMessage { return birthDatePlanSchema }

// birthDateChange is the result (and preview) of the action.
type birthDateChange struct {
	birthDatePlan
	HouseholdID uuid.UUID `json:"household_id"`
	Before      string    `json:"before"`
}

// Diff implements actions.Differ: one row on the household's record, shared.
func (BirthDateAction) Diff(params, preview json.RawMessage) ([]actions.DiffRow, error) {
	var ch birthDateChange
	if len(preview) > 0 {
		var res struct{ Changes []birthDateChange }
		if err := json.Unmarshal(preview, &res); err != nil {
			return nil, err
		}
		if len(res.Changes) != 1 {
			return nil, errors.New("identity: birth date preview: one change expected")
		}
		ch = res.Changes[0]
	} else if err := json.Unmarshal(params, &ch.birthDatePlan); err != nil {
		return nil, err
	}
	id := ""
	if ch.HouseholdID != uuid.Nil {
		id = ch.HouseholdID.String()
	}
	after := ""
	if ch.BirthDate != nil {
		after = *ch.BirthDate
	}
	return []actions.DiffRow{{Entity: "household", ID: id, Field: "birth_date", Before: ch.Before, After: after,
		Reason: "birth_date", Shared: true}}, nil
}

// DiffSpec implements actions.DiffSpecer.
func (BirthDateAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "household", Field: "birth_date"}
}

// Execute implements actions.Action: the dry run checks and reports; the approved plan writes the date in its
// author's scope, once the member it binds approved it.
func (a BirthDateAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p birthDatePlan
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: birth date: %v", actions.ErrInvalid, err)
	}
	var birth *time.Time
	if p.BirthDate != nil {
		d, err := time.Parse(time.DateOnly, *p.BirthDate)
		if err != nil {
			return nil, fmt.Errorf("%w: birth date: %v", actions.ErrInvalid, err)
		}
		v, errs := a.svc.cleanBirthDate(&d)
		if len(errs) > 0 {
			return nil, river.JobCancel(fmt.Errorf("%w: birth date: %s", actions.ErrInvalid, errs[0].Message))
		}
		birth = v
	}
	var user *uuid.UUID
	var cur *time.Time
	err := run.Tx.QueryRow(ctx, `SELECT user_id, birth_date FROM household_persons WHERE id = $1 AND household_id = $2`,
		p.PersonID, run.Scope.HouseholdID).Scan(&user, &cur)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, river.JobCancel(fmt.Errorf("%w: the person is gone", actions.ErrConflict))
	}
	if err != nil {
		return nil, err
	}
	if user == nil || *user != p.Approver || *user == run.Scope.UserID {
		return nil, river.JobCancel(fmt.Errorf("%w: the person's login changed since the plan", actions.ErrConflict))
	}
	before := ""
	if cur != nil {
		before = cur.Format(time.DateOnly)
	}
	res, err := json.Marshal(map[string]any{"changes": []birthDateChange{{birthDatePlan: p, HouseholdID: run.Scope.HouseholdID,
		Before: before}}})
	if err != nil {
		return nil, err
	}
	approved, err := planApproved(ctx, run.Tx, run.ProposalID, KindBirthDate)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil // the dry run of the plan being made
	}
	if err != nil {
		return nil, err
	}
	var byPerson bool
	if approved {
		if err := run.Tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM action_reactions WHERE proposal_id = $1 AND owner_id = $2
			AND kind = 'approval')`, run.ProposalID, p.Approver).Scan(&byPerson); err != nil {
			return nil, err
		}
	}
	if !approved || !byPerson {
		return nil, river.JobCancel(fmt.Errorf("%w: another member's birth date changes only with that member's approval",
			actions.ErrForbidden))
	}
	if _, err := run.Tx.Exec(ctx, `UPDATE household_persons SET birth_date = $2 WHERE id = $1`, p.PersonID, birth); err != nil {
		return nil, err
	}
	a.svc.logger.InfoContext(ctx, "identity: birth date approved and written", "household_id", run.Scope.HouseholdID,
		"proposal_id", run.ProposalID)
	return res, a.svc.publishHousehold(ctx, run.Tx, run.Scope, map[string]string{port.PayloadPersons: port.SettingsChanged})
}

// Revert implements actions.Action: never; the person sets their birth date again instead.
func (BirthDateAction) Revert(context.Context, actions.Run, json.RawMessage) error {
	return fmt.Errorf("%w: a birth date change is not reverted; set it again instead", actions.ErrConflict)
}
