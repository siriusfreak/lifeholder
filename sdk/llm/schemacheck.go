package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MaxStructuredUnions is how many union-typed parameters (a type array such as ["string","null"], or anyOf)
// Anthropic structured output accepts in one schema; more is refused with 400 invalid_request_error.
const MaxStructuredUnions = 16

// CheckStructuredSchema reports what Anthropic structured output (output_config.format json_schema) would
// refuse in the schema the Extractor actually sends (modelSchema: localOnly constraints such as minimum,
// maxItems and pattern are moved into descriptions first), so a schema fails in a unit test instead of
// on every production call (400 invalid_request_error):
//   - more than MaxStructuredUnions union-typed parameters (type arrays such as ["string","null"], anyOf);
//   - an enum next to a type array ("Enum value 'x' does not match declared type"), or an enum value that
//     is not of the declared type;
//   - oneOf.
//
// The rules are the provider's refusals reproduced against the API on 2026-11-22.
func CheckStructuredSchema(raw []byte) error {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("schema is not JSON: %w", err)
	}
	var root any = modelSchema(parsed)
	var problems []string
	unions := 0
	var walk func(path string, n any)
	walk = func(path string, n any) {
		switch v := n.(type) {
		case map[string]any:
			typ := v["type"]
			if _, isArr := typ.([]any); isArr {
				unions++
			}
			if _, ok := v["anyOf"]; ok {
				unions++
			}
			if _, ok := v["oneOf"]; ok {
				problems = append(problems, path+": oneOf is not supported")
			}
			if enum, ok := v["enum"].([]any); ok {
				switch t := typ.(type) {
				case []any:
					problems = append(problems, path+": enum next to a type array (use a single type; empty value for «none»)")
				case string:
					for _, e := range enum {
						if !enumFits(t, e) {
							problems = append(problems, fmt.Sprintf("%s: enum value %v is not of type %s", path, e, t))
						}
					}
				}
			}
			for k, c := range v {
				walk(path+"/"+k, c)
			}
		case []any:
			for i, c := range v {
				walk(fmt.Sprintf("%s/%d", path, i), c)
			}
		}
	}
	walk("#", root)
	if unions > MaxStructuredUnions {
		problems = append(problems, fmt.Sprintf("%d union-typed parameters (limit %d)", unions, MaxStructuredUnions))
	}
	if len(problems) > 0 {
		return fmt.Errorf("schema not accepted by structured output: %s", strings.Join(problems, "; "))
	}
	return nil
}

func hasType(typ any, want string) bool {
	switch t := typ.(type) {
	case string:
		return t == want
	case []any:
		for _, x := range t {
			if x == want {
				return true
			}
		}
	}
	return false
}

func enumFits(t string, e any) bool {
	switch t {
	case "string":
		_, ok := e.(string)
		return ok
	case "integer", "number":
		_, ok := e.(float64)
		return ok
	case "boolean":
		_, ok := e.(bool)
		return ok
	case "null":
		return e == nil
	}
	return true
}
