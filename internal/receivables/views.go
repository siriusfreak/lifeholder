package receivables

import "github.com/shopspring/decimal"

// How both APIs read what a person sends (ARCH-V2 §7.2: /api/receivables and
// lifeholder.receivables.v1 serve the same use cases, so this lives here once).

// parseOptionalAmount reads an amount a person sent: nil or "" is not known yet.
func parseOptionalAmount(s *string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	a, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, ErrInvalid
	}
	return &a, nil
}
