// Package payrollsys is the seam between the payroll module and a country's payslips (ADR 0007).
//
// The module (internal/payroll) keeps what every country shares: payslips and wage certificates
// derived from documents, the resolver (copies, corrections, year-to-date chains, certificates
// covering months), re-parsing when a parser's version moves, notices and salary matching. A Pack
// brings what is one country's: the layout parsers of its payroll engines, the schemas of the LLM
// fallback, the plausibility checks, the mapping of a year's sources onto its wage summary and the
// specs of its figures.
//
// A Payslip carries the generic amounts every country has (gross, taxable gross, withheld tax,
// social contributions, payout, one-off and equity pay) and the rest as namespaced Figures
// ("de:lohnsteuer", "nl:zvw") and Attrs ("de:tax_class"). The tables store both: the generic
// columns, figures and attrs next to the German columns they came from (the expand step, ADR 0007
// §2, ADR 0011 §1). Until the contract step the German columns stay the source the module reads;
// the figures are written with them and checked against them.
//
// Phase of R2 wave 1 (T3): the German pack lives in package payroll (pack_de.go), as the German tax
// system lives in package tax; it moves into packs/de when the packs get their own modules (K4,
// ADR 0004 §3). The interface grows with the work packages that need each part (T5: the readers
// move to the generic fields; NL-1b: the Dutch pack).
package payrollsys
