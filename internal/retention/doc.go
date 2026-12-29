// Package retention is the retention and shredding schedule «Хранить до» (ARCHITECTURE.md §9.52):
// which paper originals may be shredded now, which must never be, and until when the rest is kept.
//
// Rules live in code with their legal source (rules.go) and are applied on read, in the caller's scope,
// to every document the caller sees (documents.RetentionDocuments): the document type, the extraction's
// tax relevance and year, the transcription head and the evidence links choose the rule — never-shred
// identity papers and Urkunden; payslips until the Kontenklärung (pension, the caller's own); a lease and
// the Kaution six months after that landlord's deposit is repaid (receivables, §548 BGB); a Handwerker
// invoice two years after its year (§14b UStG); tax evidence until the Festsetzungsfrist ends; other invoices the
// regular limitation period; receipts the warranty. «May shred now» lists only documents that have a
// digital copy and a recorded paper location. Shredding is the person's confirmed act: a record
// (retention_shreds, the document's owner and visibility, who did it) and the paper location cleared; the
// digital copy stays. Either member may mark a shared document.
package retention
