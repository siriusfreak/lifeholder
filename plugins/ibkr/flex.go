package ibkr

import (
	"encoding/xml"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// Activity Flex Query XML: FlexQueryResponse > FlexStatements > FlexStatement(accountId) with the
// sections the query selects. lifeholder reads AccountInformation, SecuritiesInfo, Trades,
// CashTransactions, CorporateActions and OpenPositions; the query should include them, with
// "Include Currency Rates" and any date format (both yyyyMMdd and yyyy-MM-dd are read).

type flexResponse struct {
	XMLName    xml.Name        `xml:"FlexQueryResponse"`
	Statements []flexStatement `xml:"FlexStatements>FlexStatement"`
}

// flexStatement is one statement. A response for an explicit range from a query saved with a
// daily period holds one per business day (fromDate = toDate = that day).
type flexStatement struct {
	AccountID   string `xml:"accountId,attr"`
	FromDate    string `xml:"fromDate,attr"`
	ToDate      string `xml:"toDate,attr"`
	AccountInfo *struct {
		Currency string `xml:"currency,attr"`
	} `xml:"AccountInformation"`
	Securities []flexSecurity  `xml:"SecuritiesInfo>SecurityInfo"`
	Trades     []flexTrade     `xml:"Trades>Trade"`
	Cash       []flexCash      `xml:"CashTransactions>CashTransaction"`
	Corporate  []flexCorporate `xml:"CorporateActions>CorporateAction"`
	// OpenPositions is nil when the query has no such section (then holdings are not
	// reconciled), empty when the account holds nothing.
	OpenPositions *struct {
		Items []flexOpen `xml:"OpenPosition"`
	} `xml:"OpenPositions"`
}

func (st flexStatement) open() []flexOpen {
	if st.OpenPositions == nil {
		return nil
	}
	return st.OpenPositions.Items
}

type flexSecurity struct {
	AssetCategory string `xml:"assetCategory,attr"`
	SubCategory   string `xml:"subCategory,attr"`
	Symbol        string `xml:"symbol,attr"`
	Description   string `xml:"description,attr"`
	ISIN          string `xml:"isin,attr"`
	Currency      string `xml:"currency,attr"`
}

type flexTrade struct {
	Currency       string `xml:"currency,attr"`
	FXRateToBase   string `xml:"fxRateToBase,attr"`
	AssetCategory  string `xml:"assetCategory,attr"`
	SubCategory    string `xml:"subCategory,attr"`
	Symbol         string `xml:"symbol,attr"`
	Description    string `xml:"description,attr"`
	ISIN           string `xml:"isin,attr"`
	TradeID        string `xml:"tradeID,attr"`
	TransactionID  string `xml:"transactionID,attr"`
	TradeDate      string `xml:"tradeDate,attr"`
	DateTime       string `xml:"dateTime,attr"`
	Quantity       string `xml:"quantity,attr"`
	TradePrice     string `xml:"tradePrice,attr"`
	Proceeds       string `xml:"proceeds,attr"`
	Commission     string `xml:"ibCommission,attr"`
	CommissionCcy  string `xml:"ibCommissionCurrency,attr"`
	BuySell        string `xml:"buySell,attr"`
	LevelOfDetail  string `xml:"levelOfDetail,attr"`
	TransactionTyp string `xml:"transactionType,attr"`
}

type flexCash struct {
	Currency      string `xml:"currency,attr"`
	FXRateToBase  string `xml:"fxRateToBase,attr"`
	AssetCategory string `xml:"assetCategory,attr"`
	Symbol        string `xml:"symbol,attr"`
	Description   string `xml:"description,attr"`
	ISIN          string `xml:"isin,attr"`
	DateTime      string `xml:"dateTime,attr"`
	SettleDate    string `xml:"settleDate,attr"`
	ReportDate    string `xml:"reportDate,attr"`
	Amount        string `xml:"amount,attr"`
	Type          string `xml:"type,attr"`
	TransactionID string `xml:"transactionID,attr"`
	LevelOfDetail string `xml:"levelOfDetail,attr"`
}

type flexCorporate struct {
	Currency      string `xml:"currency,attr"`
	FXRateToBase  string `xml:"fxRateToBase,attr"`
	AssetCategory string `xml:"assetCategory,attr"`
	Symbol        string `xml:"symbol,attr"`
	Description   string `xml:"description,attr"`
	ISIN          string `xml:"isin,attr"`
	DateTime      string `xml:"dateTime,attr"`
	ReportDate    string `xml:"reportDate,attr"`
	Quantity      string `xml:"quantity,attr"`
	Amount        string `xml:"amount,attr"`
	Type          string `xml:"type,attr"`
	TransactionID string `xml:"transactionID,attr"`
}

type flexOpen struct {
	Currency       string `xml:"currency,attr"`
	FXRateToBase   string `xml:"fxRateToBase,attr"`
	AssetCategory  string `xml:"assetCategory,attr"`
	SubCategory    string `xml:"subCategory,attr"`
	Symbol         string `xml:"symbol,attr"`
	Description    string `xml:"description,attr"`
	ISIN           string `xml:"isin,attr"`
	ReportDate     string `xml:"reportDate,attr"`
	MarkPrice      string `xml:"markPrice,attr"`
	Position       string `xml:"position,attr"`
	CostBasisMoney string `xml:"costBasisMoney,attr"`
	CostBasisPrice string `xml:"costBasisPrice,attr"`
	OpenDateTime   string `xml:"openDateTime,attr"`
	LevelOfDetail  string `xml:"levelOfDetail,attr"`
}

// ReadStatements reads a Flex response into its statements (invest.FeedReader): invest merges them
// (invest.MergeFlexStatements), stores the events and prices and reconciles the holdings. A
// response without statements is none and no error.
func ReadStatements(data []byte) ([]invest.FlexStatement, error) {
	var r flexResponse
	if err := xml.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
	}
	out := make([]invest.FlexStatement, 0, len(r.Statements))
	for _, st := range r.Statements {
		one := invest.FlexStatement{AccountRef: truncate(st.AccountID, 64)}
		one.From, _ = parseFlexDate(st.FromDate)
		one.To, _ = parseFlexDate(st.ToDate)
		if err := parseStatement(st, &one); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, nil
}

// parseStatement reads one statement into out.
func parseStatement(st flexStatement, out *invest.FlexStatement) error {
	add := func(e invest.NewEvent, at string) {
		out.Events = append(out.Events, invest.FlexEvent{Event: e, At: at})
	}
	price := func(p invest.NewPrice) { out.Prices = append(out.Prices, p) }
	base := "EUR"
	if st.AccountInfo != nil && st.AccountInfo.Currency != "" {
		base = strings.ToUpper(st.AccountInfo.Currency)
	}
	if base != "EUR" {
		return invest.ErrBaseCurrency
	}
	if missingFX(st, base) {
		return invest.ErrMissingFX
	}
	// b collects the instruments the row parsers name; they are handed on below.
	b := invest.Batch{}
	for _, s := range st.Securities {
		if invest.ValidISIN(s.ISIN) {
			b.AddInstrument(invest.InstrumentInfo{ISIN: s.ISIN, Symbol: truncate(s.Symbol, 32), Name: truncate(s.Description, 200),
				Currency: s.Currency, Kind: flexKind(s.AssetCategory, s.SubCategory)})
		}
	}
	for _, t := range st.Trades {
		if t.LevelOfDetail != "" && !strings.EqualFold(t.LevelOfDetail, "EXECUTION") {
			continue // ORDER / CLOSED_LOT rows repeat the executions
		}
		e, ok := flexTradeEvent(&b, t)
		if !ok {
			out.Trades.Skipped++
			continue
		}
		out.Trades.Read++
		add(e, t.DateTime)
	}
	for _, c := range st.Cash {
		if c.LevelOfDetail != "" && !strings.EqualFold(c.LevelOfDetail, "DETAIL") {
			continue
		}
		e, ok := flexCashEvent(&b, c)
		if !ok {
			out.Cash.Skipped++
			continue
		}
		out.Cash.Read++
		add(e, c.DateTime)
	}
	for _, c := range st.Corporate {
		e, ok := flexCorporateEvent(&b, c)
		if !ok {
			out.Corporate.Skipped++
			continue
		}
		out.Corporate.Read++
		add(e, c.DateTime)
	}
	// Open positions: SUMMARY rows when the query has them, otherwise the LOT rows added up per
	// ISIN (a query set to Lot detail only). A row in scope that cannot be read (no ISIN, no
	// quantity) makes the day's snapshot unreadable: an incomplete list must never look like
	// "the account holds nothing", which would book transfers out for everything.
	var snapDay time.Time
	if st.OpenPositions != nil {
		if d, ok := parseFlexDate(st.ToDate); ok {
			snapDay = d
		}
	}
	summary, lots := map[string]invest.HeldPosition{}, map[string]invest.HeldPosition{}
	hasSummary, badSummary, badLot := false, false, false
	for _, o := range st.open() {
		isSummary := o.LevelOfDetail == "" || strings.EqualFold(o.LevelOfDetail, "SUMMARY")
		isLot := strings.EqualFold(o.LevelOfDetail, "LOT")
		if !isSummary && !isLot {
			continue
		}
		switch strings.ToUpper(o.AssetCategory) {
		case "STK", "FUND", "BOND", "":
		default:
			continue // options, futures: not in scope (as for trades)
		}
		if isSummary {
			hasSummary = true
		}
		qty, okQ := parseDecimal(o.Position)
		fx, okF := fxOrOne(o.FXRateToBase)
		if !invest.ValidISIN(o.ISIN) || !okQ || !okF {
			if isLot {
				badLot = true
			} else {
				badSummary = true
			}
			continue
		}
		day, okD := parseFlexDate(o.ReportDate)
		if snapDay.IsZero() && st.OpenPositions != nil && okD {
			snapDay = day
		}
		mark, okP := parseDecimal(o.MarkPrice)
		if isSummary {
			out.Positions++
			b.AddInstrument(invest.InstrumentInfo{ISIN: o.ISIN, Symbol: truncate(o.Symbol, 32), Name: truncate(o.Description, 200),
				Currency: o.Currency, Kind: flexKind(o.AssetCategory, o.SubCategory)})
			if okD && okP {
				price(invest.NewPrice{ISIN: o.ISIN, AsOf: day, PriceEUR: mark.Mul(fx)})
			}
		}
		hp := invest.HeldPosition{ISIN: o.ISIN, Quantity: qty, Currency: strings.ToUpper(o.Currency), FX: fx, MarkPrice: mark,
			Description: truncate(o.Description, 300)}
		hp.CostMoney, _ = parseDecimal(o.CostBasisMoney)
		hp.CostPrice, _ = parseDecimal(o.CostBasisPrice)
		if d, ok := parseFlexDate(o.OpenDateTime); ok {
			hp.OpenDate = d
		}
		into := summary
		if isLot {
			into = lots
		}
		if cur, ok := into[o.ISIN]; ok { // several rows (long and short, or lots): add up
			cur.Quantity = cur.Quantity.Add(hp.Quantity)
			cur.CostMoney = cur.CostMoney.Add(hp.CostMoney)
			if !hp.OpenDate.IsZero() && (cur.OpenDate.IsZero() || hp.OpenDate.Before(cur.OpenDate)) {
				cur.OpenDate = hp.OpenDate
			}
			hp = cur
		}
		into[o.ISIN] = hp
	}
	if !hasSummary {
		// Lot detail only: the lots are the holdings; their marks are the day's prices.
		for isin, hp := range lots {
			summary[isin] = hp
			out.Positions++
			if !snapDay.IsZero() && hp.MarkPrice.IsPositive() {
				price(invest.NewPrice{ISIN: isin, AsOf: snapDay, PriceEUR: hp.MarkPrice.Mul(hp.FX)})
			}
		}
		for _, o := range st.open() {
			if hp, ok := lots[o.ISIN]; ok && strings.EqualFold(o.LevelOfDetail, "LOT") {
				b.AddInstrument(invest.InstrumentInfo{ISIN: hp.ISIN, Symbol: truncate(o.Symbol, 32), Name: truncate(o.Description, 200),
					Currency: o.Currency, Kind: flexKind(o.AssetCategory, o.SubCategory)})
			}
		}
	}
	unreadable := badSummary || (!hasSummary && badLot)
	if unreadable {
		out.UnreadablePositions++
	}
	out.Instruments = b.Instruments
	if !snapDay.IsZero() {
		out.Holdings = &invest.HoldingSnapshot{Day: snapDay, Positions: summary, Unreadable: unreadable}
	}
	return nil
}

func flexKind(category, sub string) invest.InstrumentKind {
	switch strings.ToUpper(category) {
	case "STK":
		if strings.EqualFold(sub, "ETF") {
			return invest.InstrumentETF
		}
		return invest.InstrumentStock
	case "FUND":
		return invest.InstrumentFund
	case "BOND":
		return invest.InstrumentBond
	}
	return invest.InstrumentOther
}

// missingFX reports a row in a currency other than base without an fxRateToBase.
func missingFX(st flexStatement, base string) bool {
	foreign := func(ccy, rate string) bool {
		ccy = strings.TrimSpace(ccy)
		return ccy != "" && !strings.EqualFold(ccy, base) && strings.TrimSpace(rate) == ""
	}
	for _, t := range st.Trades {
		if foreign(t.Currency, t.FXRateToBase) {
			return true
		}
	}
	for _, c := range st.Cash {
		if foreign(c.Currency, c.FXRateToBase) {
			return true
		}
	}
	for _, c := range st.Corporate {
		if foreign(c.Currency, c.FXRateToBase) {
			return true
		}
	}
	for _, o := range st.open() {
		if foreign(o.Currency, o.FXRateToBase) {
			return true
		}
	}
	return false
}

// fxOrOne parses a rate to base; empty is 1, which missingFX limits to base-currency rows.
func fxOrOne(s string) (decimal.Decimal, bool) {
	if strings.TrimSpace(s) == "" {
		return decimal.NewFromInt(1), true
	}
	d, ok := parseDecimal(s)
	return d, ok && d.IsPositive()
}

func flexTradeEvent(b *invest.Batch, t flexTrade) (invest.NewEvent, bool) {
	kind := invest.InstrumentKind("")
	switch strings.ToUpper(t.AssetCategory) {
	case "STK", "FUND", "BOND":
		kind = flexKind(t.AssetCategory, t.SubCategory)
	default:
		return invest.NewEvent{}, false // FX conversions (CASH), options, futures: not in scope
	}
	day, ok := parseFlexDate(firstNonEmpty(t.TradeDate, t.DateTime))
	qty, okQ := parseDecimal(t.Quantity)
	proceeds, okP := parseDecimal(t.Proceeds)
	fx, okF := fxOrOne(t.FXRateToBase)
	if !invest.ValidISIN(t.ISIN) || !ok || !okQ || !okP || !okF || qty.IsZero() {
		return invest.NewEvent{}, false
	}
	price, _ := parseDecimal(t.TradePrice)
	comm, _ := parseDecimal(t.Commission)
	fee := comm.Abs()
	feeEUR := fee.Mul(fx)
	if strings.EqualFold(t.CommissionCcy, "EUR") {
		feeEUR = fee
	}
	b.AddInstrument(invest.InstrumentInfo{ISIN: t.ISIN, Symbol: truncate(t.Symbol, 32), Name: truncate(t.Description, 200),
		Currency: t.Currency, Kind: kind})
	ek := invest.KindBuy
	if qty.IsNegative() || strings.HasPrefix(strings.ToUpper(t.BuySell), "SELL") {
		ek = invest.KindSell
	}
	id := firstNonEmpty(t.TransactionID, t.TradeID)
	if id == "" {
		return invest.NewEvent{}, false
	}
	return invest.NewEvent{
		ISIN: t.ISIN, Kind: ek, TradeDate: day, Quantity: qty.Abs(), Price: price, Currency: strings.ToUpper(t.Currency),
		Amount: proceeds, Fee: fee, FXRate: fx, AmountEUR: proceeds.Mul(fx).Round(2), FeeEUR: feeEUR.Round(2),
		Description: truncate(t.Description, 300), SourceID: "trade:" + id,
		Raw: map[string]string{"tradeID": t.TradeID, "transactionID": t.TransactionID, "buySell": t.BuySell,
			"quantity": t.Quantity, "tradePrice": t.TradePrice, "proceeds": t.Proceeds, "ibCommission": t.Commission,
			"currency": t.Currency, "fxRateToBase": t.FXRateToBase, "tradeDate": t.TradeDate},
	}, true
}

func flexCashEvent(b *invest.Batch, c flexCash) (invest.NewEvent, bool) {
	amount, okA := parseDecimal(c.Amount)
	fx, okF := fxOrOne(c.FXRateToBase)
	day, okD := parseFlexDate(firstNonEmpty(c.DateTime, c.SettleDate, c.ReportDate))
	if !okA || !okF || !okD || c.TransactionID == "" {
		return invest.NewEvent{}, false
	}
	var kind invest.EventKind
	switch t := strings.ToLower(c.Type); {
	case t == "dividends" || strings.HasPrefix(t, "payment in lieu"):
		kind = invest.KindDividend
	case t == "withholding tax":
		kind = invest.KindWithholding
	case strings.Contains(t, "interest"):
		kind = invest.KindInterest
	case strings.Contains(t, "fee") || strings.Contains(t, "commission"):
		kind = invest.KindFee
	case strings.HasPrefix(t, "deposits"):
		kind = invest.KindDeposit
		if amount.IsNegative() {
			kind = invest.KindWithdrawal
		}
	default:
		return invest.NewEvent{}, false
	}
	isin := ""
	if invest.ValidISIN(c.ISIN) {
		isin = c.ISIN
		b.AddInstrument(invest.InstrumentInfo{ISIN: c.ISIN, Symbol: truncate(c.Symbol, 32), Currency: c.Currency,
			Kind: flexKind(c.AssetCategory, "")})
	} else if kind == invest.KindDividend {
		return invest.NewEvent{}, false // a dividend must name its security
	}
	return invest.NewEvent{
		ISIN: isin, Kind: kind, TradeDate: day, Currency: strings.ToUpper(c.Currency), Amount: amount, FXRate: fx,
		AmountEUR: amount.Mul(fx).Round(2), Description: truncate(c.Description, 300), SourceID: "cash:" + c.TransactionID,
		Raw: map[string]string{"type": c.Type, "amount": c.Amount, "currency": c.Currency, "fxRateToBase": c.FXRateToBase,
			"dateTime": c.DateTime, "transactionID": c.TransactionID},
	}, true
}

func flexCorporateEvent(b *invest.Batch, c flexCorporate) (invest.NewEvent, bool) {
	day, okD := parseFlexDate(firstNonEmpty(c.DateTime, c.ReportDate))
	qty, _ := parseDecimal(c.Quantity)
	amount, _ := parseDecimal(c.Amount)
	fx, okF := fxOrOne(c.FXRateToBase)
	if !invest.ValidISIN(c.ISIN) || !okD || !okF || c.TransactionID == "" {
		return invest.NewEvent{}, false
	}
	b.AddInstrument(invest.InstrumentInfo{ISIN: c.ISIN, Symbol: truncate(c.Symbol, 32), Currency: c.Currency,
		Kind: flexKind(c.AssetCategory, "")})
	return invest.NewEvent{
		ISIN: c.ISIN, Kind: invest.KindCorporateAction, TradeDate: day, Quantity: qty, Currency: strings.ToUpper(firstNonEmpty(c.Currency, "EUR")),
		Amount: amount, FXRate: fx, AmountEUR: amount.Mul(fx).Round(2), Description: truncate(c.Description, 300),
		SourceID: "ca:" + c.TransactionID,
		Raw:      map[string]string{"type": c.Type, "quantity": c.Quantity, "amount": c.Amount, "transactionID": c.TransactionID},
	}, true
}

// parseFlexDate reads the date part of "20260115", "2026-01-15", "20260115;093000",
// "2026-01-15;09:30:00" and "2026-01-15, 09:30:00".
func parseFlexDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ";, T"); i >= 0 {
		s = s[:i]
	}
	for _, layout := range []string{"20060102", "2006-01-02", "01/02/2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// parseDecimal reads "1234.56", "1.234,56", "1,234.56", "-12,5" and "" (zero, false).
func parseDecimal(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, " ", ""))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" || s == "-" {
		return decimal.Zero, false
	}
	comma, dot := strings.LastIndex(s, ","), strings.LastIndex(s, ".")
	switch {
	case comma >= 0 && dot >= 0 && comma > dot:
		s = strings.ReplaceAll(s, ".", "")
		s = strings.Replace(s, ",", ".", 1)
	case comma >= 0 && dot >= 0:
		s = strings.ReplaceAll(s, ",", "")
	case comma >= 0:
		s = strings.Replace(s, ",", ".", 1)
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

func truncate(s string, n int) string {
	r := []rune(strings.ToValidUTF8(strings.TrimSpace(s), ""))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}
