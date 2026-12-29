package payroll

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// Extractor is the part of llm.Extractor the fallback needs.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// Extraction tasks (logs, provenance).
const (
	PayslipTask     = "payroll_payslip.v1"
	CertificateTask = "payroll_certificate.v1"
)

// The schemas are sent as Anthropic structured output, which allows at most 16 union-typed (nullable)
// parameters and an enum only of the declared type (llm.CheckStructuredSchema, tested). So nothing here is
// nullable: an empty string or false means «not printed», numbers are decimal strings and ranges are
// checked in Go. The decoding still accepts null and bare numbers, so answers of the older schema read.

const decPattern = `^(|-?[0-9]+(\\.[0-9]{1,2})?)$`

const dateSchema = `{"type": "string", "pattern": "^(|[0-9]{4}-[0-9]{2}-[0-9]{2})$"}`

const amountSchema = `{"type": "string", "pattern": "` + decPattern + `"}`

// payslipSchema is the strict answer shape for a payslip; every amount is a decimal string, "" when not printed.
var payslipSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["employer", "period", "gross", "tax_gross", "lohnsteuer", "soli", "kirchensteuer", "kv", "pv", "rv", "av", "net", "payout", "tax_class", "bav", "one_off", "equity", "equity_kind", "ytd_tax_gross", "kind", "kv_voluntary", "pv_voluntary", "kv_subsidy", "pv_subsidy", "vacation_taken"],
  "properties": {
    "employer": {"type": "string", "maxLength": 200},
    "period": {"type": "string", "pattern": "^[0-9]{4}-(0[1-9]|1[0-2])$", "description": "Month the payslip is for, YYYY-MM."},
    "gross": {"type": "string", "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$", "description": "Gesamt-Brutto."},
    "tax_gross": ` + amountSchema + `,
    "lohnsteuer": ` + amountSchema + `,
    "soli": ` + amountSchema + `,
    "kirchensteuer": ` + amountSchema + `,
    "kv": ` + amountSchema + `,
    "pv": ` + amountSchema + `,
    "rv": ` + amountSchema + `,
    "av": ` + amountSchema + `,
    "net": {"type": "string", "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$", "description": "Netto-Verdienst."},
    "payout": ` + amountSchema + `,
    "tax_class": {"type": "string", "enum": ["1", "2", "3", "4", "5", "6", ""], "description": "Steuerklasse; empty when not printed."},
    "bav": ` + amountSchema + `,
    "one_off": ` + amountSchema + `,
    "equity": ` + amountSchema + `,
    "equity_kind": {"type": "string", "enum": ["rsu", "purchase", ""]},
    "ytd_tax_gross": ` + amountSchema + `,
    "kind": {"type": "string", "enum": ["regular", "correction", "supplement", ""]},
    "kv_voluntary": ` + amountSchema + `,
    "pv_voluntary": ` + amountSchema + `,
    "kv_subsidy": ` + amountSchema + `,
    "pv_subsidy": ` + amountSchema + `,
    "vacation_taken": {"type": "string", "pattern": "^(|[0-9]{1,3}(\\.[0-9])?)$", "description": "Vacation days taken so far in the year (Url.Tg.gen., Urlaub genommen); empty when not printed."}
  }
}`)

var certificateSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["employer", "year", "period_from", "period_to", "issued_on", "corrected", "gross", "lohnsteuer", "soli", "kirchensteuer", "kirchensteuer_spouse", "kirchensteuer_oneoff", "kirchensteuer_oneoff_spouse", "commute_tax_free", "commute_flat_taxed", "rv_employer", "rv_employer_prof", "rv_employee", "rv_employee_prof", "kv_employer_free", "pkv_employer_free", "pv_employer_free", "kv_employee", "pv_employee", "av_employee", "pkv_reported"],
  "properties": {
    "employer": {"type": "string", "maxLength": 200},
    "year": {"type": "integer", "minimum": 2000, "maximum": 2100},
    "period_from": ` + dateSchema + `,
    "period_to": ` + dateSchema + `,
    "issued_on": ` + dateSchema + `,
    "corrected": {"type": "boolean", "description": "true only for a corrected (korrigierte) certificate."},
    "gross": {"type": "string", "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$", "description": "Line 3."},
    "lohnsteuer": {"type": "string", "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$", "description": "Line 4."},
    "soli": ` + amountSchema + `,
    "kirchensteuer": ` + amountSchema + `,
    "kirchensteuer_spouse": ` + amountSchema + `,
    "kirchensteuer_oneoff": ` + amountSchema + `,
    "kirchensteuer_oneoff_spouse": ` + amountSchema + `,
    "commute_tax_free": ` + amountSchema + `,
    "commute_flat_taxed": ` + amountSchema + `,
    "rv_employer": ` + amountSchema + `,
    "rv_employer_prof": ` + amountSchema + `,
    "rv_employee": ` + amountSchema + `,
    "rv_employee_prof": ` + amountSchema + `,
    "kv_employer_free": ` + amountSchema + `,
    "pkv_employer_free": ` + amountSchema + `,
    "pv_employer_free": ` + amountSchema + `,
    "kv_employee": ` + amountSchema + `,
    "pv_employee": ` + amountSchema + `,
    "av_employee": ` + amountSchema + `,
    "pkv_reported": ` + amountSchema + `
  }
}`)

const instructionsCommon = "The user message is the text of one German payroll document, transcribed from a PDF. " +
	"Copy values exactly as printed; use an empty string for anything not printed and never compute or guess. Amounts are " +
	"decimal strings with a dot and no thousands separator (1.234,56 becomes 1234.56)."

// maxText bounds the text sent to the model; payslips are one or two pages.
const maxText = 30_000

// extractPayslip is the fallback when the DATEV layout parser cannot read a payslip.
func extractPayslip(ctx context.Context, ex Extractor, text string) (PayslipData, *llm.Extraction, error) {
	res, err := ex.Extract(ctx, llm.ExtractRequest{Task: PayslipTask, Schema: payslipSchema, Text: clip(text),
		Instructions: "Extract the monthly Brutto/Netto-Abrechnung (payslip). " + instructionsCommon +
			" Social insurance amounts (kv, pv, rv, av) are the employee shares of the SV block: when it has an L and an S row" +
			" (laufende and sonstige Bezüge) give their sum; a separately printed KV-Zusatzbeitrag belongs to kv and a PV" +
			" Beitragszuschlag für Kinderlose to pv (add them); a value printed after another column marker is not that field's." +
			" A voluntary member whose employer pays the Kasse prints no KV/PV in the SV block but a Netto-Abzug" +
			" (Gesamtbeitrag zur KV / PV, freiwillige KV): put it in kv_voluntary / pv_voluntary (a joint KV/PV line in" +
			" kv_voluntary) and the employer's Zuschuss zur KV / PV in kv_subsidy / pv_subsidy, leaving kv and pv empty; bav is the Entgeltumwandlung as a positive amount;" +
			" one_off is the sum of the month's Einmalbezüge (Urlaubsgeld, Weihnachtsgeld, Bonus, Prämie), empty when none;" +
			" equity is the geldwerter Vorteil of equity compensation (RSU vesting, ESPP) in the gross, empty when none;" +
			" equity_kind is rsu for vested units (RSU), purchase for discounted shares bought (ESPP, Mitarbeiteraktien), empty when none or unclear." +
			" DATEV prints the month's values next to a cumulative block (Verdienstbescheinigung, Jahreswerte): gross, tax_gross," +
			" lohnsteuer etc. are the MONTH's values (tax_gross and lohnsteuer are the sum of the L and S rows);" +
			" ytd_tax_gross is the cumulative Steuer-Brutto. kind is correction for a Korrektur-/Rückrechnung of a past month," +
			" supplement for a separate Abrechnung of sonstige Bezüge, else regular. employer is the company in the address" +
			" block, never the form's title. vacation_taken is the printed count of vacation days taken so far this year" +
			" (Url.Tg.gen., Urlaub genommen), never the entitlement (Anspruch) or the remainder (Resturlaub)."})
	if err != nil {
		return PayslipData{}, nil, err
	}
	var a struct {
		Employer                        *string
		Period                          string
		Gross, Net                      string
		TaxGross                        *string `json:"tax_gross"`
		Lohnsteuer, Soli, Kirchensteuer *string
		KV, PV, RV, AV, Payout, BAV     *string
		OneOff                          *string `json:"one_off"`
		Equity                          *string
		EquityKind                      *string `json:"equity_kind"`
		YTDTaxGross                     *string `json:"ytd_tax_gross"`
		Kind                            *string
		TaxClass                        numStr  `json:"tax_class"`
		KVVoluntary                     *string `json:"kv_voluntary"`
		PVVoluntary                     *string `json:"pv_voluntary"`
		KVSubsidy                       *string `json:"kv_subsidy"`
		PVSubsidy                       *string `json:"pv_subsidy"`
		VacationTaken                   *string `json:"vacation_taken"`
	}
	if err := json.Unmarshal(res.JSON, &a); err != nil {
		return PayslipData{}, nil, &llm.ValidationError{Task: PayslipTask}
	}
	period, err := time.Parse("2006-01", a.Period)
	if err != nil {
		return PayslipData{}, nil, &llm.ValidationError{Task: PayslipTask}
	}
	out := PayslipData{Employer: deref(a.Employer), Period: period, Currency: "EUR", TaxGross: dec(a.TaxGross),
		Lohnsteuer: dec(a.Lohnsteuer), Soli: dec(a.Soli), Kirchensteuer: dec(a.Kirchensteuer), KV: dec(a.KV), PV: dec(a.PV),
		RV: dec(a.RV), AV: dec(a.AV), Payout: dec(a.Payout), BAV: abs(dec(a.BAV)), OneOff: abs(dec(a.OneOff)),
		Equity: abs(dec(a.Equity)), YTDTaxGross: abs(dec(a.YTDTaxGross)), Kind: PayslipRegular}
	// A Firmenzahler's share fills KV/PV the SV block does not print (see voluntaryShare); a kv that
	// repeats kv_voluntary is the Gesamtbeitrag put in both, not the share.
	if out.KV == nil || out.KV.IsZero() || sameAmount(out.KV, dec(a.KVVoluntary)) {
		if v := voluntaryShare(dec(a.KVVoluntary), dec(a.KVSubsidy)); v != nil {
			out.KV = v
		}
	}
	if out.PV == nil || out.PV.IsZero() || sameAmount(out.PV, dec(a.PVVoluntary)) {
		if v := voluntaryShare(dec(a.PVVoluntary), dec(a.PVSubsidy)); v != nil {
			out.PV = v
		}
	}
	out.KV, out.PV, out.RV, out.AV = abs(out.KV), abs(out.PV), abs(out.RV), abs(out.AV)
	// The Firmenzahler rows of the text itself win over the model's reading of them: the model may
	// put the Gesamtbeitrag in kv / pv, or miss the rows of a prose transcription (ParserVersion 7).
	correctVoluntary(&out, text)
	if out.Equity != nil && a.EquityKind != nil && validEquityKind(*a.EquityKind) {
		out.EquityKind = *a.EquityKind
	}
	if a.Kind != nil && PayslipKind(*a.Kind).Valid() {
		out.Kind = PayslipKind(*a.Kind)
	}
	if a.VacationTaken != nil && *a.VacationTaken != "" {
		out.VacationTaken = dayCount(*a.VacationTaken)
	}
	if c, err := strconv.Atoi(string(a.TaxClass)); err == nil && c >= 1 && c <= 6 {
		out.TaxClass = c
	}
	g, n := dec(&a.Gross), dec(&a.Net)
	if g == nil || n == nil {
		return PayslipData{}, nil, &llm.ValidationError{Task: PayslipTask}
	}
	out.Gross, out.Net = *g, *n
	return out, res, nil
}

// extractCertificate is the fallback for a Lohnsteuerbescheinigung.
func extractCertificate(ctx context.Context, ex Extractor, text string) (CertificateData, *llm.Extraction, error) {
	res, err := ex.Extract(ctx, llm.ExtractRequest{Task: CertificateTask, Schema: certificateSchema, Text: clip(text),
		Instructions: "Extract the Lohnsteuerbescheinigung (annual wage tax certificate) by its line numbers: period_from and period_to = " +
			"line 1 (Dauer des Dienstverhältnisses / Bescheinigungszeitraum, as YYYY-MM-DD in the certificate's year), gross = 3, " +
			"lohnsteuer = 4, soli = 5, kirchensteuer = 6, kirchensteuer_spouse = 7, kirchensteuer_oneoff = 13, " +
			"kirchensteuer_oneoff_spouse = 14, commute_tax_free = 17, commute_flat_taxed = 18, rv_employer = 22a, " +
			"rv_employer_prof = 22b, rv_employee = 23a, rv_employee_prof = 23b, kv_employer_free = 24a, pkv_employer_free = 24b, " +
			"pv_employer_free = 24c, kv_employee = 25, pv_employee = 26, av_employee = 27, pkv_reported = 28; " +
			"issued_on is the print date (Datum); corrected is true for a corrected (korrigierte) certificate; employer is " +
			"the name in 'Anschrift und Steuernummer des Arbeitgebers', never the boilerplate. " + instructionsCommon})
	if err != nil {
		return CertificateData{}, nil, err
	}
	var a struct {
		Employer            *string
		Year                int
		PeriodFrom          *string `json:"period_from"`
		PeriodTo            *string `json:"period_to"`
		IssuedOn            *string `json:"issued_on"`
		Corrected           *bool
		Gross, Lohnsteuer   string
		Soli, Kirchensteuer *string
		KirchensteuerSpouse *string `json:"kirchensteuer_spouse"`
		KiStOneOff          *string `json:"kirchensteuer_oneoff"`
		KiStOneOffSpouse    *string `json:"kirchensteuer_oneoff_spouse"`
		CommuteTaxFree      *string `json:"commute_tax_free"`
		CommuteFlatTaxed    *string `json:"commute_flat_taxed"`
		RVEmployer          *string `json:"rv_employer"`
		RVEmployerProf      *string `json:"rv_employer_prof"`
		RVEmployee          *string `json:"rv_employee"`
		RVEmployeeProf      *string `json:"rv_employee_prof"`
		KVEmployerFree      *string `json:"kv_employer_free"`
		PKVEmployerFree     *string `json:"pkv_employer_free"`
		PVEmployerFree      *string `json:"pv_employer_free"`
		KVEmployee          *string `json:"kv_employee"`
		PVEmployee          *string `json:"pv_employee"`
		AVEmployee          *string `json:"av_employee"`
		PKVReported         *string `json:"pkv_reported"`
	}
	if err := json.Unmarshal(res.JSON, &a); err != nil {
		return CertificateData{}, nil, &llm.ValidationError{Task: CertificateTask}
	}
	g, l := dec(&a.Gross), dec(&a.Lohnsteuer)
	if g == nil || l == nil || a.Year < 2000 {
		return CertificateData{}, nil, &llm.ValidationError{Task: CertificateTask}
	}
	out := CertificateData{Employer: deref(a.Employer), Year: a.Year, Gross: *g, Lohnsteuer: *l, Soli: dec(a.Soli),
		Kirchensteuer: dec(a.Kirchensteuer), KirchensteuerSpouse: dec(a.KirchensteuerSpouse), CommuteTaxFree: dec(a.CommuteTaxFree),
		RVEmployer: dec(a.RVEmployer), RVEmployee: dec(a.RVEmployee), KVEmployee: dec(a.KVEmployee), PVEmployee: dec(a.PVEmployee),
		AVEmployee: dec(a.AVEmployee), KirchensteuerOneOff: dec(a.KiStOneOff), KirchensteuerOneOffSpouse: dec(a.KiStOneOffSpouse),
		CommuteFlatTaxed: dec(a.CommuteFlatTaxed), RVEmployerProf: dec(a.RVEmployerProf), RVEmployeeProf: dec(a.RVEmployeeProf),
		KVEmployerFree: dec(a.KVEmployerFree), PKVEmployerFree: dec(a.PKVEmployerFree), PVEmployerFree: dec(a.PVEmployerFree),
		PKVReported: dec(a.PKVReported), PeriodFrom: isoDay(a.PeriodFrom), PeriodTo: isoDay(a.PeriodTo), IssuedOn: isoDay(a.IssuedOn),
		Corrected: a.Corrected != nil && *a.Corrected}
	if out.PeriodFrom == nil || out.PeriodTo == nil || out.PeriodTo.Before(*out.PeriodFrom) {
		out.PeriodFrom, out.PeriodTo = nil, nil
	}
	return out, res, nil
}

// isoDay parses an optional YYYY-MM-DD.
func isoDay(s *string) *time.Time {
	if s == nil {
		return nil
	}
	t, err := time.Parse("2006-01-02", *s)
	if err != nil {
		return nil
	}
	return &t
}

// numStr is a whole number the schema asks as a string ("" = not printed); a bare JSON number or null
// is accepted too, so an answer of an older schema version still reads.
type numStr string

// UnmarshalJSON implements json.Unmarshaler.
func (n *numStr) UnmarshalJSON(b []byte) error {
	switch {
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*n = numStr(strings.TrimSpace(s))
	case string(b) == "null":
		*n = ""
	default:
		*n = numStr(b)
	}
	return nil
}

func clip(s string) string {
	if len(s) > maxText {
		s = s[:maxText]
	}
	return strings.ToValidUTF8(s, "")
}

func dec(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &v
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return truncate(strings.TrimSpace(*s), 200)
}
