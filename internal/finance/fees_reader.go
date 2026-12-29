package finance

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FeeReader implements port.FeeBookings for the fee audit (§9.46): the caller's payments with the
// account's kind and bank and the currency conversion the bank recorded (Enable Banking's
// exchange_rate, the American Express «Weitere Details», or the purpose text). Cash wallet entries
// (§9.48) are left out: a bank, card or wallet fee never comes from a wallet, and a note typed by
// hand («Gebühr Bürgeramt») is no fee of an account. An ATM withdrawal that feeds a wallet is a
// transfer to it, but its bank side is read like any payment: the ATM Entgelt and the conversion of
// a withdrawal abroad are fees of the bank account all the same.
type FeeReader struct{ db DB }

var _ port.FeeBookings = FeeReader{}

// NewFeeReader builds the reader.
func NewFeeReader(db DB) FeeReader { return FeeReader{db: db} }

// FeeBookings implements port.FeeBookings.
func (r FeeReader) FeeBookings(ctx context.Context, sc scope.Scope, f port.FeeBookingFilter) ([]port.FeeBooking, error) {
	var out []port.FeeBooking
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.account_id, a.name, COALESCE(a.bank_name, ''), a.kind,
				t.visibility = 'household' AND t.hidden_by IS NULL, t.booking_date, t.value_date, t.amount::text, t.currency,
				COALESCE(NULLIF(t.display_name, ''), t.counterparty), t.purpose, COALESCE(t.bank_tx_code, ''), COALESCE(t.mcc, ''),
				COALESCE(t.category_key, ''), t.raw->'exchange_rate',
				COALESCE(t.raw->>'Weitere Details', t.raw->>'Extended Details', '')
			FROM transactions t JOIN accounts a ON a.id = t.account_id
			WHERE t.amount < 0 AND t.source <> 'cash' AND t.booking_date BETWEEN $1 AND $2
			  AND (NOT t.is_transfer OR EXISTS (SELECT 1 FROM transactions c
			       WHERE c.source = 'cash' AND c.source_tx_id = 'atm:' || t.id::text))
			  AND (NOT $3 OR t.owner_id = lh_user_id())
			ORDER BY t.booking_date, t.id`, f.From, f.To, f.OwnOnly)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b port.FeeBooking
			var amount, details string
			var ebRate []byte
			if err := rows.Scan(&b.ID, &b.OwnerID, &b.AccountID, &b.AccountName, &b.BankName, &b.AccountKind, &b.Shared,
				&b.BookingDate, &b.ValueDate, &amount, &b.Currency, &b.Name, &b.Purpose, &b.BankTxCode, &b.MCC, &b.CategoryKey,
				&ebRate, &details); err != nil {
				return err
			}
			if b.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			if b.Currency == "EUR" {
				b.Foreign = ForeignFromRecord(ebRate, details, b.Purpose)
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

// fxCurrencies are the currencies the ECB publishes reference rates for (plus a few names banks
// write instead of the code). EUR is never foreign.
var fxCurrencies = map[string]bool{"USD": true, "JPY": true, "BGN": true, "CZK": true, "DKK": true, "GBP": true,
	"HUF": true, "PLN": true, "RON": true, "SEK": true, "CHF": true, "ISK": true, "NOK": true, "TRY": true, "AUD": true,
	"BRL": true, "CAD": true, "CNY": true, "HKD": true, "IDR": true, "ILS": true, "INR": true, "KRW": true, "MXN": true,
	"MYR": true, "NZD": true, "PHP": true, "SGD": true, "THB": true, "ZAR": true}

var fxNames = []struct {
	re   *regexp.Regexp
	code string
}{
	{regexp.MustCompile(`(?i)\b(us[- ]?dollars?|united states dollars?|us-\$)`), "USD"},
	{regexp.MustCompile(`(?i)\b(britische[sn]? pfund|pfund sterling|pounds? sterling|british pounds?)`), "GBP"},
	{regexp.MustCompile(`(?i)\b(schweizer franken|swiss francs?)`), "CHF"},
	{regexp.MustCompile(`(?i)\b(polnische[rn]? zloty|polish zloty)`), "PLN"},
	{regexp.MustCompile(`(?i)\b(japanische[rn]? yen|japanese yen)`), "JPY"},
	{regexp.MustCompile(`(?i)\b(tschechische[rn]? kronen?|czech korun[ay])`), "CZK"},
	{regexp.MustCompile(`(?i)\b(schwedische[rn]? kronen?|swedish kron[ao]r?)`), "SEK"},
	{regexp.MustCompile(`(?i)\b(d[aä]nische[rn]? kronen?|danish kron[ae]r?)`), "DKK"},
	{regexp.MustCompile(`(?i)\b(norwegische[rn]? kronen?|norwegian kron[ae]r?)`), "NOK"},
	{regexp.MustCompile(`(?i)\b(ungarische[rn]? forint|hungarian forints?)`), "HUF"},
}

const num = `([0-9]{1,3}(?:[.,' ][0-9]{3})*(?:[.,][0-9]{1,6})?|[0-9]+(?:[.,][0-9]{1,6})?)`

var (
	// A labelled original amount: «Fremdwährungsbetrag: 25,00 US-Dollar», «Foreign Spend Amount: 25.00
	// UNITED STATES DOLLARS», «Original 25,00 USD», «Betrag in Fremdwährung USD 25,00».
	fxLabelled = regexp.MustCompile(`(?i)(?:fremdw[aä]hrungsbetrag|foreign spend amount|foreign amount|originalbetrag|ursprungsbetrag|` +
		`betrag in fremdw[aä]hrung|original amount|original)\s*:?\s*(?:([A-Z]{3})\s*)?` + num + `\s*([A-Za-zÄÖÜäöü$ -]{0,40})`)
	// A bare «USD 25,00» or «25,00 USD».
	fxCodeFirst = regexp.MustCompile(`\b([A-Z]{3})\s?` + num + `\b`)
	fxCodeLast  = regexp.MustCompile(num + `\s?([A-Z]{3})\b`)
	// «1 EUR = 1,0834 USD», «1 Euro=1,0834 USD».
	fxEquals = regexp.MustCompile(`(?i)1\s*eur(?:o)?\s*=\s*` + num + `\s*([A-Z]{3})\b`)
	// «Kurs 1,0834», «Umrechnungskurs: 1,0834», «Currency Exchange Rate: 1.0834».
	fxRate = regexp.MustCompile(`(?i)(?:umrechnungskurs|wechselkurs|exchange rate|devisenkurs|kurs)\s*:?\s*([0-9]+[.,][0-9]{2,8})`)
	// A conversion fee printed inside the booking.
	fxFee = regexp.MustCompile(`(?i)(?:auslandseinsatzentgelt|auslandsentgelt|fremdw[aä]hrungsentgelt|w[aä]hrungsumrechnungsentgelt|` +
		`umrechnungsentgelt|provision|commission amount|commission|bearbeitungsgeb[uü]hr|fx fee|foreign transaction fee)\s*:?\s*(?:eur\s*)?([0-9]+[.,][0-9]{2})(\s*%)?`)
)

// ForeignFromRecord reads a currency conversion from the bank's record: Enable Banking's
// exchange_rate object (instructed_amount, exchange_rate, unit_currency), then the card issuer's
// details and the purpose text. Nil when nothing names a foreign amount.
func ForeignFromRecord(ebRate []byte, details, purpose string) *port.ForeignAmount {
	var fa *port.ForeignAmount
	if len(ebRate) > 0 && string(ebRate) != "null" {
		var e struct {
			UnitCurrency string `json:"unit_currency"`
			ExchangeRate string `json:"exchange_rate"`
			SourceCcy    string `json:"source_currency"`
			Instructed   *struct {
				Currency string `json:"currency"`
				Amount   string `json:"amount"`
			} `json:"instructed_amount"`
		}
		if json.Unmarshal(ebRate, &e) == nil && e.Instructed != nil {
			ccy := strings.ToUpper(strings.TrimSpace(e.Instructed.Currency))
			if amt, ok := parseLocaleNumber(e.Instructed.Amount); ok && fxCurrencies[ccy] && amt.Sign() != 0 {
				fa = &port.ForeignAmount{Amount: amt.Abs(), Currency: ccy}
				if r, ok := parseLocaleNumber(e.ExchangeRate); ok && r.Sign() > 0 {
					unit := strings.ToUpper(e.UnitCurrency)
					if unit == ccy {
						r = decimal.NewFromInt(1).DivRound(r, 8) // EUR per unit → units per EUR
					}
					fa.Rate = r
				}
			}
		}
	}
	text := strings.TrimSpace(details + " " + purpose)
	if fa == nil {
		fa = foreignFromText(text)
	}
	if fa == nil {
		return nil
	}
	if m := fxFee.FindStringSubmatch(text); m != nil && m[2] == "" {
		if v, ok := parseLocaleNumber(m[1]); ok && v.Sign() > 0 {
			fa.Fee = v
		}
	}
	if fa.Rate.IsZero() {
		if m := fxEquals.FindStringSubmatch(text); m != nil && strings.EqualFold(m[2], fa.Currency) {
			fa.Rate, _ = parseLocaleNumber(m[1])
		} else if m := fxRate.FindStringSubmatch(text); m != nil {
			fa.Rate, _ = parseLocaleNumber(m[1])
		}
	}
	return fa
}

func foreignFromText(text string) *port.ForeignAmount {
	if text == "" {
		return nil
	}
	if m := fxLabelled.FindStringSubmatch(text); m != nil {
		ccy := strings.ToUpper(m[1])
		if !fxCurrencies[ccy] {
			ccy = currencyOf(m[3])
		}
		if amt, ok := parseLocaleNumber(m[2]); ok && ccy != "" && amt.Sign() > 0 {
			return &port.ForeignAmount{Amount: amt, Currency: ccy}
		}
	}
	// The rate («1 EUR = 1,0834 USD») is no amount.
	text = fxEquals.ReplaceAllString(text, " ")
	for _, m := range fxCodeFirst.FindAllStringSubmatch(text, -1) {
		if fxCurrencies[m[1]] {
			if amt, ok := parseLocaleNumber(m[2]); ok && amt.Sign() > 0 {
				return &port.ForeignAmount{Amount: amt, Currency: m[1]}
			}
		}
	}
	for _, m := range fxCodeLast.FindAllStringSubmatch(text, -1) {
		if fxCurrencies[m[2]] {
			if amt, ok := parseLocaleNumber(m[1]); ok && amt.Sign() > 0 {
				return &port.ForeignAmount{Amount: amt, Currency: m[2]}
			}
		}
	}
	return nil
}

// currencyOf maps a written currency («US-Dollar», «UNITED STATES DOLLARS», «USD») to its code.
func currencyOf(s string) string {
	s = strings.TrimSpace(s)
	if f := strings.Fields(s); len(f) > 0 && fxCurrencies[strings.ToUpper(f[0])] {
		return strings.ToUpper(f[0])
	}
	for _, n := range fxNames {
		if n.re.MatchString(s) {
			return n.code
		}
	}
	return ""
}

// parseLocaleNumber reads «1.234,56», «1,234.56», «25,00», «25.00», «1'234.50» and «1,0834».
func parseLocaleNumber(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "-"))
	s = strings.NewReplacer("'", "", " ", "", " ", "").Replace(s)
	if s == "" {
		return decimal.Decimal{}, false
	}
	comma, dot := strings.LastIndex(s, ","), strings.LastIndex(s, ".")
	switch {
	case comma >= 0 && dot >= 0 && comma > dot:
		s = strings.ReplaceAll(s, ".", "")
		s = strings.Replace(s, ",", ".", 1)
	case comma >= 0 && dot >= 0:
		s = strings.ReplaceAll(s, ",", "")
	case comma >= 0:
		if strings.Count(s, ",") > 1 {
			s = strings.ReplaceAll(s, ",", "")
		} else {
			s = strings.Replace(s, ",", ".", 1)
		}
	case strings.Count(s, ".") > 1:
		s = strings.ReplaceAll(s, ".", "")
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, false
	}
	return d, true
}
