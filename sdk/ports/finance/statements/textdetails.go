package statements

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	finport "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// textReader reads booking fields out of a structured free text (finance/port.TextDetails): the
// slash-coded SEPA description of the Dutch banks («/TRTP/SEPA OVERBOEKING/IBAN/NL…/NAME/…/REMI/
// …/EREF/…», MT940 :86: and ABN AMRO's TAB file) or a labelled one («SEPA iDEAL IBAN: NL… Naam: …
// Omschrijving: …»).
type textReader struct {
	slash, labels *textForm
	noValue       []string
}

// textForm is a compiled form: the pattern of its keys (the key the first group) and the key of
// each booking field.
type textForm struct {
	keys   *regexp.Regexp
	fields map[string]string
	slash  bool
}

// textReaderFrom compiles a catalogue's structured-text reader (finport's checks passed); nil
// for none.
func textReaderFrom(d *finport.TextDetails) *textReader {
	if d == nil {
		return nil
	}
	r := &textReader{noValue: slices.Clone(d.NoValue)}
	quoted := func(keys []string) string {
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = regexp.QuoteMeta(k)
		}
		// The longer key first: «Machtiging ID:» before «ID:».
		slices.SortStableFunc(out, func(a, b string) int { return len(b) - len(a) })
		return strings.Join(out, "|")
	}
	if f := d.Slash; f != nil {
		r.slash = &textForm{keys: regexp.MustCompile(`/(` + quoted(f.Keys) + `)/`), fields: f.Fields, slash: true}
	}
	if f := d.Labels; f != nil {
		r.labels = &textForm{keys: regexp.MustCompile(`(?:^|\s)(` + quoted(f.Keys) + `)`), fields: f.Fields}
	}
	return r
}

// parts splits text into the values of its keys and the text before the first key; ok is false
// when text is not in the form (a slash text starts with one of its keys, a labelled one names
// at least one).
func (f *textForm) parts(text string) (values map[string]string, lead string, ok bool) {
	text = strings.TrimSpace(text)
	locs := f.keys.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 || (f.slash && locs[0][0] != 0) {
		return nil, "", false
	}
	values = map[string]string{}
	for i, loc := range locs {
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		v := text[loc[1]:end]
		if f.slash && i+1 == len(locs) {
			v = strings.TrimRight(v, "/")
		}
		k := text[loc[2]:loc[3]]
		if _, dup := values[k]; !dup {
			values[k] = clean(v)
		}
	}
	return values, clean(text[:locs[0][0]]), true
}

// apply fills t from text, when text is in one of the reader's forms: the fields the columns (or
// :86: subfields) left empty, and the purpose, which becomes the text's free-text part. It reports
// whether text was in a form.
func (r *textReader) apply(t *RawTransaction, text string) bool {
	if r == nil {
		return false
	}
	for _, f := range []*textForm{r.slash, r.labels} {
		if f == nil {
			continue
		}
		values, lead, ok := f.parts(text)
		if !ok {
			continue
		}
		get := func(field string) string {
			k, ok := f.fields[field]
			if !ok {
				return ""
			}
			v := values[k]
			if slices.Contains(r.noValue, v) {
				return ""
			}
			return v
		}
		setIfEmpty := func(dst *string, v string) {
			if *dst == "" {
				*dst = v
			}
		}
		// An identifier is one word; a labelled text may go on after it without a label («Incassant
		// ID: NL98ZZZ… Doorlopende incasso»).
		word := func(field string) string {
			w, _, _ := strings.Cut(get(field), " ")
			return w
		}
		setIfEmpty(&t.Counterparty, get("counterparty"))
		setIfEmpty(&t.CounterpartyIBAN, NormalizeIBAN(word("iban")))
		setIfEmpty(&t.CreditorID, word("creditor_id"))
		setIfEmpty(&t.MandateRef, word("mandate"))
		setIfEmpty(&t.EndToEndID, truncate(get("end_to_end"), 64))
		bookingText := get("booking_text")
		if _, named := f.fields["booking_text"]; !named {
			bookingText = lead
		}
		setIfEmpty(&t.BankTxCode, truncate(bookingText, 64))
		if p := get("purpose"); p != "" {
			t.Purpose = p
		} else if t.Purpose == clean(text) {
			// No free text: the text before the keys or the booking text names the booking
			// («SEPA iDEAL», «SEPA Incasso»); without either the whole text stays.
			t.Purpose = cmp.Or(lead, bookingText, t.Purpose)
		}
		return true
	}
	return false
}

// accountIBAN is the IBAN of a bare account number in a statement (finance/port.CSVAccount): the
// IBAN of a's country whose BBAN is a's bank and the number left-padded with zeros; "" when the
// number does not fit.
func accountIBAN(a *finport.CSVAccount, number string) string {
	number = strings.TrimLeft(strings.Join(strings.Fields(number), ""), "0")
	if a == nil || number == "" || len(number) > a.Digits || !digits(number) {
		return ""
	}
	return ibanOf(a.Country, a.Bank+strings.Repeat("0", a.Digits-len(number))+number)
}

// ibanOf completes a BBAN (capitals and digits) into the IBAN of country: ISO 7064 mod 97-10 over
// BBAN + country + "00", letters as numbers (A=10 … Z=35).
func ibanOf(country, bban string) string {
	var num strings.Builder
	for _, ch := range bban + country {
		switch {
		case ch >= '0' && ch <= '9':
			num.WriteRune(ch)
		case ch >= 'A' && ch <= 'Z':
			num.WriteString(strconv.Itoa(int(ch-'A') + 10))
		default:
			return ""
		}
	}
	num.WriteString("00")
	rem := 0
	for _, ch := range num.String() {
		rem = (rem*10 + int(ch-'0')) % 97
	}
	return fmt.Sprintf("%s%02d%s", country, 98-rem, bban)
}
