package pipelines

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service holds the rule use cases. Every method runs in the caller's scope.
type Service struct{ en *engine }

// List returns the rules visible in s (seeding s's built-in rules first).
func (svc *Service) List(ctx context.Context, s scope.Scope, ls ListScope) ([]Rule, error) {
	switch ls {
	case "":
		ls = ListAll
	case ListMine, ListHousehold, ListAll:
	default:
		return nil, fmt.Errorf("%w: scope", ErrInvalid)
	}
	if err := svc.en.ready(); err != nil {
		return nil, err
	}
	if err := svc.en.seeds.ensure(ctx, s); err != nil {
		return nil, err
	}
	var out []Rule
	err := svc.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = listRules(ctx, tx, ls)
		return err
	})
	return out, err
}

// Get returns one rule visible in s.
func (svc *Service) Get(ctx context.Context, s scope.Scope, id uuid.UUID) (Rule, error) {
	var out Rule
	err := svc.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = getRule(ctx, tx, id)
		return err
	})
	return out, err
}

// Check validates a draft without storing it.
func (svc *Service) Check(d Draft) error {
	if err := svc.en.ready(); err != nil {
		return err
	}
	_, err := svc.en.compiler.Compile(normalize(d))
	return err
}

func normalize(d Draft) Draft {
	d.Name = strings.TrimSpace(d.Name)
	d.TriggerKind = strings.TrimSpace(d.TriggerKind)
	if d.Visibility == "" {
		d.Visibility = scope.Private
	}
	return d
}

// Create stores a user rule. New rules start disabled unless enabled is asked for (§9.3: dry-run
// first is the default the UI offers).
func (svc *Service) Create(ctx context.Context, s scope.Scope, d Draft, enabled bool) (Rule, error) {
	return svc.create(ctx, s, newRule{draft: normalize(d), enabled: enabled, origin: OriginUser})
}

// CreateTrial stores an agent-proposed rule: disabled, marked as a trial until the owner enables it.
func (svc *Service) CreateTrial(ctx context.Context, tx pgx.Tx, s scope.Scope, d Draft) (Rule, error) {
	d = normalize(d)
	if err := svc.Check(d); err != nil {
		return Rule{}, err
	}
	return svc.insert(ctx, tx, s, newRule{draft: d, trial: true, origin: OriginAgent})
}

func (svc *Service) create(ctx context.Context, s scope.Scope, n newRule) (Rule, error) {
	if err := svc.Check(n.draft); err != nil {
		return Rule{}, err
	}
	var out Rule
	err := svc.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = svc.insert(ctx, tx, s, n)
		return err
	})
	return out, err
}

func (svc *Service) insert(ctx context.Context, tx pgx.Tx, s scope.Scope, n newRule) (Rule, error) {
	r, err := insertRule(ctx, tx, s, n)
	if err != nil {
		return Rule{}, err
	}
	return r, svc.publish(ctx, tx, s, r.ID, r.Visibility)
}

// Update changes the owner's rule. Built-in rules only switch on and off; enabling a trial rule
// accepts it.
func (svc *Service) Update(ctx context.Context, s scope.Scope, id uuid.UUID, p Patch) (Rule, error) {
	if err := svc.en.ready(); err != nil {
		return Rule{}, err
	}
	var out Rule
	err := svc.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		r, err := getRule(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.OwnerID != s.UserID {
			return ErrForbidden
		}
		if r.Origin == OriginSystem && !p.onlyEnabled() {
			return ErrSystem
		}
		d := normalize(p.apply(r.Draft()))
		if r.Origin != OriginSystem {
			if _, err := svc.en.compiler.Compile(d); err != nil {
				return err
			}
		}
		enabled, trial := r.Enabled, r.Trial
		if p.Enabled != nil {
			enabled = *p.Enabled
			trial = trial && !enabled
		}
		if out, err = updateRule(ctx, tx, id, d, enabled, trial); err != nil {
			return err
		}
		vis := out.Visibility
		if r.Visibility == scope.Household {
			vis = scope.Household // the household learns the rule left
		}
		return svc.publish(ctx, tx, s, out.ID, vis)
	})
	return out, err
}

// Delete removes the owner's rule (and its runs). Built-in rules cannot be deleted.
func (svc *Service) Delete(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	return svc.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		r, err := getRule(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case r.OwnerID != s.UserID:
			return ErrForbidden
		case r.Origin == OriginSystem:
			return ErrSystem
		}
		if err := deleteRule(ctx, tx, id); err != nil {
			return err
		}
		return svc.publish(ctx, tx, s, id, r.Visibility)
	})
}

func (svc *Service) publish(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID, v scope.Visibility) error {
	return svc.en.publisher.Publish(ctx, tx, events.Event{Kind: KindRuleChanged, SubjectKind: SubjectRule, SubjectID: id,
		OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: v, Origin: "user"})
}

// Runs lists the newest runs visible in s, optionally of one rule.
func (svc *Service) Runs(ctx context.Context, s scope.Scope, rule *uuid.UUID, limit int) ([]Run, error) {
	switch {
	case limit == 0:
		limit = 50
	case limit < 0 || limit > 200:
		return nil, fmt.Errorf("%w: limit must be 1..200", ErrInvalid)
	}
	var out []Run
	err := svc.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = listRuns(ctx, tx, rule, limit)
		return err
	})
	return out, err
}

// DryRunSample is one event the rule would have acted on, with the proposals it would have made.
type DryRunSample struct {
	EventID     uuid.UUID
	EventKind   string
	SubjectKind string
	SubjectID   uuid.UUID
	CreatedAt   time.Time
	Steps       []Rendered
}

// DryRunResult summarises a dry run.
type DryRunResult struct {
	Evaluated  int
	Matched    int
	Failed     int
	FirstError string
	Samples    []DryRunSample // the newest matches, at most maxSamples
}

// Dry-run bounds.
const (
	DefaultDryRunEvents = 200
	maxDryRunEvents     = 500
	maxSamples          = 20
)

// DryRun evaluates a stored rule over its trigger's last n events. It only reads: no proposals, no
// runs, no events (§5.7).
func (svc *Service) DryRun(ctx context.Context, s scope.Scope, id uuid.UUID, n int) (DryRunResult, error) {
	r, err := svc.Get(ctx, s, id)
	if err != nil {
		return DryRunResult{}, err
	}
	return svc.dryRun(ctx, s, r.Draft(), r.OwnerID, n)
}

// DryRunDraft evaluates an unsaved draft as if s owned it.
func (svc *Service) DryRunDraft(ctx context.Context, s scope.Scope, d Draft, n int) (DryRunResult, error) {
	return svc.dryRun(ctx, s, normalize(d), s.UserID, n)
}

func (svc *Service) dryRun(ctx context.Context, s scope.Scope, d Draft, owner uuid.UUID, n int) (DryRunResult, error) {
	en := svc.en
	switch {
	case n == 0:
		n = DefaultDryRunEvents
	case n < 0 || n > maxDryRunEvents:
		return DryRunResult{}, fmt.Errorf("%w: limit must be 1..%d", ErrInvalid, maxDryRunEvents)
	}
	if err := en.ready(); err != nil {
		return DryRunResult{}, err
	}
	cp, err := en.compiler.Compile(d)
	if err != nil {
		return DryRunResult{}, err
	}
	var evs []events.Event
	err = en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		ids, err := recentEventIDs(ctx, tx, d.TriggerKind, owner, d.Visibility, n)
		if err != nil {
			return err
		}
		for _, id := range ids {
			e, err := events.Load(ctx, tx, id)
			if err != nil {
				return err
			}
			evs = append(evs, e)
		}
		return nil
	})
	if err != nil {
		return DryRunResult{}, err
	}
	var res DryRunResult
	now := en.clock.Now()
	for _, e := range evs {
		res.Evaluated++
		facts, err := en.facts(ctx, s, cp, e.SubjectID)
		if err != nil {
			return DryRunResult{}, err
		}
		matched, steps, err := cp.evaluate(en.compiler.env(cp, e, owner, facts, now), en.actions)
		if err != nil {
			res.Failed++
			if res.FirstError == "" {
				res.FirstError = err.Error()
			}
			continue
		}
		if !matched {
			continue
		}
		res.Matched++
		if len(res.Samples) < maxSamples {
			res.Samples = append(res.Samples, DryRunSample{EventID: e.ID, EventKind: e.Kind, SubjectKind: e.SubjectKind,
				SubjectID: e.SubjectID, CreatedAt: e.CreatedAt, Steps: steps})
		}
	}
	return res, nil
}
