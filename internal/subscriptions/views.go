package subscriptions

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// What both APIs show of a subscription beyond its stored fields, and how both read what a person
// sends (ARCH-V2 §7.2: /api/subscriptions and lifeholder.subscriptions.v1 serve the same use cases,
// so these decisions live here once and the adapters only change the shape).

// editableBy says whether viewer may edit x: their own, or a shared one.
func (x Subscription) editableBy(viewer uuid.UUID) bool {
	return x.OwnerID == viewer || x.Visibility == scope.Household
}

// shownName is the name to show: the reader's display name, else the name with the merchant
// behind PayPal/Klarna.
func (x Subscription) shownName() string {
	if x.Display != "" {
		return x.Display
	}
	return viaName(x)
}

// mergedCount is the visible duplicates merged into x (nil: none).
func (x Subscription) mergedCount() *int {
	if x.MergedCount <= 0 {
		return nil
	}
	n := x.MergedCount
	return &n
}

// poolMembersCount is the participants of x's pool (nil: not shared that way).
func (x Subscription) poolMembersCount() *int {
	if x.PoolMembers <= 0 {
		return nil
	}
	n := x.PoolMembers
	return &n
}

// emailFor is the mail a signal was read from, for its mailbox owner only (§9.11).
func (g Signal) emailFor(viewer uuid.UUID) *uuid.UUID {
	if g.Source != "email" || g.OwnerID != viewer {
		return nil
	}
	id := g.SourceID
	return &id
}

// suggestionDeadline is the Kündigung deadline a stored terms suggestion would give: one that can
// be cancelled any time does not renew.
func suggestionDeadline(t Terms, anyTime bool, cat Category, today time.Time, law contractlaw.Law) (Deadline, bool) {
	if anyTime {
		t.RenewalMonths = 0
	}
	return ComputeDeadline(withCategory(t, cat), today, law)
}

// parseAmount reads an amount a person sent (a decimal string).
func parseAmount(s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, fmt.Errorf("%w: amount", ErrInvalid)
	}
	return d, nil
}

// parseOptionalAmount is parseAmount for an optional amount: nil or "" is none.
func parseOptionalAmount(s *string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := parseAmount(*s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// taxMark is the tax mark a patch sets: "none" removes it.
func taxMark(s string) TaxKind {
	if s == "none" {
		return ""
	}
	return TaxKind(s)
}

// UpdateShown is Update answering the subscription as the list shows it, with its account's name.
func (s *Service) UpdateShown(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Subscription, error) {
	x, err := s.Update(ctx, sc, id, p)
	if err != nil {
		return x, err
	}
	if names, err := s.accountNames(ctx, sc); err == nil && x.AccountID != nil {
		x.AccountName = names[*x.AccountID]
	}
	return x, nil
}

// PoolTotal is what the participants owe in one currency.
type PoolTotal struct {
	Currency string
	Amount   decimal.Decimal
}

// poolDebtTotals adds up the debts per currency, in the order the currencies first appear.
func poolDebtTotals(ds []PoolDebt) []PoolTotal {
	var out []PoolTotal
	for _, d := range ds {
		i := slices.IndexFunc(out, func(t PoolTotal) bool { return t.Currency == d.Currency })
		if i < 0 {
			out = append(out, PoolTotal{Currency: d.Currency})
			i = len(out) - 1
		}
		out[i].Amount = out[i].Amount.Add(d.Owes)
	}
	return out
}

// PoolSheet is a pool as the page shows it: the owner and the participants with what they owe and
// paid, and the charges and payments, newest first. Amounts are in Currency.
type PoolSheet struct {
	SubscriptionID uuid.UUID
	Editable       bool
	IsMine         bool
	OwnerName      string
	Currency       string
	Cadence        Cadence
	// Amount is the pool's price per charge, Monthly per month.
	Amount, Monthly decimal.Decimal
	// MyShare is the owner's part of the price, MyMonthly per month.
	MyShare, MyMonthly           decimal.Decimal
	Charged, Collected, OwedToMe decimal.Decimal
	NextCharge                   *time.Time
	// Members are the owner first, then the participants (none without participants).
	Members []PoolSheetMember
	History []PoolEntry
}

// PoolSheetMember is the owner or a participant (ID nil for the owner).
type PoolSheetMember struct {
	ID                        *uuid.UUID
	IsOwner                   bool
	Name                      string
	IBANs                     []string
	MatchWords                string
	ShareKind                 string
	ShareValue                *decimal.Decimal
	JoinedOn, LeftOn          *time.Time
	Active                    bool
	SharePerPeriod, Due, Paid decimal.Decimal
	// Owes is Due − Paid; negative: paid ahead.
	Owes                        decimal.Decimal
	LastPaidOn, PaidUntil       *time.Time
	PeriodsBehind, PeriodsAhead int
}

// PoolEntry is a charge or a payment of the history.
type PoolEntry struct {
	Kind string // charge | payment
	// ID is the charge's or the payment's (a provider charge is a payment).
	ID     uuid.UUID
	Date   time.Time
	Amount decimal.Decimal
	// Source is bank | mail | provider for a charge, bank | cash for a payment.
	Source        string
	Direction     string // a payment's in | out
	MemberID      *uuid.UUID
	TransactionID *uuid.UUID
	BookingName   string
	AccountName   string
	Note          string
	Manual        bool
	// PaymentID is the payment a person may remove.
	PaymentID *uuid.UUID
	// Parts is a charge's split, the owner's (MemberID nil) first.
	Parts []PoolPart
}

// PoolPart is one share of a charge.
type PoolPart struct {
	MemberID *uuid.UUID
	Amount   decimal.Decimal
}

// poolSheet lays out v for viewer.
func poolSheet(v PoolView, viewer uuid.UUID) PoolSheet {
	sub, st := v.Sub, v.State
	perMonth := sub.Cadence.PerMonth()
	// The pool counts in its charges' currency and price (poolTerms), which is the subscription's
	// unless the charges are all in another one.
	monthly := sub.Monthly()
	if st.Currency != sub.Currency {
		monthly = st.Price.Mul(perMonth).Round(2)
	}
	out := PoolSheet{SubscriptionID: sub.ID, Editable: v.Editable, IsMine: sub.OwnerID == viewer, OwnerName: sub.OwnerName,
		Currency: st.Currency, Cadence: sub.Cadence, Amount: st.Price, Monthly: monthly, MyShare: st.Price, MyMonthly: monthly,
		Charged: st.Charged, Collected: st.Collected, OwedToMe: st.OwedToMe}
	if len(st.Members) == 0 {
		return out
	}
	out.MyShare = st.OwnerShare
	out.MyMonthly = st.OwnerShare.Mul(perMonth).Round(2)
	next := poolNextCharge(sub, st.Charges, st.today)
	out.NextCharge = &next
	ownerPaid := decimal.Zero
	for _, c := range st.Charges {
		if c.PaidBy == nil {
			ownerPaid = ownerPaid.Add(c.Amount)
		}
	}
	// The owner's paid total is what they paid the provider less what the participants paid them;
	// what they owe is their own parts.
	ownerNet := ownerPaid.Sub(st.Collected)
	out.Members = append(out.Members, PoolSheetMember{IsOwner: true, Name: sub.OwnerName, ShareKind: ShareEqual, Active: true,
		SharePerPeriod: st.OwnerShare, Due: st.OwnerDue, Paid: ownerNet, Owes: st.OwnerDue.Sub(ownerNet)})
	for _, m := range st.Members {
		id, joined := m.Member.ID, m.Member.JoinedOn
		out.Members = append(out.Members, PoolSheetMember{ID: &id, Name: m.Member.Name, IBANs: m.Member.IBANs,
			MatchWords: m.Member.MatchWords, ShareKind: m.Member.ShareKind, ShareValue: m.Member.ShareValue, JoinedOn: &joined,
			LeftOn: m.Member.LeftOn, Active: m.Member.activeOn(st.today), SharePerPeriod: m.SharePerPeriod, Due: m.Due,
			Paid: m.Paid, Owes: m.Owes, LastPaidOn: m.LastPaidOn, PaidUntil: m.PaidUntil, PeriodsBehind: m.PeriodsBehind,
			PeriodsAhead: m.PeriodsAhead})
	}
	for _, c := range st.Charges {
		e := PoolEntry{Kind: "charge", ID: c.ID, Date: c.On, Amount: c.Amount, Source: c.Source, MemberID: c.PaidBy,
			Parts: []PoolPart{{Amount: c.OwnerPart}}}
		for _, m := range st.Members {
			if a, ok := c.Parts[m.Member.ID]; ok {
				id := m.Member.ID
				e.Parts = append(e.Parts, PoolPart{MemberID: &id, Amount: a})
			}
		}
		out.History = append(out.History, e)
	}
	for _, p := range v.Payments {
		if p.MemberID == nil {
			continue
		}
		pid := p.ID
		if p.Kind == PayProvider {
			// The charge entry stands for it; it can be removed from there.
			for i := range out.History {
				if out.History[i].ID == p.ID {
					out.History[i].PaymentID, out.History[i].Manual, out.History[i].Note = &pid, true, p.Note
				}
			}
			continue
		}
		out.History = append(out.History, PoolEntry{Kind: "payment", ID: p.ID, Date: p.PaidOn, Amount: p.Amount, Source: p.Kind,
			Direction: p.Direction, MemberID: p.MemberID, TransactionID: p.TransactionID, BookingName: p.BookingName,
			AccountName: p.AccountName, Note: p.Note, Manual: p.Manual, PaymentID: &pid})
	}
	slices.SortStableFunc(out.History, func(a, b PoolEntry) int { return b.Date.Compare(a.Date) })
	return out
}
