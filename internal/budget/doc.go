// Package budget is the budgets module (backlog item 11, ARCHITECTURE.md §9.32):
//
//   - Period: the household's budget period is the calendar month, starts on a fixed day, or on the
//     pay day learnt from the payday person's salary credits (payroll/port.Salary), moved back off
//     weekends and holidays. The learnt day is stored in the household's settings so both members
//     see the same period.
//   - Envelopes: a cap per category (a top-level key covers its children) with optional rollover. A
//     household envelope counts shared accounts only and is co-owned; a private one counts the owner's
//     own private accounts or everything they see. Spending is computed on read from finance's
//     bookings (transfers, pot moves, duplicates, income and money lent excluded; refunds and
//     reimbursements netted into the purchase's category by the stories).
//   - Pots: a target (by a date, or a fixed monthly amount), linked to an own account (progress = its
//     balance) or virtual (progress = the moves recorded). Moves are earmarking, never spending.
//   - Allowance: each member's private «Taschengeld», computed in the owner's scope over their own
//     private accounts. The partner sees only the total «X of Y», and only after the owner opted in
//     (budget_allowance_shares, written by the owner's runs); never a single booking.
//   - Alerts: the owner's daily check (and after bookings change) opens a to-do through the tasks port
//     at 80 % and at 100 % of an envelope or the allowance — notify and the ICS feeds pick it up.
//   - budget/port.Planner gives the forecast the planned spend (what the envelopes still allow, spread
//     weekly) and the pots' monthly contributions.
package budget
