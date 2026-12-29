// Package girocode reads the EPC payment QR code («GiroCode», EPC069-12 «Quick Response Code:
// Guidelines to Enable Data Capture for the Initiation of a SEPA Credit Transfer», versions 001
// and 002) from invoices: the images of a PDF or a photo, and QR codes a PDF draws as vector
// squares. The code carries the beneficiary, IBAN, amount and remittance information exactly, so
// these values replace what the LLM read from the printed page.
//
// Everything here works on untrusted input with bounded work; errors and logs never carry
// payment data.
package girocode

import (
	"errors"
	"math/big"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"golang.org/x/text/encoding/charmap"
)

// Payment is a decoded EPC QR code.
type Payment struct {
	// Version is "001" or "002".
	Version string `json:"version"`
	// BIC is optional from version 002 on.
	BIC  string `json:"bic,omitempty"`
	Name string `json:"name"`
	IBAN string `json:"iban"`
	// Amount in EUR; nil when the code leaves it to the payer.
	Amount  *decimal.Decimal `json:"amount,omitempty"`
	Purpose string           `json:"purpose,omitempty"`
	// Reference is the structured creditor reference (ISO 11649, «RF…»); Text the unstructured
	// remittance information. At most one of them is set.
	Reference string `json:"reference,omitempty"`
	Text      string `json:"text,omitempty"`
	// Info is the beneficiary-to-originator information (shown to the payer, not transferred).
	Info string `json:"info,omitempty"`
}

// ErrNotEPC means the payload is not an EPC QR code (another QR code on the page); ErrInvalid
// that it claims to be one but breaks the format (a wrong IBAN checksum, a bad amount).
var (
	ErrNotEPC  = errors.New("girocode: not an EPC QR code")
	ErrInvalid = errors.New("girocode: invalid EPC QR code")
)

// MaxPayload is the EPC limit for the whole payload in bytes.
const MaxPayload = 331

var (
	bicRe     = regexp.MustCompile(`^[A-Z]{6}[A-Z0-9]{2}([A-Z0-9]{3})?$`)
	ibanRe    = regexp.MustCompile(`^[A-Z]{2}[0-9]{2}[A-Z0-9]{11,30}$`)
	amountRe  = regexp.MustCompile(`^EUR([0-9]{1,9}(\.[0-9]{1,2})?)$`)
	purposeRe = regexp.MustCompile(`^[A-Z0-9]{4}$`)
)

// ibanLength are the IBAN lengths of the SEPA countries a German household meets most; others
// only get the checksum test.
var ibanLength = map[string]int{"DE": 22, "AT": 20, "CH": 21, "NL": 18, "BE": 16, "FR": 27, "LU": 20,
	"IT": 27, "ES": 24, "PL": 28, "CZ": 24, "DK": 18, "SE": 24, "IE": 22, "LI": 21, "GB": 22, "PT": 25,
	"FI": 18, "EE": 20, "LT": 20, "LV": 21, "SK": 24, "SI": 19, "HR": 21, "HU": 28, "RO": 24, "BG": 22,
	"GR": 27, "CY": 28, "MT": 31, "NO": 15, "IS": 26}

// Parse reads an EPC069-12 payload.
func Parse(payload []byte) (*Payment, error) {
	if len(payload) > MaxPayload+8 || !strings.HasPrefix(strings.TrimLeft(string(payload), "\ufeff"), "BCD") {
		return nil, ErrNotEPC
	}
	raw := strings.TrimPrefix(string(payload), "\ufeff")
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	if len(lines) < 7 || strings.TrimSpace(lines[0]) != "BCD" {
		return nil, ErrNotEPC
	}
	for len(lines) < 12 {
		lines = append(lines, "")
	}
	if len(lines) > 12 {
		// Anything after the 12th element must be empty.
		for _, l := range lines[12:] {
			if strings.TrimSpace(l) != "" {
				return nil, ErrInvalid
			}
		}
	}
	p := &Payment{Version: strings.TrimSpace(lines[1])}
	if p.Version != "001" && p.Version != "002" {
		return nil, ErrInvalid
	}
	text, err := decodeCharset(strings.TrimSpace(lines[2]), lines)
	if err != nil {
		return nil, err
	}
	if id := strings.TrimSpace(text[3]); id != "SCT" && id != "INST" {
		return nil, ErrInvalid
	}
	p.BIC = strings.ToUpper(strings.TrimSpace(text[4]))
	if p.BIC != "" && !bicRe.MatchString(p.BIC) {
		return nil, ErrInvalid
	}
	if p.BIC == "" && p.Version == "001" {
		return nil, ErrInvalid
	}
	p.Name = strings.TrimSpace(text[5])
	if p.Name == "" || utf8.RuneCountInString(p.Name) > 70 {
		return nil, ErrInvalid
	}
	p.IBAN = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(text[6]), " ", ""))
	if !ValidIBAN(p.IBAN) {
		return nil, ErrInvalid
	}
	if a := strings.TrimSpace(text[7]); a != "" {
		m := amountRe.FindStringSubmatch(a)
		if m == nil {
			return nil, ErrInvalid
		}
		v, err := decimal.NewFromString(m[1])
		if err != nil || v.LessThan(decimal.New(1, -2)) || v.GreaterThan(decimal.RequireFromString("999999999.99")) {
			return nil, ErrInvalid
		}
		p.Amount = &v
	}
	p.Purpose = strings.ToUpper(strings.TrimSpace(text[8]))
	if p.Purpose != "" && !purposeRe.MatchString(p.Purpose) {
		return nil, ErrInvalid
	}
	p.Reference = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(text[9]), " ", ""))
	p.Text = strings.TrimSpace(text[10])
	if p.Reference != "" && p.Text != "" {
		return nil, ErrInvalid
	}
	if len(p.Reference) > 35 || utf8.RuneCountInString(p.Text) > 140 {
		return nil, ErrInvalid
	}
	p.Info = strings.TrimSpace(text[11])
	if utf8.RuneCountInString(p.Info) > 70 {
		return nil, ErrInvalid
	}
	return p, nil
}

// decodeCharset converts the lines to UTF-8 as the code's character set element says (1 UTF-8,
// 2 ISO 8859-1, 3 ISO 8859-2, 4 ISO 8859-4, 5 ISO 8859-5, 6 ISO 8859-7, 7 ISO 8859-10,
// 8 ISO 8859-15). A Latin-1 code declared as UTF-8 (a common generator bug) is read as Latin-1.
func decodeCharset(set string, lines []string) ([]string, error) {
	var cm *charmap.Charmap
	switch set {
	case "1":
	case "2":
		cm = charmap.ISO8859_1
	case "3":
		cm = charmap.ISO8859_2
	case "4":
		cm = charmap.ISO8859_4
	case "5":
		cm = charmap.ISO8859_5
	case "6":
		cm = charmap.ISO8859_7
	case "7":
		cm = charmap.ISO8859_10
	case "8":
		cm = charmap.ISO8859_15
	default:
		return nil, ErrInvalid
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		switch {
		case cm == nil && utf8.ValidString(l):
			out[i] = l
		case cm == nil:
			out[i], _ = charmap.ISO8859_1.NewDecoder().String(l)
		case utf8.ValidString(l) && !hasHigh(l):
			out[i] = l
		default:
			s, err := cm.NewDecoder().String(l)
			if err != nil {
				return nil, ErrInvalid
			}
			out[i] = s
		}
	}
	return out, nil
}

func hasHigh(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// ValidIBAN checks the format, the country length (where known) and the ISO 13616 mod-97
// checksum.
func ValidIBAN(iban string) bool {
	if !ibanRe.MatchString(iban) {
		return false
	}
	if n, ok := ibanLength[iban[:2]]; ok && len(iban) != n {
		return false
	}
	return mod97(iban[4:]+iban[:4]) == 1
}

// ValidCreditorReference checks an ISO 11649 «RF» reference.
func ValidCreditorReference(ref string) bool {
	if len(ref) < 5 || len(ref) > 25 || !strings.HasPrefix(ref, "RF") {
		return false
	}
	return mod97(ref[4:]+ref[:4]) == 1
}

func mod97(s string) int {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteString(big.NewInt(int64(r - 'A' + 10)).String())
		default:
			return -1
		}
	}
	n, ok := new(big.Int).SetString(b.String(), 10)
	if !ok {
		return -1
	}
	return int(new(big.Int).Mod(n, big.NewInt(97)).Int64())
}

// Refs are the tokens of the remittance information a bank statement will repeat: the creditor
// reference, else the words of the free text that carry a digit (invoice and customer numbers).
func (p *Payment) Refs() []string {
	if p.Reference != "" {
		return []string{p.Reference}
	}
	var out []string
	for _, f := range strings.FieldsFunc(p.Text, func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == ':' || r == '\t'
	}) {
		f = strings.ToUpper(strings.Trim(f, ".-/#"))
		if len(f) >= 4 && len(f) <= 35 && strings.ContainsAny(f, "0123456789") && !strings.Contains(f, "@") {
			out = append(out, f)
		}
		if len(out) == 4 {
			break
		}
	}
	return out
}
