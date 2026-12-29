package tax

import (
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Withheld German tax on capital income that a source gave only as one total (a broker CSV's
// «tax» column) is spread over Anlage KAP Zeilen 37–39 (Kz 280/281/282) by the statutory rates:
// Kapitalertragsteuer K, Solidaritätszuschlag 5.5 % of K (§4 SolZG) and, for a church member,
// Kirchensteuer k × K at the Land's rate (§51a EStG; the bank withholds it after the KiStAM
// query, §51a Abs. 2c). The total is K × (1 + 0.055 + k). The split lines are marked derived on
// the sheet: the Jahressteuerbescheinigung's figures replace them.

// Each split line cites the rate it was split by: Kz 280 the KapESt rate, Kz 281 the Soli, Kz 282
// the Land's KiSt rate (with §51a EStG, srcEStG51a, and srcKiSt).
var (
	srcSolZG4   = Source{"§4 SolZG (5,5 % der Bemessungsgrundlage)", "https://www.gesetze-im-internet.de/solzg_1995/__4.html", true}
	srcEStG43a1 = Source{"§43a Abs. 1 Satz 1 Nr. 1 EStG (Kapitalertragsteuer 25 %)", "https://www.gesetze-im-internet.de/estg/__43a.html", true}
)

// SplitWithheld returns the broker years with every combined withholding spread over KapESt, Soli
// and KiSt, by each owner's church membership. Idempotent: a split year has no combined part left.
func SplitWithheld(persons []Person, capital []BrokerYear) []BrokerYear {
	church := map[uuid.UUID]decimal.Decimal{}
	for _, p := range persons {
		if p.Church != ChurchNone && p.Church != "" {
			church[p.UserID] = ChurchRate(p.State)
		}
	}
	out := make([]BrokerYear, len(capital))
	for i, by := range capital {
		if !by.WithheldCombined.IsZero() {
			kap, soli, kist := splitCombined(by.WithheldCombined, church[by.UserID])
			by.KapESt, by.Soli, by.KiSt = by.KapESt.Add(kap), by.Soli.Add(soli), by.KiSt.Add(kist)
			by.WithheldCombined, by.WithheldDerived = decimal.Zero, true
		}
		out[i] = by
	}
	return out
}

// splitCombined spreads a combined withholding: K = total / (1 + 0.055 + k), Soli and KiSt on K,
// the rounding rest on K so that the three add up to the total.
func splitCombined(total, k decimal.Decimal) (kapest, soli, kist decimal.Decimal) {
	base := total.Div(decimal.NewFromInt(1).Add(soliRate).Add(k))
	soli = base.Mul(soliRate).Round(2)
	kist = base.Mul(k).Round(2)
	return total.Sub(soli).Sub(kist), soli, kist
}
