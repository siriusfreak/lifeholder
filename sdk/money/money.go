package money

import (
	"regexp"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Money is an exact amount in a currency.
type Money struct {
	Amount   decimal.Decimal
	Currency string
}

// New returns amount in currency.
func New(amount decimal.Decimal, currency string) Money {
	return Money{Amount: amount, Currency: currency}
}

// String is "-12.34 EUR".
func (m Money) String() string { return amount(m.Amount) + " " + m.Currency }

// MaxDecimals is the most decimals the API carries (lifeholder.common.v1.Money).
const MaxDecimals = 4

// The canonical forms of lifeholder.common.v1.Money; the proto rules say the same.
var (
	amountRE   = regexp.MustCompile(`^-?[0-9]{1,15}(\.[0-9]{1,4})?$`)
	currencyRE = regexp.MustCompile(`^[A-Z]{3}$`)
)

// Rule ids of FromProto's field errors: protovalidate's, as the request rules would report them.
const (
	RuleRequired = "required"
	RulePattern  = "string.pattern"
)

// FromProto reads an API amount. It checks the canonical form itself (decimal.NewFromString also
// takes "1e5", "+1" and ".5"), so it is safe on a message protovalidate has not seen. Errors are
// apperr.FieldError with paths relative to the message ("amount", "currency"; "" when p is nil);
// put them under the request field with apperr.Under.
func FromProto(p *commonv1.Money) (Money, error) {
	if p == nil {
		return Money{}, apperr.Field("", RuleRequired, "an amount is required")
	}
	if !amountRE.MatchString(p.GetAmount()) {
		return Money{}, apperr.Field("amount", RulePattern, "must be a decimal like -12.34 with up to 4 decimals")
	}
	if !currencyRE.MatchString(p.GetCurrency()) {
		return Money{}, apperr.Field("currency", RulePattern, "must be an ISO 4217 code like EUR")
	}
	d, err := decimal.NewFromString(p.GetAmount())
	if err != nil { // unreachable after the pattern; kept so a decimal change cannot slip through
		return Money{}, apperr.Field("amount", RulePattern, err.Error())
	}
	return Money{Amount: d, Currency: p.GetCurrency()}, nil
}

// OptionalFromProto is FromProto for an optional field: nil stays nil.
func OptionalFromProto(p *commonv1.Money) (*Money, error) {
	if p == nil {
		return nil, nil
	}
	m, err := FromProto(p)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ToProto writes m for the API: two decimals at least, as numeric(14,2) stores them and the REST
// API answers today ("12.00"), more up to MaxDecimals when the amount has them; beyond that it is
// rounded half to even (banker's) to MaxDecimals.
func ToProto(m Money) *commonv1.Money {
	return &commonv1.Money{Amount: amount(m.Amount), Currency: m.Currency}
}

// OptionalToProto is ToProto for an optional value: nil stays nil.
func OptionalToProto(m *Money) *commonv1.Money {
	if m == nil {
		return nil
	}
	return ToProto(*m)
}

func amount(d decimal.Decimal) string {
	places := max(int32(2), min(-d.Exponent(), MaxDecimals))
	if -d.Exponent() > MaxDecimals {
		d = d.RoundBank(MaxDecimals)
	}
	s := d.StringFixed(places)
	// StringFixed keeps trailing zeros up to places; drop those beyond the second decimal, so
	// 1.2300 (a numeric(14,4) scan) reads 1.23 like the same amount from numeric(14,2).
	for places > 2 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
		places--
	}
	return s
}
