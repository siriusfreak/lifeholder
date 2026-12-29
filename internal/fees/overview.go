package fees

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Total is a sum of fees: Paid counts what was booked; Estimated the computed figures (price
// rises, Ratenzuschlag); Claimed what open dunning letters ask for. Dismissed items count nowhere.
type Total struct {
	Paid      decimal.Decimal
	Estimated decimal.Decimal
	Claimed   decimal.Decimal
	Count     int
}

func (t *Total) add(it Item) {
	switch {
	case it.Claimed:
		t.Claimed = t.Claimed.Add(it.Amount)
	case it.Estimated:
		t.Estimated = t.Estimated.Add(it.Amount)
	default:
		t.Paid = t.Paid.Add(it.Amount)
	}
	t.Count++
}

// CategoryTotal is the window's total of one kind.
type CategoryTotal struct {
	Kind string
	Total
}

// AccountTotal is the window's total of one account (bank account, broker account, subscription
// or the dunning letters), with its kinds.
type AccountTotal struct {
	Key    string
	Label  string
	Shared bool
	Total
	Kinds []CategoryTotal
}

// Overview is the page.
type Overview struct {
	From, To   time.Time
	Total      Total
	Categories []CategoryTotal
	Accounts   []AccountTotal
	Items      []Item
	Hints      []Hint
	// AccountFees: the household paid Kontoführung: the page links the tax module's
	// Kontoführungspauschale (16 € Werbungskosten, R062) instead of computing it again.
	AccountFees bool
	CheckedAt   *time.Time
}

// Overview returns the fees of the last 12 months the caller sees (own and shared) with totals per
// kind and per account and the hints.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	today := s.today()
	o := Overview{From: windowStart(today), To: today}
	var items []Item
	var hints []Hint
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if items, err = listItems(ctx, tx, o.From, false); err != nil {
			return err
		}
		hints, err = listHints(ctx, tx, false)
		return err
	}); err != nil {
		return o, err
	}
	summarize(&o, items)
	o.Hints = hints
	return o, nil
}

// summarize fills the totals from the items (dismissed ones are listed but not counted).
func summarize(o *Overview, items []Item) {
	o.Items = items
	byKind := map[string]*Total{}
	type acc struct {
		t     AccountTotal
		kinds map[string]*Total
	}
	byAcc := map[string]*acc{}
	var accOrder []string
	for _, it := range items {
		if it.SeenAt.After(timeOr(o.CheckedAt)) {
			t := it.SeenAt
			o.CheckedAt = &t
		}
		if it.Dismissed {
			continue
		}
		o.Total.add(it)
		if byKind[it.Kind] == nil {
			byKind[it.Kind] = &Total{}
		}
		byKind[it.Kind].add(it)
		a := byAcc[it.AccountKey]
		if a == nil {
			a = &acc{t: AccountTotal{Key: it.AccountKey, Label: it.AccountLabel, Shared: true}, kinds: map[string]*Total{}}
			byAcc[it.AccountKey] = a
			accOrder = append(accOrder, it.AccountKey)
		}
		if it.Visibility != scope.Household {
			a.t.Shared = false
		}
		a.t.add(it)
		if a.kinds[it.Kind] == nil {
			a.kinds[it.Kind] = &Total{}
		}
		a.kinds[it.Kind].add(it)
		if it.Kind == KindAccount {
			o.AccountFees = true
		}
	}
	for _, k := range Kinds {
		if t := byKind[k]; t != nil {
			o.Categories = append(o.Categories, CategoryTotal{Kind: k, Total: *t})
		}
	}
	for _, key := range accOrder {
		a := byAcc[key]
		for _, k := range Kinds {
			if t := a.kinds[k]; t != nil {
				a.t.Kinds = append(a.t.Kinds, CategoryTotal{Kind: k, Total: *t})
			}
		}
		o.Accounts = append(o.Accounts, a.t)
	}
	sum := func(t Total) decimal.Decimal { return t.Paid.Add(t.Estimated).Add(t.Claimed) }
	sort.SliceStable(o.Accounts, func(i, j int) bool { return sum(o.Accounts[i].Total).GreaterThan(sum(o.Accounts[j].Total)) })
}

func timeOr(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// SetItemDismissed marks a fee «not a fee» (or undoes it). The owner or, for a shared fee, either
// member; the owner's run then recomputes the hints.
func (s *Service) SetItemDismissed(ctx context.Context, sc scope.Scope, id uuid.UUID, dismissed bool) error {
	return s.dismiss(ctx, sc, "fee_items", id, dismissed)
}

// SetHintDismissed hides a hint (or brings it back); its to-do closes on the owner's next run.
func (s *Service) SetHintDismissed(ctx context.Context, sc scope.Scope, id uuid.UUID, dismissed bool) error {
	return s.dismiss(ctx, sc, "fee_hints", id, dismissed)
}

func (s *Service) dismiss(ctx context.Context, sc scope.Scope, table string, id uuid.UUID, dismissed bool) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		owner, vis, err := setDismissed(ctx, tx, table, id, dismissed)
		if err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, vis, "user"); err != nil {
			return err
		}
		// The owner's run recomputes the hints and the to-dos (a shared row may be the spouse's).
		return queueRun(ctx, s.jobs, tx, scope.Scope{UserID: owner, HouseholdID: sc.HouseholdID}, nil)
	})
}

// RequestRun queues the caller's run now («Проверить сейчас»).
func (s *Service) RequestRun(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueRun(ctx, s.jobs, tx, sc, nil) })
}
