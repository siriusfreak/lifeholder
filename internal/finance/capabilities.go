package finance

import (
	"slices"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.HistoryKindsProvider  = (*Module)(nil)
	_ module.EventHandlerProvider  = (*Module)(nil)
	_ module.MultipartRoutes       = (*Module)(nil)
	_ module.ToolTaintProvider     = (*Module)(nil)
	_ module.HealthSourcesProvider = (*Module)(nil)
	_ module.DerivedProvider       = (*Module)(nil)
)

// EventHandlers implements module.EventHandlerProvider: EventHandler.
func (m *Module) EventHandlers() []events.Handler { return []events.Handler{m.EventHandler()} }

// MultipartPrefixes implements module.MultipartRoutes: bank statement files (POST
// /api/finance/imports, and UploadPath for the file of an RPC import).
func (*Module) MultipartPrefixes() []string { return []string{"/api/finance/imports"} }

// RPCHistoryKinds implements module.HistoryKindsProvider: the statement file import (CommitImport), as POST /api/finance/imports.
func (*Module) RPCHistoryKinds() map[string]history.Kind { return RPCHistoryKinds() }

// ToolTaint implements module.ToolTaintProvider: the categories are the household's own words; a
// receipt's explanation quotes the bank's booking, the scan or the mail it was read from. Every
// other tool returns statement text (merchant names and purposes), the default.
func (*Module) ToolTaint() agenttools.SourceTable {
	return agenttools.SourceTable{
		ToolListCategories: {},
		ToolExplainReceipt: {Untrusted: []string{agenttools.SourceStatement, agenttools.SourceScan}, Mail: true},
	}
}

// HealthSources implements module.HealthSourcesProvider: the bank (Enable Banking), the member's own
// connection.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "bank", Kinds: []string{"finance.sync_account", "finance.sync_user", "finance.resync_user",
		"finance.periodic_sync", "finance.complete_link"}, StaleAfter: 72 * time.Hour, Integration: true, PerMember: true}}
}

// Derived implements module.DerivedProvider: the payment verdicts and links of receipt and invoice
// documents (DocumentDerived), and those of mail extractions (ReceiptDerived).
func (*Module) Derived() module.Derived {
	return module.Derived{Documents: []module.DocumentFollower{DocumentDerived{}},
		Extractions: []module.ExtractionFollower{ReceiptDerived{}}}
}

// UseDerived sets the modules' followers of transactions (module.Set.Derived: search chunks,
// to-dos, case items, ...), collected after New, after Deps.Derived and before the receipt links
// this module keeps itself; call it once, before the module starts.
func (m *Module) UseDerived(d module.Derived) {
	derived := slices.Clone(m.deps.Derived)
	for _, f := range d.Transactions {
		derived = append(derived, f)
	}
	m.svc.cfg.Derived = append(derived, receiptLinks{})
}
