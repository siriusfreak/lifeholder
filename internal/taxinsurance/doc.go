// Package taxinsurance is the tax module of the insurance register (ARCHITECTURE.md §9.73, ARCH
// §4.3): it owns tax_insurances, tax_insurance_years, tax_insurance_bookings and
// tax_insurance_docs. The tax core reads and writes them through port.Store and keeps the
// detection, the Vorsorge parts and their items.
package taxinsurance
