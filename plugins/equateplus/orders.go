package equateplus

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/xuri/excelize/v2"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// The «Completed transactions» export (CompletedTransactions_<user id>.xlsx, §9.75): the plan's own
// record of every order — vests delivered or sold to cover, transfers out, sales. A sheet of
// metadata rows (participant, user id, as-of date), then the header
//
//	Order reference | Date | Order type | Quantity | Status | Execution price | Instrument |
//	Product type | Strike price / cost basis | Taxes withheld | Fees | Net proceeds | Net units |
//	Foreign exchange currency | Foreign exchange rate | Net proceeds after foreign exchange
//
// Dates are Excel serial numbers with a time of day; empty cells are left out of the sheet (rows
// are sparse, so cells are read by their reference, not their position). invest books the orders
// (vests matched with the payslips, transfers out as the confirmation would).

// eqpXLSXLimits bound what an upload may inflate to (see calendar's xlsxLimits).
var eqpXLSXLimits = excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 16 << 20}

// maxPlanOrders bounds the rows of one export.
const maxPlanOrders = 5000

var orderColumns = map[string]string{
	"order reference": "ref", "date": "date", "order type": "type", "quantity": "qty", "status": "status",
	"execution price": "price", "instrument": "instrument", "product type": "product",
	"strike price / cost basis": "cost", "taxes withheld": "tax", "fees": "fees", "net proceeds": "net",
	"net units": "units", "foreign exchange currency": "fxccy", "foreign exchange rate": "fxrate",
	"net proceeds after foreign exchange": "netfx",
}

// IsWorkbook reports whether data is a zip (an xlsx) — the only spreadsheet the EquatePlus import
// reads.
func IsWorkbook(data []byte) bool { return bytes.HasPrefix(data, []byte("PK\x03\x04")) }

// orderKind maps an order type ("" for none booked).
func orderKind(t string) string {
	t = strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(t)), " "))
	switch {
	case strings.Contains(t, "sell to cover"), strings.Contains(t, "sell to pay"):
		return invest.OrderSellToCover
	case t == "delivery", strings.Contains(t, "release"), vestWordRe.MatchString(t):
		return invest.OrderDelivery
	case strings.Contains(t, "transfer"), strings.Contains(t, "withdraw"):
		return invest.OrderTransfer
	case strings.Contains(t, "purchase"), t == "buy":
		return invest.OrderPurchase
	case strings.HasPrefix(t, "sell"), strings.Contains(t, "sale"), strings.Contains(t, "market order"),
		strings.Contains(t, "limit order"):
		return invest.OrderSell
	}
	return ""
}

// excelDay reads an Excel serial day (time of day dropped) or a printed date.
func excelDay(s string, date1904 bool) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		// Serials before 1 March 1900 (61) count Excel's 29 February 1900: none is a plan date.
		if f < 61 || f > 200000 {
			return time.Time{}, false
		}
		base := time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC)
		if date1904 {
			base = time.Date(1904, time.January, 1, 0, 0, 0, 0, time.UTC)
		}
		return base.AddDate(0, 0, int(math.Floor(f))), true
	}
	return parseEQPDate(s)
}

// xlsxNumber reads a raw numeric cell ("120.0", "0.83") or a printed amount.
func xlsxNumber(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, false
	}
	if d, err := decimal.NewFromString(s); err == nil {
		return d, true
	}
	if d, ok := allocNumber(s); ok {
		return d, true
	}
	return eqpNumber(s)
}

// ReadOrders reads a «Completed transactions» export: its orders, oldest first.
func ReadOrders(data []byte) ([]invest.EquatePlusOrder, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), eqpXLSXLimits)
	if err != nil {
		return nil, fmt.Errorf("%w: not a readable XLSX", invest.ErrBadFile)
	}
	defer func() { _ = f.Close() }()
	date1904 := false
	if p, err := f.GetWorkbookProps(); err == nil && p.Date1904 != nil {
		date1904 = *p.Date1904
	}
	for _, sheet := range f.GetSheetList() {
		rows, err := f.GetRows(sheet, excelize.Options{RawCellValue: true})
		if err != nil {
			return nil, fmt.Errorf("%w: XLSX", invest.ErrBadFile)
		}
		if len(rows) > maxPlanOrders+20 {
			return nil, fmt.Errorf("%w: more than %d rows", invest.ErrBadFile, maxPlanOrders)
		}
		col := map[string]int{}
		var out []invest.EquatePlusOrder
		for _, row := range rows {
			if len(col) == 0 {
				c := map[string]int{}
				for i, h := range row {
					if k, ok := orderColumns[strings.ToLower(strings.Join(strings.Fields(h), " "))]; ok {
						c[k] = i
					}
				}
				_, ref := c["ref"]
				_, typ := c["type"]
				_, day := c["date"]
				_, qty := c["qty"]
				if ref && typ && day && qty {
					col = c
				}
				continue
			}
			get := func(k string) string {
				if i, ok := col[k]; ok && i < len(row) {
					return strings.TrimSpace(row[i])
				}
				return ""
			}
			if get("ref") == "" && get("type") == "" {
				continue
			}
			o := invest.EquatePlusOrder{Reference: truncate(get("ref"), 100), Type: truncate(get("type"), 60), Status: truncate(get("status"), 40),
				Instrument: truncate(get("instrument"), 200), Product: truncate(get("product"), 100), FXCurrency: get("fxccy")}
			o.Kind = orderKind(o.Type)
			day, ok := excelDay(get("date"), date1904)
			if !ok {
				return nil, fmt.Errorf("%w: date %q of order %q", invest.ErrBadFile, get("date"), o.Reference)
			}
			o.Date = day
			if o.Quantity, ok = xlsxNumber(get("qty")); !ok && o.Kind != "" {
				return nil, fmt.Errorf("%w: quantity of order %q", invest.ErrBadFile, o.Reference)
			}
			o.Quantity = o.Quantity.Abs()
			if u, ok := xlsxNumber(get("units")); ok {
				u = u.Abs()
				o.NetUnits = &u
			}
			o.Price, _ = xlsxNumber(get("price"))
			o.CostBasis, _ = xlsxNumber(get("cost"))
			o.Tax, _ = xlsxNumber(get("tax"))
			o.Fees, _ = xlsxNumber(get("fees"))
			o.NetProceeds, _ = xlsxNumber(get("net"))
			o.FXRate, _ = xlsxNumber(get("fxrate"))
			o.NetProceedsFX, _ = xlsxNumber(get("netfx"))
			o.Price, o.Tax, o.Fees = o.Price.Abs(), o.Tax.Abs(), o.Fees.Abs()
			if o.NetUnits != nil && o.NetUnits.GreaterThan(o.Quantity) {
				return nil, fmt.Errorf("%w: net units above the quantity of order %q", invest.ErrBadFile, o.Reference)
			}
			out = append(out, o)
			if len(out) > maxPlanOrders {
				return nil, fmt.Errorf("%w: more than %d orders", invest.ErrBadFile, maxPlanOrders)
			}
		}
		if len(col) > 0 {
			slices.SortStableFunc(out, func(a, b invest.EquatePlusOrder) int { return a.Date.Compare(b.Date) })
			return out, nil
		}
	}
	return nil, fmt.Errorf("%w: not an EquatePlus completed-transactions export", invest.ErrBadFile)
}
