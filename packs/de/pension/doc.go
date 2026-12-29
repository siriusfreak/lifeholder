// Package pension is «Пенсия» (ARCHITECTURE.md §9.43): the statutory pension per spouse.
//
//   - Statements: the DRV Renteninformation (yearly from 27, §109 Abs. 1 SGB VI), Rentenauskunft (every
//     three years from 55) and Versicherungsverlauf (§149 Abs. 3 SGB VI) are read deterministically from
//     the person's own extracted documents (parse.go): bereits erreichte Rentenanwartschaft, the projected
//     Regelaltersrente, Erwerbsminderungsrente, Entgeltpunkte, the Regelaltersgrenze, the yearly
//     Beitragszahlungen and the Verlauf rows. A person corrects or enters them by hand.
//   - Track: Entgeltpunkte per statement and the gain since the previous one.
//   - Gap check (gaps.go): months the Verlauf leaves uncovered, payslip RV months the Verlauf lacks,
//     a year's employee contributions against the Lohnsteuerbescheinigung (line 23a), and periods in
//     countries that count (EU/EEA/CH, UK, Sozialversicherungsabkommen) not yet reported. Findings open
//     one private Kontenklärung to-do per set (§149 Abs. 4 SGB VI; form V0100).
//   - Products: bAV / Riester / Rürup from the tax insurance register and payroll's Entgeltumwandlung,
//     plus manual ones; the Standmitteilung's figures are the person's.
//   - Projection (projection.go): Entgeltpunkte to date + future points per year × today's Rentenwert,
//     net of KVdR/PV, plus products, against a target: the Rentenlücke. Assumptions are stated.
//   - To-do «Renteninformation fällig» when the yearly statement is overdue.
//
// Everything is strictly private to its owner (CHECK visibility = 'private'): the spouse never sees a
// pension row, task or event.
package pension
