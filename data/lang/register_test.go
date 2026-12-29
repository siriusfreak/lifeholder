package lang_test

import (
	"slices"
	"testing"

	_ "github.com/siriusfreak/lifeholder/data/lang"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The core's words reach the redaction layer when the package loads: the Russian labels mask for a
// household whose content languages include ru, and only then.
func TestRedactionWordsRegistered(t *testing.T) {
	if got := llm.RegisteredLanguages(); !slices.Contains(got, "ru") {
		t.Fatalf("languages %v", got)
	}
	in := "паспорт серия 45 12 № 345678, тел. 8 (916) 123-45-67"
	if got := llm.Find(in, llm.RecognizersFor(llm.Locality{Languages: []string{"en", "ru"}})); len(got) != 2 {
		t.Errorf("with ru: %+v", got)
	}
	if got := llm.Find(in, llm.RecognizersFor(llm.Locality{Languages: []string{"en"}})); len(got) != 0 {
		t.Errorf("without ru: %+v", got)
	}
}
