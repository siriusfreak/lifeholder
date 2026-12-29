package tax

import (
	"context"
	"fmt"
	"time"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// BalanceFacts is the balances_at fact (taxsys.FactBalancesAt, ADR 0006 §5): every account the
// caller sees with its value at the end of the requested day, from finance's BalanceAt (bank
// accounts) and invest's ValuationAt (broker accounts). A value a person entered or took from an
// annual statement for the day wins over a computed one: finance applies it to its own accounts,
// this applies it to the broker accounts. A value nothing states stays unknown (Amount nil): the
// system raises a finding instead of guessing. Each value has its account's visibility. A nil part
// is left out (its accounts are missing, not unknown).
//
// No German rule reads it; a system that needs balances on a date (NL box 3 on 1 January) asks for
// it in its FactNeeds.
type BalanceFacts struct {
	Bank       finport.BalanceReader
	Brokers    investport.ValuationAtReader
	Statements finport.Statements
}

var _ taxsys.FactSource = BalanceFacts{}

// Kind implements taxsys.FactSource.
func (BalanceFacts) Kind() taxsys.FactKind { return taxsys.FactBalancesAt }

// Gather implements taxsys.FactSource: the balances at the end of r.On ([]taxsys.Balance).
func (b BalanceFacts) Gather(ctx context.Context, sc scope.Scope, _ int, r taxsys.FactRequest) (any, taxsys.SourceState, error) {
	if r.On == nil {
		return nil, taxsys.SourceFailed, fmt.Errorf("%w: %s needs its day", taxsys.ErrFactRequest, r.Kind)
	}
	out, err := b.BalancesAt(ctx, sc, *r.On)
	if err != nil {
		return nil, taxsys.SourceFailed, err
	}
	return out, "", nil
}

// BalancesAt are the accounts' values at the end of on: the bank accounts first, then the broker
// accounts, each in its provider's order.
func (b BalanceFacts) BalancesAt(ctx context.Context, sc scope.Scope, on time.Time) ([]taxsys.Balance, error) {
	day := taxsys.Day(on)
	var out []taxsys.Balance
	if b.Bank != nil {
		bs, err := b.Bank.BalancesAt(ctx, sc, day)
		if err != nil {
			return nil, fmt.Errorf("bank balances: %w", err)
		}
		for _, x := range bs {
			out = append(out, bankBalance(x, day))
		}
	}
	if b.Brokers != nil {
		vs, err := b.Brokers.ValuationsAt(ctx, sc, day)
		if err != nil {
			return nil, fmt.Errorf("broker values: %w", err)
		}
		entered := map[string]finport.Statement{}
		if b.Statements != nil && len(vs) > 0 {
			sts, err := b.Statements.StatementsAt(ctx, sc, day)
			if err != nil {
				return nil, fmt.Errorf("entered values: %w", err)
			}
			for _, st := range sts {
				if st.SubjectKind == finport.SubjectBrokerAccount {
					entered[st.SubjectID.String()] = st
				}
			}
		}
		for _, v := range vs {
			bal := brokerBalance(v, day)
			// A private broker account takes only its owner's value: finance stores a broker
			// account's value with the visibility its writer gives (it cannot read invest's
			// accounts), so another member's value of it never overrides the owner's figure.
			if st, ok := entered[v.AccountID.String()]; ok && (v.Visibility == scope.Household || st.OwnerID == v.OwnerID) {
				amount := st.Amount
				bal.Amount, bal.Origin, bal.Reason, bal.Currency = &amount, taxsys.BalanceOrigin(st.Origin), "", st.Currency
			}
			out = append(out, bal)
		}
	}
	return out, nil
}

// bankBalance is finance's balance as the fact's value.
func bankBalance(b finport.Balance, day time.Time) taxsys.Balance {
	out := taxsys.Balance{SubjectKind: taxsys.SubjectBankAccount, SubjectID: b.AccountID, OwnerID: b.OwnerID, Shared: b.Shared,
		Kind: b.Kind, Label: b.Name, On: day, Currency: b.Currency, Amount: b.Amount, Origin: taxsys.BalanceOrigin(b.Origin),
		Reason: b.Reason}
	if b.Amount == nil || !out.Origin.Valid() {
		out.Amount, out.Origin = nil, taxsys.OriginUnknown
	}
	return out
}

// brokerBalance is invest's value as the fact's value, in EUR; an unknown one has no amount.
func brokerBalance(v investport.AccountValue, day time.Time) taxsys.Balance {
	out := taxsys.Balance{SubjectKind: taxsys.SubjectBrokerAccount, SubjectID: v.AccountID, OwnerID: v.OwnerID,
		Shared: v.Visibility == scope.Household, Kind: "broker", Label: v.Label, On: day, Currency: "EUR",
		Origin: taxsys.BalanceOrigin(v.Origin), Reason: v.Reason}
	if out.Label == "" {
		out.Label = v.Broker
	}
	if !v.Known() || !out.Origin.Valid() {
		out.Origin = taxsys.OriginUnknown
		return out
	}
	value := v.Value()
	out.Amount = &value
	return out
}
