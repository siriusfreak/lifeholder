// Package rent is «Аренда» (ARCHITECTURE.md §9.41): the household's tenancy, its rent history and
// the landlord's letters checked against German tenancy law.
//
//   - Mieterhöhung: a §558 BGB request is checked for the Sperrfrist (one year after the last
//     increase), the 15 months unchanged, the Kappungsgrenze (15 % in three years in Berlin under
//     the Kappungsgrenzen-Verordnung, 20 % elsewhere, §§559–560 increases left out) and the
//     Mietspiegel values the person entered; the Zustimmungsfrist (§558b: end of the second month
//     after the Zugang) becomes a to-do. Indexmiete (§557b) and Staffelmiete (§557a) have their own
//     checks. German answer letters: consent, partial consent, refusal.
//   - Mietpreisbremse: at the start of the tenancy a hint when the net rent exceeds the local
//     comparative rent by more than 10 % (§556d; §556e previous rent; §556f exceptions) with the
//     Rüge (§556g Abs. 2) and its 30 months.
//   - Rent series from the bank: the monthly debits to the landlord's IBAN (finance/port) and the
//     days the amount stepped; the Mietvertrag from the contracts register (read only).
//   - Nebenkosten: statements read from the caller's own documents (tax's parsed statement and the
//     document's text, read only) or entered by hand, by BetrKV category against the
//     Betriebskostenspiegel (Berlin / Deutschland, params.go), the §12 HeizkostenV cut and the
//     §556 Abs. 3 objection letter.
//
// Rent is household by default; either member edits a shared tenancy. To-dos go through the tasks
// port, so notify and the ICS feeds carry them.
package rent
