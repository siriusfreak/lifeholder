package tax

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The registers' tables are taxpurchases's and taxinsurance's, written through their stores. Their
// opened value sets (a purchase line's category and depreciation, a policy's type) are the tax
// system's vocabulary, so the core checks them on the way in: WithPurchaseRegister and WithInsurance
// wrap the stores, and every write of the core goes through the wrapper (vocab.go).

// checkedPurchases is a purchase register store whose classification and verdict writes are
// checked against the tax system's line categories and depreciation methods.
type checkedPurchases struct{ purport.Store }

func (c checkedPurchases) SetLineClass(ctx context.Context, tx pgx.Tx, id uuid.UUID, lc purport.LineClass) (bool, error) {
	if err := checkValue(taxsys.FieldPurchaseCategory, string(lc.Category)); err != nil {
		return false, err
	}
	return c.Store.SetLineClass(ctx, tx, id, lc)
}

func (c checkedPurchases) SetLineVerdict(ctx context.Context, tx pgx.Tx, id uuid.UUID, by uuid.UUID, at time.Time, v purport.LineVerdict) error {
	if err := checkValues(fieldValue{taxsys.FieldDepreciation, v.Depreciation, true}); err != nil {
		return err
	}
	return c.Store.SetLineVerdict(ctx, tx, id, by, at, v)
}

// checkedInsurance is an insurance register store whose policy writes are checked against the tax
// system's insurance types.
type checkedInsurance struct{ insport.Store }

func (c checkedInsurance) Insert(ctx context.Context, tx pgx.Tx, s scope.Scope, in insport.Insurance) (uuid.UUID, error) {
	if err := checkValue(taxsys.FieldInsuranceType, in.Type); err != nil {
		return uuid.Nil, err
	}
	return c.Store.Insert(ctx, tx, s, in)
}

func (c checkedInsurance) Update(ctx context.Context, tx pgx.Tx, in insport.Insurance) error {
	if err := checkValue(taxsys.FieldInsuranceType, in.Type); err != nil {
		return err
	}
	return c.Store.Update(ctx, tx, in)
}

// checkedPurchaseStore wraps p once (nil stays nil: the register is not wired).
func checkedPurchaseStore(p purport.Store) purport.Store {
	switch p.(type) {
	case nil, checkedPurchases:
		return p
	}
	return checkedPurchases{p}
}

// checkedInsuranceStore wraps i once.
func checkedInsuranceStore(i insport.Store) insport.Store {
	if _, ok := i.(checkedInsurance); ok {
		return i
	}
	return checkedInsurance{i}
}
