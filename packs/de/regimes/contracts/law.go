// Package contracts is the German consumer-contract law (ADR 0004 §5, contractlaw.Law): the caps of
// §309 Nr. 9 BGB and §56 Abs. 3 TKG on a contract's notice and renewal, the Kündigung letter, the
// special cancellation rights after a price increase (EnWG, StromGVV/GasGVV, TKG, VVG, §561 BGB),
// and the terms after a purchase (§§355, 356, 438, 477 BGB). The code moved here unchanged from
// internal/subscriptions (terms.go, letter.go, upkeep.go) and internal/shipments/purchases.go (K9).
package contracts

import (
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Law is the German consumer-contract law.
type Law struct{}

var _ contractlaw.Law = Law{}

// fairContractsDay is when the Gesetz für faire Verbraucherverträge took effect: consumer
// contracts concluded from 1 March 2022 renew only indefinitely and can then be cancelled any time
// with at most one month's notice; the notice before the end of the initial term is at most one
// month too (§309 Nr. 9 BGB n.F.).
var fairContractsDay = time.Date(2022, 3, 1, 0, 0, 0, 0, time.UTC)

var oneMonth = contractlaw.Notice{Value: 1, Unit: contractlaw.Months}

// Rules implements contractlaw.Law (German rules; §§ 186 ff. BGB for the periods are the
// register's arithmetic):
//
//   - consumer contracts (§309 Nr. 9 BGB) concluded from 1 March 2022: at most one month's notice,
//     and after the initial term they are cancellable any time with that notice; older consumer
//     contracts renew by at most a year with at most three months' notice;
//   - consumer telecom contracts (§56 Abs. 3 TKG): after the initial term any time with at most one
//     month's notice, whenever they were concluded;
//   - other contracts (insurance under the VVG, rent, business contracts) renew by RenewalMonths
//     with the stated notice; RenewalMonths 0 means indefinite: any time with the notice.
func (Law) Rules(c contractlaw.Contract, stated contractlaw.Rules) contractlaw.Rules {
	notice, renewal := stated.Notice, stated.RenewalMonths
	newConsumer := c.Consumer && c.Start != nil && !day(*c.Start).Before(fairContractsDay)
	telecom := c.Consumer && c.Telecom
	switch {
	case newConsumer && notice.LongerThan(1):
		notice = oneMonth
	case c.Consumer && !newConsumer:
		if notice.LongerThan(3) {
			notice = contractlaw.Notice{Value: 3, Unit: contractlaw.Months}
		}
		if renewal > 12 {
			renewal = 12
		}
	}
	after := notice
	if telecom && after.LongerThan(1) {
		after = oneMonth
	}
	return contractlaw.Rules{Notice: notice, RenewalMonths: renewal, Indefinite: newConsumer || telecom, AfterNotice: after}
}

// Sale implements contractlaw.Law: from the delivery day, the Widerruf (§§355, 356 Abs. 2 Nr. 1
// BGB: 14 days, §193 BGB applies), the Beweislastumkehr (§477 Abs. 1 BGB, contracts from 2022: a
// defect that shows within one year is presumed to have existed at delivery) and the
// Gewährleistung (§438 Abs. 1 Nr. 3, Abs. 2 BGB: two years).
func (Law) Sale() contractlaw.SaleTerms {
	return contractlaw.SaleTerms{
		Withdrawal:        region.Term{Kind: region.Statutory, Length: region.Duration{Days: 14}},
		PresumptionMonths: 12,
		Warranty:          region.Term{Kind: region.Statutory, Length: region.Duration{Months: 24}},
		Sources:           []string{"§§ 355, 356 Abs. 2 BGB", "§ 477 Abs. 1 BGB", "§ 438 Abs. 1 Nr. 3 BGB"},
	}
}

// PriceRight implements contractlaw.Law: the extraordinary cancellation right a price increase
// gives by the kind of contract ("" = the general hint).
func (Law) PriceRight(category string, energy bool, locale string) string {
	en := locale != "ru"
	switch category {
	case "utilities":
		if !energy {
			return "" // water and waste have no such statute
		}
		if en {
			return "An energy supplier's price increase lets you cancel without notice to the day it takes effect (§41 Abs. 5 EnWG; in the basic supply, Grundversorgung: §5 Abs. 4 StromGVV/GasGVV); the notice of the increase must come at least a month ahead."
		}
		return "Повышение цены поставщиком энергии даёт право расторгнуть договор без срока к дате повышения (§41 Abs. 5 EnWG; в Grundversorgung — §5 Abs. 4 StromGVV/GasGVV); уведомление должно прийти минимум за месяц."
	case "telecom":
		if en {
			return "A one-sided change of a telecom contract lets you cancel at no cost within three months of the notice (§57 Abs. 1 TKG)."
		}
		return "При одностороннем изменении телеком-договора его можно расторгнуть без затрат в течение трёх месяцев после уведомления (§57 Abs. 1 TKG)."
	case "insurance":
		if en {
			return "A premium increase without better cover lets you cancel within a month of the notice, at the earliest to the day it takes effect (§40 VVG)."
		}
		return "При повышении взноса без улучшения покрытия договор можно расторгнуть в течение месяца после уведомления, не раньше даты повышения (§40 VVG)."
	case "rent":
		if en {
			return "After a rent increase demand (Mieterhöhungsverlangen) you may terminate by the end of the second month after receiving it, to the end of the month after next (§561 BGB) — on paper, signed by every tenant (§568 BGB). Check whether the increase is lawful (Mietspiegel, Kappungsgrenze)."
		}
		return "После требования о повышении аренды (Mieterhöhungsverlangen) до конца второго месяца после его получения можно расторгнуть договор к концу месяца, следующего за следующим (übernächster Monat, §561 BGB); только на бумаге с подписями всех арендаторов (§568 BGB). Проверьте законность повышения (Mietspiegel, Kappungsgrenze)."
	}
	return ""
}
