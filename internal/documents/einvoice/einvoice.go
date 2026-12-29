// Package einvoice reads German/European structured invoices (EN 16931): ZUGFeRD 2.x / Factur-X
// (CII XML embedded in a PDF/A-3), XRechnung as UN/CEFACT CII or OASIS UBL, and plain CII/UBL XML
// files. The amounts in such files are exact, so the documents module uses them instead of asking an
// LLM to read the printed page. Pure Go: encoding/xml and pdfcpu (no cgo).
//
// Everything here works on untrusted input: encoding/xml expands no external entities, inputs are
// size-bounded, and errors carry a short machine reason (Error.Reason) but never document content,
// so they are safe to log.
package einvoice

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Format is the XML syntax of an e-invoice.
type Format string

const (
	FormatCII Format = "cii" // UN/CEFACT Cross Industry Invoice (ZUGFeRD 2.x, Factur-X, XRechnung CII)
	FormatUBL Format = "ubl" // OASIS UBL 2.1 Invoice / CreditNote (XRechnung UBL, Peppol)
)

// Container says where the XML came from.
type Container string

const (
	ContainerPDF Container = "pdf" // embedded file of a (PDF/A-3) PDF
	ContainerXML Container = "xml" // the uploaded file itself
)

// MaxXMLBytes bounds the XML read from a file or an attachment.
const MaxXMLBytes = 8 << 20

// ErrNotEInvoice means the input carries no e-invoice: the caller goes on as before, nothing to log.
var ErrNotEInvoice = errors.New("einvoice: no e-invoice found")

// Error is an e-invoice that was found but cannot be used. Reason is a short machine-readable code
// such as "xml_malformed" or "totals_mismatch:BR-CO-15"; it never contains document content.
type Error struct {
	Reason string
	Err    error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return "einvoice: " + e.Reason + ": " + e.Err.Error()
	}
	return "einvoice: " + e.Reason
}

func (e *Error) Unwrap() error { return e.Err }

func reject(reason string, err error) *Error { return &Error{Reason: reason, Err: err} }

// Reason returns the Error.Reason of err, "" when err is nil or ErrNotEInvoice, else "error".
func Reason(err error) string {
	var e *Error
	switch {
	case err == nil, errors.Is(err, ErrNotEInvoice):
		return ""
	case errors.As(err, &e):
		return e.Reason
	}
	return "error"
}

// Invoice is the EN 16931 core of one e-invoice. Amounts are exactly as in the file.
type Invoice struct {
	Format    Format
	Container Container
	// Attachment is the embedded file's name for ContainerPDF.
	Attachment string
	// Guideline is BT-24 (CII guideline / UBL CustomizationID); Profile its readable name.
	Guideline string
	Profile   string

	Number   string // BT-1
	TypeCode string // BT-3: 380 invoice, 381 credit note, 384 corrected, 326 partial, …
	// CreditNote is a Gutschrift (type 381 or a UBL CreditNote): money flows back to the buyer.
	CreditNote   bool
	IssueDate    time.Time  // BT-2
	DueDate      *time.Time // BT-9
	DeliveryDate *time.Time // BT-72
	PeriodStart  *time.Time // BT-73
	PeriodEnd    *time.Time // BT-74
	Currency     string     // BT-5

	Seller         Party
	Buyer          Party
	BuyerReference string // BT-10 (Leitweg-ID for public buyers)
	Notes          []string

	Payment Payment
	VAT     []VAT
	Totals  Totals
	Lines   []Line
}

// Party is the seller or buyer.
type Party struct {
	Name      string
	VATID     string // USt-IdNr. (scheme VA)
	TaxNumber string // Steuernummer (scheme FC)
	Street    string
	PostCode  string
	City      string
	Country   string
}

// Payment is how the invoice is to be paid.
type Payment struct {
	// MeansCode is UNTDID 4461: 58 SEPA credit transfer, 30 credit transfer, 59 SEPA direct debit, …
	MeansCode   string
	IBAN        string // payee account, normalised (no spaces, upper case)
	BIC         string
	AccountName string
	// Reference is the remittance information to quote (BT-83), e.g. "RE 2026-0815".
	Reference string
	Terms     string
	// MandateRef and DebtorIBAN are set for a direct debit.
	MandateRef string
	DebtorIBAN string
}

// DirectDebit reports whether the seller collects the amount itself (nothing to transfer).
func (p Payment) DirectDebit() bool { return p.MeansCode == "59" || p.MeansCode == "49" }

// VAT is one line of the VAT breakdown (BG-23).
type VAT struct {
	Category string // S, Z, E, AE, K, G, O, L, M
	Rate     decimal.Decimal
	Basis    decimal.Decimal
	Amount   decimal.Decimal
}

// Totals are the document totals (BG-22). Optional ones are Valid=false when absent.
type Totals struct {
	LineTotal  decimal.NullDecimal // BT-106
	Allowances decimal.NullDecimal // BT-107
	Charges    decimal.NullDecimal // BT-108
	TaxBasis   decimal.Decimal     // BT-109
	TaxTotal   decimal.NullDecimal // BT-110
	GrandTotal decimal.Decimal     // BT-112
	Prepaid    decimal.NullDecimal // BT-113
	Rounding   decimal.NullDecimal // BT-114
	DuePayable decimal.Decimal     // BT-115
}

// Line is one invoice line (BG-25).
type Line struct {
	ID          string
	Name        string
	Description string
	Quantity    decimal.NullDecimal
	Unit        string // UN/ECE rec 20, e.g. HUR (hour), C62 (piece)
	NetPrice    decimal.NullDecimal
	NetAmount   decimal.Decimal // BT-131
	VATRate     decimal.NullDecimal
	VATCategory string
	// Labour marks work time (Arbeitslohn, Anfahrt) — the part of a craftsman's invoice §35a EStG
	// counts; material is never labour.
	Labour bool
}

// Text is the line's description for display: name, then description when it adds something.
func (l Line) Text() string {
	name, desc := strings.TrimSpace(l.Name), strings.TrimSpace(l.Description)
	switch {
	case name == "":
		return desc
	case desc == "" || strings.EqualFold(desc, name):
		return name
	}
	return name + " – " + desc
}

// PayableAmount is what the buyer still has to pay (BT-115), negative for a credit note.
func (inv *Invoice) PayableAmount() decimal.Decimal {
	if inv.CreditNote {
		return inv.Totals.DuePayable.Neg()
	}
	return inv.Totals.DuePayable
}

// labourWords mark work time. The bare noun "Arbeit" is left out on purpose: energy bills call the
// consumption charge "Arbeit HT" / "Arbeit NT"; "Montage" counts only as a whole word or a work
// compound, so "Montageschaum" or "Montagekleber" stay material.
//
// labourWords mark work time on German (and English) craftsman's invoices.
var labourWords = regexp.MustCompile(`(?i)(arbeitslohn|lohnkosten|lohnanteil|stundenlohn|\blohn\b|arbeitszeit|arbeitsstunde|` +
	`arbeitsleistung|arbeitskosten|arbeitswert|arbeiten\b|montage\b|montage(arbeit|kosten|zeit|leistung|stunde|pauschale|lohn)|` +
	`monteur|facharbeiter|gesellen?stunde|\bgeselle\b|` +
	`meisterstunde|helferstunde|\bhelfer\b|anfahrt|fahrtkosten|fahrzeit|fahrtpauschale|stundenverrechnungssatz|` +
	`\blabou?r\b|working time|work hours)`)

// materialWords exclude a line from labour even when it names the work it is for ("Montagematerial").
var materialWords = regexp.MustCompile(`(?i)(material|ersatzteil|zubehör|\bartikel\b|entsorgung|miete\b|leihgebühr)`)

// timeUnits are UN/ECE rec 20 codes of time: hour, minute, day (labour billed by time).
var timeUnits = map[string]bool{"HUR": true, "MIN": true}

// supplyUnits are UN/ECE rec 20 codes of energy and volume (kWh, MWh, GWh, kW, m³, litre): a line
// billed in them is a supply (power, gas, water, heating oil), never work time.
var supplyUnits = map[string]bool{"KWH": true, "MWH": true, "GWH": true, "KWT": true, "MTQ": true, "LTR": true}

// isLabour decides the labour flag of a line.
func isLabour(l Line) bool {
	text := l.Name + " " + l.Description
	if supplyUnits[strings.ToUpper(l.Unit)] || materialWords.MatchString(text) {
		return false
	}
	return labourWords.MatchString(text) || timeUnits[strings.ToUpper(l.Unit)]
}

// profileOf names the profile from the guideline (BT-24).
func profileOf(f Format, guideline string) string {
	g := strings.ToLower(guideline)
	switch {
	case strings.Contains(g, "xrechnung"):
		v := ""
		if i := strings.Index(g, "xrechnung_"); i >= 0 {
			v = " " + strings.TrimRight(strings.SplitN(g[i+len("xrechnung_"):], "#", 2)[0], ":")
		}
		return "XRechnung" + v
	case strings.Contains(g, "peppol"):
		return "Peppol BIS 3"
	case strings.HasSuffix(g, ":minimum"):
		return "MINIMUM"
	case strings.HasSuffix(g, ":basicwl"):
		return "BASIC WL"
	case strings.HasSuffix(g, ":basic"):
		return "BASIC"
	case strings.HasSuffix(g, ":extended"):
		return "EXTENDED"
	case strings.HasPrefix(g, "urn:cen.eu:en16931:2017"):
		return "EN16931"
	case f == FormatUBL:
		return "UBL"
	}
	return "CII"
}

// Label is the provenance shown as "extracted by": "ZUGFeRD/Factur-X EN16931", "XRechnung 3.0 (UBL)".
func (inv *Invoice) Label() string {
	switch {
	case strings.HasPrefix(inv.Profile, "XRechnung") || strings.HasPrefix(inv.Profile, "Peppol"):
		return fmt.Sprintf("%s (%s)", inv.Profile, strings.ToUpper(string(inv.Format)))
	case inv.Container == ContainerPDF && inv.Format == FormatCII:
		return "ZUGFeRD/Factur-X " + inv.Profile
	case inv.Profile == "UBL":
		return "UBL"
	case inv.Format == FormatUBL:
		return "UBL " + inv.Profile
	}
	return "CII " + inv.Profile
}

// normIBAN removes spaces and upper-cases; anything that does not look like an IBAN becomes "".
func normIBAN(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if len(s) < 15 || len(s) > 34 {
		return ""
	}
	for i, r := range s {
		switch {
		case i < 2 && (r < 'A' || r > 'Z'),
			i >= 2 && i < 4 && (r < '0' || r > '9'),
			!(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'):
			return ""
		}
	}
	return s
}

// clean collapses whitespace of a text field.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// amount parses a mandatory amount.
func amount(field, s string) (decimal.Decimal, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Decimal{}, reject("missing_field:"+field, nil)
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, reject("invalid_amount:"+field, nil)
	}
	return d, nil
}

// optAmount parses an optional amount.
func optAmount(field, s string) (decimal.NullDecimal, error) {
	if strings.TrimSpace(s) == "" {
		return decimal.NullDecimal{}, nil
	}
	d, err := amount(field, s)
	return decimal.NullDecimal{Decimal: d, Valid: err == nil}, err
}

func orZero(d decimal.NullDecimal) decimal.Decimal {
	if d.Valid {
		return d.Decimal
	}
	return decimal.Zero
}

// validate checks the mandatory fields and the EN 16931 calculation rules the household relies on;
// a file failing them is not trusted and goes to the LLM instead.
func (inv *Invoice) validate() error {
	switch {
	case inv.Number == "":
		return reject("missing_field:invoice_number", nil)
	case inv.IssueDate.IsZero():
		return reject("missing_field:issue_date", nil)
	case len(inv.Currency) != 3 || strings.ToUpper(inv.Currency) != inv.Currency:
		return reject("missing_field:currency", nil)
	case inv.Seller.Name == "":
		return reject("missing_field:seller_name", nil)
	}
	t := inv.Totals
	// BR-CO-10: sum of line net amounts = line total.
	if len(inv.Lines) > 0 && t.LineTotal.Valid {
		sum := decimal.Zero
		for _, l := range inv.Lines {
			sum = sum.Add(l.NetAmount)
		}
		if !sum.Equal(t.LineTotal.Decimal) {
			return reject("totals_mismatch:BR-CO-10", nil)
		}
	}
	// BR-CO-13: tax basis = line total − allowances + charges.
	if t.LineTotal.Valid && !t.LineTotal.Decimal.Sub(orZero(t.Allowances)).Add(orZero(t.Charges)).Equal(t.TaxBasis) {
		return reject("totals_mismatch:BR-CO-13", nil)
	}
	// BR-CO-14: VAT total = sum of the breakdown.
	if len(inv.VAT) > 0 {
		sum := decimal.Zero
		for _, v := range inv.VAT {
			sum = sum.Add(v.Amount)
		}
		if !sum.Equal(orZero(t.TaxTotal)) {
			return reject("totals_mismatch:BR-CO-14", nil)
		}
	}
	// BR-CO-15: grand total = tax basis + VAT total.
	if !t.TaxBasis.Add(orZero(t.TaxTotal)).Equal(t.GrandTotal) {
		return reject("totals_mismatch:BR-CO-15", nil)
	}
	// BR-CO-16: amount due = grand total − prepaid + rounding.
	if !t.GrandTotal.Sub(orZero(t.Prepaid)).Add(orZero(t.Rounding)).Equal(t.DuePayable) {
		return reject("totals_mismatch:BR-CO-16", nil)
	}
	return nil
}

// finish derives what both syntaxes share once parsed.
func (inv *Invoice) finish() error {
	inv.Profile = profileOf(inv.Format, inv.Guideline)
	if inv.TypeCode == "381" {
		inv.CreditNote = true
	}
	for i := range inv.Lines {
		inv.Lines[i].Labour = isLabour(inv.Lines[i])
	}
	inv.Payment.IBAN = normIBAN(inv.Payment.IBAN)
	inv.Payment.DebtorIBAN = normIBAN(inv.Payment.DebtorIBAN)
	return inv.validate()
}
