package server

import (
	"fmt"
	"slices"

	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/sdk/events"
)

// The modules are built by the component graph (components.go, ADR 0001 §5): each component names
// the modules it requires and uses, and composeUnits builds them in dependency order and binds
// them. What the composition root still supplies on behalf of modules whose packages do not
// implement a capability (module.Legacy, docs/roadmap.md F1) is contributed by the module's own
// component (hostImpl.supply) and handed to the module set by newApp:
//
//   - event handlers (list 2): the dispatcher's in-process consumers of identity (the household
//     settings cache), search, subscriptions, tax,
//     health, receivables, networth, budget, inventory, dunning, rent, pension, permits, fees,
//     utilities, settle, comments and tasks; pipelines, payroll, mail, finance, shipments and
//     notify implement module.EventHandlerProvider in their packages;
//   - multipart prefixes (list 4): utilities' meter photos;
//   - tool taint (list 6): what the results of the tools of search, agent, budget, permits, cases,
//     networth, settle and tax can carry (AGENT-FIRST §1.4, A0.6b), and the mail scope of tax;
//   - health sources (list 11): search's embedding backlog;
//   - subject facts (list 12): the pipelines' facts of shipments and finance, which the root's
//     adapters build because those modules cannot import the pipelines' types;
//   - derived-record followers (list 14, §9.1): what tax, taxbescheid, search, tasks,
//     subscriptions, inventory, cases, rent, retention and utilities derive from documents,
//     transactions and mail.

// uniqueHandlers refuses a handler wired twice (by name): the dispatcher would run it twice per
// event, so modules merged in parallel could double their jobs and to-dos without any error. The
// collector (module.Set.EventHandlers) refuses it already, naming both modules; this is the
// dispatcher's own guard over the list it is given.
func uniqueHandlers(hs []events.Handler) ([]events.Handler, error) {
	seen := make(map[string]bool, len(hs))
	for _, h := range hs {
		if seen[h.Name()] {
			return nil, fmt.Errorf("events: handler %q wired twice", h.Name())
		}
		seen[h.Name()] = true
	}
	return hs, nil
}

// subjectFacts are the pipelines' subject facts providers the root supplies, one per subject kind:
// the compiler refuses a second provider for a kind, so a module that needs more facts of a subject
// extends that kind's provider instead of registering another (wiring_test.go checks this).
func subjectFacts(ship ShipmentGetter, fin FinanceFactsReader) []pipelines.SubjectFacts {
	return slices.Concat(shipmentSubjectFacts(ship), financeSubjectFacts(fin))
}

// shipmentSubjectFacts are the facts of a parcel (shipment.status, …).
func shipmentSubjectFacts(ship ShipmentGetter) pipelines.Facts {
	return pipelines.Facts{newShipmentFacts(ship)}
}

// financeSubjectFacts are the facts of an account and of a booking (the bank feed guard's rules).
func financeSubjectFacts(fin FinanceFactsReader) pipelines.Facts {
	return pipelines.Facts{newAccountFacts(fin), newTransactionFacts(fin)}
}
