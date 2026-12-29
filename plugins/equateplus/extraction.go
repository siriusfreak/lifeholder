package equateplus

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// EquatePlus PDFs (release confirmation of a vest, sale confirmation, transaction statement) go
// through invest's broker PDF pipeline: stored as a document, read by the household's LLM extractor
// into this schema (Extraction), every value checked again here (ReadExtraction), then booked as
// the same rows as the CSV export. Their source ids carry the document («vest:pdf:<document>:<n>»).

// decimalPattern is a decimal string of the schema (invest's broker PDFs use the same).
const decimalPattern = `^-?[0-9]+(\\.[0-9]{1,8})?$`

// Extraction is the LLM task of the plan's PDFs (invest.PlanReader).
func Extraction() invest.PlanExtraction {
	return invest.PlanExtraction{Task: PDFTask, Instructions: pdfInstructions, Schema: PDFSchema}
}

// PDFTask names the schema version.
const PDFTask = "equateplus_pdf.v1"

// PDFSchema is equateplus_pdf v1. Numbers are positive decimal strings as printed, in
// the document's currency.
var PDFSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["document_kind", "isin", "security", "currency", "vests", "sales"],
  "properties": {
    "document_kind": {"type": "string", "enum": ["release_confirmation", "sale_confirmation", "transaction_statement", "other"]},
    "isin": {"type": ["string", "null"], "pattern": "^[A-Z]{2}[A-Z0-9]{9}[0-9]$"},
    "security": {"type": ["string", "null"], "description": "Company or security name as printed."},
    "currency": {"type": "string", "pattern": "^[A-Z]{3}$", "description": "Currency of the share prices (ISO 4217)."},
    "vests": {"type": "array", "items": {
      "type": "object", "additionalProperties": false,
      "required": ["date", "shares", "price", "shares_sold", "sale_price", "plan", "reference"],
      "properties": {
        "date": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$", "description": "Release (vest) date, YYYY-MM-DD."},
        "shares": {"type": "string", "pattern": "` + decimalPattern + `", "description": "All shares released, including those sold or withheld for tax."},
        "price": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Market price (fair market value) per share at release."},
        "shares_sold": {"type": ["string", "null"], "pattern": "` + decimalPattern + `", "description": "Shares sold to cover the tax (sell to cover); null when none were sold."},
        "sale_price": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "plan": {"type": ["string", "null"]},
        "reference": {"type": ["string", "null"]}
      }
    }},
    "sales": {"type": "array", "items": {
      "type": "object", "additionalProperties": false,
      "required": ["date", "shares", "price", "fees", "sell_to_cover", "reference"],
      "properties": {
        "date": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
        "shares": {"type": "string", "pattern": "` + decimalPattern + `"},
        "price": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Sale price per share."},
        "fees": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "sell_to_cover": {"type": "boolean", "description": "The sale paid the tax of a release."},
        "reference": {"type": ["string", "null"]}
      }
    }}
  }
}`)

const pdfInstructions = "You read one document from EquatePlus, an employee share plan platform: a release " +
	"confirmation (RSU vest), a sale confirmation or a transaction statement. List every release in vests (all shares " +
	"released, the market price per share at release, and the shares sold to cover the tax when the same document " +
	"shows them) and every sale in sales; a sale that is the sell to cover of a release listed in vests is not listed " +
	"again in sales. Copy numbers exactly as printed, converted to decimal strings with a dot. Use null for anything " +
	"not printed. Never infer an ISIN that is not printed. A document that is not from a share plan is document_kind " +
	"other with no vests and no sales."

type eqpPDFDoc struct {
	DocumentKind string       `json:"document_kind"`
	ISIN         *string      `json:"isin"`
	Security     *string      `json:"security"`
	Currency     string       `json:"currency"`
	Vests        []eqpPDFVest `json:"vests"`
	Sales        []eqpPDFSale `json:"sales"`
}

type eqpPDFVest struct {
	Date       string  `json:"date"`
	Shares     string  `json:"shares"`
	Price      string  `json:"price"`
	SharesSold *string `json:"shares_sold"`
	SalePrice  *string `json:"sale_price"`
	Plan       *string `json:"plan"`
	Reference  *string `json:"reference"`
}

type eqpPDFSale struct {
	Date        string  `json:"date"`
	Shares      string  `json:"shares"`
	Price       string  `json:"price"`
	Fees        *string `json:"fees"`
	SellToCover bool    `json:"sell_to_cover"`
	Reference   *string `json:"reference"`
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// ReadExtraction turns a validated extraction into rows; defISIN is the security when the document
// prints no ISIN (the account's one security).
func ReadExtraction(raw json.RawMessage, documentID uuid.UUID, defISIN string) (invest.EquatePlusFile, error) {
	var doc eqpPDFDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
	}
	isin := strings.ToUpper(strOr(doc.ISIN))
	if !invest.ValidISIN(isin) {
		isin = defISIN
	}
	currency := strings.ToUpper(strings.TrimSpace(doc.Currency))
	if !currencyPattern.MatchString(currency) {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: currency", invest.ErrBadFile)
	}
	if len(doc.Vests)+len(doc.Sales) == 0 {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: no share plan transactions found", invest.ErrBadFile)
	}
	if isin == "" {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: the document names no ISIN", invest.ErrBadFile)
	}
	name := truncate(strOr(doc.Security), 200)
	var f invest.EquatePlusFile
	for i, v := range doc.Vests {
		day, err := time.Parse(time.DateOnly, v.Date)
		qty, okQ := parseDecimal(v.Shares)
		price, okP := parseDecimal(v.Price)
		if err != nil || !okQ || !okP || !qty.IsPositive() || !price.IsPositive() {
			f.Skipped++
			continue
		}
		id := fmt.Sprintf("pdf:%s:v%d", documentID, i)
		raw := map[string]string{"date": v.Date, "shares": v.Shares, "price": v.Price, "reference": truncate(strOr(v.Reference), 100)}
		f.Rows = append(f.Rows, invest.EquatePlusRow{Kind: invest.PlanVest, Date: day, ISIN: isin, Name: name, Plan: truncate(strOr(v.Plan), 100),
			Quantity: qty, Price: price, Currency: currency, Amount: qty.Mul(price).Round(2), SourceID: invest.VestSourcePrefix + id, Raw: raw})
		if sold, ok := parseDecimal(strOr(v.SharesSold)); ok && sold.IsPositive() && !sold.GreaterThan(qty) {
			sp, ok := parseDecimal(strOr(v.SalePrice))
			if !ok || !sp.IsPositive() {
				sp = price
			}
			f.Rows = append(f.Rows, invest.EquatePlusRow{Kind: invest.PlanSellToCover, Date: day, ISIN: isin, Name: name, Quantity: sold,
				Price: sp, Currency: currency, Amount: sold.Mul(sp).Round(2), SourceID: invest.SellToCoverSourcePrefix + id,
				Raw: map[string]string{"shares_sold": strOr(v.SharesSold), "sale_price": strOr(v.SalePrice)}})
		}
	}
	for i, s := range doc.Sales {
		day, err := time.Parse(time.DateOnly, s.Date)
		qty, okQ := parseDecimal(s.Shares)
		price, okP := parseDecimal(s.Price)
		if err != nil || !okQ || !okP || !qty.IsPositive() || !price.IsPositive() {
			f.Skipped++
			continue
		}
		fee := decimal.Zero
		if d, ok := parseDecimal(strOr(s.Fees)); ok {
			fee = d.Abs()
		}
		kind := invest.PlanSell
		if s.SellToCover {
			kind = invest.PlanSellToCover
		}
		f.Rows = append(f.Rows, invest.EquatePlusRow{Kind: kind, Date: day, ISIN: isin, Name: name, Quantity: qty, Price: price,
			Currency: currency, Amount: qty.Mul(price).Round(2), Fee: fee,
			SourceID: kind.SourcePrefix() + fmt.Sprintf("pdf:%s:s%d", documentID, i),
			Raw:      map[string]string{"date": s.Date, "shares": s.Shares, "price": s.Price, "reference": truncate(strOr(s.Reference), 100)}})
	}
	if len(f.Rows) == 0 {
		return invest.EquatePlusFile{}, fmt.Errorf("%w: no readable share plan transactions", invest.ErrBadFile)
	}
	return f, nil
}
