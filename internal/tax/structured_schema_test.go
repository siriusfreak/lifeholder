package tax

import (
	"encoding/json"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// Every schema this package sends to the LLM must pass Anthropic structured output (see llm.CheckStructuredSchema).
func TestSchemasFitStructuredOutput(t *testing.T) {
	for name, s := range map[string]json.RawMessage{
		"insuranceDocSchema()": json.RawMessage(insuranceDocSchema()),
		"classifySchema(nil)":  json.RawMessage(classifySchema(nil)),
	} {
		if err := llm.CheckStructuredSchema(s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
