// Package taxunterhalt is the tax module of the Unterhalt register and the donation candidates
// (ARCHITECTURE.md §9.35, ARCH §4.3): it owns tax_unterhalt_recipients, _years, _payments,
// _settings and tax_donations. The tax core reads and writes them through port.Store and keeps the
// §33a calculation, the rules and the items of the return.
package taxunterhalt
