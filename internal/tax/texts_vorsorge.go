package tax

import (
	"maps"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of the couple's Basisrente room (R130, rules_vorsorge.go), merged into
// findingTexts. German tax terms stay German in both languages.

func init() { maps.Copy(findingTexts, vorsorgeTexts) }

var vorsorgeTexts = map[string]texts{
	"R130": {
		i18n.RU: text{"Совместный лимит Rürup: {room_eur}",
			"При Zusammenveranlagung Höchstbetrag Altersvorsorge общий: {cap_eur} (2 × лимит, §10 Abs. 3 S. 2 EStG) минус взносы в GRV обоих за год (доля работника и работодателя, {grv_eur}: {person_a} {grv_a_eur}, {person_b} {grv_b_eur}; ещё не прошедшие месяцы оценены по расчётным листкам до BBG RV) и Rürup — уже учтённый вместе с платежами постоянного поручения до 31.12. ({ruerup_eur}). Свободно {room_eur} на двоих; супруг без собственных взносов в GRV приносит свою долю целиком. Предлагаемое деление по собственному остатку: {person_a} {split_a_eur}, {person_b} {split_b_eur} — на вычет при совместной оценке деление не влияет, но договор должен быть на плательщика. Эффект — экономия на каждую 1 000 €; весь лимит даёт около {full_effect_eur}. Что сделать: взнос должен быть списан до 31.12. (§11 Abs. 2 EStG)."},
		i18n.EN: text{"Joint Rürup room: {room_eur}",
			"Assessed jointly, the couple shares one Altersvorsorge cap: {cap_eur} (2 × the cap, §10 Abs. 3 S. 2 EStG) minus both spouses' GRV contributions for the year (employee and employer share, {grv_eur}: {person_a} {grv_a_eur}, {person_b} {grv_b_eur}; months still to come estimated from the payslips up to the BBG RV) and Rürup already counted, with a standing order's payments still due by 31 Dec ({ruerup_eur}). {room_eur} is left for the two of you; a spouse without own GRV brings the whole share. Suggested split by each spouse's own room: {person_a} {split_a_eur}, {person_b} {split_b_eur} — jointly the split does not change the deduction, but the contract must be the payer's own. The effect is the tax saved per €1,000; the whole room saves about {full_effect_eur}. What to do: the payment must leave the account by 31 Dec (§11 Abs. 2 EStG)."},
	},
}
