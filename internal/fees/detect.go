package fees

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Fee recognition is deterministic: banks, card issuers, PayPal and Klarna name their fees with
// stable words (in Germany Kontoführung, Auslandseinsatzentgelt, Rücklastschrift, Mahngebühr …),
// and a bank's booking code may mark its own charges (the DK Geschäftsvorfallcode 805). A fee
// inside a larger booking («Bargeld 100,00 + Entgelt 4,95») counts with its printed amount only.
// The thresholds keep the payment of a whole bill from counting as its fee: a booking that merely
// mentions a dunning or a returned debit counts as a fee only when it is small or prints the fee.
//
// The words, the charge codes and the instalment surcharges are the country pack's (ADR 0004 §3,
// packs/<id>/data/fees): fees.patterns gives one RE2 pattern per key of feePatterns (embedded and
// pay_embedded with the groups amount and percent), bank_charge_codes the booking codes of a
// bank's own charges, and fees.instalments the surcharge per cadence. They take no household, so
// they are the installation's pack's (one country per installation, owner decision 2), bound at
// the start by UseCatalogs. Without a pack only finance's fee categories name a fee, and no
// instalment surcharge is estimated.
var (
	patternsKind = catalog.Kind[patternsFile, *patternsFile]{ID: "fees.patterns", Schema: 1, UniqueKeys: true,
		Check: checkPatterns}
	instalmentsKind = catalog.Kind[instalmentsFile, *instalmentsFile]{ID: "fees.instalments", Schema: 1,
		UniqueKeys: true, RequireSource: true, Check: checkInstalments}
)

func init() {
	catalog.Declare(patternsKind)
	catalog.Declare(instalmentsKind)
}

type patternsFile struct {
	catalog.Header  `yaml:",inline"`
	BankChargeCodes []string       `yaml:"bank_charge_codes"`
	Entries         []patternEntry `yaml:"entries"`
}

func (f *patternsFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

type patternEntry struct {
	catalog.Entry `yaml:",inline"`
	Pattern       string `yaml:"pattern"`
}

type instalmentEntry struct {
	catalog.Entry `yaml:",inline"`
	// Rate is the surcharge on the yearly premium as a fraction ("0.05").
	Rate decimal.Decimal `yaml:"rate"`
}

type instalmentsFile = catalog.File[instalmentEntry, *instalmentEntry]

// feePatterns are the keys of fees.patterns and the groups each reader reads (-1: only matched).
var feePatterns = map[string]int{"fee_word": -1, "embedded": 2, "return_debit": -1, "dunning": -1, "fx_fee": -1,
	"fx_lead": -1, "atm": -1, "card_fee": -1, "card_member": -1, "card_context": -1, "wallet": -1, "pay_fee": -1,
	"pay_embedded": 2, "account": -1}

func checkPatterns(f *patternsFile) error {
	var errs []error
	for _, e := range f.Entries {
		groups, known := feePatterns[e.Key]
		if !known {
			errs = append(errs, fmt.Errorf("entry %q: no reader uses this pattern", e.Key))
			continue
		}
		re, err := regexp.Compile(e.Pattern)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		case groups >= 0 && re.NumSubexp() != groups:
			errs = append(errs, fmt.Errorf("entry %q has %d groups, the reader reads %d", e.Key, re.NumSubexp(), groups))
		}
	}
	for _, c := range f.BankChargeCodes {
		if len(c) != 3 || strings.Trim(c, "0123456789") != "" {
			errs = append(errs, fmt.Errorf("bank_charge_codes: %q is not three digits", c))
		}
	}
	return errors.Join(errs...)
}

func checkInstalments(f *instalmentsFile) error {
	var errs []error
	for _, e := range f.Entries {
		if periodsPerYear(e.Key) < 2 || e.Rate.Sign() <= 0 || e.Rate.GreaterThanOrEqual(decimal.NewFromInt(1)) {
			errs = append(errs, fmt.Errorf("entry %q: a cadence paid more than once a year with a rate in (0, 1)", e.Key))
		}
	}
	return errors.Join(errs...)
}

// lexicon is the installation's pack's fee data, compiled.
type lexicon struct {
	re          map[string]*regexp.Regexp
	charges     []string
	instalments map[string]decimal.Decimal
}

var (
	neverRe = regexp.MustCompile(`[^\x00-\x{10FFFF}]`)
	active  atomic.Pointer[lexicon]
)

func lex() *lexicon {
	if l := active.Load(); l != nil {
		return l
	}
	return &lexicon{}
}

// rx is the pack's pattern key, or one that never matches.
func rx(key string) *regexp.Regexp {
	if re, ok := lex().re[key]; ok {
		return re
	}
	return neverRe
}

// UseCatalogs binds the fee catalogues of the installation's country pack (its catalogue set; nil
// for an installation without a pack). The composition root calls it once at the start, after the
// packs are enabled.
func UseCatalogs(s *catalog.Set) error {
	l := &lexicon{re: map[string]*regexp.Regexp{}, instalments: map[string]decimal.Decimal{}}
	for _, f := range catalog.Docs(s, patternsKind) {
		l.charges = append(l.charges, f.BankChargeCodes...)
		for _, e := range f.Entries {
			if _, dup := l.re[e.Key]; dup {
				return fmt.Errorf("fees.patterns: %q is in two files", e.Key)
			}
			l.re[e.Key] = regexp.MustCompile(e.Pattern) // the kind's check compiled it
		}
	}
	for _, f := range catalog.Docs(s, instalmentsKind) {
		for _, e := range f.Entries {
			if _, dup := l.instalments[e.Key]; dup {
				return fmt.Errorf("fees.instalments: %q is in two files", e.Key)
			}
			l.instalments[e.Key] = e.Rate
		}
	}
	active.Store(l)
	return nil
}

var rxGVC = regexp.MustCompile(`(?:^|\+)(\d{3})(?:\+|$)`)

// Limits (EUR) above which a booking that only names a fee is the bill, not the fee.
var (
	smallFee   = decimal.NewFromInt(15)
	smallFX    = decimal.NewFromInt(30)
	smallATM   = decimal.NewFromInt(10)
	maxCardFee = decimal.NewFromInt(400)
	maxAccount = decimal.NewFromInt(200)
)

// found is one fee read from a booking.
type found struct {
	Kind   string
	Detail string
	Amount decimal.Decimal
	Check  *FXCheck // the ECB comparison of an FX markup
}

func embeddedFee(text string, whole decimal.Decimal) (decimal.Decimal, bool) {
	return embeddedWith(rx("embedded"), text, whole)
}

func embeddedWith(rx *regexp.Regexp, text string, whole decimal.Decimal) (decimal.Decimal, bool) {
	for _, m := range rx.FindAllStringSubmatch(text, -1) {
		if m[2] != "" {
			continue // «1,75 %» is a rate
		}
		if v, ok := parseNumber(m[1]); ok && v.Sign() > 0 && v.LessThan(whole) {
			return v, true
		}
	}
	return decimal.Decimal{}, false
}

func gvcOf(code string) string {
	if m := rxGVC.FindStringSubmatch(strings.TrimSpace(code)); m != nil {
		return m[1]
	}
	return ""
}

// classify finds the fee in one payment (at most one kind; the FX fee printed inside a converted
// card payment comes from fxFees).
func classify(b finport.FeeBooking) (found, bool) {
	if b.Currency != "EUR" || b.Amount.Sign() >= 0 {
		return found{}, false
	}
	text := b.Name + " " + b.Purpose
	amt := b.Amount.Abs()
	feeWord := rx("fee_word").MatchString(text)
	whole := func(kind, detail string) (found, bool) { return found{Kind: kind, Detail: detail, Amount: amt}, true }
	embeddedOr := func(kind string, limit decimal.Decimal, needWord bool) (found, bool) {
		if v, ok := embeddedFee(text, amt); ok {
			return found{Kind: kind, Detail: "embedded", Amount: v}, true
		}
		if amt.LessThanOrEqual(limit) && (feeWord || !needWord) {
			return whole(kind, "keyword")
		}
		return found{}, false
	}
	cardCtx := rx("card_context")
	switch {
	case rx("return_debit").MatchString(text):
		return embeddedOr(KindReturnDebit, smallFee, false)
	case rx("dunning").MatchString(text):
		return embeddedOr(KindDunning, smallFee, false)
	case rx("fx_fee").MatchString(text):
		if b.Foreign != nil && !rx("fx_lead").MatchString(b.Name) && !rx("fx_lead").MatchString(b.Purpose) {
			return found{}, false // a converted purchase: fxFees reads the fee printed in it
		}
		return embeddedOr(KindFX, smallFX, false)
	case rx("atm").MatchString(text):
		if !feeWord {
			return found{}, false
		}
		return embeddedOr(KindATM, smallATM, true)
	case rx("card_fee").MatchString(text) && (b.AccountKind == "card" || cardCtx.MatchString(text)) && amt.LessThanOrEqual(maxCardFee):
		return whole(KindCard, "keyword")
	case rx("card_member").MatchString(text) && cardCtx.MatchString(text) && amt.LessThanOrEqual(maxCardFee):
		return whole(KindCard, "keyword")
	case rx("pay_fee").MatchString(text) && (rx("wallet").MatchString(text) || b.AccountKind == "wallet" || b.AccountKind == "bnpl"):
		if v, ok := embeddedWith(rx("pay_embedded"), text, amt); ok {
			return found{Kind: KindPayment, Detail: "embedded", Amount: v}, true
		}
		if amt.LessThanOrEqual(smallFX) {
			return whole(KindPayment, "keyword")
		}
		return found{}, false
	case rx("account").MatchString(text) && amt.LessThanOrEqual(maxAccount):
		return whole(KindAccount, "keyword")
	case slices.Contains(lex().charges, gvcOf(b.BankTxCode)) && amt.LessThanOrEqual(maxAccount):
		return whole(KindAccount, "code")
	case b.CategoryKey == "fees.bank" && amt.LessThanOrEqual(maxAccount):
		return whole(KindAccount, "category")
	case b.CategoryKey == "fees" || strings.HasPrefix(b.CategoryKey, "fees."):
		return whole(KindOther, "category")
	}
	return found{}, false
}

// bookingFees reads every fee of one payment: the fee classify names and, for a converted payment,
// the printed conversion fee and the markup over the ECB rate. Each amount counts once: a fee
// printed inside a converted payment (an ATM Entgelt) is no part of the conversion, and a printed
// amount both readings found (a wallet's «Provision») is the conversion fee.
func bookingFees(b finport.FeeBooking, rates map[string]decimal.Decimal) (fxResult, []found) {
	f, ok := classify(b)
	embedded := ok && b.Foreign != nil && f.Kind != KindFX && f.Detail == "embedded"
	sameAsFX := embedded && b.Foreign.Fee.Sign() > 0 && f.Amount.Equal(b.Foreign.Fee)
	var printed decimal.Decimal
	if embedded && !sameAsFX {
		printed = f.Amount
	}
	fx := fxFees(b, rates, printed)
	var out []found
	if ok && !sameAsFX {
		out = append(out, f)
		if f.Kind == KindFX || f.Detail != "embedded" {
			return fx, out // the booking is the fee itself: no conversion to judge
		}
	}
	if b.Foreign == nil {
		return fx, out
	}
	if fx.Explicit.Sign() > 0 {
		out = append(out, found{Kind: KindFX, Detail: "embedded", Amount: fx.Explicit})
	}
	if fx.Markup.Sign() > 0 {
		out = append(out, found{Kind: KindFXMarkup, Detail: "ecb", Amount: fx.Markup, Check: fx.Check})
	}
	return fx, out
}

// FX markups beyond this share of the fair amount are a mismatch (a tip, a partial capture, a
// wrong foreign amount), not a markup.
var maxMarkupShare = decimal.RequireFromString("0.10")

// rateLookback: the ECB fixes no rate on weekends and TARGET holidays; the last fixing before the
// value day stands in (as card schemes do).
const rateLookback = 5

// ecbRate finds the reference rate of day or the last fixing before it.
func ecbRate(rates map[string]decimal.Decimal, day time.Time) (decimal.Decimal, time.Time, bool) {
	for i := 0; i <= rateLookback; i++ {
		d := day.AddDate(0, 0, -i)
		if r, ok := rates[d.Format(time.DateOnly)]; ok && r.Sign() > 0 {
			return r, d, true
		}
	}
	return decimal.Decimal{}, time.Time{}, false
}

// fxDay is the day the conversion is judged on: the value day, else the booking day.
func fxDay(b finport.FeeBooking) time.Time {
	if b.ValueDate != nil {
		return *b.ValueDate
	}
	return b.BookingDate
}

// fxResult is the conversion check of one payment.
type fxResult struct {
	// Explicit is the conversion fee the bank printed inside the booking (zero: none).
	Explicit decimal.Decimal
	// Markup is what the booking cost above the foreign amount at the ECB rate (zero: none or not
	// judged); Share = Markup / fair amount.
	Markup  decimal.Decimal
	Share   decimal.Decimal
	Check   *FXCheck
	Checked bool // an ECB rate was found and the amounts are plausible
}

// fxFees compares a converted card payment with the ECB reference rate of its value day: fair =
// foreign amount / rate; markup = |amount| − printed conversion fee − printed other fee − fair.
// printed is a non-conversion fee printed in the same booking (an ATM Entgelt); it is no part of
// the converted amount.
func fxFees(b finport.FeeBooking, rates map[string]decimal.Decimal, printed decimal.Decimal) fxResult {
	var res fxResult
	if b.Foreign == nil || b.Currency != "EUR" {
		return res
	}
	res.Explicit = b.Foreign.Fee
	r, day, ok := ecbRate(rates, fxDay(b))
	if !ok || b.Foreign.Amount.Sign() <= 0 {
		return res
	}
	fair := b.Foreign.Amount.DivRound(r, 4)
	if fair.Sign() <= 0 {
		return res
	}
	charged := b.Amount.Abs().Sub(res.Explicit).Sub(printed)
	markup := charged.Sub(fair)
	share := markup.DivRound(fair, 6)
	if share.Abs().GreaterThan(maxMarkupShare) {
		return res // amounts do not belong together
	}
	res.Checked = true
	res.Check = &FXCheck{Currency: b.Foreign.Currency, Amount: b.Foreign.Amount, BankRate: b.Foreign.Rate, ECBRate: r, ECBDay: day}
	if markup.Round(2).GreaterThanOrEqual(decimal.RequireFromString("0.01")) {
		res.Markup = markup.Round(2)
		res.Share = share
	}
	return res
}

// periodsPerYear maps a subscription cadence to charges per year (0: unknown).
func periodsPerYear(cadence string) int {
	switch cadence {
	case "weekly":
		return 52
	case "monthly":
		return 12
	case "quarterly":
		return 4
	case "halfyearly", "half_yearly":
		return 2
	case "yearly":
		return 1
	}
	return 0
}

// chargesBetween counts the charges of a cadence from the first one on from to to (inclusive).
func chargesBetween(cadence string, from, to time.Time) int {
	if to.Before(from) {
		return 0
	}
	if cadence == "weekly" {
		return int(to.Sub(from).Hours()/24)/7 + 1
	}
	n := periodsPerYear(cadence)
	if n == 0 {
		return 0
	}
	step := 12 / n
	months := (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
	if to.Day() < from.Day() {
		months--
	}
	return months/step + 1
}

// Ratenzuschlag: insurers charge for paying in instalments; the pack's fees.instalments are
// typical surcharges on the yearly premium per cadence (an estimate shown as such: the policy has
// the real figure).

// instalmentSurcharge estimates the yearly Ratenzuschlag inside amount × periods: yearly paid ×
// rate / (1 + rate). ok is false for a yearly cadence or an unknown one.
func instalmentSurcharge(cadence string, amount decimal.Decimal) (decimal.Decimal, bool) {
	rate, ok := lex().instalments[cadence]
	if !ok || amount.Sign() <= 0 {
		return decimal.Decimal{}, false
	}
	yearly := amount.Mul(decimal.NewFromInt(int64(periodsPerYear(cadence))))
	return yearly.Mul(rate).DivRound(decimal.NewFromInt(1).Add(rate), 2), true
}

// parseNumber reads «1.234,56», «25,00», «25.00».
func parseNumber(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	comma, dot := strings.LastIndex(s, ","), strings.LastIndex(s, ".")
	switch {
	case comma > dot:
		s = strings.ReplaceAll(s, ".", "")
		s = strings.Replace(s, ",", ".", 1)
	case dot > comma && comma >= 0:
		s = strings.ReplaceAll(s, ",", "")
	}
	d, err := decimal.NewFromString(s)
	return d, err == nil
}
