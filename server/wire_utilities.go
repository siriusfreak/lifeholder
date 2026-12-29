package server

import (
	"context"

	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireUtilities builds energy and utilities «Счётчики» (§9.60) and the supplier switch (§9.71):
//   - bookings: finance/port.Bookings (the run reads the caller's own debits to the suppliers);
//   - docs: the bills the caller sees naming a meter or customer number (documents.BillDocuments), and the
//     documents the energy-letter pass reads (adapters_utilities.go);
//   - tasks: the Preisgarantie deadline, the Abschlag gap, the reading reminder and the switch steps (tasks/port);
//   - recv: refund and bonus receivables and their status (receivables/port);
//   - promos: the subscriptions' bonus promos (subscriptions/port), so a bonus is not proposed twice;
//   - the LLM extractor (daily budget) reads meter photos and energy letters; nil without a configured LLM.
//
// Its component registers Module.EventHandler() with the dispatcher (finance booking and document events).
func wireUtilities(d wireDeps, bookings finport.Bookings, docs *documents.Service, tasks utilities.Tasks,
	recv utilities.Receivables, promos utilities.Promos) (*utilities.Module, error) {
	deps := utilities.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings, Tasks: tasks,
		Receivables: recv, Promos: promos, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger, Planner: d.Planner,
		Law: regimes.FromPacks[utilitylaw.Law](d.Packs)}
	if docs != nil {
		deps.Bills = utilityBills{docs: docs}
		deps.Letters = utilityLetters{db: d.Pools.ScopedOnly()}
	}
	if ex := d.OptionalExtractor(); ex != nil {
		deps.Extractor = ex
	}
	return utilities.New(deps)
}

// utilityBills is utilities.Bills over documents.BillDocuments.
type utilityBills struct{ docs *documents.Service }

func (a utilityBills) BillDocuments(ctx context.Context, s scope.Scope, needles []string) ([]utilities.Bill, error) {
	ds, err := a.docs.BillDocuments(ctx, s, needles)
	if err != nil {
		return nil, err
	}
	out := make([]utilities.Bill, 0, len(ds))
	for _, x := range ds {
		out = append(out, utilities.Bill{ID: x.ID, Title: x.Title, Date: x.Date, Text: x.Text, Matched: x.Matched})
	}
	return out, nil
}

var _ utilities.Bills = utilityBills{}
