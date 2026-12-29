package mail

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.EventHandlerProvider  = (*Module)(nil)
	_ module.ToolTaintProvider     = (*Module)(nil)
	_ module.MailScopeProvider     = (*Module)(nil)
	_ module.HealthSourcesProvider = (*Module)(nil)
)

// EventHandlers implements module.EventHandlerProvider: EventHandler.
func (m *Module) EventHandlers() []events.Handler { return []events.Handler{m.EventHandler()} }

// ToolTaint implements module.ToolTaintProvider: every tool of the module returns the owner's mail.
func (m *Module) ToolTaint() agenttools.SourceTable {
	t := agenttools.SourceTable{}
	for _, tl := range m.Tools() {
		t[tl.Name()] = agenttools.Sources{Mail: true}
	}
	return t
}

// MailScope implements module.MailScopeProvider (§9.11): the module's tools, served only to tokens
// with allow_mail; every River job of its namespace and of its Gmail actions (gmail.label,
// gmail.archive: the prefixes pipelines.MailEventPrefix and MailActionPrefix name); emails and what
// was read from them.
func (m *Module) MailScope() module.MailScope {
	ms := module.MailScope{JobKinds: []string{"mail.", "gmail."}, SubjectKinds: []string{SubjectEmail, SubjectExtraction}}
	for _, t := range m.Tools() {
		ms.Tools = append(ms.Tools, t.Name())
	}
	return ms
}

// HealthSources implements module.HealthSourcesProvider: Gmail, the member's own connection (its
// syncs, backfills, attachments and label actions).
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "gmail", Kinds: []string{"mail.sync_account", "mail.sync_all", "mail.backfill",
		"mail.extend_history", "mail.attachment", "gmail.label"}, StaleAfter: 12 * time.Hour, Integration: true, PerMember: true}}
}

// UseDerived adds the modules' followers of emails (purged when a Google account is disconnected)
// and of mail extractions (shared and unshared with them), collected after New (module.Set.Derived);
// call it once, before the module starts.
func (m *Module) UseDerived(d module.Derived) {
	for _, f := range d.Mail {
		m.google.derived = append(m.google.derived, f)
	}
	for _, f := range d.Extractions {
		m.svc.derived = append(m.svc.derived, f)
	}
}
