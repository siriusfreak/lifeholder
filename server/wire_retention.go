package server

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/receivables"
	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/internal/retention"
	"github.com/siriusfreak/lifeholder/packs/de/pension"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireRetention builds the retention schedule «Хранить до» (§9.52):
//   - docs: every document the caller sees with its rule inputs (documents.RetentionDocuments) and the
//     owner's paper location cleared after shredding (documents.Service.Update);
//   - pen: the caller's own Kontenklärung state (pension.Service.Overview: Versicherungsverlauf, gaps);
//   - recv: the Mietkautionen the caller sees (receivables.Service.List, kind deposit).
//
// Its component adds retention.DocumentDerived to the documents' derived rows (the shred record follows a
// share or unshare of its document).
func wireRetention(d wireDeps, docs *documents.Service, pen *pension.Service, recv *receivables.Service) (*retention.Module, error) {
	deps := retention.Deps{DB: d.Pools.ScopedOnly(), Publisher: d.Publisher, Jobs: d.Jobs, Clock: clockFunc(d.Now),
		Location: d.Loc, Logger: d.Logger, Regions: d.Regions}
	if docs != nil {
		deps.Documents = retentionDocuments{docs: docs}
		deps.Locations = retentionDocuments{docs: docs}
	}
	if pen != nil {
		deps.Pension = retentionPension{svc: pen}
	}
	if recv != nil {
		deps.Deposits = retentionDeposits{svc: recv, loc: d.Loc}
	}
	return retention.New(deps)
}

// retentionDocuments is retention.Documents and retention.Locations over the documents module.
type retentionDocuments struct{ docs *documents.Service }

func (a retentionDocuments) RetentionDocuments(ctx context.Context, s scope.Scope) ([]retention.Document, error) {
	ds, err := a.docs.RetentionDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]retention.Document, 0, len(ds))
	for _, x := range ds {
		out = append(out, retention.Document{ID: x.ID, OwnerID: x.OwnerID, Visibility: x.Visibility, Title: x.Title,
			Issuer: x.Issuer, DocType: x.DocType, Date: x.Date, CreatedAt: x.CreatedAt, TaxCategory: x.TaxCategory,
			TaxYear: x.TaxYear, OriginalLocation: x.OriginalLocation, HasCopy: x.HasCopy, Text: x.Text, Links: x.Links})
	}
	return out, nil
}

func (a retentionDocuments) ClearOriginalLocation(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	empty := ""
	_, err := a.docs.Update(ctx, s, id, documents.Patch{OriginalLocation: &empty})
	return err
}

// retentionPension reads the caller's own Kontenklärung state: the newest Versicherungsverlauf's last day
// and the gap check's open findings.
type retentionPension struct{ svc *pension.Service }

func (a retentionPension) KontenStatus(ctx context.Context, s scope.Scope) (retention.KontenStatus, error) {
	o, err := a.svc.Overview(ctx, s)
	if err != nil {
		return retention.KontenStatus{}, err
	}
	var k retention.KontenStatus
	for _, st := range o.Statements {
		if st.Kind == pension.KindVerlauf && st.Status != pension.StatusDismissed {
			k.HasVerlauf = true
		}
	}
	for _, p := range o.Periods {
		if t := p.To; k.Through == nil || t.After(*k.Through) {
			k.Through = &t
		}
	}
	k.OpenFindings = len(o.Gaps.Findings)
	return k, nil
}

// retentionDeposits lists the Mietkautionen the caller sees, open and repaid. loc is the household
// zone (HOUSEHOLD_TZ): a deposit settled without a payment day counts from the day of its last
// change there.
type retentionDeposits struct {
	svc *receivables.Service
	loc *time.Location
}

func (a retentionDeposits) Deposits(ctx context.Context, s scope.Scope) ([]retention.Deposit, error) {
	l, err := a.svc.List(ctx, s, receivables.ListFilter{Scope: receivables.ListAll, Status: receivables.GroupAll})
	if err != nil {
		return nil, err
	}
	var out []retention.Deposit
	for _, r := range l.Items {
		if r.Kind != recport.KindDeposit || r.Status == receivables.StatusDismissed || r.Status == receivables.StatusProposed {
			continue
		}
		dep := retention.Deposit{Counterparty: r.Counterparty, Open: r.Expected(), OwnerID: r.OwnerID,
			Shared: r.Visibility == scope.Household}
		if r.Status == receivables.StatusPaid || r.Status == receivables.StatusWrittenOff {
			dep.PaidOn = depositSettledOn(r, a.loc)
		}
		out = append(out, dep)
	}
	return out, nil
}

// depositSettledOn is the day a repaid or written-off deposit was settled: its payment day, else
// the household day of its last change (a change at 00:30 in Berlin is on that day, not the UTC
// day before).
func depositSettledOn(r receivables.Receivable, loc *time.Location) *time.Time {
	if r.PaidOn != nil {
		return r.PaidOn
	}
	u := clock.Day(r.UpdatedAt, loc)
	return &u
}

var (
	_ retention.Documents = retentionDocuments{}
	_ retention.Locations = retentionDocuments{}
	_ retention.Pension   = retentionPension{}
	_ retention.Deposits  = retentionDeposits{}
)
