// Package port is what other modules may import from invest (§9.7). The tax module reads each
// person's capital income per broker and year from here, for Anlage KAP and KAP-INV, without
// depending on invest's tables or its FIFO engine.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FundCategory is the InvStG §2 fund category, which decides the Teilfreistellung (§20 InvStG).
type FundCategory string

// Fund categories.
const (
	Aktienfonds            FundCategory = "aktienfonds"
	Mischfonds             FundCategory = "mischfonds"
	Immobilienfonds        FundCategory = "immobilienfonds"
	AuslandsImmobilienfond FundCategory = "auslands_immobilienfonds"
	SonstigerFonds         FundCategory = "sonstiger_fonds"
)

// AllFundCategories in KAP-INV order.
var AllFundCategories = []FundCategory{Aktienfonds, Mischfonds, Immobilienfonds, AuslandsImmobilienfond, SonstigerFonds}

// Valid reports whether c is known.
func (c FundCategory) Valid() bool {
	for _, x := range AllFundCategories {
		if x == c {
			return true
		}
	}
	return false
}

// Teilfreistellung is the partial exemption for private investors, §20 (1) and (3) InvStG:
// 30 % equity funds, 15 % mixed funds, 60 % real-estate funds, 80 % real-estate funds investing
// mainly abroad, 0 % other funds.
func (c FundCategory) Teilfreistellung() decimal.Decimal {
	switch c {
	case Aktienfonds:
		return decimal.RequireFromString("0.30")
	case Mischfonds:
		return decimal.RequireFromString("0.15")
	case Immobilienfonds:
		return decimal.RequireFromString("0.60")
	case AuslandsImmobilienfond:
		return decimal.RequireFromString("0.80")
	}
	return decimal.Zero
}

// CapitalIncomeReader is what tax needs from invest. It returns every broker account visible in s
// (the caller's own and the spouse's shared ones) with its figures for one tax year; tax groups
// them by OwnerID into persons.
type CapitalIncomeReader interface {
	CapitalIncome(ctx context.Context, s scope.Scope, year int) (CapitalIncome, error)
}

// CapitalIncome is one tax year over all visible broker accounts.
type CapitalIncome struct {
	Year     int
	Accounts []AccountIncome
	// LossCertificates are share or general losses stuck at a domestic broker while the household
	// has matching gains elsewhere: only a Verlustbescheinigung requested from that broker by
	// 15 December (§43a (3) S. 4 EStG) lets the tax return offset them this year.
	LossCertificates []LossCertificateHint
	// Exemption is the Freistellungsauftrag check and a suggested split over the domestic brokers
	// (nil without a domestic account).
	Exemption *ExemptionPlan
}

// LossCertificateHint is one domestic account whose loss pot could offset gains elsewhere.
type LossCertificateHint struct {
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	Label     string
	// Pot is "stock" (Aktienverlusttopf: only against share gains) or "general" (sonstiger Verlusttopf).
	Pot string
	// Loss is the pot's balance at the broker; Offsettable the part matching gains elsewhere.
	Loss        decimal.Decimal
	Offsettable decimal.Decimal
	// TaxEffect estimates the tax saved this year: Offsettable × 26.375 % (Abgeltungsteuer + Soli).
	TaxEffect decimal.Decimal
	// Deadline is 15 December of the year; DeadlinePassed when it is over (the bank then carries
	// the loss forward itself).
	Deadline       time.Time
	DeadlinePassed bool
	// Visibility is private when any account behind the hint (the loss or the gains) is private.
	Visibility scope.Visibility
}

// ExemptionPlan checks the Freistellungsaufträge of a year against the Sparer-Pauschbetrag and
// suggests how to split it over the domestic brokers by their expected income. Foreign brokers
// withhold nothing and need no order.
type ExemptionPlan struct {
	Year      int
	Allowance decimal.Decimal // 1 000 € per person, 2 000 € for the jointly assessed couple
	Joint     bool
	Ordered   decimal.Decimal // sum of the orders filed
	Used      decimal.Decimal // sum of what the brokers exempted (or would have)
	// TaxOnUnused estimates German tax a broker withheld although the allowance was not used up
	// elsewhere (KapESt + Soli at 26.375 % of the unused part, at most what was withheld): money the
	// tax return gets back, and a sign the orders are split badly.
	TaxOnUnused decimal.Decimal
	Accounts    []ExemptionAllocation
	// NeedsChange is true when a suggestion differs from the order filed by at least 50 €, or the
	// orders exceed the allowance.
	NeedsChange   bool
	OverAllowance bool
	// Applicable: the year is the running one or later, so the orders can still be changed (a past
	// year's suggestion is advice for the record only).
	Applicable bool
	// Visibility is private when any account behind the plan is private; whoever turns the plan
	// into findings takes this, not the accounts' visibility (§9.15).
	Visibility scope.Visibility
}

// ExemptionAllocation is one domestic account in an ExemptionPlan.
type ExemptionAllocation struct {
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	Label     string
	Current   decimal.Decimal // order filed
	Joint     bool            // the order filed is a joint one
	Used      decimal.Decimal
	Withheld  decimal.Decimal // German tax the broker withheld in the year
	// Expected is the income the broker taxes in a year (after Teilfreistellung, pots netted): the
	// larger of the previous year and this year so far.
	Expected  decimal.Decimal
	Suggested decimal.Decimal
}

// AccountIncome is one broker account's capital income in a tax year. A person's accounts at the
// same foreign broker (e.g. two IBKR accounts) of the same visibility come as one entry: AccountID is
// the first of them, AccountIDs all of them, Label joins their labels. All amounts are EUR, rounded
// to cents, losses as positive numbers.
type AccountIncome struct {
	AccountID uuid.UUID
	// AccountIDs lists every account summed into this entry (nil: just AccountID).
	AccountIDs []uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Broker     string // "ibkr", "trade_republic", "other"
	Label      string
	// Domestic brokers withheld Abgeltungsteuer (Withheld) and issue a Jahressteuerbescheinigung;
	// their Lines are informational unless the taxpayer wants a Günstigerprüfung or a refund.
	// Foreign brokers (IBKR) withheld nothing: Lines go to Anlage KAP and KAP-INV as they are.
	Domestic bool
	Lines    Lines
	Withheld Withheld
	// Statement holds the figures of the broker's Jahressteuerbescheinigung when one was imported
	// for this year; for a domestic broker it is the authoritative KAP source.
	Statement *Statement
	// Freistellungsauftrag filed with this broker for the year and the part of it used.
	// ExemptionUsedEstimated is true when the use was computed from events, not taken from a
	// statement.
	ExemptionOrder         decimal.Decimal
	ExemptionJoint         bool
	ExemptionUsed          decimal.Decimal
	ExemptionUsedEstimated bool
	// Evidence lists the broker_event ids behind the figures (refs kind "broker_event").
	Evidence []uuid.UUID
	// WithholdingReclaims lists foreign tax withheld above the treaty rate (refundable from the
	// source country, never creditable in Germany); each comes with warning "wht_reclaim:<ISIN>".
	WithholdingReclaims []WithholdingReclaim
	// VorabpauschaleChecks compare the Vorabpauschale per fund: computed here and to be declared
	// (foreign broker), reported by the domestic broker vs. recomputed ("vp_mismatch:<ISIN>:<year>",
	// "vp_not_reported:<ISIN>:<year>"), and the forecast for the running year.
	VorabpauschaleChecks []VorabpauschaleCheck
	// Warnings are stable codes for the consumer to surface (the invest Income view explains them;
	// a tax consumer should turn them into findings, since the figures above leave the affected
	// amounts out): "missing_price:<ISIN>:<year>" (no Vorabpauschale without year start/end prices),
	// "oversold:<ISIN>", "unclassified_fund:<ISIN>", "corporate_action:<ISIN>" (needs manual review),
	// "fx_missing", "missing_cost:<ISIN>" (units of unknown Anschaffungskosten were sold, e.g. after a
	// depot transfer: no gain or loss was booked for them; the owner must enter the acquisition
	// cost), "altbestand:<ISIN>" (shares bought before 2009 were sold: their gain is not taxable and
	// was left out), "fund_pre2018:<ISIN>" (fund units bought before 2018 were sold: §56 InvStG, the
	// result was left out and must be computed by hand), "lots_reduced:<ISIN>" (units left the depot
	// without a sale and took acquisition lots the owner had entered), "wht_reclaim:<ISIN>" (foreign
	// tax above the treaty rate: see WithholdingReclaims), "vp_mismatch:<ISIN>:<year>" and
	// "vp_not_reported:<ISIN>:<year>" (a domestic broker's Vorabpauschale differs from the
	// recomputation: see VorabpauschaleChecks), "verlustbescheinigung:<year>" (see
	// CapitalIncome.LossCertificates), "fsa_over_allowance" (the Freistellungsaufträge exceed the
	// Sparer-Pauschbetrag).
	Warnings []string
	// OpenStocks are the shares (instruments of kind stock: Aktientopf) still held, valued at the
	// latest known price — what selling all of them today would realise. Only for the running year
	// (nil for a past one) and only positions of known cost with a price.
	OpenStocks []OpenStock
}

// OpenStock is one share position held in an account (all its open FIFO lots).
type OpenStock struct {
	InstrumentID uuid.UUID
	ISIN         string
	Name         string
	Quantity     decimal.Decimal
	CostEUR      decimal.Decimal
	ValueEUR     decimal.Decimal
	// Unrealized = ValueEUR − CostEUR (negative: a loss a sale would realise).
	Unrealized decimal.Decimal
	PriceAsOf  *time.Time
}

// WithholdingReclaim is the foreign withholding tax on one security's dividends in a year above
// what the double tax treaty allows (e.g. CH 35 % → 15 %, DK 27 % → 15 %).
type WithholdingReclaim struct {
	ISIN     string
	Name     string
	Country  string // ISO 3166 alpha-2 from the ISIN
	Payments int
	Gross    decimal.Decimal // gross dividends, EUR
	Withheld decimal.Decimal // foreign tax withheld, EUR
	// Rate is Withheld / Gross; TreatyRate the DBA limit for portfolio dividends.
	Rate       decimal.Decimal
	TreatyRate decimal.Decimal
	// RefundTo is the rate left after the refund: the treaty rate, or the lower domestic rate a
	// non-resident owes (France: 12.8 %).
	RefundTo decimal.Decimal
	// Reclaimable = Withheld − RefundTo × Gross: refundable abroad only.
	Reclaimable decimal.Decimal
	// Form and Authority name the refund procedure ("" when not known: check the treaty).
	Form      string
	Authority string
	// Deadline is the last day to file, when the country has a fixed term (nil otherwise).
	Deadline *time.Time
}

// Vorabpauschale check statuses.
const (
	VPSelfDeclare = "self_declare" // foreign broker: computed here, goes to KAP-INV
	VPOK          = "ok"           // domestic broker: reported ≈ recomputed
	VPMismatch    = "mismatch"     // domestic broker: reported differs from the recomputation
	VPNotReported = "not_reported" // domestic broker: nothing reported although one is due
	VPForecast    = "forecast"     // the running year, accruing on the first working day of next year
)

// VorabpauschaleCheck is one fund's Vorabpauschale for calendar year ForYear (accruing in
// January of ForYear+1, §18 (3) InvStG).
type VorabpauschaleCheck struct {
	ISIN     string
	Name     string
	Category FundCategory
	ForYear  int
	Status   string
	// Basiszins of ForYear and whether it was checked against the BMF letter.
	Basiszins         decimal.Decimal
	BasiszinsVerified bool
	// Computed by §18 InvStG from year start/end prices; Reported by the domestic broker (nil for
	// a foreign broker).
	Computed decimal.Decimal
	Reported *decimal.Decimal
	// Teilfreistellung rate and the taxable part of Computed after it.
	Teilfreistellung decimal.Decimal
	Taxable          decimal.Decimal
	// Tax estimates the Abgeltungsteuer + Soli on Taxable (26.375 %).
	Tax decimal.Decimal
}

// Lines are the KAP / KAP-INV relevant sums.
type Lines struct {
	// Anlage KAP, everything except investment funds.
	Dividends   decimal.Decimal // gross dividends of shares
	Interest    decimal.Decimal // interest received (paid interest is not deductible and left out)
	StockGains  decimal.Decimal // Aktientopf: gains from selling shares
	StockLosses decimal.Decimal // Aktientopf: losses from selling shares (only against share gains)
	OtherGains  decimal.Decimal // allgemeiner Topf: bonds, other non-fund securities
	OtherLosses decimal.Decimal
	// Foreign withholding tax (Quellensteuer) paid on dividends, and the part creditable under
	// §32d (5) EStG: at most the treaty rate (15 %) of the gross dividend.
	ForeignTaxPaid       decimal.Decimal
	ForeignTaxCreditable decimal.Decimal
	// Anlage KAP-INV, per fund category, gross (the Finanzamt applies the Teilfreistellung).
	Funds []FundLines
}

// FundLines are one fund category's KAP-INV figures.
type FundLines struct {
	Category      FundCategory
	Distributions decimal.Decimal
	// Vorabpauschale accrued on 2 January of this tax year, i.e. computed for the previous
	// calendar year with that year's Basiszins (§18 (3) InvStG).
	Vorabpauschale decimal.Decimal
	// Gains (positive) or losses (negative) from selling fund units, after deducting the
	// Vorabpauschalen already taxed for the sold units (§19 (1) InvStG).
	SaleResult decimal.Decimal
	// TaxableAfterExemption = (Distributions + Vorabpauschale + SaleResult) × (1 − rate), for
	// estimates; the form takes the gross figures.
	Teilfreistellung      decimal.Decimal
	TaxableAfterExemption decimal.Decimal
}

// Withheld is German tax a domestic broker withheld (KapESt, Soli, KiSt). Split is false when the
// source only gave the total (Total is then all there is).
type Withheld struct {
	Total  decimal.Decimal
	KapESt decimal.Decimal
	Soli   decimal.Decimal
	KiSt   decimal.Decimal
	Split  bool
}

// Statement is a Jahressteuerbescheinigung's figures.
type Statement struct {
	CapitalIncome      decimal.Decimal
	StockGains         decimal.Decimal
	StockLosses        decimal.Decimal
	OtherLosses        decimal.Decimal
	ExemptionUsed      decimal.Decimal
	KapESt             decimal.Decimal
	Soli               decimal.Decimal
	KiSt               decimal.Decimal
	ForeignTaxCredited decimal.Decimal
	DocumentID         *uuid.UUID
	Confirmed          bool
}

// Accounts returns every account behind the entry.
func (a AccountIncome) Accounts() []uuid.UUID {
	if len(a.AccountIDs) > 0 {
		return a.AccountIDs
	}
	return []uuid.UUID{a.AccountID}
}

// FundGross is the KAP-INV income of all fund categories before the Teilfreistellung.
func (a AccountIncome) FundGross() decimal.Decimal {
	sum := decimal.Zero
	for _, f := range a.Lines.Funds {
		sum = sum.Add(f.Distributions).Add(f.Vorabpauschale).Add(f.SaleResult)
	}
	return sum
}

// NetKAP is the non-fund capital income after offsetting the pots the way §20 (6) EStG allows:
// share losses only against share gains, all other losses against everything. A share loss left
// over is StockLossesLeft. For a domestic broker with a statement the certificate's figure wins.
func (a AccountIncome) NetKAP() decimal.Decimal {
	if a.Statement != nil {
		return a.Statement.CapitalIncome
	}
	l := a.Lines
	stocks := l.StockGains.Sub(l.StockLosses)
	general := l.Dividends.Add(l.Interest).Add(l.OtherGains).Sub(l.OtherLosses)
	if stocks.IsNegative() {
		return general
	}
	return general.Add(stocks)
}

// StockLossesLeft is the share loss not offset at this broker (Aktienverlusttopf).
func (a AccountIncome) StockLossesLeft() decimal.Decimal {
	if a.Statement != nil {
		return a.Statement.StockLosses
	}
	return decimal.Max(a.Lines.StockLosses.Sub(a.Lines.StockGains), decimal.Zero)
}
