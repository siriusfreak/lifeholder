package llm

import "testing"

func TestCheckStructuredSchema(t *testing.T) {
	// minimum, maxItems and pattern are stripped by modelSchema before sending, so they pass.
	ok := `{"type":"object","properties":{"a":{"type":"string","enum":["x",""]},"b":{"type":["string","null"],"pattern":"^x$"},"c":{"type":"string","maxLength":5},"d":{"type":["integer","null"],"minimum":0},"e":{"type":"array","maxItems":3,"items":{"type":"string"}}}}`
	if err := CheckStructuredSchema([]byte(ok)); err != nil {
		t.Fatalf("valid schema refused: %v", err)
	}
	bad := map[string]string{
		"enum with null type": `{"type":"object","properties":{"a":{"type":["string","null"],"enum":["x",null]}}}`,
		"enum type mismatch":  `{"type":"object","properties":{"a":{"type":"string","enum":[1]}}}`,
	}
	for name, s := range bad {
		if err := CheckStructuredSchema([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	many := `{"type":"object","properties":{`
	for i := 0; i < MaxStructuredUnions+1; i++ {
		if i > 0 {
			many += ","
		}
		many += `"p` + string(rune('a'+i)) + `":{"type":["string","null"]}`
	}
	many += `}}`
	if err := CheckStructuredSchema([]byte(many)); err == nil {
		t.Error("too many unions accepted")
	}
}
