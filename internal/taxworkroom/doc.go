// Package taxworkroom is the tax module of the häusliches Arbeitszimmer (ARCHITECTURE.md §9.74,
// ARCH §4.3): it owns tax_arbeitszimmer, the person's private setup of a year. The tax core reads
// and writes the setup through port.Store and keeps the comparison of the options and its effect.
package taxworkroom
