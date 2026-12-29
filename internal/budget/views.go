package budget

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/budget and lifeholder.budget.v1 serve the
// same use cases, so this lives here once).

func parseAmount(s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, ErrInvalid
	}
	return d, nil
}

// parseAmountPtr reads an optional amount: nil and "" are not set.
func parseAmountPtr(s *string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := parseAmount(*s)
	return &d, err
}

// personOf is how the caller sees a household member: "me" or "partner"; "" for nobody.
func personOf(sc scope.Scope, id *uuid.UUID) string {
	switch {
	case id == nil:
		return ""
	case *id == sc.UserID:
		return "me"
	}
	return "partner"
}

// periodView is the period as the page pages through it.
type periodView struct {
	Start, End, LastDay, PrevDate, NextDate time.Time
	Days, DaysLeft                          int
}

func periodOf(o Overview) periodView {
	p := o.Period
	daysLeft := 0
	switch {
	case o.Today.Before(p.Start):
		daysLeft = p.Days()
	case p.Contains(o.Today):
		daysLeft = int(p.End.Sub(o.Today).Hours()/24 + 0.5)
	}
	return periodView{Start: p.Start, End: p.End, LastDay: p.End.AddDate(0, 0, -1), PrevDate: p.Start.AddDate(0, 0, -1),
		NextDate: p.End, Days: p.Days(), DaysLeft: daysLeft}
}

// potInput is a new pot as a person sends it.
func potInput(name, target string, monthly *string, date *time.Time, account *uuid.UUID, shared bool) (PotInput, error) {
	in := PotInput{Name: name, TargetDate: date, AccountID: account, Shared: shared}
	var err error
	if in.Target, err = parseAmount(target); err == nil {
		in.Monthly, err = parseAmountPtr(monthly)
	}
	return in, err
}

// potUpdate replaces a pot's fields as a person sends them.
func potUpdate(name, target string, monthly *string, date *time.Time, account *uuid.UUID, archived bool) (PotUpdate, error) {
	in := PotUpdate{Name: name, TargetDate: date, AccountID: account, Archived: archived}
	var err error
	if in.Target, err = parseAmount(target); err == nil {
		in.Monthly, err = parseAmountPtr(monthly)
	}
	return in, err
}

// moveInput is a move of a virtual pot as a person sends it.
func moveInput(amount string, note *string, day *time.Time) (MoveInput, error) {
	in := MoveInput{Day: day}
	if note != nil {
		in.Note = *note
	}
	var err error
	in.Amount, err = parseAmount(amount)
	return in, err
}
