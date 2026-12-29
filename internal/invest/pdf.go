package invest

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/investtax"
)

// Broker PDFs (Trade Republic Abrechnungen, Dividendenabrechnungen, Jahressteuerbescheinigung,
// other domestic brokers' equivalents) are read by the LLM Extractor into this schema. The PDF is
// untrusted data: the Extractor fences it and validates the answer against the schema, and every
// value is checked again here (ISIN check digit, dates, decimals) before it becomes an event.

// PDFExtractionTask names the schema version.
const PDFExtractionTask = "broker_pdf.v1"

const decimalPattern = `^-?[0-9]+(\\.[0-9]{1,8})?$`

// PDFSchema is broker_pdf v1. Amounts are positive decimal strings in EUR as printed; the kind
// gives the sign.
var PDFSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["document_kind", "events", "tax_statement"],
  "properties": {
    "document_kind": {"type": "string", "enum": ["trade_confirmation", "income_statement", "annual_tax_statement", "other"]},
    "events": {"type": "array", "items": {
      "type": "object", "additionalProperties": false,
      "required": ["kind", "isin", "name", "date", "quantity", "price_eur", "amount_eur", "fee_eur", "kapest_eur", "soli_eur", "kist_eur", "foreign_tax_eur", "reference"],
      "properties": {
        "kind": {"type": "string", "enum": ["buy", "sell", "dividend", "interest", "vorabpauschale"]},
        "isin": {"type": ["string", "null"], "pattern": "^[A-Z]{2}[A-Z0-9]{9}[0-9]$"},
        "name": {"type": ["string", "null"]},
        "date": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$", "description": "Trade date or payment date, YYYY-MM-DD."},
        "quantity": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "price_eur": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "amount_eur": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Gross amount (Kurswert / Bruttoertrag / Vorabpauschale) in EUR, positive."},
        "fee_eur": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "kapest_eur": {"type": ["string", "null"], "pattern": "` + decimalPattern + `", "description": "Kapitalertragsteuer withheld, positive; negative when refunded."},
        "soli_eur": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "kist_eur": {"type": ["string", "null"], "pattern": "` + decimalPattern + `"},
        "foreign_tax_eur": {"type": ["string", "null"], "pattern": "` + decimalPattern + `", "description": "Foreign withholding tax (Quellensteuer), positive."},
        "reference": {"type": ["string", "null"], "description": "Order, execution or statement number printed on the document."}
      }
    }},
    "tax_statement": {
      "type": ["object", "null"], "additionalProperties": false,
      "required": ["year", "capital_income", "stock_gains", "stock_losses", "other_losses", "exemption_used", "kapest", "soli", "kist", "foreign_tax_credited"],
      "properties": {
        "year": {"type": "integer"},
        "capital_income": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Höhe der Kapitalerträge (Zeile 7 of Anlage KAP), may be negative."},
        "stock_gains": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Gewinne aus Aktienveräußerungen."},
        "stock_losses": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Nicht ausgeglichene Verluste aus Aktienveräußerungen, positive."},
        "other_losses": {"type": "string", "pattern": "` + decimalPattern + `", "description": "Nicht ausgeglichene Verluste ohne Aktien, positive."},
        "exemption_used": {"type": "string", "pattern": "` + decimalPattern + `", "description": "In Anspruch genommener Sparer-Pauschbetrag."},
        "kapest": {"type": "string", "pattern": "` + decimalPattern + `"},
        "soli": {"type": "string", "pattern": "` + decimalPattern + `"},
        "kist": {"type": "string", "pattern": "` + decimalPattern + `"},
        "foreign_tax_credited": {"type": "string", "pattern": "` + decimalPattern + `"}
      }
    }
  }
}`)

func pdfInstructions(broker Broker) string {
	return "You read one document from the German broker " + broker.DisplayName() + ": a trade confirmation " +
		"(Wertpapierabrechnung Kauf/Verkauf, Sparplanausführung), an income statement (Dividende, Ausschüttung, " +
		"Zinsen, Vorabpauschale) or the annual tax certificate (Jahressteuerbescheinigung). List every transaction " +
		"it confirms in events and, only for a Jahressteuerbescheinigung, fill tax_statement; otherwise null. " +
		"Copy numbers exactly as printed, converted to decimal strings with a dot; amounts in EUR. Use null for " +
		"anything not printed. Never infer an ISIN that is not printed. A document that is not from a broker is " +
		"document_kind other with no events."
}

type pdfDoc struct {
	DocumentKind string        `json:"document_kind"`
	Events       []pdfEvent    `json:"events"`
	TaxStatement *pdfStatement `json:"tax_statement"`
}

type pdfEvent struct {
	Kind          string  `json:"kind"`
	ISIN          *string `json:"isin"`
	Name          *string `json:"name"`
	Date          string  `json:"date"`
	Quantity      *string `json:"quantity"`
	PriceEUR      *string `json:"price_eur"`
	AmountEUR     string  `json:"amount_eur"`
	FeeEUR        *string `json:"fee_eur"`
	KapEStEUR     *string `json:"kapest_eur"`
	SoliEUR       *string `json:"soli_eur"`
	KiStEUR       *string `json:"kist_eur"`
	ForeignTaxEUR *string `json:"foreign_tax_eur"`
	Reference     *string `json:"reference"`
}

type pdfStatement struct {
	Year               int    `json:"year"`
	CapitalIncome      string `json:"capital_income"`
	StockGains         string `json:"stock_gains"`
	StockLosses        string `json:"stock_losses"`
	OtherLosses        string `json:"other_losses"`
	ExemptionUsed      string `json:"exemption_used"`
	KapESt             string `json:"kapest"`
	Soli               string `json:"soli"`
	KiSt               string `json:"kist"`
	ForeignTaxCredited string `json:"foreign_tax_credited"`
}

// TaxStatement is a parsed Jahressteuerbescheinigung.
type TaxStatement struct {
	Year               int
	CapitalIncome      decimal.Decimal
	StockGains         decimal.Decimal
	StockLosses        decimal.Decimal
	OtherLosses        decimal.Decimal
	ExemptionUsed      decimal.Decimal
	KapESt             decimal.Decimal
	Soli               decimal.Decimal
	KiSt               decimal.Decimal
	ForeignTaxCredited decimal.Decimal
}

// ParsePDFExtraction turns a validated extraction into a batch and, for an annual certificate, the
// statement. Events get source ids "pdf:<document>:<n>" so re-running an import is idempotent.
func ParsePDFExtraction(raw json.RawMessage, broker Broker, documentID uuid.UUID) (Batch, *TaxStatement, error) {
	var doc pdfDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Batch{}, nil, fmt.Errorf("%w: %v", ErrBadFile, err)
	}
	b := Batch{Broker: broker, BaseCurrency: "EUR"}
	for i, pe := range doc.Events {
		evs, ok := pdfEvents(&b, pe, fmt.Sprintf("pdf:%s:%d", documentID, i))
		if !ok {
			b.Skipped++
			continue
		}
		b.Events = append(b.Events, evs...)
	}
	var st *TaxStatement
	if doc.DocumentKind == "annual_tax_statement" && doc.TaxStatement != nil {
		s, ok := parseTaxStatement(*doc.TaxStatement)
		if !ok {
			return Batch{}, nil, fmt.Errorf("%w: unreadable tax statement", ErrBadFile)
		}
		st = &s
	}
	if len(b.Events) == 0 && st == nil {
		return Batch{}, nil, fmt.Errorf("%w: no broker transactions found", ErrBadFile)
	}
	return b, st, nil
}

func optDecimal(s *string) (*decimal.Decimal, bool) {
	if s == nil {
		return nil, true
	}
	d, ok := parseDecimal(*s)
	if !ok {
		return nil, false
	}
	return &d, true
}

func pdfEvents(b *Batch, pe pdfEvent, id string) ([]NewEvent, bool) {
	kind := EventKind(pe.Kind)
	day, err := time.Parse(time.DateOnly, pe.Date)
	amount, okA := parseDecimal(pe.AmountEUR)
	if err != nil || !okA || !kind.Valid() {
		return nil, false
	}
	isin := ""
	if pe.ISIN != nil {
		isin = *pe.ISIN
	}
	if isin != "" && !ValidISIN(isin) {
		return nil, false
	}
	qty, okQ := optDecimal(pe.Quantity)
	price, okP := optDecimal(pe.PriceEUR)
	fee, okF := optDecimal(pe.FeeEUR)
	kap, ok1 := optDecimal(pe.KapEStEUR)
	soli, ok2 := optDecimal(pe.SoliEUR)
	kist, ok3 := optDecimal(pe.KiStEUR)
	foreign, ok4 := optDecimal(pe.ForeignTaxEUR)
	if !okQ || !okP || !okF || !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, false
	}
	e := NewEvent{ISIN: isin, Kind: kind, TradeDate: day, Currency: "EUR", FXRate: decimal.NewFromInt(1),
		SourceID: id, Raw: map[string]string{"kind": pe.Kind, "date": pe.Date, "amount_eur": pe.AmountEUR}}
	if pe.Name != nil {
		e.Description = truncate(*pe.Name, 300)
	}
	if pe.Reference != nil {
		e.Raw["reference"] = truncate(*pe.Reference, 100)
	}
	if qty != nil {
		e.Quantity = qty.Abs()
	}
	if price != nil {
		e.Price = *price
	}
	if fee != nil {
		e.Fee, e.FeeEUR = fee.Abs(), fee.Abs().Round(2)
	}
	switch kind {
	case KindBuy:
		e.Amount = amount.Abs().Neg()
		if isin == "" || !e.Quantity.IsPositive() {
			return nil, false
		}
	case KindSell:
		e.Amount = amount.Abs()
		if isin == "" || !e.Quantity.IsPositive() {
			return nil, false
		}
	case KindDividend, KindInterest, KindVorabpauschale:
		e.Amount = amount
		if kind != KindInterest && isin == "" {
			return nil, false
		}
	default:
		return nil, false
	}
	e.AmountEUR = e.Amount.Round(2)
	// Printed taxes are positive amounts withheld; stored as cash effects (negative = paid).
	total := decimal.Zero
	for _, p := range []struct {
		src *decimal.Decimal
		dst **decimal.Decimal
	}{{kap, &e.KapEStEUR}, {soli, &e.SoliEUR}, {kist, &e.KiStEUR}} {
		if p.src != nil {
			v := p.src.Neg().Round(2)
			*p.dst = &v
			total = total.Add(v)
		}
	}
	e.TaxEUR = total
	if isin != "" {
		name := ""
		if pe.Name != nil {
			name = truncate(*pe.Name, 200)
		}
		b.AddInstrument(InstrumentInfo{ISIN: isin, Name: name, Currency: "EUR", Kind: InstrumentOther})
	}
	out := []NewEvent{e}
	if foreign != nil && foreign.IsPositive() && isin != "" {
		out = append(out, NewEvent{ISIN: isin, Kind: KindWithholding, TradeDate: day, Currency: "EUR",
			FXRate: decimal.NewFromInt(1), Amount: foreign.Neg(), AmountEUR: foreign.Neg().Round(2),
			Description: "Quellensteuer", SourceID: id + ":wht", Raw: map[string]string{"foreign_tax_eur": *pe.ForeignTaxEUR}})
	}
	return out, true
}

func parseTaxStatement(p pdfStatement) (TaxStatement, bool) {
	if p.Year < 2000 || p.Year > 2100 {
		return TaxStatement{}, false
	}
	vals := []string{p.CapitalIncome, p.StockGains, p.StockLosses, p.OtherLosses, p.ExemptionUsed, p.KapESt, p.Soli, p.KiSt, p.ForeignTaxCredited}
	ds := make([]decimal.Decimal, len(vals))
	for i, v := range vals {
		d, ok := parseDecimal(strings.TrimSpace(v))
		if !ok {
			return TaxStatement{}, false
		}
		ds[i] = d.Round(2)
	}
	return TaxStatement{Year: p.Year, CapitalIncome: ds[0], StockGains: ds[1], StockLosses: ds[2].Abs(),
		OtherLosses: ds[3].Abs(), ExemptionUsed: ds[4].Abs(), KapESt: ds[5], Soli: ds[6], KiSt: ds[7],
		ForeignTaxCredited: ds[8]}, true
}

// Extraction is the German capital-tax ledger's document reader (investtax.Extractor): broker_pdf.v1
// over the trade confirmations, income statements and the Jahressteuerbescheinigung of a German
// broker. The broker PDF import (jobs.go) runs the same task.
func (deCapitalTax) Extraction() investtax.Extraction {
	return investtax.Extraction{Task: PDFExtractionTask, Schema: PDFSchema,
		Instructions: func(institution string) string { return pdfInstructions(Broker(institution)) }}
}
