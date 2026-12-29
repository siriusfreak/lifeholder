package equateplus

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// The «Allocations» downloads of one transaction and the Computershare «Confirmation of transfer»
// (§9.75). The allocations come in two layouts, both without a date, an ISIN or a type:
//   - a vest (release): Plan, Instrument, Cost basis (+ unit), Gain per unit (+ unit), Quantity,
//     Tax amount (withheld) — one row per grant; the gain per unit is the market value per share at
//     vest (the cost basis of an RSU is 0), the quantity the gross shares released, the tax what
//     the plan reports withheld for them;
//   - a transfer out of the plan: Plan, Instrument, Quantity — the shares of each grant moved.
//
// invest places the vest by matching it to a payslip vest, the transfer by the confirmation or the
// receiving broker's transfer. The confirmation PDF has a text layer read here deterministically
// (ReadConfirmation); the LLM task (extraction.go) stays the fallback for other EquatePlus PDFs.

var allocColumns = map[string]string{
	"plan": "plan", "instrument": "instrument", "cost basis": "cost", "gain per unit": "gain",
	"gain per unit (unit)": "gainUnit", "quantity": "qty", "tax amount (withheld)": "tax", "tax amount": "tax",
}

// allocHeader maps an allocations header; nil when the header is not one of the two layouts.
func allocHeader(header []string) (map[string]int, string) {
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(spaceRun.ReplaceAllString(h, " ")))
		if k, ok := allocColumns[h]; ok {
			if _, dup := col[k]; !dup {
				col[k] = i
			}
		}
	}
	_, plan := col["plan"]
	_, qty := col["qty"]
	_, inst := col["instrument"]
	if !plan || !qty || !inst {
		return nil, ""
	}
	_, gain := col["gain"]
	_, tax := col["tax"]
	switch {
	case gain && tax:
		return col, invest.AllocVest
	case len(header) == 3:
		return col, invest.AllocTransfer
	}
	return nil, ""
}

// IsAllocations reports whether data is an allocations download (either layout).
func IsAllocations(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return false
	}
	_, layout := allocHeader(header)
	return layout != ""
}

// allocNumberRe is an amount of an English export: thousands with commas, decimals with a dot.
var allocNumberRe = regexp.MustCompile(`^-?[0-9]{1,3}(,[0-9]{3})*(\.[0-9]+)?$|^-?[0-9]+(\.[0-9]+)?$`)

// allocNumber reads «US$ 4,321.09», «1,450», «99.1234» (an English export: a comma always groups
// thousands); any currency sign or code around it is left out.
func allocNumber(s string) (decimal.Decimal, bool) {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r == ',', r == '.', r == '-':
			return r
		}
		return -1
	}, s)
	if !allocNumberRe.MatchString(s) {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(strings.ReplaceAll(s, ",", ""))
	return d, err == nil
}

// parseAllocations reads an allocations download (either layout).
func parseAllocations(data []byte) (invest.EquatePlusAllocations, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return invest.EquatePlusAllocations{}, fmt.Errorf("%w: not UTF-8 text", invest.ErrBadFile)
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return invest.EquatePlusAllocations{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
	}
	col, layout := allocHeader(header)
	if layout == "" {
		return invest.EquatePlusAllocations{}, fmt.Errorf("%w: not an EquatePlus allocations download", invest.ErrBadFile)
	}
	out := invest.EquatePlusAllocations{Layout: layout}
	var canon []string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return invest.EquatePlusAllocations{}, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
		}
		if blankRecord(rec) {
			continue
		}
		get := func(k string) string {
			if i, ok := col[k]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		qty, ok := allocNumber(get("qty"))
		if !ok || !qty.IsPositive() {
			return invest.EquatePlusAllocations{}, fmt.Errorf("%w: quantity %q", invest.ErrBadFile, get("qty"))
		}
		if out.Grants == 0 {
			out.Plan, out.Instrument = truncate(get("plan"), 100), truncate(get("instrument"), 200)
		}
		out.Grants++
		out.Shares = out.Shares.Add(qty)
		if layout == invest.AllocVest {
			price, ok := allocNumber(get("gain"))
			if !ok || !price.IsPositive() {
				return invest.EquatePlusAllocations{}, fmt.Errorf("%w: gain per unit %q", invest.ErrBadFile, get("gain"))
			}
			ccy := firstNonEmpty(eqpCurrency(get("gainUnit")), eqpCurrencyOf(get("gainUnit")), eqpCurrencyOf(get("tax")))
			if ccy == "" || !currencyPattern.MatchString(ccy) {
				return invest.EquatePlusAllocations{}, fmt.Errorf("%w: currency %q", invest.ErrBadFile, get("gainUnit"))
			}
			// One release has one market value: grants at different prices are different vests.
			if out.Currency != "" && (ccy != out.Currency || !price.Equal(out.Price)) {
				return invest.EquatePlusAllocations{}, fmt.Errorf("%w: the rows are of different vests (prices differ)", invest.ErrBadFile)
			}
			out.Price, out.Currency = price, ccy
			if t := get("tax"); t != "" {
				tax, ok := allocNumber(t)
				if !ok {
					return invest.EquatePlusAllocations{}, fmt.Errorf("%w: tax amount %q", invest.ErrBadFile, t)
				}
				out.Tax = out.Tax.Add(tax.Abs())
			}
		}
		canon = append(canon, strings.Join(rec, "\x1f"))
	}
	if out.Grants == 0 {
		return invest.EquatePlusAllocations{}, fmt.Errorf("%w: no rows", invest.ErrBadFile)
	}
	sum := sha256.Sum256([]byte(layout + "\x1e" + strings.Join(canon, "\x1e")))
	out.Key = hex.EncodeToString(sum[:12])
	return out, nil
}

var (
	unitsRe       = regexp.MustCompile(`(?i)^([0-9][0-9\s\x{00a0}\x{202f},.]*)\s*units?\b`)
	destinationRe = regexp.MustCompile(`(?i)brokerage account\s+([A-Za-z0-9\-]{3,40})\s+at\s+(.+?)\s*$`)
)

// ReadConfirmation reads the text layer of a «Confirmation of transfer» (one string per
// page). ok is false when the text is not one; an error when it is one with a field unreadable.
func ReadConfirmation(pages []string) (invest.EquatePlusTransfer, bool, error) {
	var lines []string
	for _, p := range pages {
		for l := range strings.SplitSeq(p, "\n") {
			if l = strings.TrimSpace(strings.Map(normalizeSpace, l)); l != "" {
				lines = append(lines, l)
			}
		}
	}
	found := false
	for _, l := range lines {
		if strings.EqualFold(l, "Confirmation of transfer") {
			found = true
			break
		}
	}
	if !found {
		return invest.EquatePlusTransfer{}, false, nil
	}
	// valueOf is the text after «label:» on its line, else the next line.
	valueOf := func(label string) string {
		for i, l := range lines {
			rest, ok := cutPrefixFold(l, label)
			if !ok {
				continue
			}
			rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), ":"))
			if rest != "" {
				return rest
			}
			if i+1 < len(lines) && !strings.HasSuffix(lines[i+1], ":") {
				return lines[i+1]
			}
			return ""
		}
		return ""
	}
	var t invest.EquatePlusTransfer
	t.TransactionID = truncate(valueOf("Transaction ID"), 100)
	t.ISIN = strings.ToUpper(valueOf("ISIN"))
	if !invest.ValidISIN(t.ISIN) {
		return invest.EquatePlusTransfer{}, true, fmt.Errorf("%w: the confirmation names no valid ISIN", invest.ErrBadFile)
	}
	t.Ticker = truncate(valueOf("Instrument"), 20)
	day, ok := parseEQPDate(valueOf("Execution date"))
	if !ok {
		return invest.EquatePlusTransfer{}, true, fmt.Errorf("%w: execution date", invest.ErrBadFile)
	}
	t.Executed = day
	if s, ok := parseEQPDate(valueOf("Settlement date")); ok {
		t.Settled = &s
	}
	for i, l := range lines {
		m := unitsRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		qty, ok := allocNumber(strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, m[1]))
		if !ok || !qty.IsPositive() {
			continue
		}
		t.Shares = qty
		// The security's name is printed above the transfer line («<name>», «Transfer», «N units»).
		for j := i - 1; j >= 0 && j >= i-3; j-- {
			if strings.EqualFold(lines[j], "Transfer") || strings.HasSuffix(lines[j], ":") {
				continue
			}
			if strings.Contains(strings.ToLower(lines[j]), "share") {
				t.Name = truncate(lines[j], 200)
			}
			break
		}
		break
	}
	if !t.Shares.IsPositive() {
		return invest.EquatePlusTransfer{}, true, fmt.Errorf("%w: transfer quantity", invest.ErrBadFile)
	}
	for _, l := range lines {
		if m := destinationRe.FindStringSubmatch(l); m != nil {
			t.DestinationAccount, t.DestinationBroker = strings.ToUpper(m[1]), truncate(m[2], 100)
			break
		}
	}
	return t, true, nil
}

func normalizeSpace(r rune) rune {
	if r == ' ' || r == ' ' || r == ' ' {
		return ' '
	}
	return r
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return "", false
	}
	return s[len(prefix):], true
}
