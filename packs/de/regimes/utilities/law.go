// Package utilities is the German energy-supply law of the utilities register (ADR 0004 §5,
// utilitylaw.Law): the dated table of the EnWG and StromGVV/GasGVV periods, the basic supply
// (Grundversorgung) and the substitute supply (Ersatzversorgung), and the 11-digit
// Marktlokations-ID. The table moved here unchanged from internal/utilities/legal.go (K9).
package utilities

import (
	"regexp"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
)

// The legal deadlines of a supplier switch (§9.71), dated so a change of the law is a new entry, not an edit.
// Sources, checked 2026-11-22 on gesetze-im-internet.de:
//   - §40c Abs. 1 EnWG: the final bill (Schlussrechnung) within six weeks of the end of supply.
//   - §40c Abs. 3 EnWG: a refund from it is paid within two weeks.
//   - §20 Abs. 1 StromGVV / GasGVV: the basic supply (Grundversorgung) is cancellable with two weeks' notice.
//   - §38 Abs. 2 EnWG: the substitute supply (Ersatzversorgung) ends after three months at the latest.
//   - §41 Abs. 5 EnWG: a price change of a special contract is notified at least one month ahead and gives a
//     right to cancel without notice (Sonderkündigungsrecht) to the day it takes effect.
//   - §5 Abs. 2 StromGVV / GasGVV: in the basic supply, six weeks ahead.
//   - §309 Nr. 9 BGB (since 2022-03-01): after the minimum term a contract runs on with one month's notice.
//   - §675x BGB: a SEPA Core debit may be reclaimed from the bank within eight weeks.
//   - §111a EnWG: the supplier answers a complaint within four weeks; then §111b EnWG Schlichtungsstelle Energie.
//   - §§195, 199 BGB: claims lapse three years after the end of the year they arose.

// Law is the German energy-supply law.
type Law struct{}

var _ utilitylaw.Law = Law{}

func since(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

// legalParams are the parameters in force, newest last per name.
var legalParams = []utilitylaw.Param{
	{Name: "FinalBillWeeks", Value: 6, Unit: "week", Citation: "§40c Abs. 1 EnWG", Since: since("2021-07-27")},
	{Name: "RefundDays", Value: 14, Unit: "day", Citation: "§40c Abs. 3 EnWG", Since: since("2021-07-27")},
	{Name: "BasicNoticeDays", Value: 14, Unit: "day", Citation: "§20 Abs. 1 StromGVV/GasGVV", Since: since("2006-11-08")},
	{Name: "SubstituteMaxMonths", Value: 3, Unit: "month", Citation: "§38 Abs. 2 EnWG", Since: since("2005-07-13")},
	{Name: "PriceNoticeSpecialMonths", Value: 1, Unit: "month", Citation: "§41 Abs. 5 EnWG", Since: since("2021-07-27")},
	{Name: "PriceNoticeBasicWeeks", Value: 6, Unit: "week", Citation: "§5 Abs. 2 StromGVV/GasGVV", Since: since("2014-10-30")},
	{Name: "AfterMinTermNoticeMonths", Value: 1, Unit: "month", Citation: "§309 Nr. 9 BGB", Since: since("2022-03-01")},
	{Name: "SepaRefundWeeks", Value: 8, Unit: "week", Citation: "§675x BGB", Since: since("2009-10-31")},
	{Name: "ComplaintAnswerWeeks", Value: 4, Unit: "week", Citation: "§111a EnWG", Since: since("2011-08-04")},
	{Name: "ClaimYears", Value: 3, Unit: "year", Citation: "§§195, 199 BGB", Since: since("2002-01-01")},
}

// Params implements utilitylaw.Law.
func (Law) Params() []utilitylaw.Param { return legalParams }

// The German supply types (stored as these legacy keys, ADR 0002 §3).
const (
	SupplyBasic      = "basic_supply"      // Grundversorgung (StromGVV/GasGVV)
	SupplySubstitute = "substitute_supply" // Ersatzversorgung (§38 EnWG)
)

// SupplyTypes implements utilitylaw.Law.
func (Law) SupplyTypes() []string { return []string{SupplyBasic, SupplySubstitute} }

// reMaLo is the Marktlokations-ID: 11 digits.
var reMaLo = regexp.MustCompile(`^[0-9]{11}$`)

// MeterPointID implements utilitylaw.Law: the MaLo without spaces, 11 digits.
func (Law) MeterPointID(raw string) (string, bool) {
	id := strings.ToLower(strings.Join(strings.Fields(raw), ""))
	return id, reMaLo.MatchString(id)
}
