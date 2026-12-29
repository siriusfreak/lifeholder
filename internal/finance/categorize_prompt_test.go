package finance

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
)

// The prompt snapshot of categorisation (ADR 0004 §9): only the household sentence depends on the
// household, a German one reads R1's text word for word.
func TestCategorizePromptSnapshot(t *testing.T) {
	examples := []string{"REWE → food.groceries"}
	german := llmInstructions(prompts.NewHousehold("DE", nil, nil), examples)
	if !strings.HasPrefix(german.Text, r1CategorizeHead) || !strings.HasSuffix(german.Text, "\nHow this household categorised merchants before:\nREWE → food.groceries\n") {
		t.Errorf("the German prompt differs from R1:\n%s", german.Text)
	}
	if in := llmInstructions(prompts.NewHousehold("NL", nil, nil), nil).Text; !strings.HasPrefix(in, "You categorise the bank transactions of a private household in the Netherlands. For every") {
		t.Errorf("a Dutch household: %s", in[:120])
	}
	none := llmInstructions(prompts.Default(), nil)
	if !strings.HasPrefix(none.Text, "You categorise the bank transactions of a private household. For every") || len(none.Version) != 8 {
		t.Errorf("no country: %q %s", none.Version, none.Text[:100])
	}
}

const r1CategorizeHead = "You categorise the bank transactions of a private household in Germany. For every input line " +
	"(id | booking date | amount | counterparty | merchant | purpose) return its id and the single best category key " +
	"from the list below. Negative amounts are money spent, positive ones money received. Give a confidence from 0 " +
	"to 1 and be honest: below 0.6 when the counterparty is a private person, the purpose says nothing or you do " +
	"not know the merchant. Use a parent key (without a dot) only when no child fits.\n\nCategories:\n"
