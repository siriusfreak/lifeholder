// Package llm holds what every LLM caller shares, independent of the provider behind it:
//
//   - Registry holds the providers a binary knows (BackendSpec: anthropic, openai_compat, any
//     provider plugin, RegisterBackend), picks the primary (LLM_PRIMARY_PROVIDER, else the
//     first configured) and the secondary (the next configured), and reads their prices
//     (LoadPricing). With none configured the app runs without LLM features: every model
//     answers ErrNotConfigured.
//
//   - Provider hands out ADK model.LLM instances for a model id under a per-call Policy. The
//     secondary backend is only wired in when the policy allows it, because §9.3 forbids sending
//     private mail, document and tax content to a second processor unless the user enabled that.
//     A policy may also prefer it (the secondary first, the primary as stand-in); RouteFor is the
//     one place that decides. Each backend runs the model id it is asked for when it serves it,
//     else its default (the modules' defaults are Claude ids).
//
//   - Fallback retries a request on the stand-in model when the primary cannot answer.
//
//   - Metered checks a Budget before each call and records token usage and estimated cost
//     through a Recorder (Accountant → Meter → Prometheus).
//
//   - Extractor turns text and/or PDF/image bytes into one JSON object validated against a JSON
//     schema, and reports provider, model and usage so derived values can record provenance.
//
//   - Every model Provider hands out sits behind the redaction layer (redact.go, redact_model.go,
//     §9.62): IBANs, Steuer-IDs, SV-Nr, document numbers, card numbers and phone numbers are
//     replaced by reversible placeholders before the request leaves, per task and per member
//     switch, and each request a backend received is reported to a CallLog (no content).
//
// The adapters and their specs are plugins (plugins/anthropic, plugins/openaicompat), which
// register their BackendSpec with RegisterBackend; they tag every response with the provider name and a detailed Usage (see ProviderOf, UsageOf) so the wrappers
// here need no knowledge of a specific API. Nothing in this package logs prompt or response bodies.
//
// Stability: experimental
package llm
