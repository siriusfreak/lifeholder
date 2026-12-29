// Package jobctl is the allow-list of background runs a person may start on demand (§9.67): each
// Trigger is a module's own use case that queues per-owner scoped jobs in the caller's scope (never
// a periodic fan-out, never raw River). The MCP endpoint's run_job tool serves exactly this list,
// and system_status maps a failed job kind to the trigger that re-runs it (Covers).
//
// Stability: experimental
package jobctl

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Needs is the argument a trigger takes.
type Needs string

// Arguments.
const (
	NeedsNone Needs = "none"
	NeedsYear Needs = "year"
	NeedsID   Needs = "id"
	// NeedsOptionalYear: year may be given (0 = all).
	NeedsOptionalYear Needs = "year?"
	// NeedsOptionalID: id may be given (nil = all).
	NeedsOptionalID Needs = "id?"
)

// Args are a trigger call's arguments, checked against Needs before Run.
type Args struct {
	Year int
	ID   uuid.UUID
}

// Result is what a trigger did: the jobs it queued (when the use case reports them), whether an
// identical unfinished job was queued already, and a small module-defined summary (counts only).
type Result struct {
	JobIDs       []int64 `json:"job_ids,omitempty"`
	Deduplicated bool    `json:"deduplicated"`
	Queued       bool    `json:"queued"`
	Detail       any     `json:"detail,omitempty"`
}

// Trigger is one on-demand run.
type Trigger struct {
	// Name is "<module>.<run>", what run_job takes.
	Name    string
	Summary string
	// Covers are the River job kinds this run re-does, so a failed kind can name its trigger.
	Covers []string
	// Mail: the run reads or writes mail (§9.11); only for tokens with allow_mail.
	Mail  bool
	Needs Needs
	Run   func(ctx context.Context, s scope.Scope, a Args) (Result, error)
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

// Errors.
var (
	ErrUnknown = errors.New("jobctl: unknown trigger")
	ErrArgs    = errors.New("jobctl: invalid arguments")
	ErrMail    = errors.New("jobctl: this run touches mail; the token has no access to mail")
)

// Set is the validated allow-list.
type Set struct {
	byName map[string]Trigger
	names  []string
}

// NewSet validates names (unique, "<module>.<run>"), arguments and bodies.
func NewSet(ts ...Trigger) (*Set, error) {
	s := &Set{byName: map[string]Trigger{}}
	for _, t := range ts {
		if !namePattern.MatchString(t.Name) {
			return nil, fmt.Errorf("jobctl: invalid trigger name %q", t.Name)
		}
		if _, dup := s.byName[t.Name]; dup {
			return nil, fmt.Errorf("jobctl: duplicate trigger %q", t.Name)
		}
		if t.Run == nil {
			return nil, fmt.Errorf("jobctl: %s: no Run", t.Name)
		}
		switch t.Needs {
		case "":
			t.Needs = NeedsNone
		case NeedsNone, NeedsYear, NeedsID, NeedsOptionalYear, NeedsOptionalID:
		default:
			return nil, fmt.Errorf("jobctl: %s: unknown needs %q", t.Name, t.Needs)
		}
		s.byName[t.Name] = t
		s.names = append(s.names, t.Name)
	}
	slices.Sort(s.names)
	return s, nil
}

// Names lists the triggers, sorted.
func (s *Set) Names() []string { return slices.Clone(s.names) }

// Get returns a trigger by name.
func (s *Set) Get(name string) (Trigger, bool) {
	t, ok := s.byName[name]
	return t, ok
}

// Covering returns the trigger that re-runs River job kind ("" when none does).
func (s *Set) Covering(kind string) string {
	if s == nil {
		return ""
	}
	for _, n := range s.names {
		if slices.Contains(s.byName[n].Covers, kind) {
			return n
		}
	}
	return ""
}

// Run checks the trigger exists, its mail gate and its arguments, then runs it in s.
func (s *Set) Run(ctx context.Context, sc scope.Scope, name string, a Args, mailAllowed bool) (Result, error) {
	t, ok := s.byName[name]
	if !ok {
		return Result{}, fmt.Errorf("%w: %q; allowed: %s", ErrUnknown, clip(name), strings.Join(s.names, ", "))
	}
	if t.Mail && !mailAllowed {
		return Result{}, ErrMail
	}
	if err := sc.Validate(); err != nil {
		return Result{}, err
	}
	switch t.Needs {
	case NeedsYear:
		if a.Year < 2000 || a.Year > 2100 {
			return Result{}, fmt.Errorf("%w: %s needs a year", ErrArgs, name)
		}
	case NeedsOptionalYear:
		if a.Year != 0 && (a.Year < 2000 || a.Year > 2100) {
			return Result{}, fmt.Errorf("%w: year", ErrArgs)
		}
	case NeedsID:
		if a.ID == uuid.Nil {
			return Result{}, fmt.Errorf("%w: %s needs an id", ErrArgs, name)
		}
	}
	return t.Run(ctx, sc, a)
}

func clip(s string) string {
	if len(s) > 60 {
		return s[:60]
	}
	return s
}

// Unfinished are the job states an on-demand run collapses with.
var Unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
	rivertype.JobStateRunning, rivertype.JobStateScheduled}

// OnDemand are the insert options of a run a person started: unique by args among unfinished jobs
// only, never by period, so a manual run collapses only with one still pending and neither swallows
// nor is swallowed by the daily run (whose ByPeriod uniqueness keeps its own slot).
func OnDemand() *river.InsertOpts {
	return &river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: Unfinished}}
}

// FromInsert is the Result of one InsertTx.
func FromInsert(res *rivertype.JobInsertResult) Result {
	if res == nil || res.Job == nil {
		return Result{Queued: true}
	}
	return Result{JobIDs: []int64{res.Job.ID}, Deduplicated: res.UniqueSkippedAsDuplicate, Queued: true}
}
