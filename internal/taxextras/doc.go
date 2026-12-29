// Package taxextras is the tax module of the smaller registers (ARCH §4.3): the Nebenkosten
// statements (ARCHITECTURE.md §9.34, tax_nebenkosten) and the Pflege-Pauschbetrag care entries of
// the medical view (§9.36, tax_medical_care). The tax core reads and writes them through
// port.Store and keeps the parsing, the calculation, the rules and the items.
package taxextras
