package pipelines

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/types"
	"github.com/expr-lang/expr/vm"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ActionCatalog is the part of actions.Registry the engine needs.
type ActionCatalog interface {
	Get(kind string) (actions.Action, bool)
	ValidateParams(kind string, params json.RawMessage) error
	Kinds() []string
}

var _ ActionCatalog = (*actions.Registry)(nil)

// Optional action traits, declared by the action types themselves (§9.2, §9.3).
type autoApprover interface{ AutoApprove() bool }
type externalMutator interface{ External() bool }

// autoApprovable: only actions that say so run without the owner's click.
func autoApprovable(a actions.Action) bool {
	x, ok := a.(autoApprover)
	return ok && x.AutoApprove()
}

// external: an action that does not declare External() == false is treated as changing an
// external system, which household rules may not do.
func external(a actions.Action) bool {
	x, ok := a.(externalMutator)
	return !ok || x.External()
}

// Limits of a rule.
const (
	maxName      = 200
	maxCondition = 4000
	maxSteps     = 5
	maxExprNodes = 1000
)

// Compiler type-checks conditions and step templates against the trigger's environment:
// `event` (kind, subject ids, visibility, origin, depth, mine, created_at), `payload` (the kind's
// declared payload), the subject's facts under its kind name (e.g. `shipment.status`) and `today`.
type Compiler struct {
	catalog  *events.Catalog
	payloads map[string]Fields
	facts    map[string]SubjectFacts
	actions  ActionCatalog
	loc      *time.Location
}

// NewCompiler indexes payload schemas and fact providers; providers for reserved names, invalid
// field types and payloads of undeclared kinds are wiring bugs.
func NewCompiler(catalog *events.Catalog, reg ActionCatalog, payloads []PayloadSchema, facts []SubjectFacts, loc *time.Location, logger *slog.Logger) (*Compiler, error) {
	c := &Compiler{catalog: catalog, payloads: map[string]Fields{}, facts: map[string]SubjectFacts{}, actions: reg, loc: loc}
	for _, p := range payloads {
		if _, ok := catalog.Lookup(p.Kind); !ok {
			// Schemas for modules that are not wired (yet) are harmless: no event of that kind exists.
			logger.Debug("pipelines: payload schema for an undeclared kind", "kind", p.Kind)
			continue
		}
		if err := checkFields(p.Fields); err != nil {
			return nil, fmt.Errorf("pipelines: payload %s: %w", p.Kind, err)
		}
		c.payloads[p.Kind] = p.Fields
	}
	for _, f := range facts {
		k := f.SubjectKind()
		if reserved[k] {
			return nil, fmt.Errorf("pipelines: facts for reserved name %q", k)
		}
		if _, dup := c.facts[k]; dup {
			return nil, fmt.Errorf("pipelines: second facts provider for %q", k)
		}
		if err := checkFields(f.Fields()); err != nil {
			return nil, fmt.Errorf("pipelines: facts %s: %w", k, err)
		}
		c.facts[k] = f
	}
	return c, nil
}

func checkFields(f Fields) error {
	for name, t := range f {
		if !t.valid() {
			return fmt.Errorf("field %s: unknown type %q", name, t)
		}
	}
	return nil
}

// triggerable: rules may not listen to their own module's events (a run event would re-trigger),
// nor to the decision queue's (a rule's proposal would re-trigger it).
func triggerable(kind string) bool {
	return !strings.HasPrefix(kind, "pipeline.") && !strings.HasPrefix(kind, "actions.")
}

// envFor is the expr environment for a trigger kind; subject is "" when the subject has no facts.
func (c *Compiler) envFor(kind string) (env types.Map, subject string, ok bool) {
	spec, ok := c.catalog.Lookup(kind)
	if !ok {
		return nil, "", false
	}
	env = types.Map{"event": eventType, "payload": c.payloads[kind].exprType(), "today": timeType}
	if f, ok := c.facts[spec.SubjectKind]; ok {
		env[spec.SubjectKind] = f.Fields().exprType()
		subject = spec.SubjectKind
	}
	return env, subject, true
}

func (c *Compiler) functions() []expr.Option {
	return []expr.Option{
		expr.Function("day", func(p ...any) (any, error) {
			return p[0].(time.Time).In(c.loc).Format(time.DateOnly), nil
		}, new(func(time.Time) string)),
		expr.Function("addDays", func(p ...any) (any, error) {
			return p[0].(time.Time).AddDate(0, 0, p[1].(int)), nil
		}, new(func(time.Time, int) time.Time)),
	}
}

// value is a compiled step parameter: a literal, an expression, or an object/array of values.
type value struct {
	literal any
	program *vm.Program
	object  map[string]value
	array   []value
}

type compiledStep struct {
	action actions.Action
	params value
	static bool // no expressions: params are known at save time
	auto   bool // effective: asked for and allowed
}

// compiled is a rule ready to evaluate.
type compiled struct {
	kind      string
	subject   string // facts subject kind, "" = none
	needFacts bool
	cond      *vm.Program // nil = always
	steps     []compiledStep
}

// Compile checks d completely and returns every problem at once.
func (c *Compiler) Compile(d Draft) (*compiled, error) {
	var probs []Problem
	add := func(field, format string, args ...any) {
		probs = append(probs, Problem{Field: field, Message: fmt.Sprintf(format, args...)})
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(d.Name)); n == 0 || n > maxName {
		add("name", "must be 1..%d characters", maxName)
	}
	if !d.Visibility.Valid() {
		add("visibility", "must be private or household")
	}
	env, subject, ok := c.envFor(d.TriggerKind)
	switch {
	case !ok:
		add("trigger_kind", "unknown event kind %q", d.TriggerKind)
	case !triggerable(d.TriggerKind):
		add("trigger_kind", "rules cannot react to pipeline events")
	}
	out := &compiled{kind: d.TriggerKind, subject: subject}
	opts := append([]expr.Option{expr.Env(env), expr.MaxNodes(maxExprNodes)}, c.functions()...)
	if ok && strings.TrimSpace(d.Condition) != "" {
		if utf8.RuneCountInString(d.Condition) > maxCondition {
			add("condition", "longer than %d characters", maxCondition)
		} else if p, err := expr.Compile(d.Condition, append(slices.Clone(opts), expr.AsBool())...); err != nil {
			add("condition", "%s", exprMessage(err))
		} else {
			out.cond = p
			out.needFacts = out.needFacts || uses(p, subject)
		}
	}
	if len(d.Steps) == 0 || len(d.Steps) > maxSteps {
		add("steps", "a rule has 1..%d steps", maxSteps)
	}
	for i, st := range d.Steps {
		a, found := c.actions.Get(st.Action)
		if !found {
			add(stepField(i, "action"), "unknown action %q", st.Action)
			continue
		}
		if d.Visibility == scope.Household && external(a) {
			add(stepField(i, "action"), "household rules may only use actions that change nothing outside lifeholder")
		}
		if st.Auto && !autoApprovable(a) {
			add(stepField(i, "auto"), "%s always waits for approval", st.Action)
		}
		cs := compiledStep{action: a, auto: st.Auto && autoApprovable(a), static: true}
		if ok {
			var stepProbs []Problem
			cs.params = compileValue(map[string]any(st.Params), stepField(i, "params"), opts, &stepProbs, &cs.static, func(p *vm.Program) {
				out.needFacts = out.needFacts || uses(p, subject)
			})
			probs = append(probs, stepProbs...)
			if len(stepProbs) == 0 && cs.static {
				raw, err := json.Marshal(nonNilParams(st.Params))
				if err == nil {
					err = c.actions.ValidateParams(st.Action, raw)
				}
				if err != nil {
					add(stepField(i, "params"), "%s", strings.TrimPrefix(err.Error(), actions.ErrInvalid.Error()+": "))
				}
			}
		}
		out.steps = append(out.steps, cs)
	}
	if len(probs) > 0 {
		return nil, &ValidationError{Problems: probs}
	}
	return out, nil
}

func nonNilParams(p map[string]any) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	return p
}

func compileValue(v any, field string, opts []expr.Option, probs *[]Problem, static *bool, onProgram func(*vm.Program)) value {
	switch x := v.(type) {
	case string:
		switch {
		case strings.HasPrefix(x, "=="):
			return value{literal: x[1:]}
		case strings.HasPrefix(x, "="):
			*static = false
			p, err := expr.Compile(x[1:], opts...)
			if err != nil {
				*probs = append(*probs, Problem{Field: field, Message: exprMessage(err)})
				return value{}
			}
			onProgram(p)
			return value{program: p}
		}
		return value{literal: x}
	case map[string]any:
		obj := make(map[string]value, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			obj[k] = compileValue(x[k], field+"."+k, opts, probs, static, onProgram)
		}
		return value{object: obj}
	case []any:
		arr := make([]value, len(x))
		for i, e := range x {
			arr[i] = compileValue(e, fmt.Sprintf("%s[%d]", field, i), opts, probs, static, onProgram)
		}
		return value{array: arr}
	}
	return value{literal: v}
}

// exprMessage keeps expr's position ("line:col") and message without the source excerpt.
func exprMessage(err error) string {
	var fe *file.Error
	if errors.As(err, &fe) {
		return fmt.Sprintf("%d:%d: %s", fe.Line, fe.Column+1, fe.Message)
	}
	return err.Error()
}

// uses reports whether p reads the identifier name (the subject's facts).
func uses(p *vm.Program, name string) bool {
	if name == "" {
		return false
	}
	v := &identVisitor{name: name}
	node := p.Node()
	ast.Walk(&node, v)
	return v.found
}

type identVisitor struct {
	name  string
	found bool
}

func (v *identVisitor) Visit(n *ast.Node) {
	if id, ok := (*n).(*ast.IdentifierNode); ok && id.Value == v.name {
		v.found = true
	}
}

// Rendered is one step ready to become a proposal.
type Rendered struct {
	Action string
	Params json.RawMessage
	Auto   bool
}

// evaluate runs the condition and, when it holds, renders and validates every step's params.
func (c *compiled) evaluate(env map[string]any, reg ActionCatalog) (bool, []Rendered, error) {
	if c.cond != nil {
		out, err := expr.Run(c.cond, env)
		if err != nil {
			return false, nil, fmt.Errorf("condition: %w", err)
		}
		if ok, _ := out.(bool); !ok {
			return false, nil, nil
		}
	}
	steps := make([]Rendered, len(c.steps))
	for i, st := range c.steps {
		v, err := st.params.render(env)
		if err != nil {
			return true, nil, fmt.Errorf("step %d (%s): %w", i+1, st.action.Kind(), err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return true, nil, fmt.Errorf("step %d (%s): %w", i+1, st.action.Kind(), err)
		}
		if err := reg.ValidateParams(st.action.Kind(), raw); err != nil {
			return true, nil, fmt.Errorf("step %d (%s): %w", i+1, st.action.Kind(), err)
		}
		steps[i] = Rendered{Action: st.action.Kind(), Params: raw, Auto: st.auto}
	}
	return true, steps, nil
}

func (v value) render(env map[string]any) (any, error) {
	switch {
	case v.program != nil:
		out, err := expr.Run(v.program, env)
		if t, ok := out.(time.Time); ok {
			return t.Format(time.RFC3339), err
		}
		return out, err
	case v.object != nil:
		out := make(map[string]any, len(v.object))
		for k, x := range v.object {
			r, err := x.render(env)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case v.array != nil:
		out := make([]any, len(v.array))
		for i, x := range v.array {
			r, err := x.render(env)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	return v.literal, nil
}

// env builds the runtime environment of cp for e as seen by a rule of owner at now; facts are the
// subject's (nil when cp does not read them or the subject is gone).
func (c *Compiler) env(cp *compiled, e events.Event, owner uuid.UUID, facts map[string]any, now time.Time) map[string]any {
	y, m, d := now.In(c.loc).Date()
	env := map[string]any{
		"event":   eventValues(e, owner),
		"payload": c.payloads[e.Kind].values(decodePayload(e.Payload)),
		"today":   time.Date(y, m, d, 0, 0, 0, 0, c.loc),
	}
	if cp.subject != "" {
		env[cp.subject] = c.facts[cp.subject].Fields().values(facts)
	}
	return env
}

// FieldInfo describes one field of a trigger's environment for the editor.
type FieldInfo struct {
	Name string
	Type FieldType
}

// TriggerInfo describes a kind rules may react to.
type TriggerInfo struct {
	Kind        string
	SubjectKind string
	Description string
	Fields      []FieldInfo // event.*, payload.*, <subject>.*
}

// Triggers lists every kind rules may react to with the fields their conditions can use.
func (c *Compiler) Triggers() []TriggerInfo {
	specs := c.catalog.Specs()
	sort.Slice(specs, func(i, j int) bool { return specs[i].Kind < specs[j].Kind })
	var out []TriggerInfo
	for _, s := range specs {
		if !triggerable(s.Kind) {
			continue
		}
		ti := TriggerInfo{Kind: s.Kind, SubjectKind: s.SubjectKind, Description: s.Description}
		for _, name := range slices.Sorted(maps.Keys(eventType)) {
			ti.Fields = append(ti.Fields, FieldInfo{Name: "event." + name, Type: eventFieldTypes[name]})
		}
		ti.Fields = append(ti.Fields, prefixed("payload.", c.payloads[s.Kind])...)
		if f, ok := c.facts[s.SubjectKind]; ok {
			ti.Fields = append(ti.Fields, prefixed(s.SubjectKind+".", f.Fields())...)
		}
		out = append(out, ti)
	}
	return out
}

var eventFieldTypes = map[string]FieldType{
	"kind": FieldString, "subject_kind": FieldString, "subject_id": FieldString, "visibility": FieldString,
	"origin": FieldString, "depth": FieldInt, "mine": FieldBool, "created_at": FieldTime,
}

func prefixed(prefix string, f Fields) []FieldInfo {
	out := make([]FieldInfo, 0, len(f))
	for _, name := range slices.Sorted(maps.Keys(f)) {
		out = append(out, FieldInfo{Name: prefix + name, Type: f[name]})
	}
	return out
}
