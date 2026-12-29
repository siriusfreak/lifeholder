package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MaxDepth is where the dispatcher cuts event chains (rule → action → event → rule ...).
const MaxDepth = 3

// Event is one outbox row. Payload holds ids and enums only; anything a consumer needs beyond that
// it reads from the subject row under its own scope, so visibility changes cannot leak through
// stale event copies.
type Event struct {
	ID            uuid.UUID
	Kind          string // "<module>.<what>", e.g. document.created, shipment.delivered
	SubjectKind   string // document, email, transaction, shipment, ...
	SubjectID     uuid.UUID
	OwnerID       uuid.UUID
	HouseholdID   uuid.UUID
	Visibility    scope.Visibility
	Payload       json.RawMessage // object of ids/enums; nil = {}
	CausationID   uuid.UUID       // uuid.Nil when not caused by another event
	CorrelationID uuid.UUID       // defaults to ID
	Depth         int
	Origin        string // ingest | user | system | action:<run id>
	CreatedAt     time.Time
}

// CausedBy makes e a consequence of parent: same correlation, parent as cause, one level deeper.
func (e Event) CausedBy(parent Event) Event {
	e.CausationID = parent.ID
	e.CorrelationID = parent.CorrelationID
	if e.CorrelationID == uuid.Nil {
		e.CorrelationID = parent.ID
	}
	e.Depth = parent.Depth + 1
	return e
}

// KindSpec declares an event kind a module emits (Module.EventKinds). The UI uses SubjectKind to
// map notices to query keys.
type KindSpec struct {
	Kind        string
	SubjectKind string
	Description string
}

var (
	kindPattern    = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	subjectPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	originPattern  = regexp.MustCompile(`^(ingest|user|system|action:[A-Za-z0-9_.:-]+)$`)
)

// Catalog is the set of declared kinds; Publish rejects undeclared ones so typos fail in tests
// instead of producing events no rule listens to.
type Catalog struct {
	specs map[string]KindSpec
}

// NewCatalog validates and indexes specs.
func NewCatalog(specs ...KindSpec) (*Catalog, error) {
	c := &Catalog{specs: map[string]KindSpec{}}
	for _, s := range specs {
		if !kindPattern.MatchString(s.Kind) || !subjectPattern.MatchString(s.SubjectKind) {
			return nil, fmt.Errorf("events: invalid kind spec %q/%q", s.Kind, s.SubjectKind)
		}
		if _, dup := c.specs[s.Kind]; dup {
			return nil, fmt.Errorf("events: duplicate kind %q", s.Kind)
		}
		c.specs[s.Kind] = s
	}
	return c, nil
}

// Lookup returns the spec of kind.
func (c *Catalog) Lookup(kind string) (KindSpec, bool) {
	s, ok := c.specs[kind]
	return s, ok
}

// Specs returns all declared kinds.
func (c *Catalog) Specs() []KindSpec {
	out := make([]KindSpec, 0, len(c.specs))
	for _, s := range c.specs {
		out = append(out, s)
	}
	return out
}

var errInvalid = errors.New("events: invalid event")

func (e Event) validate(c *Catalog) error {
	var problems []string
	if !kindPattern.MatchString(e.Kind) {
		problems = append(problems, "kind")
	}
	if !subjectPattern.MatchString(e.SubjectKind) {
		problems = append(problems, "subject_kind")
	}
	if e.SubjectID == uuid.Nil || e.OwnerID == uuid.Nil || e.HouseholdID == uuid.Nil {
		problems = append(problems, "ids")
	}
	if !e.Visibility.Valid() {
		problems = append(problems, "visibility")
	}
	if !originPattern.MatchString(e.Origin) {
		problems = append(problems, "origin")
	}
	if e.Depth < 0 {
		problems = append(problems, "depth")
	}
	if len(e.Payload) > 0 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(e.Payload, &obj) != nil {
			problems = append(problems, "payload must be a JSON object")
		}
	}
	if c != nil {
		spec, ok := c.Lookup(e.Kind)
		switch {
		case !ok:
			problems = append(problems, "undeclared kind "+e.Kind)
		case spec.SubjectKind != e.SubjectKind:
			problems = append(problems, "subject_kind does not match spec")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", errInvalid, strings.Join(problems, ", "))
	}
	return nil
}

// Notice is what reaches the browser: enough to invalidate queries, nothing else. Owner and
// visibility are kept for filtering and never serialised.
type Notice struct {
	ID          uuid.UUID `json:"id"`
	Kind        string    `json:"kind"`
	SubjectKind string    `json:"subject_kind"`
	SubjectID   uuid.UUID `json:"subject_id"`

	OwnerID     uuid.UUID        `json:"-"`
	HouseholdID uuid.UUID        `json:"-"`
	Visibility  scope.Visibility `json:"-"`
}

// KindReset tells a subscriber it may have missed notices (hub reconnect, slow consumer, replay
// window exceeded) and should refetch everything.
const KindReset = "reset"

// Visible is the SSE predicate. It must match the events SELECT policy; scope.CanSee is the
// single implementation of that rule in Go.
func Visible(s scope.Scope, n Notice) bool {
	if n.Kind == KindReset {
		return true
	}
	return s.CanSee(n.OwnerID, n.HouseholdID, n.Visibility)
}

// wire is the pg_notify payload: ids and visibility only, well under the 8000-byte limit.
type wire struct {
	ID          uuid.UUID        `json:"id"`
	Kind        string           `json:"kind"`
	SubjectKind string           `json:"subject_kind"`
	SubjectID   uuid.UUID        `json:"subject_id"`
	OwnerID     uuid.UUID        `json:"owner_id"`
	HouseholdID uuid.UUID        `json:"household_id"`
	Visibility  scope.Visibility `json:"visibility"`
}

func (w wire) notice() Notice {
	return Notice{ID: w.ID, Kind: w.Kind, SubjectKind: w.SubjectKind, SubjectID: w.SubjectID,
		OwnerID: w.OwnerID, HouseholdID: w.HouseholdID, Visibility: w.Visibility}
}
