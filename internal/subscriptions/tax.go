package subscriptions

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var (
	_ port.TaxReader       = (*Service)(nil)
	_ port.InsuranceReader = (*Service)(nil)
)

// TaxSubscriptions implements port.TaxReader: the visible subscriptions marked for tax, with what
// their charges of the year add up to (only the charges the caller can see).
func (s *Service) TaxSubscriptions(ctx context.Context, sc scope.Scope, year int) ([]port.TaxSubscription, error) {
	if year < 2000 || year > 2100 {
		return nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	from := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(1, 0, 0)
	var out []port.TaxSubscription
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		subs, err := listSubs(ctx, tx, false)
		if err != nil {
			return err
		}
		for _, x := range subs {
			// Suggested ones are not confirmed yet, ignored ones are not subscriptions: neither is
			// claimed. A cancelled one still counts with what it was charged in the year.
			if x.TaxKind == "" || x.Status == StatusIgnored || x.Status == StatusSuggested {
				continue
			}
			charges, err := listCharges(ctx, tx, x.ID)
			if err != nil {
				return err
			}
			t := port.TaxSubscription{ID: x.ID, OwnerID: x.OwnerID, Name: x.Name, Category: string(x.Category),
				Kind: string(x.TaxKind), Share: decimal.NewFromInt(1), Visibility: x.Visibility,
				PeriodMonths: x.Cadence.Months(), Monthly: x.Monthly()}
			if x.TaxKind == TaxWerbungskosten && x.WorkShare != nil {
				t.Share = *x.WorkShare
			}
			for _, c := range charges {
				if c.ChargedOn.Before(from) || !c.ChargedOn.Before(to) {
					continue
				}
				t.Paid = t.Paid.Add(c.Amount)
				t.Charges++
				t.ChargeList = append(t.ChargeList, port.TaxCharge{On: c.ChargedOn, Amount: c.Amount})
				on := c.ChargedOn
				t.LastPaid = &on
				if c.TransactionID != nil {
					t.TransactionIDs = append(t.TransactionIDs, *c.TransactionID)
				} else if c.ExtractionID != nil {
					t.ExtractionIDs = append(t.ExtractionIDs, *c.ExtractionID)
				}
			}
			if t.Charges == 0 {
				// Bank and mail subscriptions are known by their charges: none in the year means
				// nothing was paid. Only a manual one (paid where lifeholder cannot see) is estimated.
				if x.Origin != OriginManual {
					continue
				}
				months := activeMonths(x, year, s.today())
				if months == 0 {
					continue
				}
				t.Paid = x.Monthly().Mul(decimal.NewFromInt(int64(months))).Round(2)
				t.Estimated = true
			}
			t.Deductible = t.Paid.Mul(t.Share).Round(2)
			out = append(out, t)
		}
		return nil
	})
	return out, err
}

// InsuranceSubscriptions implements port.InsuranceReader: the visible subscriptions in category
// insurance or marked Vorsorge, suggestions and cancelled ones included, ignored ones not, each with
// its charges around the year (only the charges the caller can see).
func (s *Service) InsuranceSubscriptions(ctx context.Context, sc scope.Scope, year int) ([]port.InsuranceSubscription, error) {
	if year < 2000 || year > 2100 {
		return nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	from := time.Date(year-1, 12, 20, 0, 0, 0, 0, time.UTC)
	to := time.Date(year+1, 1, 10, 0, 0, 0, 0, time.UTC)
	var out []port.InsuranceSubscription
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		subs, err := listSubs(ctx, tx, false)
		if err != nil {
			return err
		}
		for _, x := range subs {
			if x.Status == StatusIgnored || (x.Category != "insurance" && x.TaxKind != TaxVorsorge) {
				continue
			}
			charges, err := listCharges(ctx, tx, x.ID)
			if err != nil {
				return err
			}
			in := port.InsuranceSubscription{ID: x.ID, OwnerID: x.OwnerID, Visibility: x.Visibility, Name: x.Name,
				Merchant: x.Merchant, CreditorID: x.CreditorID, MandateRef: x.MandateRef, Amount: x.Amount.Abs(),
				Cadence: string(x.Cadence), Active: x.Status == StatusActive, TaxKind: string(x.TaxKind),
				TermsDocumentID: x.TermsDocID}
			for _, c := range charges {
				if c.ChargedOn.Before(from) || c.ChargedOn.After(to) {
					continue
				}
				if c.TransactionID != nil {
					in.TransactionIDs = append(in.TransactionIDs, *c.TransactionID)
				} else if c.ExtractionID != nil {
					in.ExtractionIDs = append(in.ExtractionIDs, *c.ExtractionID)
				}
			}
			out = append(out, in)
		}
		return nil
	})
	return out, err
}

// activeMonths estimates how many months of year a subscription without charges ran: from its
// creation (or the year's start) to its cancellation, today or the year's end.
func activeMonths(x Subscription, year int, today time.Time) int {
	start := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	if c := day(x.CreatedAt); c.Year() == year {
		start = time.Date(year, c.Month(), 1, 0, 0, 0, 0, time.UTC)
	} else if c.Year() > year {
		return 0
	}
	end := time.Date(year, 12, 1, 0, 0, 0, 0, time.UTC)
	if today.Year() == year {
		end = time.Date(year, today.Month(), 1, 0, 0, 0, 0, time.UTC)
	} else if today.Year() < year {
		return 0
	}
	if x.CancelledOn != nil && x.CancelledOn.Year() == year {
		end = time.Date(year, x.CancelledOn.Month(), 1, 0, 0, 0, 0, time.UTC)
	} else if x.CancelledOn != nil && x.CancelledOn.Year() < year {
		return 0
	}
	n := (end.Year()-start.Year())*12 + int(end.Month()-start.Month()) + 1
	return max(n, 0)
}
