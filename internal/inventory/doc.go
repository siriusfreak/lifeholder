// Package inventory is the home inventory and the Hausrat sum check (backlog item 12,
// ARCHITECTURE.md §9.33):
//
//   - Items: things in the flat with room, category, serial number, purchase price and Neuwert
//     (replacement value, no depreciation), warranty dates and photos/receipts (documents linked as
//     attachments). Entered by hand or taken over from the tax purchase register (purchase lines),
//     shipments orders (with their Gewährleistung/Garantie) and receipt documents, read through
//     consumer ports server adapts (§9.7); one item per source in the household.
//   - Visibility: an item has its purchase's visibility (household when nothing in it is private; the
//     import suggests household for a purchase paid from a shared account), a manual one is household
//     by default; household items are co-edited, only the owner shares, unshares or deletes. A
//     member's private items count in the household check only as amounts and only after they opt
//     in (inventory_private_totals).
//   - Hausrat check: the Versicherungssumme against the items' Neuwert (Unterversicherung, §75 VVG),
//     the living area × 650 €/m² (the usual Unterversicherungsverzicht threshold) and the valuables
//     cap (Wertsachen, by default 20 % of the sum). Suggestions for the sum and the area are read from
//     the Hausrat policy's and the rent contract's documents. A finding opens one household to-do of
//     the settings' owner through the tasks port (so notify and the ICS feed see it).
//   - Claim pack: a printable German list (Schadenaufstellung / Stehlgutliste) and a ZIP with that
//     list, a CSV and every linked receipt and photo the caller can open.
package inventory
