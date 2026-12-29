package statements

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// MT940 reads SWIFT MT940 statements: the statement lines of every bank, and fields :86: and :25:
// as the country's banks fill them, the installation's dialect (the country pack's
// finance/port.MT940Kind; German banks: the DK structured subfields ?00..?63 and the SEPA keywords
// EREF+, MREF+, CRED+, SVWZ+). Without a dialect :86: is the purpose text and :25: an IBAN.
type MT940 struct {
	// dialect is the dialect to read; nil: the installed one.
	dialect *mt940Dialect
}

// mt940Dialect is a dialect of the catalogue, ready to apply.
type mt940Dialect struct {
	key        string
	codeDigits int            // the leading business transaction code of :86:
	sub        *regexp.Regexp // a subfield marker and its two digits
	purpose    []string
	name       []string
	iban       []string
	bookingTxt []string
	keywords   *regexp.Regexp    // nil: none
	fields     map[string]string // purpose, creditor_id, mandate, end_to_end → keyword
	noValue    []string
	account    *finport.MT940Account
	text       *textReader // :86: as a structured text without subfields (the Dutch «/TRTP/…»)
}

// dialectFrom compiles a catalogue dialect (finport's checks passed: two-digit subfield codes,
// keywords of capitals).
func dialectFrom(d *finport.MT940Dialect) *mt940Dialect {
	out := &mt940Dialect{key: d.Key, codeDigits: d.Details.CodeDigits,
		purpose: d.Details.Purpose, name: d.Details.Name, iban: d.Details.IBAN, bookingTxt: d.Details.BookingText,
		fields: d.Fields, noValue: d.NoValue, account: d.Account, text: textReaderFrom(d.Text)}
	if d.Details.Subfield != "" {
		out.sub = regexp.MustCompile(regexp.QuoteMeta(d.Details.Subfield) + `(\d{2})`)
	}
	if len(d.Keywords) > 0 {
		out.keywords = regexp.MustCompile(`(` + strings.Join(d.Keywords, "|") + `)\+`)
	}
	return out
}

func (m MT940) d() *mt940Dialect {
	if m.dialect != nil {
		return m.dialect
	}
	if f := installedMT940.Load(); f != nil {
		return (*f)().dialect
	}
	return nil
}

// installedMT940 is the installed pack's dialect (UseInstalledMT940).
var installedMT940 atomic.Pointer[func() MT940]

// UseInstalledMT940 installs the dialect an MT940 without one reads: finance installs the
// installed pack's when it loads; nothing else does. Without it a plain MT940 is read.
func UseInstalledMT940(installed func() MT940) { installedMT940.Store(&installed) }

// MT940In is the MT940 reader of the catalogue dialect d (nil: plain MT940).
func MT940In(d *finport.MT940Dialect) MT940 {
	if d == nil {
		return MT940{}
	}
	return MT940{dialect: dialectFrom(d)}
}

// Format implements FileImporter.
func (MT940) Format() string { return string(TxMT940) }

// Detect implements FileImporter.
func (MT940) Detect(filename string, head []byte) int {
	h := string(head)
	if strings.Contains(h, ":20:") && strings.Contains(h, ":25:") && (strings.Contains(h, ":60F:") || strings.Contains(h, ":60M:")) {
		return 95
	}
	lower := strings.ToLower(filename)
	if (strings.HasSuffix(lower, ".sta") || strings.HasSuffix(lower, ".mt940")) && strings.Contains(h, ":61:") {
		return 60
	}
	return 0
}

// field61 is the statement line: value date YYMMDD, optional booking date MMDD, D/C/RD/RC, an
// optional funds code, the amount with a decimal comma, the transaction type N+3 and references.
var field61 = regexp.MustCompile(`^(\d{6})(\d{4})?(RC|RD|C|D)([A-Z])?(\d+,\d{0,2})N?([A-Z0-9]{3})?([^/]*)(?://(.*))?`)

var mt940Tag = regexp.MustCompile(`^:(\d{2}[A-Z]?):`)

type mt940Line struct {
	tag   string
	value string
}

// mt940Fields splits the text into tagged fields; continuation lines belong to the previous field.
// :86: continuations are joined without a separator (the bank wrapped at a fixed width).
func mt940Fields(text string) []mt940Line {
	var out []mt940Line
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimRight(raw, " \r")
		if m := mt940Tag.FindStringSubmatch(line); m != nil {
			out = append(out, mt940Line{tag: m[1], value: line[len(m[0]):]})
			continue
		}
		if line == "-" || line == "" || len(out) == 0 {
			if line == "-" {
				out = append(out, mt940Line{tag: "-"})
			}
			continue
		}
		last := &out[len(out)-1]
		if last.tag == "86" {
			last.value += line
		} else {
			last.value += "\n" + line
		}
	}
	return out
}

// Parse implements FileImporter.
func (m MT940) Parse(data []byte) (Statement, error) {
	d := m.d()
	var st Statement
	var pending *RawTransaction
	flush := func() {
		if pending != nil {
			st.Transactions = append(st.Transactions, *pending)
			pending = nil
		}
	}
	for _, f := range mt940Fields(string(decodeText(data))) {
		switch f.tag {
		case "25":
			iban := d.accountIBAN(f.value)
			if st.IBAN != "" && iban != "" && iban != st.IBAN {
				return Statement{}, fmt.Errorf("%w: the file holds statements of several accounts", ErrInvalid)
			}
			if iban != "" {
				st.IBAN = iban
			}
		case "60F", "60M":
			if len(f.value) >= 10 {
				st.Currency = f.value[7:10]
			}
		case "62F", "62M":
			flush()
			if amt, at, ok := mt940Balance(f.value); ok {
				st.Balance, st.BalanceAt = &amt, &at
			}
		case "61":
			flush()
			t, err := mt940Statement(f.value, st.Currency)
			if err != nil {
				return Statement{}, err
			}
			pending = &t
		case "86":
			if pending != nil {
				d.applyDetails(pending, f.value)
			}
		case "-":
			flush()
		}
	}
	flush()
	if len(st.Transactions) == 0 && st.IBAN == "" {
		return Statement{}, fmt.Errorf("%w: no MT940 statement found", ErrInvalid)
	}
	return st, nil
}

// accountIBAN reads :25:, which is an IBAN or, with the dialect's account form, "bank code/account
// number" (a currency may follow the account number).
func (d *mt940Dialect) accountIBAN(v string) string {
	v = strings.TrimSpace(strings.SplitN(v, "\n", 2)[0])
	if iban := NormalizeIBAN(v); iban != "" {
		return iban
	}
	if d == nil || d.account == nil {
		return ""
	}
	code, acct, ok := strings.Cut(v, "/")
	if !ok {
		return ""
	}
	acct = strings.TrimSpace(acct)
	if n := len(acct); n > 3 && strings.Trim(acct[n-3:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
		acct = strings.TrimSpace(acct[:n-3]) // «1234567890EUR»: the account's currency
	}
	a := d.account
	return bbanIBAN(a.Country, a.BankCode, a.Account, code, acct)
}

func mt940Balance(v string) (decimal.Decimal, time.Time, bool) {
	// C261118EUR1180,44
	if len(v) < 11 {
		return decimal.Decimal{}, time.Time{}, false
	}
	at, err := time.Parse("060102", v[1:7])
	if err != nil {
		return decimal.Decimal{}, time.Time{}, false
	}
	amt, err := parseAmount(v[10:], true)
	if err != nil {
		return decimal.Decimal{}, time.Time{}, false
	}
	if v[0] == 'D' {
		amt = amt.Neg()
	}
	return amt, at, true
}

func mt940Statement(v, currency string) (RawTransaction, error) {
	m := field61.FindStringSubmatch(strings.SplitN(v, "\n", 2)[0])
	if m == nil {
		return RawTransaction{}, fmt.Errorf("%w: MT940 :61: line %q", ErrInvalid, truncate(v, 40))
	}
	value, err := time.Parse("060102", m[1])
	if err != nil {
		return RawTransaction{}, fmt.Errorf("%w: MT940 value date", ErrInvalid)
	}
	booking := value
	if m[2] != "" {
		b, err := time.Parse("0102", m[2])
		if err != nil {
			return RawTransaction{}, fmt.Errorf("%w: MT940 booking date", ErrInvalid)
		}
		booking = time.Date(value.Year(), b.Month(), b.Day(), 0, 0, 0, 0, time.UTC)
		// Booked in January for a December value date or the other way round.
		switch {
		case value.Month() == time.December && b.Month() == time.January:
			booking = booking.AddDate(1, 0, 0)
		case value.Month() == time.January && b.Month() == time.December:
			booking = booking.AddDate(-1, 0, 0)
		}
	}
	amt, err := parseAmount(m[5], true)
	if err != nil {
		return RawTransaction{}, err
	}
	// D = debit, RC = reversal of a credit (money out as well).
	if m[3] == "D" || m[3] == "RC" {
		amt = amt.Neg()
	}
	t := RawTransaction{BookingDate: booking, ValueDate: &value, Amount: amt, Currency: currency,
		BankTxCode: m[6]}
	ref := strings.TrimSpace(m[8])
	if ref != "" && ref != "NONREF" {
		t.SourceTxID = ref
	}
	t.Raw = map[string]any{"format": "mt940", "line61": truncate(v, 200)}
	return t, nil
}

// applyDetails reads :86: in the dialect: with the DK dialect "GVC?00text?20..?29 purpose?30BIC
// ?31IBAN?32..?33 name?34key?60..?63". Without a dialect, or without subfields, the field is the
// purpose text.
func (d *mt940Dialect) applyDetails(t *RawTransaction, v string) {
	if d == nil {
		t.Purpose = clean(v)
		return
	}
	if n := d.codeDigits; n > 0 && len(v) >= n && digits(v[:n]) {
		t.BankTxCode = v[:n]
		v = v[n:]
	}
	subs := map[string]string{}
	var locs [][]int
	if d.sub != nil {
		locs = d.sub.FindAllStringSubmatchIndex(v, -1)
	}
	for i, loc := range locs {
		end := len(v)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		subs[v[loc[2]:loc[3]]] += v[loc[1]:end]
	}
	if len(locs) == 0 {
		t.Purpose = clean(v)
		d.text.apply(t, v)
		return
	}
	join := func(codes []string) string {
		var b strings.Builder
		for _, k := range codes {
			b.WriteString(subs[k])
		}
		return b.String()
	}
	text := join(d.purpose)
	t.Counterparty = clean(join(d.name))
	t.CounterpartyIBAN = NormalizeIBAN(join(d.iban))
	parts := d.keywordParts(text)
	if k, ok := d.fields["purpose"]; ok && hasKey(parts, k) {
		t.Purpose = clean(parts[k])
	} else if d.keywords != nil {
		t.Purpose = clean(d.keywords.ReplaceAllString(text, " "))
	} else {
		t.Purpose = clean(text)
	}
	t.CreditorID = clean(parts[d.fields["creditor_id"]])
	t.MandateRef = clean(parts[d.fields["mandate"]])
	if e := clean(parts[d.fields["end_to_end"]]); !slices.Contains(d.noValue, e) {
		t.EndToEndID = e
	}
	bookingText := clean(join(d.bookingTxt))
	if t.Purpose == "" {
		t.Purpose = bookingText
	}
	t.Raw["booking_text"] = bookingText
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// keywordParts splits "EREF+x MREF+y SVWZ+z" into its keyword values; none without keywords.
func (d *mt940Dialect) keywordParts(s string) map[string]string {
	if d.keywords == nil {
		return map[string]string{}
	}
	return sepaParts(d.keywords, s)
}

// sepaParts splits "EREF+x MREF+y SVWZ+z" into its keyword values (keywords: the keyword
// pattern, its first group the keyword).
func sepaParts(keywords *regexp.Regexp, s string) map[string]string {
	out := map[string]string{}
	locs := keywords.FindAllStringSubmatchIndex(s, -1)
	for i, loc := range locs {
		end := len(s)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		out[s[loc[2]:loc[3]]] = s[loc[1]:end]
	}
	return out
}
