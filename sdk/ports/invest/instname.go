package invest

import (
	"regexp"
	"strings"
	"unicode"
)

// instrumentName returns s when it can name a security, else "" (callers then show the ISIN).
func instrumentName(s string) string {
	s = strings.TrimSpace(s)
	if !strings.ContainsFunc(s, unicode.IsLetter) || notANameRe.MatchString(s) {
		return ""
	}
	return s
}

// notANamePattern matches what a source sometimes puts where the security's name belongs: a
// month and year ("Dez. 2026", "December 2026", "12/2026"), a bare date or a number. Such a
// fragment comes from a statement line read in the wrong column (a bond's maturity, the period
// of a Vorabpauschale) and must not become the name every later import keeps.
//
// The pattern is written so it means the same in Go (RE2) and in PostgreSQL (ARE, with ~*):
// upsertInstrument passes it to SQL so a stored fragment is replaced by the next real name.
const (
	notANamePattern = `^[[:space:][:digit:].]*` +
		`(jan|feb|m(ä|ae|a)r|apr|ma[iy]|jun|jul|aug|sep|o[ck]t|nov|de[zc])[[:alpha:]]*\.?` +
		`[[:space:]/-]*[[:digit:]]{2,4}[[:space:]]*$`
)

var (
	notANameRe = regexp.MustCompile(`(?i)` + notANamePattern)
)
