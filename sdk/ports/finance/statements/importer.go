package statements

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"golang.org/x/text/encoding/charmap"
)

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// FileImporter reads one statement file format (§3 port: CAMT.053, MT940, the country pack's
// statement profiles and the plugins' statement formats: bank CSV exports, spreadsheet downloads).
// Detect scores how sure it is that head (the decoded first bytes) is its format, 0 = not at all;
// Parse reads the whole file. Importers are pure: no I/O, no clock.
type FileImporter interface {
	Format() string
	Detect(filename string, head []byte) int
	Parse(data []byte) (Statement, error)
}

// Importers is the set of known formats; Pick chooses by the highest Detect score.
type Importers []FileImporter

// headSize is how much of a file detection looks at; CSV preambles (ING) are well below it.
const headSize = 8 << 10

// Pick returns the importer for data, or ErrUnknownFormat.
func (is Importers) Pick(filename string, data []byte) (FileImporter, error) {
	head := decodeText(data)
	if len(head) > headSize {
		head = head[:headSize]
	}
	var best FileImporter
	bestScore := 0
	for _, imp := range is {
		if s := imp.Detect(filename, head); s > bestScore {
			best, bestScore = imp, s
		}
	}
	if best == nil {
		return nil, ErrUnknownFormat
	}
	return best, nil
}

// decodeText returns data as UTF-8: bank exports are UTF-8 (with or without BOM) or Windows-1252
// (German banks' older exports).
func decodeText(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if utf8.Valid(data) {
		return data
	}
	out, err := charmap.Windows1252.NewDecoder().Bytes(data)
	if err != nil {
		return data
	}
	return out
}

// parseGermanAmount reads "-1.234,50", "1234,50", "+47,85 €" or "-47.85" (when dotDecimal).
func parseAmount(s string, decimalComma bool) (decimal.Decimal, error) {
	s = strings.TrimSpace(strings.NewReplacer("€", "", "EUR", "", " ", "", " ", "", "'", "").Replace(s))
	if decimalComma {
		s = strings.ReplaceAll(s, ".", "")
		s = strings.Replace(s, ",", ".", 1)
	} else {
		s = strings.ReplaceAll(s, ",", "")
	}
	s = strings.TrimPrefix(s, "+")
	if s == "" {
		return decimal.Decimal{}, fmt.Errorf("%w: empty amount", ErrInvalid)
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("%w: amount %q", ErrInvalid, s)
	}
	return d.Round(2), nil
}

func parseDate(s string, layouts ...string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: date %q", ErrInvalid, s)
}

// bbanIBAN builds the IBAN of an account of country from its bank code (codeLen digits) and
// account number (at most accountLen digits, left-padded with zeros), for a country whose BBAN is
// just these two (MT940 :25: and older CSV exports name accounts that way: «Bankleitzahl/
// Kontonummer» in Germany, codeLen 8 and accountLen 10); "" when they do not fit.
func bbanIBAN(country string, codeLen, accountLen int, bankCode, account string) string {
	bankCode, account = strings.TrimSpace(bankCode), strings.TrimLeft(strings.TrimSpace(account), "0")
	if len(country) != 2 || len(bankCode) != codeLen || account == "" || len(account) > accountLen || !digits(bankCode) ||
		!digits(account) {
		return ""
	}
	bban := bankCode + strings.Repeat("0", accountLen-len(account)) + account
	// ISO 7064 mod 97-10 over BBAN + country + "00" with letters as numbers (A=10 … Z=35).
	var num strings.Builder
	num.WriteString(bban)
	for _, ch := range country {
		if ch < 'A' || ch > 'Z' {
			return ""
		}
		num.WriteString(strconv.Itoa(int(ch-'A') + 10))
	}
	num.WriteString("00")
	rem := 0
	for _, ch := range num.String() {
		rem = (rem*10 + int(ch-'0')) % 97
	}
	return fmt.Sprintf("%s%02d%s", country, 98-rem, bban)
}
