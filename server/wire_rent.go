package server

import (
	"context"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/rent"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireRent builds the rent module («Аренда», §9.41):
//   - bookings: finance/port.Bookings (the rent series to the landlord's IBAN);
//   - subs: the contracts register's rent contracts (rentContracts, read only: contracts owns the
//     Mietvertrag);
//   - tx + docs: the caller's own Nebenkosten statements (rentStatements: what tax's §35a parser
//     read, plus the document's text for the cost lines; read only);
//   - tasks: to-dos (tasks/port Creator + Closer), so notify and the ICS feeds pick them up.
//
// Its component registers Module.EventHandler() with the dispatcher and rent.DocumentDerived with
// documents.
func wireRent(d wireDeps, bookings finport.Bookings, subs *subscriptions.Service, tx *tax.Service, docs *documents.Service,
	tasks rent.Tasks) (*rent.Module, error) {
	deps := rent.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings, Tasks: tasks,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger,
		Law: regimes.FromPacks[rentlaw.Law](d.Packs), Regions: d.Regions}
	if subs != nil {
		deps.Contracts = rentContracts{subs: subs}
	}
	if docs != nil {
		deps.Statements = rentStatements{tax: tx, docs: docs}
	}
	return rent.New(deps)
}

// rentContracts lists the rent contracts of the contracts register the caller sees.
type rentContracts struct{ subs *subscriptions.Service }

func (a rentContracts) RentContracts(ctx context.Context, s scope.Scope) ([]rent.RentContract, error) {
	l, err := a.subs.Contracts(ctx, s, subscriptions.ContractFilter{Scope: subscriptions.ListAll, Category: "rent"})
	if err != nil {
		return nil, err
	}
	out := make([]rent.RentContract, 0, len(l.Items))
	for _, x := range l.Items {
		c := rent.RentContract{ID: x.ID, Name: x.Display, Merchant: x.Merchant, Shared: x.Visibility == scope.Household,
			Amount: x.Amount, Start: x.Terms.Start, DocumentID: x.TermsDocID}
		if c.Name == "" {
			c.Name = x.Name
		}
		if c.Start == nil {
			c.Start = x.FirstCharge
		}
		switch {
		case x.CancelEffective != nil:
			c.Ends = x.CancelEffective
		case x.CancelledOn != nil:
			c.Ends = x.CancelledOn
		}
		out = append(out, c)
	}
	return out, nil
}

// rentStatements reads the caller's own statement documents (documents) with what tax parsed from
// them (period, balance, advances, the Zugang the person entered): read only on both sides.
type rentStatements struct {
	tax  *tax.Service
	docs *documents.Service
}

func (a rentStatements) OwnStatements(ctx context.Context, s scope.Scope) ([]rent.SourceStatement, error) {
	ds, err := a.docs.StatementDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	parsed := map[uuid.UUID]tax.NKView{}
	if a.tax != nil {
		vs, err := a.tax.ListNebenkosten(ctx, s)
		if err != nil {
			return nil, err
		}
		for _, v := range vs {
			if v.Mine {
				parsed[v.DocumentID] = v
			}
		}
	}
	out := make([]rent.SourceStatement, 0, len(ds))
	for _, d := range ds {
		if d.OwnerID != s.UserID {
			continue
		}
		st := rent.SourceStatement{DocumentID: d.ID, Shared: d.Visibility == scope.Household, Title: d.Title, Landlord: d.Issuer,
			IssuedOn: d.IssuedOn, Text: d.Text}
		// The Zugang as tax reads it (§9.34): the day the person entered, else the issue date (the
		// earlier reading), else the day it reached lifeholder.
		created := d.CreatedAt
		st.ReceivedOn = d.IssuedOn
		if st.ReceivedOn == nil {
			st.ReceivedOn = &created
		}
		if v, ok := parsed[d.ID]; ok {
			st.PeriodFrom, st.PeriodTo, st.Balance, st.Advances = v.PeriodFrom, v.PeriodTo, v.Balance, v.Advances
			if v.Landlord != "" {
				st.Landlord = v.Landlord
			}
			if v.ReceivedManual != nil {
				st.ReceivedOn = v.ReceivedManual
			}
		}
		out = append(out, st)
	}
	return out, nil
}

var (
	_ rent.Contracts       = rentContracts{}
	_ rent.StatementSource = rentStatements{}
)
