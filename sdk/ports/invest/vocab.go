package invest

// The open value sets of invest (ADR 0002 §3): an account's broker, and where an import, an
// event and a price came from. invest registers its own values (the "other" broker of an account
// added by hand, the broker PDFs it extracts, manual entries); each broker plugin registers its
// broker and its sources (plugins/ibkr, plugins/traderepublic, plugins/equateplus, roadmap X5), so a
// disabled broker's stored keys read as vocabulary orphans. The database checks only the shape.
// instruments.fund_category stays closed: InvStG fund categories of the German ledger.
const (
	SetBroker       = "broker_accounts.broker"
	SetImportSource = "broker_imports.source"
	SetEventSource  = "broker_events.source"
	SetPriceSource  = "instrument_prices.source"
)
