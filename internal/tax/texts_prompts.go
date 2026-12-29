package tax

import (
	"strconv"
	"strings"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// classifyTask names the purchase-line classification (logs, provenance).
const classifyTask = "tax_purchase_class.v1"

// classifyBase is the purchase-line classifier's base prompt (ADR 0004 §1, roadmap T8): it names no
// country. A pack fills where the household is ({{where}}), the deduction rules of its income tax
// ({{rules}}; the German pack: the condensed German employee rules, spec §3.2) and how the household's
// tax unit reads in them (the slots unit.*); {{unit}} is the year's unit described from data
// (classifyInstructions). The input lines are untrusted data; the extractor fences them.
var classifyBase = prompts.Register(prompts.Base{
	Task: "tax_purchase_class",
	Text: map[string]string{"en": "You classify purchase lines of a private household{{where}} for the income tax return of\n" +
		"{{unit}}. Each input line is:\n" +
		"L<n> | <kind> | <merchant> | <description> | qty <q> | <amount> <currency> | <date> | fin:<bank category> [| hint:<x>] [| only:wk]\n" +
		"\n{{rules}}"},
	Slots: map[string]map[string]string{
		"where":         {"en": ""},
		"unit.couple":   {"en": "two persons assessed jointly"},
		"unit.single":   {"en": "one person"},
		"unit.separate": {"en": "{count} persons, each assessed alone"},
		"rules": {"en": "Return one result per input ref. This household's country has no deduction rules here: give every " +
			"line category none, subcategory none, reason unclear, a confidence of 0, and work_share and labour_share null."},
	},
	Vars: []string{"unit"},
})

// classifyInstructions is the classifier's instruction for household h whose tax unit is u.
func classifyInstructions(h prompts.Household, u Unit) prompts.Rendered {
	return classifyBase.Render(h, i18n.EN, map[string]string{"unit": unitPhrase(classifyBase, h, u)})
}

// unitPhrase describes tax unit u in base's unit.* slots for h: a couple, one person, or several
// persons assessed alone.
func unitPhrase(base prompts.Base, h prompts.Household, u Unit) string {
	switch {
	case u.Couple():
		return base.Slot(h, i18n.EN, "unit.couple")
	case len(u.Members) <= 1:
		return base.Slot(h, i18n.EN, "unit.single")
	}
	return strings.ReplaceAll(base.Slot(h, i18n.EN, "unit.separate"), "{count}", strconv.Itoa(len(u.Members)))
}
