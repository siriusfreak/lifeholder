// Package taxtrips is the tax module of the trips register (ARCHITECTURE.md §9.38, ARCH §4.3): it
// owns tax_trips, tax_trip_costs, tax_work_claims and tax_applications. The tax core reads and
// writes them through port.Store and keeps the calculation, the rules and the items of the return.
package taxtrips
