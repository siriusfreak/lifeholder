// Package contracts is the Dutch consumer-contract law (ADR 0004 §5, contractlaw.Law): the Wet van
// Dam (art. 6:236 sub j BW) and the telecom rule of art. 7.2ab Telecommunicatiewet on a contract's
// notice and renewal, the opzegging letter, the hints after a price change, and the terms after a
// purchase. Research and sources: docs/research/nl/process-and-deadlines.md §4-5 and the NL-R
// table packs/nl/drafts/contract_rules/consumer.yaml, which this code implements. Every rule is
// unverified [V] until a second reviewer checks it (ADR 0004 §10).
package contracts

import (
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Law is the Dutch consumer-contract law.
type Law struct{}

var _ contractlaw.Law = Law{}

// vanDamDay is when the Wet van Dam took effect: a consumer contract for regular delivery concluded
// from 1 December 2011 continues after its first term only for an indefinite time, cancellable with
// at most one month's notice (art. 6:236 sub j BW) [V: the day is background knowledge].
var vanDamDay = time.Date(2011, 12, 1, 0, 0, 0, 0, time.UTC)

var (
	oneMonth    = contractlaw.Notice{Value: 1, Unit: contractlaw.Months}
	threeMonths = contractlaw.Notice{Value: 3, Unit: contractlaw.Months}
)

// Rules implements contractlaw.Law:
//
//   - consumer contracts concluded from 1 December 2011 (art. 6:236 sub j BW, the Wet van Dam): after
//     the first term only indefinite continuation with at most one month's notice; a longer notice
//     than one month is presumed unreasonably onerous (art. 6:237 sub l BW), so it is capped for the
//     first term as well;
//   - older consumer contracts: tacit renewal by at most a year with at most three months' notice
//     (the rule before the Wet van Dam) [V];
//   - consumer telecom contracts (art. 7.2ab (1) and 7.2a Telecommunicatiewet): after the first term
//     cancellable every month, at most one month's notice, whenever they were concluded;
//   - other contracts (business contracts, or an unknown kind) keep their stated terms; RenewalMonths
//     0 means indefinite.
//
// Newspapers and magazines (art. 6:236 sub p, q, s BW: a renewal of at most three months is allowed)
// have no category of their own in the register; they get the general rule, which is the stricter
// reading for the business [V].
func (Law) Rules(c contractlaw.Contract, stated contractlaw.Rules) contractlaw.Rules {
	notice, renewal := stated.Notice, stated.RenewalMonths
	vanDam := c.Consumer && c.Start != nil && !day(*c.Start).Before(vanDamDay)
	telecom := c.Consumer && c.Telecom
	switch {
	case vanDam && notice.LongerThan(1):
		notice = oneMonth
	case c.Consumer && !vanDam:
		if notice.LongerThan(3) {
			notice = threeMonths
		}
		if renewal > 12 {
			renewal = 12
		}
	}
	after := notice
	if (vanDam || telecom) && after.LongerThan(1) {
		after = oneMonth
	}
	return contractlaw.Rules{Notice: notice, RenewalMonths: renewal, Indefinite: vanDam || telecom, AfterNotice: after}
}

// Sale implements contractlaw.Law: from the delivery day the EU withdrawal of 14 days (art. 6:230o
// BW), the presumption that a defect showing within a year existed at delivery (art. 7:18 (2) BW),
// and the conformity of art. 7:17 BW, which lasts as long as the buyer may expect the thing to last:
// two years is the floor the register shows, not the Dutch limit [V].
func (Law) Sale() contractlaw.SaleTerms {
	return contractlaw.SaleTerms{
		Withdrawal:        region.Term{Kind: region.Statutory, Length: region.Duration{Days: 14}},
		PresumptionMonths: 12,
		Warranty:          region.Term{Kind: region.Statutory, Length: region.Duration{Months: 24}},
		Sources:           []string{"art. 6:230o BW", "art. 7:18 lid 2 BW", "art. 7:17, 7:23 BW (verwachte levensduur)"},
	}
}

// PriceRight implements contractlaw.Law: what a price change allows by the kind of contract ("" =
// no Dutch rule the pack knows). Hints, not advice, and unverified [V].
func (Law) PriceRight(category string, energy bool, locale string) string {
	t, ok := priceRights[category]
	if !ok || (category == "utilities" && !energy) {
		return ""
	}
	switch locale {
	case "ru":
		return t.ru
	case "nl":
		return t.nl
	}
	return t.en
}

type text struct{ en, ru, nl string }

var priceRights = map[string]text{
	"utilities": {
		en: "An energy supplier must announce a change of its prices or terms at least 30 days ahead; you may then cancel free of charge (Elektriciteitswet 1998, Gaswet; ACM) — and a variable contract can be cancelled with one month's notice anyway.",
		ru: "Поставщик энергии обязан объявить изменение цен или условий минимум за 30 дней; после этого договор можно расторгнуть без затрат (Elektriciteitswet 1998, Gaswet; ACM), а договор с переменной ценой и так расторгается с уведомлением за месяц.",
		nl: "Een energieleverancier moet een wijziging van prijzen of voorwaarden ten minste 30 dagen vooraf aankondigen; u kunt dan kosteloos opzeggen (Elektriciteitswet 1998, Gaswet; ACM). Een variabel contract kunt u sowieso met een maand opzegtermijn opzeggen.",
	},
	"telecom": {
		en: "A one-sided change of a telecom contract lets you cancel free of charge without notice, within a month of the announcement (art. 7.2 (3) Telecommunicatiewet, art. 105 (4) EECC).",
		ru: "При одностороннем изменении телеком-договора его можно расторгнуть без затрат и без срока уведомления в течение месяца после объявления (art. 7.2 lid 3 Telecommunicatiewet, art. 105(4) EECC).",
		nl: "Bij een eenzijdige wijziging van een telecomcontract kunt u binnen een maand na de aankondiging kosteloos en zonder opzegtermijn opzeggen (art. 7.2 lid 3 Telecommunicatiewet, art. 105 lid 4 EECC).",
	},
	"insurance": {
		en: "A premium increase or a worse cover usually lets you cancel within a month of the notice: check the policy conditions (the insurer's own clause). The basic health insurance can be switched every year until 31 December.",
		ru: "Повышение взноса или ухудшение покрытия обычно даёт право расторгнуть договор в течение месяца после уведомления — проверьте условия полиса. Базовую медицинскую страховку можно сменить каждый год до 31 декабря.",
		nl: "Bij een premieverhoging of een slechtere dekking kunt u meestal binnen een maand na de mededeling opzeggen: zie de polisvoorwaarden. De basisverzekering kunt u elk jaar tot 31 december wijzigen.",
	},
	"rent": {
		en: "A rent increase does not end the lease: you may object to it and, depending on the segment, ask the Huurcommissie to judge it (social rent: before the effective date; mid-rent and free sector: within four months, art. 7:248 (4) BW).",
		ru: "Повышение аренды не прекращает договор: его можно оспорить и, в зависимости от сегмента, обратиться в Huurcommissie (социальное жильё — до даты повышения; средний и свободный сектор — в течение четырёх месяцев, art. 7:248 lid 4 BW).",
		nl: "Een huurverhoging beëindigt de huur niet: u kunt bezwaar maken en, afhankelijk van het segment, de Huurcommissie vragen erover te oordelen (sociale huur: vóór de ingangsdatum; middenhuur en vrije sector: binnen vier maanden, art. 7:248 lid 4 BW).",
	},
}

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
