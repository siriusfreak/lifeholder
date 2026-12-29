// Package index defines the Chunker port modules implement so their records become searchable
// chunks under the same visibility as the source row, plus the text utilities chunkers share:
// paragraph splitting with overlap, quote stripping for mail, and the language table of full-text
// search (lang.go: text search configurations, the language guess, language names; ADR 0009 §5).
//
// Stability: experimental
package index
