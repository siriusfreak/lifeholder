// Package health is the Krankenkasse module (backlog item 6, ARCHITECTURE.md §9.27):
//
//   - Zusatzbeitrag watch: the insurer's Zusatzbeitrag is derived from each month's payslip KV
//     contribution (payroll/port.KVContributions: employee rate = 7.3 % + half the Zusatzbeitrag on the
//     SV base the RV contribution gives, capped at the KV Beitragsbemessungsgrenze). A rise, or a rate above the year's average
//     Zusatzbeitrag (params.go), opens one private to-do with the € per year and the
//     Sonderkündigungsrecht (§175 Abs. 4 SGB V). Neutral information; no insurer is ever recommended.
//   - Bonus programme: a per-person checklist of activities, proposed from calendar events (dentist,
//     check-up, vaccination, screening); a February to-do to hand the year in; the payout is matched
//     from the person's bookings (own accounts; a joint one by member number or name) by the insurer's name or IBAN (finance/port.Bookings) and
//     published as health.bonus_paid.
//   - Bonusheft: on 1 October a to-do when no dentist visit is recorded for the year.
//
// Everything is strictly private to its owner (CHECK visibility = 'private'): the spouse never sees
// a health row, task or event, and nothing reaches household views.
package health
