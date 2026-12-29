package statements

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// cardDigits keeps the digits of a masked card account («-21004», «XXXX-XXXXXX-21004»): the last
// five at most.
func cardDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	if len(d) > 5 {
		d = d[len(d)-5:]
	}
	return d
}

// csvCol is a logical column of a bank CSV export.
type csvCol int

const (
	colBooking csvCol = iota
	colValue
	colCounterparty
	colPayer // DKB: payer and payee are separate columns; the sign picks one
	colPayee
	colIBAN
	colPurpose
	colBookingText
	colAmount
	colCurrency
	colCreditorID
	colMandate
	colEndToEnd
	colStatus
	colOwnIBAN
	colCardAccount // a card's account column: the card number's last digits (Amex «Konto #»)
	colDetails     // further details of a card booking (Amex «Weitere Details»)
	colDescriptor  // what the statement shows (Amex «Erscheint auf Ihrer Abrechnung als»)
	colReference   // the booking's reference (Amex «Betreff», PayPal «Transaktionscode»)
	colRelated     // the reference of the booking a row belongs to (PayPal «Zugehöriger Transaktionscode»)
	colImpact      // what the row does to the balance (PayPal «Auswirkung auf Guthaben»: Soll, Haben, Memo)
	colEmailFrom   // the sender's address (PayPal «Absender E-Mail-Adresse»)
	colEmailTo     // the receiver's address (PayPal «Empfänger E-Mail-Adresse»)
	colSign        // the direction of an unsigned amount (ING «Af Bij»)
)

// csvColumns are the logical columns by their names in the statement profiles
// (finance/port.CSVColumns).
var csvColumns = map[string]csvCol{"booking": colBooking, "value": colValue, "counterparty": colCounterparty,
	"payer": colPayer, "payee": colPayee, "iban": colIBAN, "purpose": colPurpose, "booking_text": colBookingText,
	"amount": colAmount, "currency": colCurrency, "creditor_id": colCreditorID, "mandate": colMandate,
	"end_to_end": colEndToEnd, "status": colStatus, "own_iban": colOwnIBAN, "card_account": colCardAccount,
	"details": colDetails, "descriptor": colDescriptor, "reference": colReference, "related": colRelated,
	"impact": colImpact, "email_from": colEmailFrom, "email_to": colEmailTo, "sign": colSign}

// csvProfile maps one bank's export to RawTransaction. Columns are found by header name, so a
// reordered export still parses; the profile is chosen by its signature headers. The profiles are
// the country pack's statement profiles (finance/port.BankCSVKind, profilesFrom; none without a
// pack) and the layouts of the plugins' statement formats (statement_formats.go).
type csvProfile struct {
	id    string
	bank  string
	comma rune
	// signatures: the profile matches a header row containing all names of any one signature.
	signatures   [][]string
	cols         map[csvCol][]string
	dates        []string
	decimalComma bool
	// skip reports rows that are not booked yet (pending card payments).
	skip func(status string) bool
	// autoDecimal reads each amount as «1.234,56» or «1,234.56», whichever it is.
	autoDecimal bool
	// invert flips the sign: card issuers list purchases as positive amounts.
	invert bool
	// kind of the account the file creates; uidPrefix + colCardAccount identifies it.
	kind      AccountKind
	uidPrefix string
	// weakSignatures match only when the file name has one of filenameHints (a header too common
	// to tell the bank by: «Datum, Beschreibung, Betrag»).
	weakSignatures [][]string
	filenameHints  []string
	// skipRow leaves out a row that is no booking of the account (PayPal memo lines); finish
	// completes the statement from all its rows (a plugin's step: PayPal's account key, names of
	// conversion lines, foreign-currency lines).
	skipRow func(get func(csvCol) string) bool
	finish  func(st *Statement)
	// dayFirstHeaders: a header row with one of them writes slash dates DD/MM by default.
	dayFirstHeaders []string
	// balance reads the account's balance from the lines above the header; nil: none.
	balance *preambleRule
	// debit and credit are the sign column's values of an unsigned amount (ING «Af», «Bij»);
	// none: the amounts are signed.
	debit, credit []string
	// positions: a file without a header row (ABN AMRO TAB), each column at its index, every
	// booking row fields cells long.
	positions map[csvCol]int
	fields    int
	// details reads the purpose's structured text; account makes a bare own account number an
	// IBAN.
	details *textReader
	account *finport.CSVAccount
}

// preambleRule finds the balance line above a header row: a first cell that starts with one of
// prefixes or is one of labels, the amount in the second cell, the day (layout, found by day)
// anywhere in the first.
type preambleRule struct {
	prefixes, labels []string
	decimalComma     bool
	layout           string
	day              *regexp.Regexp
}

// csvFinishers are the steps a pack's profile may name as its finish. None today: the one there was
// (PayPal's) is the paypal plugin's own, which a plugin's statement format brings in Go
// (statement_formats.go).
var csvFinishers = map[string]func(st *Statement){}

// Layouts are the statement layouts of one file of the catalogue kind finance.bank_csv (a pack's
// statement profiles, a plugin's statement format), ready to read: one CSV layout per separator of
// each entry, and the spreadsheet downloads' (an entry with xlsx, its first separator's).
type Layouts struct{ csv, xlsx []csvProfile }

// ReadLayouts reads the layouts of a statement profiles file; path names it in errors. An entry
// that names an unknown finish step or account kind is an error naming the file and the entry.
func ReadLayouts(path string, f *finport.BankCSVFile) (Layouts, error) {
	csv, xlsx, err := profilesFrom(path, f)
	return Layouts{csv: csv, xlsx: xlsx}, err
}

// Keys are the layouts' profile keys, in the file's order.
func (l Layouts) Keys() []string {
	var out []string
	for _, p := range l.csv {
		if !slices.Contains(out, p.id) {
			out = append(out, p.id)
		}
	}
	return out
}

// CSV are the CSV importers of the layouts, in the order Pick tries them.
func (l Layouts) CSV() Importers {
	out := make(Importers, 0, len(l.csv))
	for _, p := range l.csv {
		out = append(out, CSVImporter{profile: p})
	}
	return out
}

// XLSX are the spreadsheet importers of the layouts.
func (l Layouts) XLSX() Importers {
	out := make(Importers, 0, len(l.xlsx))
	for _, p := range l.xlsx {
		out = append(out, XLSXImporter{profile: p})
	}
	return out
}

// profilesFrom turns a statement profiles file into profiles, one per separator of each entry, and
// the profiles of the spreadsheet downloads (an entry with xlsx, its first separator's).
func profilesFrom(path string, f *finport.BankCSVFile) (profiles, xlsx []csvProfile, err error) {
	var errs []error
	var balance *preambleRule
	if f.Preamble != nil && f.Preamble.Balance != nil {
		b := f.Preamble.Balance
		layout, _ := finport.DayLayout(b.Date)
		balance = &preambleRule{prefixes: slices.Clone(b.StartsWith), labels: slices.Clone(b.Equals),
			decimalComma: b.Decimal == finport.DecimalComma, layout: layout, day: dayPattern(layout)}
	}
	for _, e := range f.Entries {
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("%s: entry %q: %s", path, e.Key, fmt.Sprintf(format, args...)))
		}
		p := csvProfile{id: e.Key, bank: e.Bank, decimalComma: e.Decimal == finport.DecimalComma,
			autoDecimal: e.Decimal == finport.DecimalAuto, invert: e.Invert, kind: AccountKind(e.Kind),
			uidPrefix: e.AccountPrefix, signatures: e.Signatures, weakSignatures: e.WeakSignatures,
			filenameHints: e.FilenameHints, dayFirstHeaders: e.DayFirstHeaders, balance: balance,
			cols: map[csvCol][]string{}, fields: e.Fields, details: textReaderFrom(e.Details), account: e.Account}
		if s := e.Sign; s != nil {
			p.debit, p.credit = s.Debit, s.Credit
		}
		if len(e.Positions) > 0 {
			p.positions = map[csvCol]int{}
			for name, at := range e.Positions {
				col, ok := csvColumns[name]
				if !ok {
					fail("position %q is not a column finance reads", name)
					continue
				}
				p.positions[col] = at
			}
		}
		if p.kind != "" && !p.kind.Valid() {
			fail("kind %q is not an account kind", e.Kind)
		}
		for name, headers := range e.Columns {
			col, ok := csvColumns[name]
			if !ok {
				fail("column %q is not one finance reads", name)
				continue
			}
			p.cols[col] = headers
		}
		for _, d := range e.Dates {
			layout, _ := finport.DayLayout(d)
			p.dates = append(p.dates, layout)
		}
		if booked, pending := e.Booked, e.Pending; len(booked) > 0 || len(pending) > 0 {
			p.skip = func(status string) bool {
				if status != "" && len(booked) > 0 && !slices.ContainsFunc(booked, func(b string) bool { return strings.EqualFold(status, b) }) {
					return true
				}
				low := strings.ToLower(status)
				return slices.ContainsFunc(pending, func(w string) bool { return strings.Contains(low, w) })
			}
		}
		if r := e.SkipRows; r != nil {
			col, values := csvColumns[r.Column], r.Values
			p.skipRow = func(get func(csvCol) string) bool {
				v := strings.TrimSpace(get(col))
				return slices.ContainsFunc(values, func(x string) bool { return strings.EqualFold(v, x) })
			}
		}
		if e.Finish != "" {
			if p.finish = csvFinishers[e.Finish]; p.finish == nil {
				steps := strings.Join(slices.Sorted(maps.Keys(csvFinishers)), ", ")
				if steps == "" {
					steps = "it has none"
				}
				fail("finish %q is not a step of finance (%s)", e.Finish, steps)
			}
		}
		for i, sep := range e.Separators {
			q := p
			q.comma, _ = utf8.DecodeRuneInString(sep)
			profiles = append(profiles, q)
			if i == 0 && e.XLSX {
				xlsx = append(xlsx, q)
			}
		}
	}
	return profiles, xlsx, errors.Join(errs...)
}

// dayPattern finds a day written in a Go layout of digits and separators («02.01.2006» →
// \d{2}\.\d{2}\.\d{4}).
func dayPattern(layout string) *regexp.Regexp {
	var b strings.Builder
	for _, r := range layout {
		if r >= '0' && r <= '9' {
			b.WriteString(`\d`)
		} else {
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return regexp.MustCompile(b.String())
}

// CSVImporter reads one bank's CSV export.
type CSVImporter struct{ profile csvProfile }

// Format implements FileImporter.
func (c CSVImporter) Format() string { return "csv:" + c.profile.id }

// Separator is the field separator the importer reads.
func (c CSVImporter) Separator() rune { return c.profile.comma }

func readCSV(text []byte, comma rune) [][]string {
	r := csv.NewReader(bytes.NewReader(text))
	r.Comma, r.FieldsPerRecord, r.LazyQuotes = comma, -1, true
	var rows [][]string
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A malformed preamble line (ING's free text) must not stop the header search.
			continue
		}
		for i := range row {
			row[i] = strings.TrimSpace(row[i])
		}
		rows = append(rows, row)
	}
	return rows
}

// header finds the header row and the column index of each logical column.
func (p csvProfile) header(rows [][]string) (int, map[csvCol]int, bool) {
	i, idx, _, ok := p.headerSig(rows, true)
	return i, idx, ok
}

// headerSig is header; weak reports a match by a weak signature only (tried when withWeak). A
// file without a header row (positions) has its "header" at -1 when its first booking rows have
// the profile's shape.
func (p csvProfile) headerSig(rows [][]string, withWeak bool) (int, map[csvCol]int, bool, bool) {
	if p.positions != nil {
		return -1, p.positions, false, p.shaped(rows)
	}
	if i, idx, ok := p.headerOf(rows, p.signatures); ok {
		return i, idx, false, true
	}
	if !withWeak || len(p.weakSignatures) == 0 {
		return 0, nil, false, false
	}
	i, idx, ok := p.headerOf(rows, p.weakSignatures)
	return i, idx, ok, ok
}

func (p csvProfile) headerOf(rows [][]string, sigs [][]string) (int, map[csvCol]int, bool) {
	for i, row := range rows {
		for _, sig := range sigs {
			if !containsAll(row, sig) {
				continue
			}
			idx := map[csvCol]int{}
			for col, names := range p.cols {
				for _, n := range names {
					// The last occurrence: ING has Saldo;Währung;Betrag;Währung, the amount's
					// currency is the second one.
					if j := lastIndex(row, n); j >= 0 {
						idx[col] = j
						break
					}
				}
			}
			return i, idx, true
		}
	}
	return 0, nil, false
}

// shapedRows is how many booking rows a file without a header must show in its profile's shape.
const shapedRows = 3

// shaped reports whether the first booking rows of a file without a header (up to shapedRows)
// have the profile's fields, a booking day and an amount. The last row of a file's head may be
// cut, so a last row out of shape after one in shape does not count against it.
func (p csvProfile) shaped(rows [][]string) bool {
	var booked [][]string
	for _, row := range rows {
		if !isBlank(row) {
			booked = append(booked, row)
		}
	}
	n := 0
	for i, row := range booked {
		ok := len(row) == p.fields
		if ok {
			_, err := parseDate(row[p.positions[colBooking]], p.dates...)
			_, err2 := parseAmount(row[p.positions[colAmount]], p.decimalComma)
			ok = err == nil && err2 == nil
		}
		if !ok {
			return n > 0 && i == len(booked)-1
		}
		if n++; n == shapedRows {
			break
		}
	}
	return n > 0
}

func containsAll(row, names []string) bool {
	for _, n := range names {
		if !slices.Contains(row, n) {
			return false
		}
	}
	return true
}

func lastIndex(row []string, name string) int {
	for j := len(row) - 1; j >= 0; j-- {
		if row[j] == name {
			return j
		}
	}
	return -1
}

// Detect implements FileImporter.
func (c CSVImporter) Detect(filename string, head []byte) int {
	return c.profile.detect(filename, readCSV(head, c.profile.comma))
}

// detect scores a file's rows: 90 for the profile's header, 40 for a weak header in a file whose
// name hints at the bank.
func (p csvProfile) detect(filename string, rows [][]string) int {
	_, _, weak, ok := p.headerSig(rows, true)
	name := strings.ToLower(filename)
	switch {
	case !ok:
		return 0
	case p.positions != nil:
		// Rows of the profile's shape: likely, more so in a file named like the bank's.
		if slices.ContainsFunc(p.filenameHints, func(h string) bool { return strings.Contains(name, h) }) {
			return 80
		}
		return 60
	case !weak:
		return 90
	}
	for _, h := range p.filenameHints {
		if strings.Contains(name, h) {
			return 40
		}
	}
	return 0
}

// Parse implements FileImporter.
func (c CSVImporter) Parse(data []byte) (Statement, error) {
	p := c.profile
	return p.parseRows(readCSV(decodeText(data), p.comma))
}

// parseRows reads the rows of an export (CSV records or spreadsheet rows).
func (p csvProfile) parseRows(rows [][]string) (Statement, error) {
	hdr, idx, ok := p.header(rows)
	if !ok {
		return Statement{}, ErrUnknownFormat
	}
	if _, ok := idx[colAmount]; !ok {
		return Statement{}, fmt.Errorf("%w: %s CSV without an amount column", ErrInvalid, p.bank)
	}
	preamble := rows[:max(hdr, 0)]
	st := Statement{IBAN: preambleIBAN(preamble), Currency: "EUR", BankName: p.bank, Kind: p.kind}
	st.Balance, st.BalanceAt = p.balance.read(preamble)
	if p.invert {
		// A card statement's preamble names no account balance of ours.
		st.IBAN, st.Balance, st.BalanceAt = "", nil, nil
	}
	var names []string
	if hdr >= 0 {
		names = rows[hdr]
	} else {
		// A file without a header: its raw fields go by the columns' names.
		names = make([]string, p.fields)
		for name, col := range csvColumns {
			if j, ok := p.positions[col]; ok {
				names[j] = name
			}
		}
	}
	dates := p.dates
	if j, ok := idx[colBooking]; ok {
		dates = slashOrder(rows[hdr+1:], j, dates, slices.ContainsFunc(p.dayFirstHeaders, func(h string) bool {
			return slices.Contains(names, h)
		}))
	}
	for n, row := range rows[hdr+1:] {
		if isBlank(row) {
			continue
		}
		get := func(col csvCol) string {
			if j, ok := idx[col]; ok && j < len(row) {
				return row[j]
			}
			return ""
		}
		if p.skip != nil && p.skip(get(colStatus)) {
			continue
		}
		if p.skipRow != nil && p.skipRow(get) {
			continue
		}
		// A row without a booking day is not booked yet: Commerzbank exports pending
		// ("vorgemerkt") rows that way, without any status column.
		if strings.TrimSpace(get(colBooking)) == "" {
			continue
		}
		t, err := p.transaction(get, dates)
		if err != nil {
			return Statement{}, fmt.Errorf("row %d: %w", hdr+n+2, err)
		}
		t.Raw = map[string]any{"format": "csv:" + p.id}
		if acct := cardDigits(get(colCardAccount)); acct != "" && p.uidPrefix != "" {
			if st.AccountUID == "" {
				st.AccountUID = p.uidPrefix + acct
				st.AccountName = truncate(p.bank+" …"+acct, 120)
			}
			if uid := p.uidPrefix + acct; !slices.Contains(st.AccountUIDs, uid) {
				st.AccountUIDs = append(st.AccountUIDs, uid)
			}
		}
		for j, name := range names {
			if j < len(row) && name != "" {
				t.Raw[name] = row[j]
			}
		}
		if own := cmp.Or(NormalizeIBAN(get(colOwnIBAN)), accountIBAN(p.account, get(colOwnIBAN))); own != "" && st.IBAN == "" {
			st.IBAN = own
		}
		st.Transactions = append(st.Transactions, t)
	}
	if p.finish != nil {
		p.finish(&st)
	}
	return st, nil
}

func (p csvProfile) transaction(get func(csvCol) string, dates []string) (RawTransaction, error) {
	booking, err := parseDate(get(colBooking), dates...)
	if err != nil {
		return RawTransaction{}, err
	}
	decimalComma := p.decimalComma
	if p.autoDecimal {
		decimalComma = isDecimalComma(get(colAmount))
	}
	amt, err := parseAmount(get(colAmount), decimalComma)
	if err != nil {
		return RawTransaction{}, err
	}
	if p.invert {
		amt = amt.Neg()
	}
	if p.debit != nil {
		sign := strings.TrimSpace(get(colSign))
		is := func(v string) bool { return strings.EqualFold(v, sign) }
		switch {
		case slices.ContainsFunc(p.debit, is):
			amt = amt.Abs().Neg()
		case slices.ContainsFunc(p.credit, is):
			amt = amt.Abs()
		default:
			return RawTransaction{}, fmt.Errorf("%w: %q is neither %s nor %s", ErrInvalid, sign,
				strings.Join(p.debit, "/"), strings.Join(p.credit, "/"))
		}
	}
	t := RawTransaction{BookingDate: booking, Amount: amt, Currency: "EUR",
		Counterparty: clean(get(colCounterparty)), CounterpartyIBAN: NormalizeIBAN(get(colIBAN)),
		Purpose: clean(get(colPurpose)), BankTxCode: clean(get(colBookingText)),
		CreditorID: clean(get(colCreditorID)), MandateRef: clean(get(colMandate))}
	if cur := strings.ToUpper(get(colCurrency)); len(cur) == 3 {
		t.Currency = cur
	}
	if t.Counterparty == "" {
		if amt.Sign() < 0 {
			t.Counterparty = clean(get(colPayee))
		} else {
			t.Counterparty = clean(get(colPayer))
		}
	}
	if e := clean(get(colEndToEnd)); e != "NOTPROVIDED" {
		t.EndToEndID = e
	}
	if v := get(colValue); v != "" {
		if vd, err := parseDate(v, dates...); err == nil {
			t.ValueDate = &vd
		}
	}
	if d := clean(get(colDescriptor)); d != "" && t.Counterparty == "" {
		t.Counterparty = d
	}
	if details := clean(get(colDetails)); details != "" {
		t.Purpose = clean(t.Purpose + " " + details)
	}
	if ref := strings.Trim(clean(get(colReference)), "'\"` "); ref != "" {
		t.SourceTxID, t.EndToEndID = ref, truncate(ref, 64)
	}
	p.details.apply(&t, get(colPurpose))
	if t.Purpose == "" && t.BankTxCode != "" {
		t.Purpose = t.BankTxCode
	}
	return t, nil
}

// preambleIBAN finds the account's IBAN in the lines above the header ("Girokonto";"DE12 …",
// "IBAN;DE12 …", "Kontonummer:";"DE12… / Girokonto").
func preambleIBAN(rows [][]string) string {
	for _, row := range rows {
		for _, cell := range row {
			before, _, _ := strings.Cut(cell, " / ")
			if iban := NormalizeIBAN(before); iban != "" {
				return iban
			}
		}
	}
	return ""
}

// read finds the balance in the lines above the header ("Kontostand vom 18.11.2026:";"1.234,56 €"
// at DKB, "Saldo;1.180,44;EUR" at ING); nil, nil without a rule or a balance line.
func (r *preambleRule) read(rows [][]string) (*decimal.Decimal, *time.Time) {
	if r == nil {
		return nil, nil
	}
	for _, row := range rows {
		if len(row) < 2 || !(slices.ContainsFunc(r.prefixes, func(p string) bool { return strings.HasPrefix(row[0], p) }) ||
			slices.Contains(r.labels, row[0])) {
			continue
		}
		amt, err := parseAmount(row[1], r.decimalComma)
		if err != nil {
			continue
		}
		var at *time.Time
		if m := r.day.FindString(row[0]); m != "" {
			if d, err := time.Parse(r.layout, m); err == nil {
				at = &d
			}
		}
		return &amt, at
	}
	return nil, nil
}

func isBlank(row []string) bool {
	for _, c := range row {
		if c != "" {
			return false
		}
	}
	return true
}

// isDecimalComma reports whether an amount is written «1.234,56» (comma last) rather than
// «1,234.56».
func isDecimalComma(s string) bool {
	c, d := strings.LastIndex(s, ","), strings.LastIndex(s, ".")
	return c > d
}

// slashOrder picks the day/month order of slash dates. A layout whose header names the day first
// (dayFirst: one of the profile's day-first headers, «Datum» in the German American Express
// download) writes DD/MM/YYYY unless a second part above 12 proves MM/DD; the English one
// MM/DD/YYYY unless a first part above 12 proves DD/MM.
func slashOrder(rows [][]string, col int, layouts []string, dayFirst bool) []string {
	ddmm := func() []string {
		out := make([]string, 0, len(layouts))
		for _, l := range layouts {
			out = append(out, strings.NewReplacer("01/02/", "02/01/").Replace(l))
		}
		return out
	}
	for _, row := range rows {
		if col >= len(row) {
			continue
		}
		parts := strings.SplitN(strings.TrimSpace(row[col]), "/", 3)
		if len(parts) != 3 {
			continue
		}
		first, err1 := strconv.Atoi(parts[0])
		second, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil {
			continue
		}
		switch {
		case first > 12:
			return ddmm()
		case second > 12:
			return layouts
		}
	}
	if dayFirst {
		return ddmm()
	}
	return layouts
}
