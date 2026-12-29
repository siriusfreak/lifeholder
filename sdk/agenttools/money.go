package agenttools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Money fields of a tool's result, for MaskAmount. A field is money by its type, never by luck of
// its name alone:
//   - a Money shape: an object whose properties are amount and currency (common.v1 Money, the
//     modules' {amount, currency} pairs);
//   - a field whose description names the currency (EUR or €): the convention every tool output
//     type follows for decimal money values (ToolVariant.Refund "…, EUR", payroll's payout, …),
//     maps of amounts included (budget's spent per envelope).
//
// MoneyPaths lists them per tool from its output schema (the declaration's ResponseJsonSchema,
// inferred from the Go output type or generated from the proto response), in the envelope's path
// convention (a.b, [] per element, * for a map's values). The name pattern (amountKey) stays as the
// net for untyped outputs. Free text (summaries, notes, excerpts) is not covered: an amount written
// into a sentence stays visible, which the app says next to the toggle.

var currencyInDescription = regexp.MustCompile(`\b(EUR|USD)\b|€`)

// MoneyPaths returns the paths of the money fields in a tool's output schema (any JSON Schema
// value: *jsonschema.Schema, a map, raw JSON), sorted; nil when there is none or the schema cannot
// be read.
func MoneyPaths(schema any) []string {
	if schema == nil {
		return nil
	}
	var root map[string]any
	switch s := schema.(type) {
	case map[string]any:
		root = s
	case json.RawMessage:
		if json.Unmarshal(s, &root) != nil {
			return nil
		}
	default:
		b, err := json.Marshal(schema)
		if err != nil || json.Unmarshal(b, &root) != nil {
			return nil
		}
	}
	w := moneySchemaWalker{root: root, seen: map[string]bool{}}
	w.walk(root, "", "", 0)
	out := make([]string, 0, len(w.paths))
	for p := range w.paths {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

type moneySchemaWalker struct {
	root  map[string]any
	paths map[string]bool
	seen  map[string]bool // $refs on the current branch (recursive types)
}

func (w *moneySchemaWalker) add(p string) {
	if w.paths == nil {
		w.paths = map[string]bool{}
	}
	w.paths[p] = true
}

// resolve follows a local $ref (#/$defs/X, #/definitions/X).
func (w *moneySchemaWalker) resolve(s map[string]any) (map[string]any, string) {
	ref, _ := s["$ref"].(string)
	if ref == "" {
		return s, ""
	}
	for _, prefix := range []string{"#/$defs/", "#/definitions/"} {
		if name, ok := strings.CutPrefix(ref, prefix); ok {
			defs, _ := w.root[strings.TrimSuffix(strings.TrimPrefix(prefix, "#/"), "/")].(map[string]any)
			if d, ok := defs[name].(map[string]any); ok {
				return d, ref
			}
		}
	}
	return s, ""
}

func (w *moneySchemaWalker) walk(s map[string]any, key, path string, depth int) {
	if s == nil || depth > 32 {
		return
	}
	s, ref := w.resolve(s)
	if ref != "" {
		if w.seen[ref] {
			return
		}
		w.seen[ref] = true
		defer delete(w.seen, ref)
	}
	if path != "" && isMoneySchema(s, key) {
		w.add(path)
		return
	}
	for _, alt := range []string{"anyOf", "oneOf", "allOf"} {
		if list, ok := s[alt].([]any); ok {
			for _, x := range list {
				if m, ok := x.(map[string]any); ok {
					w.walk(m, key, path, depth+1)
				}
			}
		}
	}
	if props, ok := s["properties"].(map[string]any); ok {
		for k, v := range props {
			if m, ok := v.(map[string]any); ok {
				w.walk(m, k, join(path, k), depth+1)
			}
		}
	}
	if items, ok := s["items"].(map[string]any); ok {
		w.walk(items, key, path+"[]", depth+1)
	}
	if ap, ok := s["additionalProperties"].(map[string]any); ok {
		w.walk(ap, key, join(path, "*"), depth+1)
	}
}

// isMoneySchema: a Money shape, or a described amount that is not the currency code itself.
func isMoneySchema(s map[string]any, key string) bool {
	if props, ok := s["properties"].(map[string]any); ok {
		_, amount := props["amount"]
		_, currency := props["currency"]
		if amount && currency && len(props) <= 3 {
			return true
		}
	}
	if currencyKey(key) {
		return false
	}
	d, _ := s["description"].(string)
	return currencyInDescription.MatchString(d)
}

// currencyKey names a currency code, never an amount.
func currencyKey(key string) bool {
	k := strings.ToLower(key)
	return k == "currency" || strings.HasSuffix(k, "_currency") || k == "currency_code"
}

// moneyIndex answers whether a result path is (inside) a money field: exact paths, and * matching
// any one map key.
type moneyIndex struct{ patterns [][]string }

func newMoneyIndex(paths []string) moneyIndex {
	var ix moneyIndex
	for _, p := range paths {
		ix.patterns = append(ix.patterns, strings.Split(p, "."))
	}
	return ix
}

// match reports whether segs (the result path split by key: a key's own dots stay in its segment,
// [] appended per array level) is a money path. * matches any one key, *[] any key's elements.
func (ix moneyIndex) match(segs []string) bool {
	for _, pat := range ix.patterns {
		if len(pat) != len(segs) {
			continue
		}
		ok := true
		for i := range pat {
			if pat[i] == segs[i] {
				continue
			}
			if suffix, wild := strings.CutPrefix(pat[i], "*"); wild && strings.HasSuffix(segs[i], suffix) &&
				!strings.HasSuffix(strings.TrimSuffix(segs[i], suffix), "[]") {
				continue
			}
			ok = false
			break
		}
		if ok {
			return true
		}
	}
	return false
}
