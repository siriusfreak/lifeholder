package server

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// moneyLike is the test's own, deliberately wide idea of a money field: a key or a description
// that speaks of amounts. Every leaf it matches must be masked by MaskAmount, unless notMoney says
// it is something else.
var moneyLike = regexp.MustCompile(`(?i)amount|betrag|\beur\b|_eur$|€|price|cost|fee\b|_fee|total|\bsum\b|_sum|balance|gross|brutto|` +
	`\bnet\b|^net_|_net$|netto|payout|refund|income_tax|_tax$|^tax$|steuer|soli|spent|saving|withheld|paid|salary|gehalt|budget|` +
	`\blimit\b|zve|rent\b|miete|gain|loss|dividend|interest|distribution|vorabpauschale|pauschale|deduct|contribution|beitrag|premium|` +
	`income|payment|credit|debit|value|worth|owed|owing|outstanding|surplus|deficit|kosten|cash|usd|abschlag`)

// notMoney are leaves moneyLike matches that are not amounts: rates, counts, classes, dates, ids,
// names and free text (free text is best-effort, the app says so next to the toggle).
var notMoney = regexp.MustCompile(`(?i)(^|\.)(` + strings.Join([]string{
	`[a-z_]*rate`, `[a-z_]*_count`, `count`, `[a-z_]*_id`, `id`, `ref`, `[a-z_]*_ref`, `tax_class`, `[a-z_]*_date`, `[a-z_]*_at`,
	`date`, `month`, `year`, `[a-z_]*currency`, `[a-z_]*_days`, `[a-z_]*percent[a-z_]*`, `[a-z_]*share`, `[a-z_]*_months`,
	`title`, `name`, `summary`, `note`, `notes`, `reason`, `description`, `hint`, `label`, `kind`, `status`, `[a-z_]*_kind`,
	`[a-z_]*_status`, `category`, `[a-z_]*_as_of`, `[a-z_]*_on`, `on`, `[a-z_]*_until`, `[a-z_]*_quantity`, `[a-z_]*_split`,
	`[a-z_]*_type`, `assessment`, `kennzahl`, `chosen`, `parent`, `duplicate[a-z_]*`, `[a-z_]*_beats`, `beats_[a-z_]*`, `rule`,
	`home_office`, `[a-z_]*_feed`, `behind`, `unfavourable`, `filled`, `persons`, `[a-z_]*text[a-z_]*`, `[a-z_]*excerpt`, `message`, `warning[s]?`, `source`, `[a-z_]*_source`,
}, "|") + `)$`)

// notMoneyIn are single fields of one tool that moneyLike mistakes for money.
var notMoneyIn = map[string][]string{
	"list_subscriptions": {"subscriptions.tax"}, // the tax use (Werbungskosten, …), not an amount
}

// Every money field of every tool's output (MCP tools and operator tools, hand-written and
// generated) is masked under MaskAmount: a sample result is built from each output schema with a
// number in every leaf, masked with the tool's MoneyPaths, and any leaf that speaks of money and
// is still a number fails.
func TestEveryMoneyFieldIsMasked(t *testing.T) {
	e := newE2E(t)
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	type declared interface {
		Declaration() *genai.FunctionDeclaration
	}
	built := e.app.tools.Build(s)
	built = append(built, e.app.ops.Build(s)...)
	checked := 0
	for _, bt := range built {
		d, ok := bt.(declared)
		if !ok {
			t.Errorf("%s has no declaration", bt.Name())
			continue
		}
		decl := d.Declaration()
		if decl.ResponseJsonSchema == nil {
			continue
		}
		var schema map[string]any
		b, _ := json.Marshal(decl.ResponseJsonSchema)
		if err := json.Unmarshal(b, &schema); err != nil {
			t.Fatal(err)
		}
		g := sampler{root: schema, descs: map[string]string{}}
		sample, _ := g.value(schema, "", 0).(map[string]any)
		if sample == nil {
			continue
		}
		masked, _ := agenttools.MaskResult(sample, agenttools.Envelope{},
			agenttools.Masking{Classes: []string{agenttools.MaskAmount}, Money: agenttools.MoneyPaths(decl.ResponseJsonSchema)})
		for _, leaf := range leaves(masked, "") {
			checked++
			if leaf.masked {
				continue
			}
			if notMoney.MatchString(leaf.path) {
				continue
			}
			if slices.Contains(notMoneyIn[decl.Name], leaf.path) {
				continue
			}
			last := leaf.path[strings.LastIndex(leaf.path, ".")+1:]
			if moneyLike.MatchString(last) || moneyLike.MatchString(g.descs[leaf.path]) {
				t.Errorf("%s: %s is not masked (description %q)", decl.Name, leaf.path, g.descs[leaf.path])
			}
		}
	}
	if checked < 200 {
		t.Fatalf("only %d leaves checked", checked)
	}
}

// sampler builds a value for a JSON schema: numbers in every scalar leaf (strings hold a decimal),
// one element per array and one key per map; descs keeps each leaf's description by path.
type sampler struct {
	root  map[string]any
	descs map[string]string
	depth int
}

func (g *sampler) value(s map[string]any, path string, depth int) any {
	if depth > 12 {
		return nil
	}
	if ref, _ := s["$ref"].(string); ref != "" {
		name := ref[strings.LastIndex(ref, "/")+1:]
		for _, k := range []string{"$defs", "definitions"} {
			if defs, ok := g.root[k].(map[string]any); ok {
				if d, ok := defs[name].(map[string]any); ok {
					s = d
				}
			}
		}
	}
	if d, _ := s["description"].(string); d != "" && path != "" {
		g.descs[strings.ReplaceAll(path, "[]", "")] = d
	}
	for _, alt := range []string{"anyOf", "oneOf"} {
		if list, ok := s[alt].([]any); ok {
			for _, x := range list {
				if m, ok := x.(map[string]any); ok && m["type"] != "null" {
					return g.value(m, path, depth+1)
				}
			}
		}
	}
	typ := s["type"]
	if list, ok := typ.([]any); ok {
		for _, x := range list {
			if x != "null" {
				typ = x
				break
			}
		}
	}
	switch typ {
	case "object", nil:
		props, _ := s["properties"].(map[string]any)
		ap, _ := s["additionalProperties"].(map[string]any)
		if props == nil && ap == nil {
			if typ == nil {
				return "1234.56"
			}
			return map[string]any{}
		}
		out := map[string]any{}
		for k, v := range props {
			if m, ok := v.(map[string]any); ok {
				out[k] = g.value(m, join(path, k), depth+1)
			}
		}
		if ap != nil {
			out["Muster"] = g.value(ap, join(path, "Muster"), depth+1)
		}
		return out
	case "array":
		items, _ := s["items"].(map[string]any)
		return []any{g.value(items, path, depth+1)}
	case "string":
		if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
			return enum[0]
		}
		if f, _ := s["format"].(string); f == "date-time" || f == "date" || f == "uuid" {
			return "2026-01-01"
		}
		return "1234.56"
	case "number":
		return 1234.56
	case "integer":
		return 1234.0
	case "boolean":
		return true
	}
	return nil
}

func join(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}

type leaf struct {
	path   string
	masked bool
}

// leaves are the scalar leaves that still hold a sample number (path without []).
func leaves(v any, path string) []leaf {
	var out []leaf
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, leaves(x[k], join(path, k))...)
		}
	case []any:
		for _, c := range x {
			out = append(out, leaves(c, path)...)
		}
	case string:
		if x == "‹amount›" {
			out = append(out, leaf{path: path, masked: true})
		} else if x == "1234.56" {
			out = append(out, leaf{path: path})
		}
	case float64:
		out = append(out, leaf{path: path})
	}
	return out
}
