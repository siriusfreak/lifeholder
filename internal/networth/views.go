package networth

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/networth and lifeholder.networth.v1 serve
// the same use cases, so this lives here once).

func parseAmount(s string, field string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, fmt.Errorf("%w: %s", ErrInvalid, field)
	}
	return d, nil
}

// parseAmountPtr reads an optional amount: nil and "" are not set.
func parseAmountPtr(s *string, field string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := parseAmount(*s, field)
	return &d, err
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// viewOr is the requested view; "" is the caller's own.
func viewOr(v string) View {
	if v == "" {
		return ViewMine
	}
	return View(v)
}

// ShareInput is one member's share of a household item as a person sends it.
type ShareInput struct {
	UserID uuid.UUID
	Pct    string
}

func sharesOf(in []ShareInput) ([]Share, error) {
	out := make([]Share, 0, len(in))
	for _, sh := range in {
		pct, err := parseAmount(sh.Pct, "pct")
		if err != nil {
			return nil, err
		}
		out = append(out, Share{UserID: sh.UserID, Pct: pct})
	}
	return out, nil
}

// AssetFields are an asset as a person sends it.
type AssetFields struct {
	Kind, Name, Value            string
	Shared, Linear               bool
	AcquiredOn, DisposedOn       *time.Time
	PurchasePrice, ResidualValue *string
	Years                        *int
	IncludeHousehold             bool
	Note                         string
}

func (in AssetFields) asset() (Asset, error) {
	a := Asset{Kind: AssetKind(in.Kind), Name: in.Name, Shared: in.Shared, AcquiredOn: in.AcquiredOn, DisposedOn: in.DisposedOn,
		Linear: in.Linear, DepreciationYrs: deref(in.Years), IncludeHousehold: in.IncludeHousehold, Note: in.Note}
	var err error
	if a.Value, err = parseAmount(in.Value, "value"); err != nil {
		return a, err
	}
	if a.PurchasePrice, err = parseAmountPtr(in.PurchasePrice, "purchase_price"); err != nil {
		return a, err
	}
	if rv, err := parseAmountPtr(in.ResidualValue, "residual_value"); err != nil {
		return a, err
	} else if rv != nil {
		a.ResidualValue = *rv
	}
	return a, nil
}

// LiabilityFields are a liability as a person sends it.
type LiabilityFields struct {
	Kind, Name, Creditor, MatchText, Principal string
	AnnualRate, InstallmentAmount              *string
	Installments                               int
	FirstDue                                   time.Time
	OpenedOn, ClosedOn                         *time.Time
	AccountID                                  *uuid.UUID
	Shared, IncludeHousehold                   bool
	Note                                       string
}

func (in LiabilityFields) liability() (Liability, error) {
	l := Liability{Kind: LiabilityKind(in.Kind), Name: in.Name, Creditor: in.Creditor, MatchText: in.MatchText,
		Installments: in.Installments, FirstDue: day(in.FirstDue), OpenedOn: in.OpenedOn, ClosedOn: in.ClosedOn, AccountID: in.AccountID,
		Shared: in.Shared, IncludeHousehold: in.IncludeHousehold, Note: in.Note}
	var err error
	if l.Principal, err = parseAmount(in.Principal, "principal"); err != nil {
		return l, err
	}
	if l.AnnualRate, err = parseAmountPtr(in.AnnualRate, "annual_rate"); err != nil {
		return l, err
	}
	l.InstallmentAmount, err = parseAmountPtr(in.InstallmentAmount, "installment_amount")
	return l, err
}

// termOf is a savings term as a person sends it.
func termOf(account uuid.UUID, rate string, follow *string, promo, matures *time.Time, note string) (SavingsTerm, error) {
	t := SavingsTerm{AccountID: account, PromoUntil: promo, MaturesOn: matures, Note: note}
	var err error
	if t.Rate, err = parseAmount(rate, "rate"); err == nil {
		t.FollowRate, err = parseAmountPtr(follow, "follow_rate")
	}
	return t, err
}

// classOf is the class an item is listed under; a liability has none of its own.
func classOf(iv ItemView) Class {
	if iv.Class == "" {
		return ClassLiabilities
	}
	return iv.Class
}
