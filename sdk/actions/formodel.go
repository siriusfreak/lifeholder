package actions

import "encoding/json"

// MaxModelChanges bounds the changes a model reads of a plan's preview or an apply's result; the
// stored preview and result keep every change.
const MaxModelChanges = 50

// ForModel cuts a long "changes" list to its first MaxModelChanges entries and says how many there
// are (changes_total, changes_truncated), and leaves out the "undo" state an action keeps beside its
// changes for its revert (the rows from before, with whatever text they held: a carrier's status
// line, a tracking number in it); the model reads what changes, never that. Results that are not an
// object with a changes list are returned as they are.
func ForModel(raw json.RawMessage) json.RawMessage { return forModel(raw, false) }

// resultForModel is ForModel for what apply_changes returns, where the client only has to tell the
// person what changed: also the matcher's candidate lists in before/after states are reduced to
// their count (candidates_total).
func resultForModel(raw json.RawMessage) json.RawMessage { return forModel(raw, true) }

func forModel(raw json.RawMessage, compact bool) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	var changes []json.RawMessage
	if json.Unmarshal(m["changes"], &changes) != nil {
		return raw
	}
	cut := len(changes) > MaxModelChanges
	_, undo := m["undo"]
	if !cut && !compact && !undo {
		return raw
	}
	delete(m, "undo")
	if cut {
		m["changes_total"], _ = json.Marshal(len(changes))
		changes = changes[:MaxModelChanges]
		m["changes_truncated"] = json.RawMessage(`true`)
	}
	if compact {
		for i, c := range changes {
			changes[i] = dropCandidates(c)
		}
	}
	m["changes"], _ = json.Marshal(changes)
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

// dropCandidates replaces every "candidates" list inside one change with its length.
func dropCandidates(raw json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	changed := false
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if l, ok := t["candidates"].([]any); ok {
				delete(t, "candidates")
				t["candidates_total"] = len(l)
				changed = true
			}
			for _, c := range t {
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	if !changed {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}
