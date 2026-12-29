package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject facts of the bank feed guard's seeded rules (ARCHITECTURE.md §9.24): the titles of
// «balance differs», «not synced», «no bookings» and «unusual debit» to-dos name the account or the
// booking. They are read in the rule owner's scope like any other finance call, so a rule never
// learns the name of something its owner cannot see.

// FinanceFactsReader is the part of finance.Service the facts adapters read.
type FinanceFactsReader interface {
	ListAccounts(ctx context.Context, sc scope.Scope, ls finance.ListScope) ([]finance.Account, error)
	GetTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID) (finance.Transaction, error)
}

func financeNotFound(err error) error {
	if errors.Is(err, finance.ErrNotFound) || errors.Is(err, finance.ErrForbidden) {
		return fmt.Errorf("%w: %w", pipelines.ErrNotFound, err)
	}
	return err
}

// accountFacts: `account.name`, `account.bank`.
type accountFacts struct{ svc FinanceFactsReader }

func newAccountFacts(svc FinanceFactsReader) pipelines.SubjectFacts { return accountFacts{svc: svc} }

func (accountFacts) SubjectKind() string { return finance.SubjectAccount }

func (accountFacts) Fields() pipelines.Fields {
	return pipelines.Fields{"name": pipelines.FieldString, "bank": pipelines.FieldString}
}

func (f accountFacts) Facts(ctx context.Context, s scope.Scope, id uuid.UUID) (map[string]any, error) {
	accts, err := f.svc.ListAccounts(ctx, s, finance.ListAll)
	if err != nil {
		return nil, financeNotFound(err)
	}
	for _, a := range accts {
		if a.ID == id {
			return map[string]any{"name": a.Name, "bank": a.BankName}, nil
		}
	}
	return nil, financeNotFound(finance.ErrNotFound)
}

// transactionFacts: `transaction.name`, `transaction.account`.
type transactionFacts struct{ svc FinanceFactsReader }

func newTransactionFacts(svc FinanceFactsReader) pipelines.SubjectFacts {
	return transactionFacts{svc: svc}
}

func (transactionFacts) SubjectKind() string { return finance.SubjectTransaction }

func (transactionFacts) Fields() pipelines.Fields {
	return pipelines.Fields{"name": pipelines.FieldString, "account": pipelines.FieldString}
}

func (f transactionFacts) Facts(ctx context.Context, s scope.Scope, id uuid.UUID) (map[string]any, error) {
	t, err := f.svc.GetTransaction(ctx, s, id)
	if err != nil {
		return nil, financeNotFound(err)
	}
	name := t.DisplayName
	for _, n := range []string{t.Counterparty, t.MerchantName} {
		if name == "" {
			name = n
		}
	}
	return map[string]any{"name": name, "account": t.AccountName}, nil
}
