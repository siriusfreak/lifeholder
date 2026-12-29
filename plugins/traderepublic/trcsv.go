package traderepublic

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// Trade Republic "Transaktionsexport" (Profil → Kontoauszüge → Transaktionsexport, since April
// 2026): one CSV for depot and cash, comma separated and quoted, ISO dates, dot decimals, a
// category (CASH, TRADING, DELIVERY, CORPORATE_ACTION, ...) and a type (BUY, SELL, DIVIDEND,
// DISTRIBUTION, INTEREST_PAYMENT, TAX_OPTIMIZATION, CARD_TRANSACTION, ...). TR publishes no
// specification: columns are found by header name with German and English aliases, and the
// mapping below is what public importers (Portfolio Performance forum) observed. Rows that are not
// investment events (card payments, transfers between own accounts) are counted as skipped.
//
// Amounts are cash effects in the account currency (EUR); a row in another currency is skipped
// rather than converted with a guessed rate convention.

var trColumns = map[string][]string{
	"datetime": {"datetime", "timestamp", "zeitpunkt"},
	"date":     {"date", "datum", "booking_date", "buchungsdatum"},
	"category": {"category", "kategorie"},
	"type":     {"type", "typ", "transaction_type", "transaktionstyp", "art"},
	"isin":     {"isin", "symbol"},
	"name":     {"name", "asset_name", "wertpapier", "instrument"},
	"shares":   {"shares", "quantity", "anzahl", "stück", "stueck"},
	"price":    {"price", "kurs", "preis"},
	"amount":   {"amount", "betrag"},
	"fee":      {"fee", "fees", "gebühr", "gebühren", "gebuehr"},
	"tax":      {"tax", "taxes", "steuer", "steuern"},
	"currency": {"currency", "währung", "waehrung"},
	"asset":    {"asset_class", "assetclass", "anlageklasse"},
	"desc":     {"description", "beschreibung"},
	"id":       {"transaction_id", "transaktions_id", "transaktions-id", "id", "reference", "referenz"},
}

// Parse reads a Transaktionsexport into one batch (invest.StatementReader).
func Parse(data []byte) (invest.Batch, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return invest.Batch{}, fmt.Errorf("%w: not UTF-8 text", invest.ErrBadFile)
	}
	firstLine, _, _ := bytes.Cut(data, []byte("\n"))
	r := csv.NewReader(bytes.NewReader(data))
	if bytes.Count(firstLine, []byte(";")) > bytes.Count(firstLine, []byte(",")) {
		r.Comma = ';'
	}
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return invest.Batch{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
	}
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(h))
		for key, aliases := range trColumns {
			if _, done := col[key]; done {
				continue
			}
			for _, a := range aliases {
				if h == a {
					col[key] = i
				}
			}
		}
	}
	if _, ok := col["type"]; !ok {
		return invest.Batch{}, fmt.Errorf("%w: no type column", invest.ErrBadFile)
	}
	if _, ok := col["amount"]; !ok {
		return invest.Batch{}, fmt.Errorf("%w: no amount column", invest.ErrBadFile)
	}
	_, hasDate := col["date"]
	_, hasDateTime := col["datetime"]
	if !hasDate && !hasDateTime {
		return invest.Batch{}, fmt.Errorf("%w: no date column", invest.ErrBadFile)
	}

	b := invest.Batch{Broker: invest.BrokerTradeRepublic, BaseCurrency: "EUR"}
	type row struct {
		e  invest.NewEvent
		at string
	}
	var rows []row
	seen := map[string]int{}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return invest.Batch{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
		}
		get := func(k string) string {
			if i, ok := col[k]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		e, ok := trEvent(&b, get)
		if !ok {
			b.Skipped++
			continue
		}
		if e.SourceID == "" {
			// No id column: the row's content is its identity; identical rows (two equal savings
			// plan executions) are told apart by their position among equals.
			sum := sha256.Sum256([]byte(strings.Join(rec, "\x1f")))
			key := hex.EncodeToString(sum[:12])
			seen[key]++
			e.SourceID = fmt.Sprintf("row:%s:%d", key, seen[key])
		}
		rows = append(rows, row{e: e, at: get("datetime")})
	}
	// Exports list newest first; FIFO needs oldest first. Without a time column, same-day rows
	// keep their file order under the stable sort, so a newest-first file is reversed first:
	// otherwise a buy and a sell of one day would be booked sell first.
	if len(rows) > 1 && rows[0].e.TradeDate.After(rows[len(rows)-1].e.TradeDate) {
		slices.Reverse(rows)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].e.TradeDate.Equal(rows[j].e.TradeDate) {
			return rows[i].e.TradeDate.Before(rows[j].e.TradeDate)
		}
		return rows[i].at < rows[j].at
	})
	for _, rw := range rows {
		b.Events = append(b.Events, rw.e)
	}
	if len(b.Events) == 0 && b.Skipped == 0 {
		return invest.Batch{}, fmt.Errorf("%w: no rows", invest.ErrBadFile)
	}
	return b, nil
}

// trKind maps category/type to an event kind; ok is false for rows that are not investment events.
func trKind(category, typ string) (invest.EventKind, bool) {
	t := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(typ), " ", "_"))
	c := strings.ToUpper(strings.TrimSpace(category))
	switch {
	case strings.Contains(t, "CANCEL"):
		return "", false
	case strings.Contains(t, "VORAB"):
		return invest.KindVorabpauschale, true
	case t == "BUY" || t == "KAUF" || t == "SAVINGS_PLAN" || t == "SPARPLAN" || t == "SAVEBACK" || t == "ROUND_UP":
		return invest.KindBuy, true
	case t == "SELL" || t == "VERKAUF":
		return invest.KindSell, true
	case t == "DIVIDEND" || t == "DIVIDENDE" || t == "DISTRIBUTION" || t == "AUSSCHÜTTUNG" || t == "AUSSCHUETTUNG":
		return invest.KindDividend, true
	case strings.HasPrefix(t, "INTEREST") || t == "ZINSEN" || t == "ZINSZAHLUNG":
		return invest.KindInterest, true
	case strings.HasPrefix(t, "TAX") || strings.HasPrefix(t, "STEUER"):
		return invest.KindTax, true
	case t == "DEPOSIT" || t == "EINZAHLUNG":
		return invest.KindDeposit, true
	case t == "WITHDRAWAL" || t == "AUSZAHLUNG":
		return invest.KindWithdrawal, true
	case c == "TRADING" && strings.HasSuffix(t, "_FEE"):
		return invest.KindFee, true
	}
	return "", false
}

func trEvent(b *invest.Batch, get func(string) string) (invest.NewEvent, bool) {
	kind, ok := trKind(get("category"), get("type"))
	if !ok {
		return invest.NewEvent{}, false
	}
	day, ok := parseTRDate(firstNonEmpty(get("date"), get("datetime")))
	if !ok {
		return invest.NewEvent{}, false
	}
	currency := strings.ToUpper(firstNonEmpty(get("currency"), "EUR"))
	if currency != "EUR" {
		return invest.NewEvent{}, false
	}
	amount, ok := parseDecimal(get("amount"))
	if !ok {
		return invest.NewEvent{}, false
	}
	qty, _ := parseDecimal(get("shares"))
	qty = qty.Abs()
	price, _ := parseDecimal(get("price"))
	fee, _ := parseDecimal(get("fee"))
	tax, _ := parseDecimal(get("tax"))
	isin := strings.ToUpper(get("isin"))
	if isin != "" && !invest.ValidISIN(isin) {
		isin = ""
	}
	instKind, ok := trAssetKind(get("asset"), get("name"))
	if !ok {
		return invest.NewEvent{}, false // crypto: §23 EStG, not capital income
	}
	if kind == invest.KindTax {
		tax = decimal.Zero // the amount is the tax; a filled tax column would count it twice
	}
	switch kind {
	case invest.KindBuy:
		amount = amount.Abs().Neg()
	case invest.KindSell, invest.KindDeposit:
		amount = amount.Abs()
	case invest.KindWithdrawal, invest.KindFee:
		amount = amount.Abs().Neg()
	}
	if (kind == invest.KindBuy || kind == invest.KindSell) && (isin == "" || !qty.IsPositive()) {
		return invest.NewEvent{}, false
	}
	if (kind == invest.KindDividend || kind == invest.KindVorabpauschale) && isin == "" {
		return invest.NewEvent{}, false
	}
	if isin != "" {
		b.AddInstrument(invest.InstrumentInfo{ISIN: isin, Name: truncate(get("name"), 200), Currency: "EUR", Kind: instKind})
	}
	one := decimal.NewFromInt(1)
	return invest.NewEvent{
		ISIN: isin, Kind: kind, TradeDate: day, Quantity: qty, Price: price, Currency: "EUR",
		Amount: amount, Fee: fee.Abs(), FXRate: one, AmountEUR: amount.Round(2), FeeEUR: fee.Abs().Round(2),
		// The tax column is a cash effect like the amount: negative = withheld, positive = refund.
		TaxEUR:      tax.Round(2),
		Description: truncate(firstNonEmpty(get("desc"), get("name")), 300),
		SourceID:    truncate(get("id"), 200),
		Raw: map[string]string{"datetime": get("datetime"), "date": get("date"), "category": get("category"),
			"type": get("type"), "isin": get("isin"), "shares": get("shares"), "price": get("price"),
			"amount": get("amount"), "fee": get("fee"), "tax": get("tax"), "currency": get("currency"), "id": get("id")},
	}, true
}

// trAssetKind maps the asset class column (STOCK, FUND, ETF, BOND, CRYPTO, ...); without it the
// name decides between ETF and "other" (the user classifies it). ok is false for crypto.
func trAssetKind(asset, name string) (invest.InstrumentKind, bool) {
	switch strings.ToUpper(strings.TrimSpace(asset)) {
	case "STOCK", "SHARE", "AKTIE", "EQUITY":
		return invest.InstrumentStock, true
	case "ETF", "ETP":
		return invest.InstrumentETF, true
	case "FUND", "FONDS":
		return invest.InstrumentFund, true
	case "BOND", "ANLEIHE":
		return invest.InstrumentBond, true
	case "CRYPTO", "KRYPTO":
		return "", false
	}
	n := strings.ToUpper(name)
	if strings.Contains(n, "ETF") || strings.Contains(n, "UCITS") {
		return invest.InstrumentETF, true
	}
	return invest.InstrumentOther, true
}

func parseTRDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return t, true
		}
		if t, err := time.Parse("02.01.2006", s[:10]); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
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

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
