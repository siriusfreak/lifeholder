package server

import (
	"context"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/packs/de/pension"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// payrollPension is the part of payroll's service the pension module reads (payroll/port).
type payrollPension interface {
	payport.KVContributions
	payport.Wages
	payport.Salary
}

// wirePension builds the pension module (ARCHITECTURE.md §9.43):
//   - docs: the caller's own DRV letters (pensionDocuments over documents.Service.PensionDocuments);
//   - taxSvc: bAV / Riester / Rürup policies of the insurance register (pensionRegister);
//   - pay: payslip RV contributions and Entgeltumwandlung, the LStB's line 23a, the payouts (payroll/port);
//   - tasks: «Renteninformation fällig» and Kontenklärung to-dos (tasks/port Creator + Closer).
//
// Its component registers Module.EventHandler() with the dispatcher (document.*, payroll.payslip_imported).
func wirePension(d wireDeps, docs *documents.Service, taxSvc *tax.Service, pay payrollPension,
	tasks pension.Tasks) (*pension.Module, error) {
	return pension.New(pension.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs,
		Documents: pensionDocuments{docs: docs}, Register: pensionRegister{tax: taxSvc, now: d.Now}, KV: pay, Wages: pay,
		Salary: pay, Tasks: tasks, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger})
}

// pensionDocuments is pension.DocumentSource over the documents module (the caller's own letters).
type pensionDocuments struct{ docs *documents.Service }

func (a pensionDocuments) PensionDocuments(ctx context.Context, s scope.Scope) ([]pension.Document, error) {
	ds, err := a.docs.PensionDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]pension.Document, 0, len(ds))
	for _, d := range ds {
		out = append(out, pension.Document{ID: d.ID, Title: d.Title, Date: d.IssuedOn, CreatedAt: d.CreatedAt, Text: d.Text})
	}
	return out, nil
}

var _ pension.DocumentSource = pensionDocuments{}

// pensionRegister is pension.RegisterSource over tax's insurance register (the caller's policies).
type pensionRegister struct {
	tax *tax.Service
	now func() time.Time
}

func (a pensionRegister) PensionPolicies(ctx context.Context, s scope.Scope) ([]pension.RegisterProduct, error) {
	ps, err := a.tax.PensionPolicies(ctx, s, a.now().Year())
	if err != nil {
		return nil, err
	}
	kinds := map[string]string{tax.InsBAV: pension.ProductBAV, tax.InsRiester: pension.ProductRiester,
		tax.InsRuerup: pension.ProductRuerup}
	out := make([]pension.RegisterProduct, 0, len(ps))
	for _, p := range ps {
		out = append(out, pension.RegisterProduct{Ref: p.ID.String(), Kind: kinds[p.Type], Name: p.Name, Provider: p.Insurer,
			Yearly: p.Yearly})
	}
	return out, nil
}

var _ pension.RegisterSource = pensionRegister{}
