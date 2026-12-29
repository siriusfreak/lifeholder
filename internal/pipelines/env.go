package pipelines

import (
	"context"
	"encoding/json"
	"time"

	"github.com/expr-lang/expr/types"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FieldType is the type of a payload or subject field a condition may use.
type FieldType string

const (
	FieldString  FieldType = "string"
	FieldInt     FieldType = "int"
	FieldNumber  FieldType = "number"
	FieldBool    FieldType = "bool"
	FieldTime    FieldType = "time" // RFC 3339 timestamp or YYYY-MM-DD in JSON
	FieldStrings FieldType = "string_list"
)

// Fields declares named fields.
type Fields map[string]FieldType

// PayloadSchema declares the payload fields of one event kind. The platform catalog has no payload
// schemas (events carry ids and enums only), so the kinds rules may inspect are declared here or
// passed in by the composition root; a kind without one has an empty payload.
type PayloadSchema struct {
	Kind   string
	Fields Fields
}

// SubjectFacts exposes a few non-content facts of an event's subject to conditions (e.g. a parcel's
// status), read in the rule owner's scope so RLS still decides what a rule can see. Payloads hold
// ids only, so this is how a rule asks "is the parcel at a pickup point?".
type SubjectFacts interface {
	SubjectKind() string
	Fields() Fields
	// Facts returns the subject's field values; ErrNotFound (or any error wrapping it) when the
	// subject is gone or not visible, which evaluates with zero values.
	Facts(ctx context.Context, s scope.Scope, id uuid.UUID) (map[string]any, error)
}

// BuiltinPayloads are the payloads the seeded rules read. Modules publishing these kinds put the
// fields into events.Event.Payload as JSON.
var BuiltinPayloads = []PayloadSchema{
	// finance: one event when a bank consent has 14 days left (§9.6).
	{Kind: "finance.consent_expiring", Fields: Fields{"expires_at": FieldTime}},
	// tax: a statutory deadline (Abgabefrist, Einspruch, Verlustbescheinigung) is near. The
	// Basisrente payment date also carries the room left and the tax the whole room saves (EUR).
	{Kind: "tax.deadline_upcoming", Fields: Fields{"deadline_kind": FieldString, "due": FieldTime, "year": FieldInt,
		"room_eur": FieldInt, "effect_eur": FieldInt}},
}

// Names the environment reserves; a subject kind with one of them gets no facts.
var reserved = map[string]bool{"event": true, "payload": true, "today": true, "day": true, "addDays": true}

var (
	timeType = types.TypeOf(time.Time{})
	// eventType is what every condition sees about the event itself.
	eventType = types.Map{
		"kind": types.String, "subject_kind": types.String, "subject_id": types.String,
		"visibility": types.String, "origin": types.String, "depth": types.Int,
		"mine": types.Bool, "created_at": timeType,
	}
)

func (t FieldType) valid() bool {
	switch t {
	case FieldString, FieldInt, FieldNumber, FieldBool, FieldTime, FieldStrings:
		return true
	}
	return false
}

func (t FieldType) exprType() types.Type {
	switch t {
	case FieldInt:
		return types.Int
	case FieldNumber:
		return types.Float64
	case FieldBool:
		return types.Bool
	case FieldTime:
		return timeType
	case FieldStrings:
		return types.TypeOf([]string{})
	default:
		return types.String
	}
}

func (f Fields) exprType() types.Map {
	m := types.Map{}
	for name, t := range f {
		m[name] = t.exprType()
	}
	return m
}

// values converts raw values (decoded JSON or a facts map) to the declared types; missing or
// mistyped fields get the zero value, so conditions never see a type they were not compiled for.
func (f Fields) values(raw map[string]any) map[string]any {
	out := make(map[string]any, len(f))
	for name, t := range f {
		out[name] = convert(t, raw[name])
	}
	return out
}

func convert(t FieldType, v any) any {
	switch t {
	case FieldInt:
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
		return 0
	case FieldNumber:
		switch n := v.(type) {
		case float64:
			return n
		case int:
			return float64(n)
		}
		return 0.0
	case FieldBool:
		b, _ := v.(bool)
		return b
	case FieldTime:
		switch x := v.(type) {
		case time.Time:
			return x
		case string:
			for _, layout := range []string{time.RFC3339Nano, time.DateOnly} {
				if ts, err := time.Parse(layout, x); err == nil {
					return ts
				}
			}
		}
		return time.Time{}
	case FieldStrings:
		switch xs := v.(type) {
		case []string:
			return xs
		case []any:
			out := make([]string, 0, len(xs))
			for _, x := range xs {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
		return []string{}
	default:
		s, _ := v.(string)
		return s
	}
}

func decodePayload(p json.RawMessage) map[string]any {
	var m map[string]any
	if len(p) > 0 {
		_ = json.Unmarshal(p, &m) // the outbox only stores JSON objects
	}
	return m
}

// eventValues is the runtime value of `event` for a rule owned by owner.
func eventValues(e events.Event, owner uuid.UUID) map[string]any {
	return map[string]any{
		"kind": e.Kind, "subject_kind": e.SubjectKind, "subject_id": e.SubjectID.String(),
		"visibility": string(e.Visibility), "origin": e.Origin, "depth": e.Depth,
		"mine": e.OwnerID == owner, "created_at": e.CreatedAt,
	}
}
