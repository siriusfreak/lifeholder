// Package llmlog is «Какая модель что видела» (research3 backlog item 2, ARCHITECTURE.md §9.62): the
// per-member log of LLM calls and the member's redaction switches.
//
// The redaction itself lives in platform/llm (it wraps every model the Provider hands out, so
// mail, documents, finance, tax, payroll, subscriptions, search and the agent all pass through
// it); this module stores what it reports and what it asks:
//
//   - Service.LogCall implements llm.CallLog: one llm_calls row per request a backend received
//     under a member's scope — task, provider, model, start, duration, tokens, outcome, and per
//     class how many values were masked or sent as they are (and why). Never content.
//   - Service.DisabledClasses implements llm.RedactionPrefs: the classes the member switched
//     masking off for (cached 30 s per member; a read error masks everything).
//
// Privacy: both tables are private to the member (CHECK visibility = 'private'); the spouse never
// sees whose model saw what. The log is append-only for the app role, clearable by its owner and
// pruned after 400 days.
package llmlog
