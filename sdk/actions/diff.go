package actions

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// DiffRow is one field of one record a plan changes, as the person reviews it (AGENT-FIRST §2.2):
// built by the server from the stored dry-run preview (or, for a proposal that cannot be
// previewed, from its params), never from the agent's text. Before and after are display
// strings; free_text marks a value someone typed or an agent wrote (a title, a name, a note),
// which is shown whole and never batch-approved from an untrusted session.
type DiffRow struct {
	Entity   string `json:"entity"`
	ID       string `json:"id,omitempty"`
	Label    string `json:"label,omitempty"`
	Field    string `json:"field"`
	Before   string `json:"before"`
	After    string `json:"after"`
	Reason   string `json:"reason,omitempty"`
	Shared   bool   `json:"shared,omitempty"`
	FreeText bool   `json:"free_text,omitempty"`
	// Unverified: the server could not tell whether the household sees the record (no resolver
	// or table knows its kind, or it has no id). Such a row counts as possibly shared for the
	// class and the mail rule (fail closed), but is never shown to the spouse.
	Unverified bool `json:"unverified,omitempty"`
	// The record's facts from its resolver, for the client to label it in the reader's locale.
	Name     string `json:"name,omitempty"`
	Date     string `json:"date,omitempty"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	// SpouseLabel, when set, is the only description the spouse's view of a shared row gets: the
	// row's label, name, date and amount are the author's (they may name a private record's
	// details before the plan is applied, e.g. who is cared for and at which Pflegegrad).
	SpouseLabel string `json:"spouse_label,omitempty"`
}

// Ref is the row's record as kind:id ("" without an id).
func (r DiffRow) Ref() string {
	if r.ID == "" {
		return ""
	}
	return r.Entity + ":" + r.ID
}

func (r DiffRow) recordKey() string {
	if r.ID != "" {
		return r.Entity + ":" + r.ID
	}
	return r.Entity + "#" + r.Label
}

// MaxDiffRows bounds the stored diff; the queue shows the first rows and "N more".
const MaxDiffRows = 500

// Differ builds an action's diff itself, when the generic reading of its preview is not enough.
type Differ interface {
	Diff(params, preview json.RawMessage) ([]DiffRow, error)
}

// DiffSpec tells the generic diff what an action's preview is about: the record kind of its
// changes (a subject kind such as "transaction"; default the kind's first segment) and the field
// name for scalar before/after or from/to pairs (default "value").
//
// Table names the table of Entity's records (with id and visibility columns) when no ref resolver
// knows the kind, so the server reads each record's visibility itself; Private declares that the
// kind's records can never be household-visible (its table checks visibility = 'private').
// Without either, a record of an unresolvable kind is unverified and the plan fails closed.
type DiffSpec struct {
	Entity  string
	Field   string
	Table   string
	Private bool
}

// EmptyRefuser marks a DryRunSafe kind whose plan is refused when its dry run changes nothing
// (every record already is as planned): such a plan would only be an empty card in the queue.
type EmptyRefuser interface{ RefuseEmpty() }

// DiffSpecer declares an action's DiffSpec.
type DiffSpecer interface{ DiffSpec() DiffSpec }

// DiffSpecser declares the entity kinds of an action whose changes touch several kinds of record
// (one plan over bills, care entries and statements): each kind's table or privacy, for the rows
// its own Differ builds.
type DiffSpecser interface{ DiffSpecs() []DiffSpec }

var tablePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// entities is what the registered actions' DiffSpecs say about each entity kind.
func (r *Registry) entities() map[string]DiffSpec {
	out := map[string]DiffSpec{}
	for _, a := range r.actions {
		var specs []DiffSpec
		if s, ok := a.(DiffSpecer); ok {
			specs = append(specs, s.DiffSpec())
		}
		if s, ok := a.(DiffSpecser); ok {
			specs = append(specs, s.DiffSpecs()...)
		}
		for _, spec := range specs {
			if spec.Entity == "" {
				continue
			}
			prev := out[spec.Entity]
			if spec.Table != "" && tablePattern.MatchString(spec.Table) {
				prev.Table = spec.Table
			}
			prev.Private = prev.Private || spec.Private
			prev.Entity = spec.Entity
			out[spec.Entity] = prev
		}
	}
	return out
}

// diff builds kind's rows for a plan. A broken preview gives no rows, never an error: the plan is
// still reviewable by its preview and summary, but ok is false then, and the plan is kept for the
// app and never batch-approved (no_diff). A preview read fine with no changes gives no rows and ok.
func (r *Registry) diff(kind string, params, preview json.RawMessage) (rows []DiffRow, ok bool) {
	a, found := r.actions[kind]
	if !found {
		return []DiffRow{}, false
	}
	if d, isDiffer := a.(Differ); isDiffer {
		rows, err := d.Diff(params, preview)
		if err == nil {
			return capRows(rows), true
		}
	}
	spec := DiffSpec{}
	if s, isSpecer := a.(DiffSpecer); isSpecer {
		spec = s.DiffSpec()
	}
	if spec.Entity == "" {
		spec.Entity, _, _ = strings.Cut(kind, ".")
	}
	if spec.Field == "" {
		spec.Field = "value"
	}
	if len(preview) > 0 {
		rows = GenericDiff(spec, preview)
	} else {
		rows = ParamsDiff(spec, params)
	}
	return capRows(rows), rows != nil
}

func capRows(rows []DiffRow) []DiffRow {
	if rows == nil {
		rows = []DiffRow{}
	}
	if len(rows) > MaxDiffRows {
		rows = rows[:MaxDiffRows]
	}
	return rows
}

// outcomes that did not change the record.
var unchangedOutcomes = []string{"unchanged", "skipped", "not_found", "locked", "split", "forbidden"}

// freeTextFields are field names whose values are free text.
var freeTextFields = []string{"title", "name", "note", "notes", "comment", "description", "text", "template", "merchant",
	"label", "purpose", "summary", "body", "subject", "message", "question"}

// IsFreeText reports whether a field holds free text.
func IsFreeText(field string) bool {
	f := strings.ToLower(field)
	for _, k := range freeTextFields {
		if f == k || strings.HasSuffix(f, "_"+k) {
			return true
		}
	}
	return false
}

// GenericDiff reads the usual preview shapes: a "changes" list (or the object itself) of changes,
// each with an id ("id" or a "*_id" uuid), an optional outcome (changed rows only), and its values
// as before_<field>/after_<field> pairs, as before/after or from/to objects (one row per differing
// key) or as before/after or from/to scalars (one row named spec.Field, or the change's "field").
func GenericDiff(spec DiffSpec, preview json.RawMessage) []DiffRow {
	var top map[string]json.RawMessage
	if json.Unmarshal(preview, &top) != nil {
		return nil
	}
	type change struct {
		part string // the key of a "changes" object the change was under
		c    map[string]json.RawMessage
	}
	var changes []change
	if raw, ok := top["changes"]; ok {
		var list []map[string]json.RawMessage
		var parts map[string]json.RawMessage
		switch {
		case json.Unmarshal(raw, &list) == nil:
			for _, c := range list {
				changes = append(changes, change{c: c})
			}
		case json.Unmarshal(raw, &parts) == nil:
			// An object of named parts, each one change or a list of changes ({"claim": {...},
			// "mails": [...]}); other values (totals after the plan) are not changes.
			keys := make([]string, 0, len(parts))
			for k := range parts {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				var one map[string]json.RawMessage
				var many []map[string]json.RawMessage
				if json.Unmarshal(parts[k], &one) == nil && one != nil {
					changes = append(changes, change{part: k, c: one})
				} else if json.Unmarshal(parts[k], &many) == nil {
					for _, c := range many {
						changes = append(changes, change{part: k, c: c})
					}
				}
			}
		default:
			return nil
		}
	} else {
		changes = []change{{c: top}}
	}
	rows := []DiffRow{}
	for _, ch := range changes {
		c := ch.c
		if o := jsonString(c["outcome"]); o != "" && slices.Contains(unchangedOutcomes, o) {
			continue
		}
		base := DiffRow{Entity: spec.Entity, ID: changeID(spec.Entity, c), Reason: firstString(c, "op", "action", "kind")}
		if base.ID == "" {
			base.Label = firstString(c, "day", "date", "month", "year", "key")
			if base.Label == "" {
				base.Label = ch.part
			}
		}
		if v := jsonString(c["visibility"]); v == "household" {
			base.Shared = true
		}
		field := spec.Field
		if f := jsonString(c["field"]); f != "" {
			field = f
		}
		rows = append(rows, changeRows(base, field, c)...)
	}
	return rows
}

func changeRows(base DiffRow, field string, c map[string]json.RawMessage) []DiffRow {
	var out []DiffRow
	add := func(f string, before, after json.RawMessage) {
		b, a := display(before), display(after)
		if b == a {
			return
		}
		r := base
		r.Field, r.Before, r.After, r.FreeText = f, b, a, IsFreeText(f)
		if f == "visibility" && (b == "household" || a == "household") {
			r.Shared = true
		}
		out = append(out, r)
	}
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if f, ok := strings.CutPrefix(k, "before_"); ok {
			add(f, c[k], c["after_"+f])
		} else if f, ok := strings.CutPrefix(k, "after_"); ok {
			if _, paired := c["before_"+f]; !paired {
				add(f, nil, c[k])
			}
		}
	}
	for _, pair := range [][2]string{{"before", "after"}, {"from", "to"}} {
		b, hasB := c[pair[0]]
		a, hasA := c[pair[1]]
		if !hasB && !hasA {
			continue
		}
		bo, bObj := object(b)
		ao, aObj := object(a)
		if bObj || aObj {
			fields := map[string]bool{}
			for k := range bo {
				fields[k] = true
			}
			for k := range ao {
				fields[k] = true
			}
			names := make([]string, 0, len(fields))
			for k := range fields {
				names = append(names, k)
			}
			slices.Sort(names)
			for _, k := range names {
				add(k, bo[k], ao[k])
			}
			continue
		}
		add(field, b, a)
	}
	// Visibility of the record itself, when the change says it and no row covers it.
	if len(out) > 0 && base.Shared {
		for i := range out {
			out[i].Shared = true
		}
	}
	return out
}

// ParamsDiff is the diff of a proposal without a preview: what its params will set, one row per
// top-level scalar (before empty).
func ParamsDiff(spec DiffSpec, params json.RawMessage) []DiffRow {
	var p map[string]json.RawMessage
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	base := DiffRow{Entity: spec.Entity, ID: changeID(spec.Entity, p)}
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows := []DiffRow{}
	shared := jsonString(p["visibility"]) == "household"
	for _, k := range keys {
		if k == "id" || strings.HasSuffix(k, "_id") {
			continue
		}
		if _, isObj := object(p[k]); isObj {
			continue
		}
		v := display(p[k])
		if v == "" {
			continue
		}
		rows = append(rows, DiffRow{Entity: base.Entity, ID: base.ID, Field: k, After: v, FreeText: IsFreeText(k), Shared: shared})
	}
	return rows
}

// changeID is the change's record id: "id", "<entity>_id", or the first other "*_id" uuid.
func changeID(entity string, c map[string]json.RawMessage) string {
	for _, k := range []string{"id", entity + "_id"} {
		if s := jsonString(c[k]); isUUID(s) {
			return s
		}
	}
	keys := make([]string, 0, len(c))
	for k := range c {
		if strings.HasSuffix(k, "_id") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if s := jsonString(c[k]); isUUID(s) {
			return s
		}
	}
	return ""
}

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

func firstString(c map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		if s := jsonString(c[k]); s != "" {
			return s
		}
	}
	return ""
}

func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func object(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	return m, true
}

// display is a JSON value as text: strings as they are, null and missing as "", numbers and
// booleans in JSON form, lists and objects as compact JSON.
func display(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
