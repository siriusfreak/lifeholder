package tax

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/internal/platform/investtax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Facts by kind (ADR 0006 §5). The tax system says what it needs (taxsys.FactNeeder: the German
// system's list is deFactNeeds), and the engine asks exactly those providers in the caller's scope:
//
//   - a provider contributed through UseFactSources, which replaces whatever else provides its kind,
//     so the composition root moves one source at a time;
//   - for the German capital facts (de:capital_kap), the German capital-tax ledger given to
//     UseCapitalTax (investtax.Ledger, invest's KAP figures);
//   - otherwise the legacy field of Sources (Wages, Workdays, Capital, Documents, Subscriptions),
//     each adapted to the kind it provides.
//
// A kind without a provider is "not connected", as a nil source always was. The gathered set is
// turned into the German snapshot's typed facts (Facts) with the status list in the needs' order.

// FactCapitalKAP is the German pack's capital-income fact: the Anlage KAP and KAP-INV figures per
// person and broker ([]BrokerYear, or the German capital-tax ledger's investport.CapitalIncome).
const FactCapitalKAP taxsys.FactKind = "de:capital_kap"

// legacyFact adapts one field of Sources to the kind it provides.
type legacyFact[T any] struct {
	kind taxsys.FactKind
	read func(ctx context.Context, sc scope.Scope, year int) ([]T, error)
}

func (l legacyFact[T]) Kind() taxsys.FactKind { return l.kind }

func (l legacyFact[T]) Gather(ctx context.Context, sc scope.Scope, year int, _ taxsys.FactRequest) (any, taxsys.SourceState, error) {
	out, err := l.read(ctx, sc, year)
	if err != nil {
		return nil, taxsys.SourceFailed, err
	}
	return out, "", nil
}

// legacyFacts are the connected fact fields of src as fact sources.
func (src Sources) legacyFacts() []taxsys.FactSource {
	var out []taxsys.FactSource
	if src.Wages != nil {
		out = append(out, legacyFact[WageSummary]{kind: taxsys.FactWages, read: src.Wages.AnnualWages})
	}
	if src.Workdays != nil {
		out = append(out, legacyFact[WorkdaySummary]{kind: taxsys.FactWorkdays, read: src.Workdays.Workdays})
	}
	if src.Capital != nil {
		out = append(out, legacyFact[BrokerYear]{kind: FactCapitalKAP, read: src.Capital.CapitalIncome})
	}
	if src.Documents != nil {
		out = append(out, legacyFact[TaxDocument]{kind: taxsys.FactDocuments, read: src.Documents.TaxDocuments})
	}
	if src.Subscriptions != nil {
		out = append(out, legacyFact[SubscriptionTax]{kind: taxsys.FactSubscriptions, read: src.Subscriptions.TaxSubscriptions})
	}
	return out
}

// UseFactSources sets the contributed fact providers (Contribute[taxsys.FactSource]): each replaces
// the legacy source and the ledger of its kind. Two providers of one kind, or one of an invalid
// kind, are refused.
func (s *Service) UseFactSources(srcs ...taxsys.FactSource) error {
	set, err := taxsys.NewFactSources(srcs...) // skips nil providers, typed nils included
	if err != nil {
		return err
	}
	s.contributed = set
	return nil
}

// UseCapitalTax sets the capital-tax ledgers of the enabled packs (Registrar.CapitalTax): the
// German one provides de:capital_kap in place of Sources.Capital.
func (s *Service) UseCapitalTax(ls ...investtax.Ledger) error {
	set, err := investtax.NewLedgers(ls...)
	if err != nil {
		return err
	}
	s.capitalTax = set
	return nil
}

// factSources are the providers the engine asks, by kind (see the top of the file).
func (s *Service) factSources() (taxsys.FactSources, error) {
	byKind := map[taxsys.FactKind]taxsys.FactSource{}
	for _, src := range s.sources.legacyFacts() {
		byKind[src.Kind()] = src
	}
	if l, ok := s.capitalTax.For(deJurisdiction); ok {
		byKind[FactCapitalKAP] = investtax.Facts(l, FactCapitalKAP)
	}
	for _, k := range s.contributed.Kinds() {
		src, _ := s.contributed.Source(k)
		byKind[k] = src
	}
	list := make([]taxsys.FactSource, 0, len(byKind))
	for _, src := range byKind {
		list = append(list, src)
	}
	return taxsys.NewFactSources(list...)
}

// gatherFacts gathers what sys needs for year in the caller's scope.
func (s *Service) gatherFacts(ctx context.Context, sc scope.Scope, sys taxsys.System, year int) Facts {
	fs, err := s.factSources()
	if err != nil { // UseFactSources refused the set already: unreachable
		s.logger.ErrorContext(ctx, "tax: fact sources", "error", err)
	}
	return gatherFacts(ctx, fs, sc, year, taxsys.Needs(sys, year), s.logger)
}

// statusNames are the API's names of the fact kinds the overview has always listed.
var statusNames = map[taxsys.FactKind]SourceName{
	taxsys.FactWages: SrcWages, taxsys.FactWorkdays: SrcWorkdays, FactCapitalKAP: SrcCapital,
	taxsys.FactDocuments: SrcDocuments, taxsys.FactSubscriptions: SrcSubscriptions,
	taxsys.FactPurchases: SrcPurchases, taxsys.FactInsurances: SrcInsurances,
}

// statusName is the status list's name of kind: the API's name, or the kind itself for a kind the
// API's enum does not list yet.
func statusName(kind taxsys.FactKind) SourceName {
	if n, ok := statusNames[kind]; ok {
		return n
	}
	return SourceName(kind)
}

// gatherFacts asks fs for needs and turns the answers into the German typed facts. A provider's
// failure is logged and shows as failed; a value of a type the German facts cannot hold is failed
// too.
func gatherFacts(ctx context.Context, fs taxsys.FactSources, sc scope.Scope, year int, needs []taxsys.FactRequest,
	logger *slog.Logger) Facts {
	set := fs.Gather(ctx, sc, year, needs, func(r taxsys.FactRequest, err error) {
		if !errors.Is(err, context.Canceled) {
			logger.WarnContext(ctx, "tax: source failed", "source", string(statusName(r.Kind)), "fact", r.Key(), "error", err)
		}
	})
	var f Facts
	for _, g := range set.Facts() {
		st := SourceStatus{Name: statusName(g.Request.Kind), Key: string(g.Request.Kind), State: g.State, Count: g.Count}
		if err := f.put(g); err != nil {
			logger.WarnContext(ctx, "tax: source failed", "source", string(st.Name), "fact", g.Request.Key(), "error", err)
			st.State, st.Count = SourceFailed, 0
		} else if g.Request.Kind == FactCapitalKAP && (g.State == SourceOK || g.State == SourceEmpty) {
			// The ledger's figures count by broker year, as the legacy source's did.
			st.Count, st.State = len(f.Capital), SourceOK
			if st.Count == 0 {
				st.State = SourceEmpty
			}
		}
		f.Status = append(f.Status, st)
	}
	return f
}

// put stores one gathered fact in its typed field. Kinds the German snapshot does not read are
// left out (they keep their status).
func (f *Facts) put(g taxsys.Fact) error {
	if g.Value == nil {
		return nil
	}
	bad := func() error {
		return fmt.Errorf("%w: %s holds %T", taxsys.ErrFactType, g.Request.Key(), g.Value)
	}
	switch g.Request.Kind {
	case taxsys.FactWages:
		v, ok := g.Value.([]WageSummary)
		if !ok {
			return bad()
		}
		f.Wages = v
	case taxsys.FactWorkdays:
		v, ok := g.Value.([]WorkdaySummary)
		if !ok {
			return bad()
		}
		f.Workdays = v
	case FactCapitalKAP:
		switch v := g.Value.(type) {
		case []BrokerYear:
			f.Capital = v
		case investport.CapitalIncome:
			f.Capital = kapBrokerYears(v)
		default:
			return bad()
		}
	case taxsys.FactDocuments:
		v, ok := g.Value.([]TaxDocument)
		if !ok {
			return bad()
		}
		f.Documents = v
	case taxsys.FactSubscriptions:
		v, ok := g.Value.([]SubscriptionTax)
		if !ok {
			return bad()
		}
		f.Subscriptions = v
	}
	return nil
}
