package equateplus

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// The transaction history, «Transactions → Export» as CSV, and the release-confirmation layout
// (one row per vest with the shares sold to cover). EquatePlus publishes no specification: columns
// are found by header name with English and German aliases. A vest (release) is a row of every
// vested share at the market value at vest, sell-to-cover and other sales are sales, amounts in
// the plan's currency; invest converts them with the ECB rates of their days
// (invest.EquatePlusBatch).

var eqpColumns = map[string][]string{
	"date": {"date", "transaction date", "release date", "vest date", "vesting date", "trade date", "execution date",
		"datum", "transaktionsdatum", "freigabedatum", "ausführungsdatum"},
	"type":       {"type", "transaction type", "transaction", "activity", "event", "transaktionsart", "transaktion", "art", "vorgang"},
	"plan":       {"plan", "plan name", "plan type", "planname"},
	"instrument": {"instrument", "security", "share", "company", "instrument name", "security name", "wertpapier", "aktie"},
	"isin":       {"isin"},
	"qty": {"quantity", "number of shares", "shares", "units", "quantity released", "number of shares released",
		"shares released", "shares vested", "anzahl", "stück", "stueck", "anzahl aktien"},
	"price": {"price", "market price", "fair market value", "fmv", "share price", "release price", "vest price",
		"fmv per share", "market value per share", "execution price", "kurs", "marktpreis", "preis"},
	"currency": {"currency", "price currency", "währung", "waehrung"},
	"amount": {"amount", "value", "gross amount", "market value", "gross proceeds", "total value", "betrag",
		"bruttobetrag", "wert"},
	"fee":  {"fees", "fee", "commission", "charges", "gebühren", "gebühr", "gebuehren"},
	"tax":  {"tax", "taxes", "tax withheld", "steuer", "steuern"},
	"fx":   {"exchange rate", "fx rate", "wechselkurs"},
	"ref":  {"reference", "reference number", "transaction id", "transaction reference", "order id", "order reference", "id", "referenz"},
	"sold": {"shares sold", "shares sold to cover", "number of shares sold", "sold to cover", "verkaufte aktien"},
	"withheld": {"shares withheld", "shares withheld for tax", "withheld shares", "number of shares withheld",
		"einbehaltene aktien"},
	"saleP": {"sale price", "sell price", "selling price", "verkaufspreis", "verkaufskurs"},
}

// ReadHistory reads the transaction history («Transactions → Export» as CSV, or the
// release-confirmation layout); opt fills in what it leaves out.
func ReadHistory(data []byte, opt invest.EquatePlusOptions) (invest.EquatePlusFile, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: not UTF-8 text", invest.ErrBadFile)
	}
	firstLine, _, _ := bytes.Cut(data, []byte("\n"))
	r := csv.NewReader(bytes.NewReader(data))
	switch {
	case bytes.Count(firstLine, []byte(";")) > bytes.Count(firstLine, []byte(",")):
		r.Comma = ';'
	case bytes.Count(firstLine, []byte("\t")) > bytes.Count(firstLine, []byte(",")):
		r.Comma = '\t'
	}
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
	}
	col := eqpHeader(header)
	dateCol, ok := col["date"]
	if !ok {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: no date column", invest.ErrBadFile)
	}
	if _, ok := col["qty"]; !ok {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: no quantity column", invest.ErrBadFile)
	}
	_, hasType := col["type"]
	_, hasSold := col["sold"]
	_, hasWithheld := col["withheld"]
	if !hasType && !hasSold && !hasWithheld {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: no transaction type column", invest.ErrBadFile)
	}
	defISIN := strings.ToUpper(strings.TrimSpace(opt.ISIN))
	if defISIN != "" && !invest.ValidISIN(defISIN) {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: isin", invest.ErrInvalid)
	}
	defCurrency := strings.ToUpper(strings.TrimSpace(opt.Currency))
	if defCurrency == "" {
		defCurrency = "EUR"
	}
	if !currencyPattern.MatchString(defCurrency) {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: currency", invest.ErrInvalid)
	}
	var recs [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return invest.EquatePlusFile{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
		}
		recs = append(recs, rec)
	}
	order, err := slashOrder(opt.DateOrder, header, dateCol, r.Comma, recs)
	if err != nil {
		return invest.EquatePlusFile{}, err
	}
	var out invest.EquatePlusFile
	seen := map[string]int{}
	missingISIN := false
	for _, rec := range recs {
		if blankRecord(rec) {
			continue
		}
		get := func(k string) string {
			if i, ok := col[k]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		rows, ok, noISIN := eqpRows(get, hasType, defISIN, opt.Name, defCurrency, order)
		if noISIN {
			missingISIN = true
		}
		if !ok {
			out.Skipped++
			continue
		}
		sum := sha256.Sum256([]byte(strings.Join(rec, "\x1f")))
		key := hex.EncodeToString(sum[:12])
		seen[key]++
		for i := range rows {
			if rows[i].SourceID == "" {
				rows[i].SourceID = fmt.Sprintf("%srow:%s:%d", rows[i].Kind.SourcePrefix(), key, seen[key])
			}
		}
		out.Rows = append(out.Rows, rows...)
	}
	if len(out.Rows) == 0 {
		if missingISIN {
			return invest.EquatePlusFile{}, fmt.Errorf("%w: the file names no ISIN; give the plan's ISIN", invest.ErrInvalid)
		}
		if out.Skipped == 0 {
			return invest.EquatePlusFile{}, fmt.Errorf("%w: no rows", invest.ErrBadFile)
		}
	}
	// FIFO needs oldest first, and on one day the vest before the sales of its shares (the file's
	// order otherwise: the sort is stable).
	slices.SortStableFunc(out.Rows, func(a, b invest.EquatePlusRow) int {
		if c := a.Date.Compare(b.Date); c != 0 {
			return c
		}
		return eqpOrder(a.Kind) - eqpOrder(b.Kind)
	})
	return out, nil
}

func blankRecord(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

var (
	spaceRun    = regexp.MustCompile(`[\s_]+`)
	parenNoteRe = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
)

func eqpHeader(header []string) map[string]int {
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(spaceRun.ReplaceAllString(h, " ")))
		h = strings.TrimSuffix(strings.TrimSuffix(h, ":"), " ")
		// «Date (MM/DD/YYYY)», «Price (USD)»: the name without its parenthesised note.
		h = strings.TrimSpace(parenNoteRe.ReplaceAllString(h, ""))
		for key, aliases := range eqpColumns {
			if _, done := col[key]; done {
				continue
			}
			if slices.Contains(aliases, h) {
				col[key] = i
			}
		}
	}
	return col
}

func eqpOrder(k invest.PlanRowKind) int {
	switch k {
	case invest.PlanVest, invest.PlanPurchase:
		return 0
	case invest.PlanSellToCover, invest.PlanWithhold:
		return 1
	case invest.PlanSell:
		return 2
	}
	return 3
}

// vestWordRe is «vest», «vested», «vesting» as a word of a transaction type.
var vestWordRe = regexp.MustCompile(`\bvest(?:ed|ing|s)?\b`)

// eqpTypeKind maps the transaction type; ok is false for rows that are no event of the depot
// (grants, forfeitures, cancellations, cash movements).
func eqpTypeKind(t string) (invest.PlanRowKind, bool) {
	t = strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(t, "-", " ")), " "))
	has := func(ws ...string) bool {
		for _, w := range ws {
			if strings.Contains(t, w) {
				return true
			}
		}
		return false
	}
	switch {
	case t == "":
		return "", false
	case has("cancel", "storn", "lapse", "forfeit", "verfall"):
		return "", false
	case has("shares withheld", "share withholding", "withheld for tax", "withhold to cover", "withheld to cover",
		"net settlement", "net share settlement", "aktieneinbehalt", "einbehaltene aktien", "einbehalt") && !has("dividend"):
		// Net settlement: the plan kept shares for the tax instead of selling them (before
		// «release»: «Release – shares withheld» is the withholding, not the vest).
		return invest.PlanWithhold, true
	case has("sell to cover", "sale for tax", "sell for tax", "sold for tax", "tax sale", "sale to cover",
		"sold to cover", "steuerdeckung", "verkauf zur steuer", "verkauf für steuer"):
		return invest.PlanSellToCover, true
	case has("release", "freigabe", "unverfallbar") || vestWordRe.MatchString(t):
		// «Award release» is a vest; «vest» only as a word («reinvestment» is none).
		return invest.PlanVest, true
	case has("grant", "award", "allocation", "zuteilung", "zusage"):
		return "", false
	case has("purchase", "espp", "kauf") && !has("verkauf"):
		return invest.PlanPurchase, true
	case has("sell", "sale", "verkauf"):
		return invest.PlanSell, true
	case has("dividend"):
		return invest.PlanDividend, true
	case has("transfer in", "deposit", "einlieferung", "einbuchung"):
		return "", false // shares arriving from elsewhere: no plan event R133 or FIFO reads
	case has("transfer", "withdraw", "übertrag", "uebertrag", "delivery", "lieferung"):
		return invest.PlanTransferOut, true
	}
	return "", false
}

// eqpRows reads one record: one event, or for a release-confirmation row the vest and its
// sell-to-cover sale. noISIN reports a share event dropped for want of an ISIN.
func eqpRows(get func(string) string, hasType bool, defISIN, defName, defCurrency, order string) (rows []invest.EquatePlusRow, ok, noISIN bool) {
	kind := invest.PlanVest
	if hasType {
		k, known := eqpTypeKind(get("type"))
		if !known {
			return nil, false, false
		}
		kind = k
	}
	day, ok := parseEQPDateOrder(get("date"), order)
	if !ok {
		return nil, false, false
	}
	isin := strings.ToUpper(get("isin"))
	if isin == "" || !invest.ValidISIN(isin) {
		isin = defISIN
	}
	if isin == "" {
		return nil, false, true
	}
	name := truncate(firstNonEmpty(get("instrument"), defName, get("plan")), 200)
	currency := strings.ToUpper(firstNonEmpty(eqpCurrency(get("currency")), eqpCurrencyOf(get("price")), eqpCurrencyOf(get("amount")), defCurrency))
	if !currencyPattern.MatchString(currency) {
		return nil, false, false
	}
	qty, _ := eqpNumber(get("qty"))
	qty = qty.Abs()
	price, _ := eqpNumber(get("price"))
	price = price.Abs()
	amount, hasAmount := eqpNumber(get("amount"))
	amount = amount.Abs()
	fee, _ := eqpNumber(get("fee"))
	fee = fee.Abs()
	if !qty.IsPositive() && kind != invest.PlanDividend {
		return nil, false, false
	}
	switch {
	case price.IsPositive() && !hasAmount:
		amount = qty.Mul(price).Round(2)
	case !price.IsPositive() && hasAmount && qty.IsPositive():
		price = amount.Div(qty).Round(8)
	}
	if kind == invest.PlanVest || kind == invest.PlanPurchase {
		// The cost is the market value of every vested share; a gross amount column of a vest row
		// may already be net of the shares sold, so the price decides when it is printed.
		if price.IsPositive() {
			amount = qty.Mul(price).Round(2)
		}
	}
	if !amount.IsPositive() && kind != invest.PlanTransferOut && kind != invest.PlanWithhold {
		return nil, false, false
	}
	ref := truncate(get("ref"), 150)
	raw := map[string]string{"date": get("date"), "type": get("type"), "plan": get("plan"), "quantity": get("qty"),
		"price": get("price"), "currency": get("currency"), "amount": get("amount"), "fee": get("fee"), "tax": get("tax"),
		"exchange_rate": get("fx"), "reference": ref}
	base := invest.EquatePlusRow{Kind: kind, Date: day, ISIN: isin, Name: name, Plan: truncate(get("plan"), 100), Quantity: qty,
		Price: price, Currency: currency, Amount: amount, Fee: fee, Raw: raw}
	if ref != "" {
		base.SourceID = kind.SourcePrefix() + ref
	}
	rows = append(rows, base)
	if sold, ok := eqpNumber(get("sold")); ok && sold.Abs().IsPositive() && (kind == invest.PlanVest || kind == invest.PlanPurchase) {
		sold = sold.Abs()
		if sold.GreaterThan(qty) {
			return nil, false, false
		}
		sp, ok := eqpNumber(get("saleP"))
		if !ok || !sp.IsPositive() {
			sp = price
		}
		sale := invest.EquatePlusRow{Kind: invest.PlanSellToCover, Date: day, ISIN: isin, Name: name, Plan: base.Plan, Quantity: sold,
			Price: sp.Abs(), Currency: currency, Amount: sold.Mul(sp.Abs()).Round(2),
			Raw: map[string]string{"date": get("date"), "shares_sold": get("sold"), "sale_price": get("saleP"), "reference": ref}}
		if ref != "" {
			sale.SourceID = invest.SellToCoverSourcePrefix + ref
		}
		if sale.Amount.IsPositive() {
			rows = append(rows, sale)
		}
	}
	if wh, ok := eqpNumber(get("withheld")); ok && wh.Abs().IsPositive() && (kind == invest.PlanVest || kind == invest.PlanPurchase) {
		wh = wh.Abs()
		if wh.GreaterThan(qty) {
			return nil, false, false
		}
		w := invest.EquatePlusRow{Kind: invest.PlanWithhold, Date: day, ISIN: isin, Name: name, Plan: base.Plan, Quantity: wh, Price: price,
			Currency: currency, Amount: wh.Mul(price).Round(2),
			Raw: map[string]string{"date": get("date"), "shares_withheld": get("withheld"), "reference": ref}}
		if ref != "" {
			w.SourceID = invest.WithholdSourcePrefix + ref
		}
		rows = append(rows, w)
	}
	return rows, true, false
}

var (
	currencyWordRe = regexp.MustCompile(`\b([A-Z]{3})\b`)
	numberCleanRe  = regexp.MustCompile(`[^0-9,.\-]`)
)

// eqpCurrency is a currency cell («USD», «US$» aside).
func eqpCurrency(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	switch s {
	case "$", "US$":
		return "USD"
	case "€":
		return "EUR"
	case "£":
		return "GBP"
	}
	if currencyPattern.MatchString(s) {
		return s
	}
	return ""
}

// eqpCurrencyOf is a currency printed inside an amount («USD 123.45», «123,45 €»).
func eqpCurrencyOf(s string) string {
	switch {
	case strings.Contains(s, "€"):
		return "EUR"
	case strings.Contains(s, "$"):
		return "USD"
	case strings.Contains(s, "£"):
		return "GBP"
	}
	if m := currencyWordRe.FindStringSubmatch(strings.ToUpper(s)); m != nil && currencyPattern.MatchString(m[1]) {
		return m[1]
	}
	return ""
}

// eqpNumber reads a number with any currency sign or code around it.
func eqpNumber(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")")
	s = numberCleanRe.ReplaceAllString(s, "")
	d, ok := parseDecimal(s)
	if ok && neg {
		d = d.Neg()
	}
	return d, ok
}

var monthAbbr = map[string]time.Month{"jan": 1, "feb": 2, "mar": 3, "mär": 3, "apr": 4, "may": 5, "mai": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "okt": 10, "nov": 11, "dec": 12, "dez": 12}

var (
	dayMonYearRe = regexp.MustCompile(`^(\d{1,2})[\s\-.]+([A-Za-zä]{3})[A-Za-zä]*\.?[\s\-.]+(\d{4})`)
	monDayYearRe = regexp.MustCompile(`^([A-Za-zä]{3})[A-Za-zä]*\.?\s+(\d{1,2}),?\s+(\d{4})`)
	slashDateRe  = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})`)
)

// slashOrder decides the order of day and month in the file's slash dates. The rows decide when
// one has a part above 12 (31/12/2026 is day first, 12/31/2026 month first) — both kinds in one
// file is an error; then the caller's choice; then the export's locale: a header that spells the
// format («Date (MM/DD/YYYY)»), German column names or the semicolon a German locale exports with
// mean day first. A file whose slash dates stay ambiguous (03/04/2026) is rejected: a wrong vest or
// sale date moves the ECB rate, the FIFO order and even the tax year (§20 Abs. 4 S. 1 EStG converts
// at the days of acquisition and sale), so it is not guessed.
func slashOrder(choice string, header []string, dateCol int, comma rune, recs [][]string) (string, error) {
	if choice != "" && choice != invest.DateDMY && choice != invest.DateMDY {
		return "", fmt.Errorf("%w: date order %q (use %s or %s)", invest.ErrInvalid, choice, invest.DateDMY, invest.DateMDY)
	}
	dayFirst, monthFirst, ambiguous := "", "", ""
	for _, rec := range recs {
		if dateCol >= len(rec) {
			continue
		}
		cell := strings.TrimSpace(rec[dateCol])
		m := slashDateRe.FindStringSubmatch(cell)
		if m == nil {
			continue
		}
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		switch {
		case a > 12 && b <= 12:
			dayFirst = cmp.Or(dayFirst, cell)
		case b > 12 && a <= 12:
			monthFirst = cmp.Or(monthFirst, cell)
		case a != b:
			ambiguous = cmp.Or(ambiguous, cell)
		}
	}
	switch {
	case dayFirst != "" && monthFirst != "":
		return "", fmt.Errorf("%w: the file mixes day-first (%s) and month-first (%s) dates", invest.ErrBadFile, dayFirst, monthFirst)
	case dayFirst != "":
		if choice == invest.DateMDY {
			return "", fmt.Errorf("%w: %s cannot be month first", invest.ErrInvalid, dayFirst)
		}
		return invest.DateDMY, nil
	case monthFirst != "":
		if choice == invest.DateDMY {
			return "", fmt.Errorf("%w: %s cannot be day first", invest.ErrInvalid, monthFirst)
		}
		return invest.DateMDY, nil
	case choice != "":
		return choice, nil
	}
	if o := headerDateOrder(header, dateCol, comma); o != "" {
		return o, nil
	}
	if ambiguous != "" {
		return "", fmt.Errorf("%w: dates like %s can be read day first or month first; export with another date format "+
			"(31 Dec 2026, 31.12.2026) or give the date order (%s or %s)", invest.ErrInvalid, ambiguous, invest.DateDMY, invest.DateMDY)
	}
	return invest.DateDMY, nil // no ambiguous slash date in the file
}

// germanHeaders are column names only a German export prints (eqpColumns' German aliases).
var germanHeaders = []string{"datum", "transaktionsdatum", "freigabedatum", "ausführungsdatum", "transaktionsart",
	"transaktion", "vorgang", "planname", "wertpapier", "aktie", "anzahl", "stück", "stueck", "anzahl aktien", "kurs",
	"marktpreis", "preis", "währung", "waehrung", "betrag", "bruttobetrag", "wert", "gebühren", "gebühr", "gebuehren",
	"steuer", "steuern", "wechselkurs", "referenz", "verkaufte aktien", "verkaufspreis", "verkaufskurs", "einbehaltene aktien"}

// headerDateOrder is the date order the export's header implies ("" = none): a format spelled in
// the date column's name, German column names, or a semicolon-separated (German locale) export.
func headerDateOrder(header []string, dateCol int, comma rune) string {
	if dateCol < len(header) {
		h := strings.ToLower(header[dateCol])
		switch {
		case strings.Contains(h, "dd/mm") || strings.Contains(h, "tt/mm") || strings.Contains(h, "tt.mm"):
			return invest.DateDMY
		case strings.Contains(h, "mm/dd"):
			return invest.DateMDY
		}
	}
	for _, h := range header {
		h = strings.ToLower(strings.TrimSpace(spaceRun.ReplaceAllString(h, " ")))
		if slices.Contains(germanHeaders, strings.TrimSuffix(h, ":")) {
			return invest.DateDMY
		}
	}
	if comma == ';' {
		return invest.DateDMY
	}
	return ""
}

// parseISOOrDottedDate reads the first ten characters as 2026-12-31 or 31.12.2026.
func parseISOOrDottedDate(s string) (time.Time, bool) {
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

// parseEQPDate reads a date with slash dates day first (parseEQPDateOrder).
func parseEQPDate(s string) (time.Time, bool) { return parseEQPDateOrder(s, "") }

// parseEQPDateOrder reads ISO, German (31.12.2026), slashes (in order; invest.DateDMY when ""; a part
// above 12 is the day whatever the order) and month names (31 Dec 2026, Dec 31, 2026).
func parseEQPDateOrder(s, order string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if t, ok := parseISOOrDottedDate(s); ok {
		return t, true
	}
	civil := func(y, m, d int) (time.Time, bool) {
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if t.Year() != y || int(t.Month()) != m || t.Day() != d {
			return time.Time{}, false
		}
		return t, true
	}
	if m := slashDateRe.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		if (order == invest.DateMDY && mo <= 12) || (mo > 12 && d <= 12) {
			d, mo = mo, d // a US export (12/31/2026): month first
		}
		return civil(y, mo, d)
	}
	if m := dayMonYearRe.FindStringSubmatch(s); m != nil {
		mo, ok := monthAbbr[strings.ToLower(m[2])]
		if !ok {
			return time.Time{}, false
		}
		d, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[3])
		return civil(y, int(mo), d)
	}
	if m := monDayYearRe.FindStringSubmatch(s); m != nil {
		mo, ok := monthAbbr[strings.ToLower(m[1])]
		if !ok {
			return time.Time{}, false
		}
		d, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		return civil(y, int(mo), d)
	}
	return time.Time{}, false
}
