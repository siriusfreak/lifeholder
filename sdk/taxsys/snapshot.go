package taxsys

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Snapshot is what the engine gathered for one evaluation, as the viewer sees it.
type Snapshot struct {
	Year Year
	// Viewer is the member the snapshot was read for (uuid.Nil in pure tests).
	Viewer uuid.UUID
	// Shared reports whether every input the calculation uses is visible to the household:
	// findings derived from it are private to the viewer otherwise.
	Shared bool
	// Today is when the engine read the snapshot; a system's "running year" is Today's year.
	Today time.Time
	// Native is the system's own input in the type it expects (DE: tax.Snapshot), until the facts
	// (T6) and the tax unit (T8) describe it generically. A system rejects a value of another type.
	Native any
}

// Year is a stored tax year as a system sees it.
type Year struct {
	ID           uuid.UUID // uuid.Nil = not stored yet
	Year         int
	Jurisdiction string
	Status       string // open | filed | assessed | final
	// Settings is the year's settings object: tax_years.settings merged with the columns a system
	// still keeps (DE: assessment, with_advisor), as the system's settings codec reads them.
	Settings json.RawMessage
	// ParamsVersion and ParamsState are what the year's last evaluation used ("" = not evaluated).
	ParamsVersion string
	ParamsState   ParamState
}

// Scenario is a what-if over a snapshot.
type Scenario struct {
	// Base starts from the snapshot's data; false computes only the figures Changes give.
	Base bool
	// Changes are the system's own scenario fields as JSON (DE: the estimate_tax arguments).
	Changes json.RawMessage
}

// ErrSettings reports a settings or choice value that is not a JSON object.
var ErrSettings = errors.New("taxsys: settings must be a JSON object")

// SettingsObject decodes a settings object; empty input and null are the empty object.
func SettingsObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return nil, fmt.Errorf("%w: %s", ErrSettings, raw)
	}
	return out, nil
}

// MergeSettings applies a variant's Choice to settings: every top-level key of choice replaces the
// key in settings. The result is a JSON object with sorted keys.
func MergeSettings(settings, choice json.RawMessage) (json.RawMessage, error) {
	s, err := SettingsObject(settings)
	if err != nil {
		return nil, err
	}
	c, err := SettingsObject(choice)
	if err != nil {
		return nil, err
	}
	for k, v := range c {
		s[k] = v
	}
	return json.Marshal(s)
}
