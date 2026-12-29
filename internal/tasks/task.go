package tasks

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectKind is the event subject of tasks.
const SubjectKind = "task"

// Status of a task.
type Status string

const (
	StatusOpen      Status = "open"
	StatusDone      Status = "done"
	StatusDismissed Status = "dismissed"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool { return s == StatusOpen || s == StatusDone || s == StatusDismissed }

// Priority of a task: escalated tasks are high.
type Priority string

const (
	PriorityNormal Priority = "normal"
	PriorityHigh   Priority = "high"
)

// Valid reports whether p is a known priority.
func (p Priority) Valid() bool { return p == PriorityNormal || p == PriorityHigh }

// Recurrence makes a task come back: when it is done, the next occurrence is created with the
// due date moved by one period.
type Recurrence string

const (
	RecurNone      Recurrence = ""
	RecurMonthly   Recurrence = "monthly"
	RecurQuarterly Recurrence = "quarterly"
	RecurYearly    Recurrence = "yearly"
	// RecurCustom repeats every RecurEvery RecurUnit (every 2 weeks, every 10 days, every 2 years).
	RecurCustom Recurrence = "custom"
)

// Valid reports whether r is a known recurrence ("" = none).
func (r Recurrence) Valid() bool {
	return r == RecurNone || r == RecurMonthly || r == RecurQuarterly || r == RecurYearly || r == RecurCustom
}

// Unit is the unit of a custom recurrence interval.
type Unit string

const (
	UnitDay   Unit = "day"
	UnitWeek  Unit = "week"
	UnitMonth Unit = "month"
	UnitYear  Unit = "year"
)

// Valid reports whether u is a known unit.
func (u Unit) Valid() bool { return u == UnitDay || u == UnitWeek || u == UnitMonth || u == UnitYear }

// maxEvery bounds a custom interval (999 days is about three years).
const maxEvery = 999

// RecurFrom says what the next occurrence is counted from.
type RecurFrom string

const (
	// FromDue counts whole periods from the series' anchor (the default; a late completion does
	// not move the series).
	FromDue RecurFrom = "due"
	// FromCompletion counts one period from the day an occurrence was done (descaling: three
	// months after the last time, not after the planned day).
	FromCompletion RecurFrom = "completion"
)

// Valid reports whether f is known.
func (f RecurFrom) Valid() bool { return f == FromDue || f == FromCompletion }

// Rotation says how a household chore's assignee changes from one occurrence to the next.
type Rotation string

const (
	RotationNone Rotation = "none" // the same member each time
	// RotationRoundRobin hands each next occurrence to the next member of the rotation's turn
	// order (Task.RotationMembers, or every adult of the household in member order), so for two
	// members the other one (ADR 0008 §4). Stored as "alternate", its name from when a household
	// had two members; the table's CHECK keeps that value.
	RotationRoundRobin Rotation = "alternate"
)

// Valid reports whether r is known.
func (r Rotation) Valid() bool { return r == RotationNone || r == RotationRoundRobin }

// rotationName reads a rotation's short name: the stored and REST "alternate", and "round_robin",
// the short name of ROTATION_ROUND_ROBIN once tasks.proto declares it first (ADR 0008 §7).
func rotationName(s string) Rotation {
	if s == "round_robin" {
		return RotationRoundRobin
	}
	return Rotation(s)
}

// AssignTo names an assignee relative to the caller.
type AssignTo string

const (
	AssignNone AssignTo = "none"
	AssignMe   AssignTo = "me"
	// AssignMember is another member: the one the member id that comes with it names (any member,
	// the caller too), else the household's only other adult; with more than one other adult that
	// is ambiguous (ErrAmbiguousMember). Short name "partner", the REST API's (ASSIGN_TO_PARTNER,
	// ASSIGNEE_PARTNER and their aliases ASSIGN_TO_MEMBER, ASSIGNEE_OTHER).
	AssignMember AssignTo = "partner"
	// AssignPartner is the rule from when a household had two members, kept for the in-process
	// callers that predate member ids (the demo seed in server): the first other member in
	// member order (users.created_at, id), never ambiguous, so such a caller keeps working in a
	// household of three until it names the member. Go only: the APIs' "partner" is AssignMember,
	// and the REST adapter refuses this value (assignFromREST).
	//
	// Deprecated: use AssignMember with AssignMemberID.
	AssignPartner AssignTo = "partner:first"
)

// Valid reports whether a is known.
func (a AssignTo) Valid() bool {
	return a == AssignNone || a == AssignMe || a == AssignMember || a == AssignPartner
}

// assignName reads an assignee's short name: "partner", and "member" and "other", the short names
// of ASSIGN_TO_MEMBER and ASSIGNEE_OTHER once tasks.proto declares them first (ADR 0008 §7).
func assignName(s string) AssignTo {
	if s == "member" || s == "other" {
		return AssignMember
	}
	return AssignTo(s)
}

// maxRotationMembers bounds a rotation's turn order (the table's CHECK).
const maxRotationMembers = 20

// rotationMembersOf is the turn order a task with rotation r stores: none without a round robin.
func rotationMembersOf(r Rotation, ids []uuid.UUID) []uuid.UUID {
	if r != RotationRoundRobin {
		return nil
	}
	return ids
}

// checkRotationMembers checks a turn order's shape: 1..maxRotationMembers ids, none twice. Whether
// they are members of the household is the service's check (rotationMembersIn).
func checkRotationMembers(ids []uuid.UUID) error {
	if len(ids) == 0 || len(ids) > maxRotationMembers {
		return fmt.Errorf("%w: a rotation goes round 1..%d members", ErrInvalid, maxRotationMembers)
	}
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		if id == uuid.Nil || seen[id] {
			return fmt.Errorf("%w: rotation members must be distinct member ids", ErrInvalid)
		}
		seen[id] = true
	}
	return nil
}

// Interval canonicalizes "every n u": the presets keep their names (one month is monthly, three
// months quarterly, twelve months or one year yearly), anything else is custom.
func Interval(n int, u Unit) (Recurrence, int, Unit, error) {
	if n < 1 || n > maxEvery || !u.Valid() {
		return RecurNone, 0, "", fmt.Errorf("%w: recurrence interval must be 1..%d days, weeks, months or years", ErrInvalid, maxEvery)
	}
	switch {
	case u == UnitMonth && n == 1:
		return RecurMonthly, 0, "", nil
	case u == UnitMonth && n == 3:
		return RecurQuarterly, 0, "", nil
	case (u == UnitMonth && n == 12) || (u == UnitYear && n == 1):
		return RecurYearly, 0, "", nil
	}
	return RecurCustom, n, u, nil
}

// months is the period of r in months.
func (r Recurrence) months() int {
	switch r {
	case RecurMonthly:
		return 1
	case RecurQuarterly:
		return 3
	case RecurYearly:
		return 12
	}
	return 0
}

// period is t's recurrence as "every n u" (0 when it does not recur).
func (t Task) period() (int, Unit) {
	if t.Recurrence == RecurCustom {
		return t.RecurEvery, t.RecurUnit
	}
	return t.Recurrence.months(), UnitMonth
}

// addPeriods moves d by k times "every n u"; months and years by the region's month arithmetic
// (DE §188 BGB: the 31st becomes the month's last day), counted from d so a series does not drift.
func addPeriods(rules region.DeadlineRules, d time.Time, k, n int, u Unit) time.Time {
	switch u {
	case UnitDay:
		return dateOnly(d).AddDate(0, 0, k*n)
	case UnitWeek:
		return dateOnly(d).AddDate(0, 0, 7*k*n)
	case UnitYear:
		return rules.AddMonths(d, 12*k*n)
	}
	return rules.AddMonths(d, k*n)
}

// Origin says how a task came to be.
type Origin string

const (
	OriginUser   Origin = "user"   // created in the UI
	OriginAction Origin = "action" // an executed task.create proposal (rule, chat, agent)
	OriginModule Origin = "module" // another module through tasks/port
)

// Task is one to-do.
type Task struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility
	Title       string
	Notes       string
	Due         *time.Time // a calendar day (UTC midnight of that date)
	Status      Status
	CompletedAt *time.Time
	SourceKind  string
	SourceID    uuid.UUID // uuid.Nil when SourceKind is ""
	Origin      Origin
	// SnoozedUntil hides an open task from the open list until that day.
	SnoozedUntil *time.Time
	Priority     Priority
	EscalatedAt  *time.Time
	Recurrence   Recurrence
	SeriesID     uuid.UUID // first occurrence of a recurring series; uuid.Nil when not recurring
	// RecurAnchor is the nominal day the series counts from (before a weekend/holiday shift).
	RecurAnchor *time.Time
	// EditedAt is when a person last changed the title, due day, visibility or priority.
	EditedAt *time.Time
	// RecurEvery and RecurUnit are the interval of a custom recurrence (0 and "" otherwise).
	RecurEvery int
	RecurUnit  Unit
	RecurFrom  RecurFrom
	// AssigneeID is the household member a shared chore is for (uuid.Nil = anyone).
	AssigneeID uuid.UUID
	Rotation   Rotation
	// RotationMembers is a round robin's turn order (nil: every adult of the household in member
	// order); nil without a rotation.
	RotationMembers []uuid.UUID
	// CompletedBy is who ticked the task off or dismissed it (uuid.Nil when unknown, closed by a
	// module, or open).
	CompletedBy uuid.UUID
	DedupeKey   string // internal: never in the API
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Snoozed reports whether t is hidden from the open list on day today.
func (t Task) Snoozed(today time.Time) bool {
	return t.SnoozedUntil != nil && t.SnoozedUntil.After(dateOnly(today))
}

// Errors returned by the service.
var (
	ErrNotFound  = errors.New("tasks: not found")
	ErrForbidden = errors.New("tasks: only the owner may do this")
	ErrInvalid   = errors.New("tasks: invalid input")
	// ErrAmbiguousMember is "the other member" (AssignMember without a member id) in a household
	// with more than one other adult: the call has to name the member (ADR 0008 §4). It is an
	// ErrInvalid, so the REST API answers bad_request; the RPC answers a field violation with
	// the rule ReasonAmbiguousMember.
	ErrAmbiguousMember = fmt.Errorf("%w: %s: more than one other member, name the member", ErrInvalid, ReasonAmbiguousMember)
)

// ReasonAmbiguousMember is the stable reason of ErrAmbiguousMember (ADR 0008 §4).
const ReasonAmbiguousMember = "tasks.ambiguous_member"

// NewTask is the input to Create.
type NewTask struct {
	Title      string
	Notes      string
	Due        *time.Time
	SourceKind string
	SourceID   uuid.UUID
	DedupeKey  string
	Visibility scope.Visibility
	Origin     Origin
	ProposalID uuid.UUID // set by the task.create action
	Recurrence Recurrence
	Priority   Priority // default normal
	SeriesID   uuid.UUID
	// RecurAnchor is the nominal day a recurring series counts from (default: Due).
	RecurAnchor *time.Time
	// RecurEvery and RecurUnit set any interval (canonicalized by Interval: one month is
	// monthly); they override Recurrence.
	RecurEvery int
	RecurUnit  Unit
	RecurFrom  RecurFrom // default due
	// Assign names the assignee relative to the creator (household tasks only), AssignMemberID
	// the member AssignMember means (uuid.Nil: the only other adult); AssigneeID is the resolved
	// member (set by Service.Create, or by the next occurrence of a series).
	Assign         AssignTo
	AssignMemberID uuid.UUID
	AssigneeID     uuid.UUID
	Rotation       Rotation // default none; a round robin needs an assignee
	// RotationMembers is a round robin's turn order (nil: every adult in member order).
	RotationMembers []uuid.UUID
	// SnoozedUntil hides the new task until that day (a template's to-do that is not due yet).
	SnoozedUntil *time.Time
}

// Limits shared by the API, the action schema and the table checks.
const (
	maxTitle = 300
	maxNotes = 4000
	maxKey   = 200
)

var sourceKindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// normalize validates n and fills defaults.
func (n NewTask) normalize() (NewTask, error) {
	n.Title = strings.TrimSpace(n.Title)
	if n.Origin != OriginUser {
		// A generated title quotes sums as its source wrote them; a person's own stays as typed.
		n.Title = ruAmounts(n.Title)
	}
	if n.Title == "" || utf8.RuneCountInString(n.Title) > maxTitle {
		return n, fmt.Errorf("%w: title must be 1..%d characters", ErrInvalid, maxTitle)
	}
	if utf8.RuneCountInString(n.Notes) > maxNotes {
		return n, fmt.Errorf("%w: notes too long", ErrInvalid)
	}
	if n.Visibility == "" {
		n.Visibility = scope.Private
	}
	if !n.Visibility.Valid() {
		return n, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if (n.SourceKind == "") != (n.SourceID == uuid.Nil) || (n.SourceKind != "" && !sourceKindPattern.MatchString(n.SourceKind)) {
		return n, fmt.Errorf("%w: source kind and id go together", ErrInvalid)
	}
	if len(n.DedupeKey) > maxKey {
		return n, fmt.Errorf("%w: dedupe key too long", ErrInvalid)
	}
	switch n.Origin {
	case OriginUser, OriginAction, OriginModule:
	default:
		return n, fmt.Errorf("%w: origin", ErrInvalid)
	}
	if n.Priority == "" {
		n.Priority = PriorityNormal
	}
	if !n.Priority.Valid() || !n.Recurrence.Valid() {
		return n, fmt.Errorf("%w: priority or recurrence", ErrInvalid)
	}
	switch {
	case n.RecurEvery != 0 || n.RecurUnit != "":
		r, every, unit, err := Interval(n.RecurEvery, n.RecurUnit)
		if err != nil {
			return n, err
		}
		n.Recurrence, n.RecurEvery, n.RecurUnit = r, every, unit
	case n.Recurrence == RecurCustom:
		return n, fmt.Errorf("%w: a custom recurrence needs an interval", ErrInvalid)
	}
	if n.RecurFrom == "" || n.Recurrence == RecurNone {
		n.RecurFrom = FromDue
	}
	if n.Rotation == "" {
		n.Rotation = RotationNone
	}
	n.Rotation, n.Assign = rotationName(string(n.Rotation)), assignName(string(n.Assign))
	if n.AssignMemberID != uuid.Nil && n.Assign == "" {
		n.Assign = AssignMember
	}
	if !n.RecurFrom.Valid() || !n.Rotation.Valid() || (n.Assign != "" && !n.Assign.Valid()) {
		return n, fmt.Errorf("%w: recur_from, rotation or assignee", ErrInvalid)
	}
	if n.AssignMemberID != uuid.Nil && n.Assign != AssignMember {
		return n, fmt.Errorf("%w: a member id goes with the assignee member", ErrInvalid)
	}
	assigned := n.AssigneeID != uuid.Nil || (n.Assign != "" && n.Assign != AssignNone)
	if assigned && n.Visibility != scope.Household {
		return n, fmt.Errorf("%w: only a household task has an assignee", ErrInvalid)
	}
	if n.Rotation == RotationRoundRobin && !assigned {
		return n, fmt.Errorf("%w: a rotation starts with an assignee", ErrInvalid)
	}
	if n.RotationMembers != nil {
		if n.Rotation != RotationRoundRobin {
			return n, fmt.Errorf("%w: rotation members go with a round-robin rotation", ErrInvalid)
		}
		if err := checkRotationMembers(n.RotationMembers); err != nil {
			return n, err
		}
	}
	if n.Recurrence != RecurNone && n.Due == nil {
		return n, fmt.Errorf("%w: a recurring task needs a due date", ErrInvalid)
	}
	if n.Due != nil {
		d := dateOnly(*n.Due)
		n.Due = &d
	}
	return n, nil
}

// dateOnly keeps the calendar day of t (in t's location) as UTC midnight, the form pgx uses for date.
func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Patch changes a task; nil fields stay as they are.
type Patch struct {
	Title      *string
	Notes      *string
	Due        *time.Time
	ClearDue   bool
	Status     *Status
	Visibility *scope.Visibility
	// SnoozedUntil hides the task until that day; ClearSnooze shows it again.
	SnoozedUntil *time.Time
	ClearSnooze  bool
	Priority     *Priority // high = escalate, normal = de-escalate
	Recurrence   *Recurrence
	// RecurEvery and RecurUnit (together) set any interval; they override Recurrence.
	RecurEvery *int
	RecurUnit  *Unit
	RecurFrom  *RecurFrom
	// Assign changes who a household chore is for (none clears it), AssignMemberID names the
	// member AssignMember means (uuid.Nil: the only other adult); Swap hands this occurrence to the
	// next member of the rotation's turn order (for two members the other one).
	Assign         *AssignTo
	AssignMemberID uuid.UUID
	Swap           bool
	Rotation       *Rotation
	// RotationMembers sets a round robin's turn order; ClearRotationMembers makes it every adult
	// in member order again.
	RotationMembers      []uuid.UUID
	ClearRotationMembers bool
	// Skip dismisses this occurrence of a recurring task and creates the next one; the turn is
	// not used up (the same member keeps the next one).
	Skip bool
	// byPerson marks a change made by a person (Service.Update), not by a module.
	byPerson bool
	// assignee and clearAssignee are Assign/Swap resolved to a member (Service.Update).
	assignee      *uuid.UUID
	clearAssignee bool
	// actor is who makes the change (completed_by).
	actor uuid.UUID
}

// names reads the short names of p's assignee and rotation as the service spells them (the
// aliases of ADR 0008 §7), and a member id without an assignee as AssignMember.
func (p *Patch) names() {
	if p.Assign != nil {
		a := assignName(string(*p.Assign))
		p.Assign = &a
	} else if p.AssignMemberID != uuid.Nil {
		a := AssignMember
		p.Assign = &a
	}
	if p.Rotation != nil {
		r := rotationName(string(*p.Rotation))
		p.Rotation = &r
	}
}

// edited reports whether p is a person's change of what a module that made the task set.
func (p Patch) edited() bool {
	return p.byPerson && (p.Title != nil || p.Due != nil || p.ClearDue || p.Visibility != nil || p.Priority != nil)
}

func (p Patch) validate() error {
	if p.Title != nil {
		t := strings.TrimSpace(*p.Title)
		if t == "" || utf8.RuneCountInString(t) > maxTitle {
			return fmt.Errorf("%w: title must be 1..%d characters", ErrInvalid, maxTitle)
		}
	}
	if p.Notes != nil && utf8.RuneCountInString(*p.Notes) > maxNotes {
		return fmt.Errorf("%w: notes too long", ErrInvalid)
	}
	if p.Status != nil && !p.Status.Valid() {
		return fmt.Errorf("%w: status", ErrInvalid)
	}
	if p.Visibility != nil && !p.Visibility.Valid() {
		return fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if p.ClearDue && p.Due != nil {
		return fmt.Errorf("%w: due and clear_due together", ErrInvalid)
	}
	if p.ClearSnooze && p.SnoozedUntil != nil {
		return fmt.Errorf("%w: snoozed_until and clear_snooze together", ErrInvalid)
	}
	if (p.Priority != nil && !p.Priority.Valid()) || (p.Recurrence != nil && !p.Recurrence.Valid()) {
		return fmt.Errorf("%w: priority or recurrence", ErrInvalid)
	}
	if (p.RecurEvery == nil) != (p.RecurUnit == nil) {
		return fmt.Errorf("%w: recur_every and recur_unit go together", ErrInvalid)
	}
	if p.Recurrence != nil && *p.Recurrence == RecurCustom && p.RecurEvery == nil {
		return fmt.Errorf("%w: a custom recurrence needs an interval", ErrInvalid)
	}
	if (p.RecurFrom != nil && !p.RecurFrom.Valid()) || (p.Rotation != nil && !p.Rotation.Valid()) ||
		(p.Assign != nil && !p.Assign.Valid()) {
		return fmt.Errorf("%w: recur_from, rotation or assignee", ErrInvalid)
	}
	if p.AssignMemberID != uuid.Nil && p.Assign != nil && *p.Assign != AssignMember {
		return fmt.Errorf("%w: a member id goes with the assignee member", ErrInvalid)
	}
	if p.Swap && (p.Assign != nil || p.AssignMemberID != uuid.Nil) {
		return fmt.Errorf("%w: swap and assignee together", ErrInvalid)
	}
	if p.RotationMembers != nil {
		if p.ClearRotationMembers || (p.Rotation != nil && *p.Rotation != RotationRoundRobin) {
			return fmt.Errorf("%w: rotation members go with a round-robin rotation", ErrInvalid)
		}
		if err := checkRotationMembers(p.RotationMembers); err != nil {
			return err
		}
	}
	if p.Skip && p.Status != nil {
		return fmt.Errorf("%w: skip and status together", ErrInvalid)
	}
	return nil
}

// interval resolves p's recurrence: RecurEvery/RecurUnit canonicalized (one month is monthly),
// else Recurrence as given. every/unit are set for a custom one only.
func (p *Patch) interval() error {
	if p.RecurEvery == nil {
		return nil
	}
	r, every, unit, err := Interval(*p.RecurEvery, *p.RecurUnit)
	if err != nil {
		return err
	}
	p.Recurrence, p.RecurEvery, p.RecurUnit = &r, &every, &unit
	return nil
}

// ListScope narrows a list by ownership.
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// ListFilter narrows List.
type ListFilter struct {
	Scope ListScope // default all
	// Open lists open tasks (due first); otherwise done and dismissed ones, newest first.
	Open bool
	// Snoozed includes open tasks snoozed past today (the deadlines list shows them apart).
	Snoozed bool
	Limit   int // default 50, max 200
}

func (f ListFilter) normalize() (ListFilter, error) {
	switch f.Scope {
	case "":
		f.Scope = ListAll
	case ListMine, ListHousehold, ListAll:
	default:
		return f, fmt.Errorf("%w: scope", ErrInvalid)
	}
	switch {
	case f.Limit == 0:
		f.Limit = 50
	case f.Limit < 0 || f.Limit > 200:
		return f, fmt.Errorf("%w: limit must be 1..200", ErrInvalid)
	}
	return f, nil
}
