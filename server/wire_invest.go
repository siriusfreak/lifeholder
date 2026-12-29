package server

import (
	"github.com/siriusfreak/lifeholder/internal/invest"
)

// wireInvest builds the invest module. docs stores uploaded broker PDFs as documents of the
// uploader (source "broker") and reads them back for extraction; pass nil to disable PDF import.
// The returned module's Service() is the German capital-tax ledger for tax (CapitalTax) and its
// valuations on a date (ValuationAt). The Flex Web Service's client is the ibkr plugin's
// (IBKR_FLEX_URL, alias INVEST_IBKR_FLEX_URL); INVEST_IBKR_SYNC_TIME stays invest's.
func wireInvest(d wireDeps, docs invest.DocumentSink) (*invest.Module, error) {
	cfg, err := invest.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	deps := invest.Deps{
		DB:        d.Pools.ForModule(),
		Publisher: d.Publisher,
		Jobs:      d.Jobs,
		Docs:      docs,
		// The first IBKR sync backfills from the household's "load data since" date.
		HistoryStart: d.HistoryStart,
		Planner:      d.Planner, // plan_fund_type (§9.84)
		Clock:        clockFunc(d.Now),
		Loc:          d.Loc,
		Logger:       d.Logger,
	}
	// Typed nil pointers must not become non-nil interfaces: the module checks for nil.
	if d.Sealer != nil {
		deps.Sealer = d.Sealer
	}
	if ex := d.OptionalExtractor(); ex != nil {
		deps.Extractor = ex
	}
	return invest.New(cfg, deps)
}

// bindInvestBrokers hands invest the broker sources the plugins contribute (invest.BrokerSource,
// ADR 0001 §4): invest's Bind calls it with host.All[invest.BrokerSource]. A broker whose plugin is
// disabled (LIFEHOLDER_DISABLE=ibkr, traderepublic or equateplus) refuses new links and imports;
// what it imported stays.
func bindInvestBrokers(d wireDeps, m *invest.Module, sources []invest.BrokerSource) error {
	if err := m.UseBrokerSources(sources...); err != nil {
		return err
	}
	for _, b := range []invest.Broker{invest.BrokerIBKR, invest.BrokerTradeRepublic, invest.BrokerEquatePlus} {
		if !m.Service().BrokerEnabled(b) {
			d.Logger.Info("invest: broker plugin not enabled; its links and imports are off", "broker", string(b))
		}
	}
	return nil
}
