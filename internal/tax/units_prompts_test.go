package tax

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The tax prompts' snapshot (roadmap T8, ADR 0004 §9): a German couple's purchase classification and
// a German household's insurance-document pass send v1's instructions word for word; the unit is
// described from data; a household without a pack names no country.
func TestTaxPromptsSnapshot(t *testing.T) {
	de, err := prompts.LoadBook("de", os.DirFS(filepath.Join("..", "..", "packs", "de", "data")))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []prompts.Base{classifyBase, insuranceDocBase} {
		if err := prompts.CheckBook(de, b); err != nil {
			t.Fatal(err)
		}
	}
	v1 := func(name string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "prompts", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	german := prompts.NewHousehold("DE", []string{"de", "en", "ru"}, de)
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	couple := unitFromLogins(2025, []uuid.UUID{a, b})
	if got := classifyInstructions(german, couple).Text; got != v1("tax_purchase_class.v1.txt") {
		t.Errorf("the German couple's classification differs from v1:\n%s", got)
	}
	if got := insuranceDocBase.Render(german, i18n.EN, nil).Text; got != v1("tax_insurance_doc.v1.txt") {
		t.Errorf("the German insurance pass differs from v1:\n%s", got)
	}
	single := classifyInstructions(german, unitFromLogins(2025, []uuid.UUID{a})).Text
	if !strings.Contains(single, "income tax return of\none employee (Arbeitnehmer). Each input line is:") {
		t.Errorf("a single German employee: %s", single[:200])
	}
	three := classifyInstructions(german, unitFromLogins(2025, []uuid.UUID{a, b, c})).Text
	if !strings.Contains(three, "return of\n3 employees (Arbeitnehmer, each assessed alone). Each") {
		t.Errorf("three German employees: %s", three[:200])
	}
	nl := prompts.NewHousehold("NL", []string{"nl"}, nil)
	for _, got := range []string{classifyInstructions(nl, couple).Text, insuranceDocBase.Render(nl, i18n.EN, nil).Text} {
		if strings.Contains(got, "German") || strings.Contains(got, "Germany") || strings.Contains(got, "§") {
			t.Errorf("the neutral prompt names a country: %s", got)
		}
	}
	if got := classifyInstructions(nl, couple).Text; !strings.Contains(got, "return of\ntwo persons assessed jointly.") {
		t.Errorf("the neutral couple: %s", got[:160])
	}
}
