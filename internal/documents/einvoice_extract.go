package documents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
)

// E-invoices (ZUGFeRD / Factur-X / XRechnung): a PDF with embedded CII/UBL XML or a plain XML
// file is mapped straight into document_extraction v1 — exact amounts, no LLM call. The same
// columns, the deadline → to-do sync and the tax views read it like any extraction; the extra
// "einvoice" object carries what only the XML knows (invoice number, payee IBAN, service period,
// labour lines for §35a) as matching signals.

// EInvoiceProvider is the extraction_provider of documents read from their e-invoice XML.
const EInvoiceProvider = "einvoice"

// parseEInvoice looks for an e-invoice in a document's bytes by its sniffed type.
func parseEInvoice(ctx context.Context, mimeType string, data []byte) (*einvoice.Invoice, error) {
	switch mimeType {
	case "application/pdf":
		return parsebox.ParseEInvoicePDF(ctx, data)
	case "text/xml":
		return einvoice.ParseXML(data)
	}
	return nil, einvoice.ErrNotEInvoice
}

// einvoiceJSON is the "einvoice" object inside the extraction.
type einvoiceJSON struct {
	Format        string             `json:"format"`
	Profile       string             `json:"profile"`
	Guideline     string             `json:"guideline,omitempty"`
	Container     string             `json:"container"`
	Attachment    string             `json:"attachment,omitempty"`
	InvoiceNumber string             `json:"invoice_number"`
	TypeCode      string             `json:"type_code,omitempty"`
	CreditNote    bool               `json:"credit_note"`
	IssueDate     string             `json:"issue_date"`
	DueDate       *string            `json:"due_date"`
	DeliveryDate  *string            `json:"delivery_date"`
	ServicePeriod *einvoicePeriod    `json:"service_period"`
	Seller        einvoiceParty      `json:"seller"`
	Buyer         einvoiceParty      `json:"buyer"`
	BuyerRef      string             `json:"buyer_reference,omitempty"`
	Payment       einvoicePayment    `json:"payment"`
	Totals        map[string]*string `json:"totals"`
	Labour        *einvoiceLabour    `json:"labour"`
}

type einvoicePeriod struct {
	Start *string `json:"start"`
	End   *string `json:"end"`
}

type einvoiceParty struct {
	Name      string `json:"name"`
	VATID     string `json:"vat_id,omitempty"`
	TaxNumber string `json:"tax_number,omitempty"`
	Address   string `json:"address,omitempty"`
	Country   string `json:"country,omitempty"`
}

type einvoicePayment struct {
	MeansCode   string `json:"means_code,omitempty"`
	DirectDebit bool   `json:"direct_debit"`
	IBAN        string `json:"iban,omitempty"`
	BIC         string `json:"bic,omitempty"`
	AccountName string `json:"account_name,omitempty"`
	Reference   string `json:"reference,omitempty"`
	MandateRef  string `json:"mandate_ref,omitempty"`
	Terms       string `json:"terms,omitempty"`
	// Payable is BT-115, negative for a credit note: the amount a bank transaction should show.
	Payable string `json:"payable"`
}

// einvoiceLabour sums the labour lines (net, and gross at each line's VAT rate): the
// Arbeitskosten §35a Abs. 3 EStG counts are the gross labour.
type einvoiceLabour struct {
	Lines int    `json:"lines"`
	Net   string `json:"net"`
	Gross string `json:"gross"`
}

// lineJSON is a line_items entry: the v1 fields plus the e-invoice's own.
type lineJSON struct {
	Desc      string   `json:"desc"`
	Qty       *float64 `json:"qty"`
	Amount    *string  `json:"amount"`
	Unit      string   `json:"unit,omitempty"`
	UnitPrice *string  `json:"unit_price,omitempty"`
	VATRate   *float64 `json:"vat_rate,omitempty"`
	Labour    bool     `json:"labour"`
}

func cents(d decimal.Decimal) string { return d.StringFixed(2) }

func isoDate(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(time.DateOnly)
	return &s
}

func ddmmyyyy(t time.Time) string { return t.Format("02.01.2006") }

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func address(p einvoice.Party) string {
	city := strings.TrimSpace(p.PostCode + " " + p.City)
	parts := []string{}
	for _, s := range []string{p.Street, city} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

// einvoiceExtraction maps an e-invoice to document_extraction v1 (plus "einvoice", "source" and
// "confidence"); summary and the requested action are in locale (ru|en), the transcription and
// title in German like the invoice.
func einvoiceExtraction(inv *einvoice.Invoice, locale string) (json.RawMessage, error) {
	ru := locale == "ru"
	pick := func(r, e string) string {
		if ru {
			return r
		}
		return e
	}
	sign := func(d decimal.Decimal) decimal.Decimal {
		if inv.CreditNote {
			return d.Neg()
		}
		return d
	}
	t := inv.Totals
	payable := inv.PayableAmount()
	kindDE := "Rechnung"
	if inv.CreditNote {
		kindDE = "Gutschrift"
	}

	vat := []map[string]any{}
	for _, v := range inv.VAT {
		rate, _ := v.Rate.Float64()
		vat = append(vat, map[string]any{"rate": rate, "amount": cents(sign(v.Amount))})
	}

	items := []lineJSON{}
	labour := einvoiceLabour{Net: "0.00", Gross: "0.00"}
	labourNet, labourGross := decimal.Zero, decimal.Zero
	for _, l := range inv.Lines {
		amt := cents(sign(l.NetAmount))
		item := lineJSON{Desc: cutRunes(l.Text(), 500), Amount: &amt, Unit: l.Unit, Labour: l.Labour}
		if item.Desc == "" {
			item.Desc = "Pos. " + l.ID
		}
		if l.Quantity.Valid {
			q, _ := l.Quantity.Decimal.Float64()
			item.Qty = &q
		}
		if l.NetPrice.Valid {
			p := l.NetPrice.Decimal.String()
			item.UnitPrice = &p
		}
		if l.VATRate.Valid {
			r, _ := l.VATRate.Decimal.Float64()
			item.VATRate = &r
		}
		if l.Labour {
			labour.Lines++
			labourNet = labourNet.Add(l.NetAmount)
			labourGross = labourGross.Add(l.NetAmount.Mul(decimal.NewFromInt(100).Add(l.VATRate.Decimal)).Div(decimal.NewFromInt(100)))
		}
		items = append(items, item)
	}
	var labourOut *einvoiceLabour
	if labour.Lines > 0 {
		labour.Net, labour.Gross = cents(sign(labourNet)), cents(sign(labourGross.Round(2)))
		labourOut = &labour
	}

	totals := map[string]*string{}
	put := func(k string, d decimal.NullDecimal) {
		if d.Valid {
			s := cents(d.Decimal)
			totals[k] = &s
		}
	}
	put("line_total", t.LineTotal)
	put("allowance_total", t.Allowances)
	put("charge_total", t.Charges)
	put("tax_basis", decimal.NewNullDecimal(t.TaxBasis))
	put("tax_total", t.TaxTotal)
	put("grand_total", decimal.NewNullDecimal(t.GrandTotal))
	put("prepaid", t.Prepaid)
	put("rounding", t.Rounding)
	put("due_payable", decimal.NewNullDecimal(t.DuePayable))

	ei := einvoiceJSON{
		Format: string(inv.Format), Profile: inv.Profile, Guideline: inv.Guideline, Container: string(inv.Container),
		Attachment: inv.Attachment, InvoiceNumber: inv.Number, TypeCode: inv.TypeCode, CreditNote: inv.CreditNote,
		IssueDate: inv.IssueDate.Format(time.DateOnly), DueDate: isoDate(inv.DueDate), DeliveryDate: isoDate(inv.DeliveryDate),
		Seller: einvoiceParty{Name: inv.Seller.Name, VATID: inv.Seller.VATID, TaxNumber: inv.Seller.TaxNumber,
			Address: address(inv.Seller), Country: inv.Seller.Country},
		Buyer:    einvoiceParty{Name: inv.Buyer.Name, Address: address(inv.Buyer), Country: inv.Buyer.Country},
		BuyerRef: inv.BuyerReference,
		Payment: einvoicePayment{MeansCode: inv.Payment.MeansCode, DirectDebit: inv.Payment.DirectDebit(),
			IBAN: inv.Payment.IBAN, BIC: inv.Payment.BIC, AccountName: inv.Payment.AccountName,
			Reference: inv.Payment.Reference, MandateRef: inv.Payment.MandateRef, Terms: inv.Payment.Terms,
			Payable: cents(payable)},
		Totals: totals,
		Labour: labourOut,
	}
	if inv.PeriodStart != nil || inv.PeriodEnd != nil {
		ei.ServicePeriod = &einvoicePeriod{Start: isoDate(inv.PeriodStart), End: isoDate(inv.PeriodEnd)}
	}

	// A transfer still to make becomes the document's deadline and action (→ to-do); a direct
	// debit or a credit note asks for nothing.
	var deadline, action *string
	toPay := !inv.CreditNote && !inv.Payment.DirectDebit() && payable.IsPositive()
	if toPay {
		deadline = isoDate(inv.DueDate)
		a := fmt.Sprintf(pick("Оплатить счёт %s (%s): %s %s", "Pay invoice %s (%s): %s %s"),
			inv.Number, inv.Seller.Name, cents(payable), inv.Currency)
		if inv.Payment.IBAN != "" {
			a += fmt.Sprintf(pick(" на IBAN %s", " to IBAN %s"), inv.Payment.IBAN)
		}
		if ref := inv.Payment.Reference; ref != "" {
			a += fmt.Sprintf(pick(", назначение «%s»", ", reference \"%s\""), ref)
		}
		action = &a
	}

	summary := fmt.Sprintf(pick("Электронный счёт (%s) № %s от %s на %s %s.", "E-invoice (%s) no. %s from %s for %s %s."),
		inv.Label(), inv.Number, inv.Seller.Name, cents(sign(t.GrandTotal)), inv.Currency)
	if inv.CreditNote {
		summary = fmt.Sprintf(pick("Электронная Gutschrift (%s) № %s от %s на %s %s.", "E-credit note (%s) no. %s from %s for %s %s."),
			inv.Label(), inv.Number, inv.Seller.Name, cents(t.GrandTotal), inv.Currency)
	}
	switch {
	case toPay && inv.DueDate != nil:
		summary += fmt.Sprintf(pick(" К оплате %s %s до %s.", " %s %s due by %s."), cents(payable), inv.Currency, ddmmyyyy(*inv.DueDate))
	case inv.Payment.DirectDebit() && payable.IsPositive():
		summary += fmt.Sprintf(pick(" %s %s будут списаны по SEPA-Lastschrift.", " %s %s will be collected by SEPA direct debit."), cents(payable), inv.Currency)
	}

	category := "none"
	if labourOut != nil && !inv.CreditNote {
		category = "Handwerkerleistung_35a"
	}
	lang := "de"
	if c := inv.Seller.Country; c != "" && c != "DE" && c != "AT" && c != "CH" && c != "LI" {
		lang = "other"
	}
	var issuerVAT *string
	if inv.Seller.VATID != "" {
		issuerVAT = &inv.Seller.VATID
	}
	out := map[string]any{
		"doc_type": "invoice",
		"language": lang,
		"title":    cutRunes(fmt.Sprintf("%s – %s %s", inv.Seller.Name, kindDE, inv.Number), 120),
		"issuer":   map[string]any{"name": inv.Seller.Name, "vat_id": issuerVAT},
		"date":     inv.IssueDate.Format(time.DateOnly),
		"amounts": map[string]any{
			"total":    cents(sign(t.GrandTotal)),
			"currency": inv.Currency,
			"vat":      vat,
		},
		"line_items": items,
		"tax_relevance": map[string]any{
			"category": category, "person": "unknown", "year": inv.IssueDate.Year(),
		},
		"deadline":        deadline,
		"action_required": action,
		"full_text":       cutRunes(einvoiceText(inv), maxTextInput),
		"summary":         summary,
		"source":          EInvoiceProvider,
		"confidence":      1,
		"einvoice":        ei,
	}
	return json.Marshal(out)
}

// einvoiceText is the transcription: a plain-text rendering of the XML in German, so search, the
// RAG index and the duplicate key find the same words and numbers as on the printed invoice.
func einvoiceText(inv *einvoice.Invoice) string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	kind := "Rechnung"
	if inv.CreditNote {
		kind = "Gutschrift"
	}
	line("%s %s (%s)", kind, inv.Number, inv.Label())
	line("Rechnungsdatum: %s", ddmmyyyy(inv.IssueDate))
	seller := inv.Seller.Name
	if a := address(inv.Seller); a != "" {
		seller += ", " + a
	}
	line("Rechnungssteller: %s", seller)
	if inv.Seller.VATID != "" {
		line("USt-IdNr.: %s", inv.Seller.VATID)
	}
	if inv.Seller.TaxNumber != "" {
		line("Steuernummer: %s", inv.Seller.TaxNumber)
	}
	if inv.Buyer.Name != "" {
		line("Rechnungsempfänger: %s", inv.Buyer.Name)
	}
	if inv.BuyerReference != "" {
		line("Käuferreferenz: %s", inv.BuyerReference)
	}
	if inv.PeriodStart != nil && inv.PeriodEnd != nil {
		line("Leistungszeitraum: %s – %s", ddmmyyyy(*inv.PeriodStart), ddmmyyyy(*inv.PeriodEnd))
	}
	if inv.DeliveryDate != nil {
		line("Leistungsdatum: %s", ddmmyyyy(*inv.DeliveryDate))
	}
	for _, l := range inv.Lines {
		qty := ""
		if l.Quantity.Valid {
			qty = l.Quantity.Decimal.String() + " " + l.Unit
			if l.NetPrice.Valid {
				qty += " × " + l.NetPrice.Decimal.String()
			}
			qty = " (" + strings.TrimSpace(qty) + ")"
		}
		rate := ""
		if l.VATRate.Valid {
			rate = " USt " + l.VATRate.Decimal.String() + " %"
		}
		mark := ""
		if l.Labour {
			mark = " [Arbeitskosten]"
		}
		line("Pos. %s: %s%s = %s %s%s%s", l.ID, l.Text(), qty, cents(l.NetAmount), inv.Currency, rate, mark)
	}
	t := inv.Totals
	if t.LineTotal.Valid {
		line("Summe Positionen netto: %s %s", cents(t.LineTotal.Decimal), inv.Currency)
	}
	if t.Allowances.Valid && !t.Allowances.Decimal.IsZero() {
		line("Nachlässe: %s %s", cents(t.Allowances.Decimal), inv.Currency)
	}
	if t.Charges.Valid && !t.Charges.Decimal.IsZero() {
		line("Zuschläge: %s %s", cents(t.Charges.Decimal), inv.Currency)
	}
	line("Nettobetrag: %s %s", cents(t.TaxBasis), inv.Currency)
	for _, v := range inv.VAT {
		line("USt %s %% auf %s: %s %s", v.Rate.String(), cents(v.Basis), cents(v.Amount), inv.Currency)
	}
	line("Gesamtbetrag: %s %s", cents(t.GrandTotal), inv.Currency)
	if t.Prepaid.Valid && !t.Prepaid.Decimal.IsZero() {
		line("Bereits gezahlt: %s %s", cents(t.Prepaid.Decimal), inv.Currency)
	}
	line("Zahlbetrag: %s %s", cents(t.DuePayable), inv.Currency)
	if inv.DueDate != nil {
		line("Fällig am: %s", ddmmyyyy(*inv.DueDate))
	}
	p := inv.Payment
	if p.DirectDebit() {
		line("Zahlungsart: SEPA-Lastschrift")
		if p.MandateRef != "" {
			line("Mandatsreferenz: %s", p.MandateRef)
		}
	}
	if p.IBAN != "" {
		line("IBAN: %s", p.IBAN)
	}
	if p.BIC != "" {
		line("BIC: %s", p.BIC)
	}
	if p.Reference != "" {
		line("Verwendungszweck: %s", p.Reference)
	}
	if p.Terms != "" {
		line("Zahlungsbedingungen: %s", p.Terms)
	}
	for _, n := range inv.Notes {
		line("%s", n)
	}
	return strings.TrimRight(b.String(), "\n")
}

// InvoiceSignals are an e-invoice's payment facts, for matching the document to the bank
// transaction that paid it.
type InvoiceSignals struct {
	Number    string
	Reference string // remittance information the payer was asked to quote
	IBAN      string // payee account
	Currency  string
	// Payable is the amount due (BT-115), negative for a credit note.
	Payable     decimal.Decimal
	IssueDate   time.Time
	DueDate     *time.Time
	DirectDebit bool
	MandateRef  string // SEPA mandate of a direct debit
}

// invoiceSignals reads them back from a stored extraction; nil unless it came from an e-invoice.
func invoiceSignals(provider *string, extracted []byte) *InvoiceSignals {
	if provider == nil || *provider != EInvoiceProvider || len(extracted) == 0 {
		return nil
	}
	var x struct {
		Amounts struct {
			Currency string `json:"currency"`
		} `json:"amounts"`
		EInvoice einvoiceJSON `json:"einvoice"`
	}
	if err := json.Unmarshal(extracted, &x); err != nil {
		return nil
	}
	e := x.EInvoice
	issue, err := time.Parse(time.DateOnly, e.IssueDate)
	if err != nil {
		return nil
	}
	payable, err := decimal.NewFromString(e.Payment.Payable)
	if err != nil {
		return nil
	}
	s := &InvoiceSignals{Number: e.InvoiceNumber, Reference: e.Payment.Reference, IBAN: e.Payment.IBAN,
		Currency: x.Amounts.Currency, Payable: payable, IssueDate: issue, DirectDebit: e.Payment.DirectDebit,
		MandateRef: e.Payment.MandateRef}
	if e.DueDate != nil {
		if d, err := time.Parse(time.DateOnly, *e.DueDate); err == nil {
			s.DueDate = &d
		}
	}
	return s
}
