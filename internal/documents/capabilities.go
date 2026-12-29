package documents

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.APIRouter         = (*Module)(nil)
	_ module.MultipartRoutes   = (*Module)(nil)
	_ module.ToolTaintProvider = (*Module)(nil)
)

// APIRoutes implements module.APIRouter: the bulk edit of documents (§9.57), a hand-written route
// beside the generated /api/documents ones, behind the session chain.
func (m *Module) APIRoutes(mux *http.ServeMux, chain httpx.Chain) {
	mux.Handle("POST /api/documents/bulk", chain.Then(BulkHandler(m.svc, m.logger)))
}

// MultipartPrefixes implements module.MultipartRoutes: document uploads (POST /api/documents and
// below).
func (*Module) MultipartPrefixes() []string { return []string{"/api/documents"} }

// ToolTaint implements module.ToolTaintProvider for the hand-written tools: a document's text is a
// scan's. documents_list, a generated tool, declares its own in its proto options (ADR 0001 §9).
func (*Module) ToolTaint() agenttools.SourceTable {
	scan := []string{agenttools.SourceScan}
	return agenttools.SourceTable{ToolGetFile: {Untrusted: scan}, "find_duplex_scans": {Untrusted: scan}}
}

// UseDerived adds the modules' followers of documents (module.Set.Derived: search chunks, payslips,
// verdicts, ...), collected after New; call it once, before the module starts.
func (m *Module) UseDerived(d module.Derived) {
	for _, f := range d.Documents {
		m.svc.derived = append(m.svc.derived, f)
	}
}
