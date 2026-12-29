package server

import (
	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

// wireFinance builds the finance module; derived (search chunks) follows account sharing and
// deletion. The bank provider is a plugin's (bindFinanceBanks); the kNN step runs when an embedder
// is configured, the LLM step when an extractor is. The bank redirect URL is PUBLIC_ORIGIN +
// /api/bank/callback (mounted by the module itself), and the bank list's default country is the
// household's (identity's settings).
// The returned module's TaxReader() implements internal/finance/port.TaxReader for tax, and the
// CSRF middleware must accept multipart bodies under /api/finance (statement upload).
// payables (mail/port.Payables, the mail module's reader) feeds receipt ↔ transaction matching;
// tasks (tasks/port.Creator) gets the «pay this invoice» to-dos. Either may be nil. broker
// (invest/port.CashMovementReader) feeds the bank ↔ broker pairing; nil leaves those links alone.
// docs (finance.DocumentPayables over documents) makes receipt and invoice documents a source of
// the matcher; nil leaves them out.
// klarna (mail/port.KlarnaMails, the owner's Klarna mails) and plans (the late-bound proposals as
// finance.JobPlanner) let the receipt matching plan the splits of Klarna lump debits, once the
// klarna plugin's splitter is bound (bindFinanceContributions); either nil leaves that out.
func wireFinance(d wireDeps, derived []finance.Derived, payables mailport.Payables, tasks finance.TaskCreator,
	broker investport.CashMovementReader, docs finance.DocumentPayables, klarna mailport.KlarnaMails,
	plans finance.JobPlanner) (*finance.Module, error) {
	cfg, err := finance.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	deps := finance.Deps{
		DB:           d.Pools.ForModule(),
		Publisher:    d.Publisher,
		Jobs:         d.Jobs,
		Clock:        clockFunc(d.Now),
		Location:     d.Loc,
		Derived:      derived,
		HistoryStart: d.HistoryStart,
		Payables:     payables,
		Tasks:        tasks,
		Broker:       broker,
		Documents:    docs,
		PublicOrigin: d.Cfg.PublicOrigin,
		Logger:       d.Logger,
		Planner:      d.Planner,
		Klarna:       klarna,
		JobPlanner:   plans,
	}
	// Typed nil pointers must not become non-nil interfaces: the module checks for nil.
	if d.Sealer != nil {
		deps.Sealer = d.Sealer
	}
	if d.Embedder != nil {
		deps.Embedder = d.Embedder
	}
	if ex := d.OptionalExtractor(); ex != nil {
		deps.Extractor = ex
	}
	m, err := finance.New(cfg, deps)
	if err != nil {
		return nil, err
	}
	if d.Households != nil {
		m.UseHouseholds(d.Households)
	}
	return m, nil
}

// bindFinanceBanks hands finance the bank providers the plugins contribute (finport.BankLink, ADR
// 0001 §4): finance's Bind calls it with host.All[finport.BankLink]. Enable Banking
// (plugins/enablebanking) contributes one when ENABLEBANKING_APP_ID and ENABLEBANKING_KEY_PATH are
// set; without any, bank linking is off and statements come from file imports only.
func bindFinanceBanks(d wireDeps, m *finance.Module, links []finport.BankLink) error {
	if err := m.UseBankLinks(links...); err != nil {
		return err
	}
	if !m.BankLinking() {
		d.Logger.Info("finance: ENABLEBANKING_APP_ID not set; bank linking is off, statements come from file imports")
	}
	return nil
}

// bindFinanceContributions hands finance what the plugins contribute to its extension points
// besides banks (roadmap X7, ADR 0001 §4): the statement formats (finance.StatementFormat: amex,
// paypal), which the importers try after the pack's profiles, and the lump-debit splitter
// (finance.LumpDebitSplitter: klarna), which splits Klarna's lump debits by the orders in the owner's
// Klarna mails. finance's Bind calls it with host.All of each. Without the formats those downloads
// are not recognised; without the splitter lump debits stay whole and finance_review lists none.
func bindFinanceContributions(m *finance.Module, formats []finance.StatementFormat, splitters []finance.LumpDebitSplitter) error {
	if err := m.UseStatementFormats(formats...); err != nil {
		return err
	}
	return m.UseLumpDebitSplitters(splitters...)
}
