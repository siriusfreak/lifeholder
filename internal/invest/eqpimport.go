package invest

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseFX wires the ECB reference rates (fx/port) the EquatePlus import converts plan currencies
// with (late-bound in main.go; nil leaves non-EUR rows out of an import).
func (s *Service) UseFX(r fxport.Reader) *Service {
	s.fx = r
	return s
}

// resolveEquatePlusAccount returns the target account of an EquatePlus upload: the given one
// (owner only; an EquatePlus or "other" account) or the caller's EquatePlus account, created if
// needed (foreign: EquatePlus withholds no German tax).
func (s *Service) resolveEquatePlusAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, f ImportFile) (Account, error) {
	if f.AccountID != nil {
		a, err := s.lockOwnedAccount(ctx, tx, sc, *f.AccountID)
		if err != nil {
			return Account{}, err
		}
		if a.Broker != BrokerEquatePlus && a.Broker != BrokerOther {
			return Account{}, fmt.Errorf("%w: not an EquatePlus account", ErrInvalid)
		}
		return a, nil
	}
	a, created, err := ensureAccount(ctx, tx, sc, newAccount{broker: BrokerEquatePlus, label: "EquatePlus", domestic: false})
	if err != nil {
		return Account{}, err
	}
	if created {
		err = s.publish(ctx, tx, KindAccountUpdated, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, a.Visibility, "user", nil)
	}
	return a, err
}

// equatePlusBatch converts a transaction history to EUR with the ECB rates of its days.
func (s *Service) equatePlusBatch(ctx context.Context, sc scope.Scope, file EquatePlusFile) (Batch, int, error) {
	var rates fxport.Table
	var err error
	if ccys := file.Currencies(); len(ccys) > 0 {
		from, to := file.Span()
		if rates, err = fxport.Load(ctx, s.fx, sc, ccys, from, to); err != nil {
			return Batch{}, 0, err
		}
	}
	b, noRate := EquatePlusBatch(file, rates)
	if len(b.Events) == 0 && noRate > 0 {
		return Batch{}, noRate, fmt.Errorf("%w: no ECB exchange rate for the plan currency on the file's days", ErrBadFile)
	}
	return b, noRate, nil
}

// ImportEquatePlusCSV parses and stores an EquatePlus transaction history (or an allocations
// download, or the completed-transactions XLSX) at once: vest lots at
// the value at vest, sell-to-cover and other sales. Re-importing the same rows adds nothing (the
// row's reference, else its content, is the source id).
func (s *Service) ImportEquatePlusCSV(ctx context.Context, sc scope.Scope, f ImportFile) (Import, error) {
	read, err := s.planReader(BrokerEquatePlus)
	if err != nil {
		return Import{}, err
	}
	pf, err := read.ReadPlan(f.Data, EquatePlusOptions{ISIN: f.ISIN, Name: f.Name, Currency: f.Currency, DateOrder: f.DateOrder})
	if err != nil {
		return Import{}, err
	}
	switch {
	case pf.Kind == PlanOrders:
		// The «Completed transactions» export (eqpxlsx.go).
		return s.importEquatePlusXLSX(ctx, sc, f, pf.Orders)
	case pf.Kind == PlanAllocations && pf.Allocations != nil:
		// The «Allocations» download of one vest or transfer (eqpalloc.go).
		if pf.Allocations.Layout == AllocVest {
			return s.importVestAllocations(ctx, sc, f, *pf.Allocations)
		}
		return s.importTransferAllocations(ctx, sc, f, *pf.Allocations)
	case pf.Kind != PlanHistory || pf.History == nil:
		return Import{}, fmt.Errorf("%w: not an EquatePlus file", ErrBadFile)
	}
	b, _, err := s.equatePlusBatch(ctx, sc, *pf.History)
	if err != nil {
		return Import{}, err
	}
	if b, err = skipEvents(b, f.SkipRows); err != nil {
		return Import{}, err
	}
	var out Import
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := s.resolveEquatePlusAccount(ctx, tx, sc, f)
		if err != nil {
			return err
		}
		id, err := insertImport(ctx, tx, sc, a.Visibility, &a.ID, SourceEquatePlus, ImportRunning, f.Filename, nil)
		if err != nil {
			return err
		}
		res, err := s.apply(ctx, tx, sc, a, b, id, SourceEquatePlus, nil, "user")
		if err != nil {
			return err
		}
		// A transfer row of the history replaces a transfer inferred from IBKR and links in its place.
		if _, err := s.syncPlanTransfers(ctx, tx, sc, a.ID); err != nil {
			return err
		}
		res.status, res.account = ImportDone, &a
		if err := s.finish(ctx, tx, sc, id, a.Visibility, res, "user"); err != nil {
			return err
		}
		out, err = getImport(ctx, tx, id)
		return err
	})
	return out, err
}
