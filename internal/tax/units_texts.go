package tax

import (
	"maps"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of de:UNIT_CONFIRM (units.go), merged into findingTexts. German tax terms stay German
// in both languages.

func init() { maps.Copy(findingTexts, unitTexts) }

var unitTexts = map[string]texts{
	RuleUnitConfirm + ".pending": {
		i18n.RU: text{"Подтвердите брак для совместной декларации",
			"Налог считается как Zusammenveranlagung супругов {person_a} и {person_b}: так считалось и раньше, " +
				"когда приложение ещё не знало о ваших отношениях, и поэтому оно записало брак само. Подтвердите его " +
				"(или исправьте) в Настройки → Семья: тогда расчёт опирается на ваши слова, а не на число участников."},
		i18n.EN: text{"Confirm the marriage behind the joint return",
			"The tax is computed as the Zusammenveranlagung of the spouses {person_a} and {person_b}: it was computed so " +
				"before the app knew your relationship, which is why it recorded the marriage itself. Confirm it (or correct " +
				"it) in Settings → Household, so the calculation rests on what you said and not on the number of members."},
	},
	RuleUnitConfirm + ".assumed": {
		i18n.RU: text{"Укажите, состоите ли вы в браке",
			"Налог считается как Zusammenveranlagung {person_a} и {person_b}, но отношения между вами в приложении не " +
				"указаны. Укажите их в Настройки → Семья: в браке или зарегистрированном партнёрстве декларация остаётся " +
				"совместной, иначе каждый декларирует отдельно."},
		i18n.EN: text{"Say whether you are married",
			"The tax is computed as the Zusammenveranlagung of {person_a} and {person_b}, but the app has no relationship " +
				"between you. Enter it in Settings → Household: married or in a registered partnership the return stays " +
				"joint, otherwise each of you files alone."},
	},
}
