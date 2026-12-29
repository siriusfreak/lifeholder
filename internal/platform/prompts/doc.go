// Package prompts is the prompt fragment registry of ADR 0004 §1 and ADR 0009 §1, §3: the core's
// base prompts are country-neutral, and a country pack fills their slots with fragments per task
// and locale (packs/<id>/data/prompts/<task>.yaml) and explains its legal terms in a glossary
// (packs/<id>/data/glossary.yaml).
//
//   - A module declares each LLM task's base prompt (Base, registered with Register): its text per
//     locale with {{slot}} and {{var}} placeholders, and the neutral text of every slot a pack may
//     fill. Render fills the slots from the household's pack, the vars from the caller (the
//     household sentence, a date), and names the result's version: the base's hash, and the pack
//     fragments' hash when the pack has any for the task ("3f2a9c1b+de.77ab01c2").
//     Rendered.Context carries the version to the LLM call log (llm.WithPromptVersion).
//   - Schema enums that depend on the country or the household's languages (an extraction's
//     language, a document's tax category) are rendered too: Household.Languages are the content
//     languages, Household.Enum a pack's values for a task's field with the core's neutral list.
//   - The fragments and the glossary are pack catalogues (kinds "prompts" and "glossary", declared
//     here and validated when the pack is enabled, ADR 0004 §3). A legal term stays in the pack's
//     legal language in every UI locale (pack.Manifest.LegalTerms); the glossary explains it in
//     the reader's, for prompts and for the web's Term tooltip.
//   - Which household a call is for: the composition root installs a Resolver (Use, NewResolver
//     over the pack resolver and the identity settings); For answers the household of a scope.
//     Without a resolver every household reads Default: no country, no pack, the content languages
//     every household had before it could set its own. Locality hands the same answer to the
//     redaction layer (llm.Provider.UseLocality), which then masks with the household's pack's and
//     languages' recognisers.
//
// Prompt texts are instructions to a model, not interface texts: they are keyed by locale codes
// here, outside the interface catalogues and their translation overlays (ADR 0009 §2).
package prompts
