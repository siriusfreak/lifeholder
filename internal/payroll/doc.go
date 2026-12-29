// Package payroll imports DATEV payslips and Lohnsteuerbescheinigungen per person, parses them
// deterministically with an Extractor fallback, and matches payouts to salary credits.
//
// What is German sits behind the payroll pack interface (internal/platform/payrollsys, ADR 0007):
// the DATEV parser, the fallback's schemas, the plausibility checks and the wage summary's line
// mapping (pack_de.go). The rows keep their German columns and carry the generic figures next to
// them (the expand step of ADR 0007 §2).
package payroll
