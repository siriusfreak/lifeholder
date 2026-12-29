// Package taxpurchases is the tax module of the purchase register (ARCHITECTURE.md §9.70–9.72,
// ARCH §4.3): it owns tax_purchases, tax_purchase_members, tax_purchase_lines, tax_purchase_prefs
// and tax_assets. The tax core reads and writes them through port.Store and keeps the grouping,
// the classification, the calculation, the rules and the items.
package taxpurchases
