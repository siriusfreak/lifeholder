// Package cases is «Дела» (Vorgänge, ARCHITECTURE.md §9.44): a case groups documents, mails,
// transactions, tasks and notes about one matter (Kfz-Unfall 2026, Steuer 2025, Einbürgerung) with a
// status and a timeline. Cases are made by hand or from suggestions — documents (and bookings, order
// mails) that name the same Aktenzeichen, Schadennummer, Kassenzeichen or Steuernummer. Each item
// keeps the visibility of what it points at: in a household case a private document or an email
// stays visible to its owner only (§9.11).
package cases
