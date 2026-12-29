package settle

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// How both APIs read what a person sends (ARCH-V2 §7.2: /api/settle and lifeholder.settle.v1
// serve the same use cases, so this lives here once).

// parseAmount reads a decimal a person sent: nil is not sent.
func parseAmount(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, ErrInvalid
	}
	return &d, nil
}

// settingsInput is a split change; categories nil keeps the caller's choice, an empty list clears
// it.
func settingsInput(mode string, fixedUser *uuid.UUID, fixedPct, threshold *string, categories []string, start *time.Time) (SettingsInput, error) {
	in := SettingsInput{Mode: mode, FixedUserID: fixedUser, Categories: categories, StartMonth: start}
	var err error
	if in.FixedPct, err = parseAmount(fixedPct); err != nil {
		return in, err
	}
	in.Threshold, err = parseAmount(threshold)
	return in, err
}

// entryInput is a settlement or an adjustment recorded by hand.
func entryInput(kind string, payer, payee uuid.UUID, amount string, day time.Time, note *string) (EntryInput, error) {
	in := EntryInput{Kind: kind, PayerID: payer, PayeeID: payee, Day: day}
	if note != nil {
		in.Note = *note
	}
	amt, err := parseAmount(&amount)
	if err != nil {
		return in, err
	}
	in.Amount = *amt
	return in, nil
}
