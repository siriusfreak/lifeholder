package server

import (
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/emergency"
)

func TestEmergencyDocCandidateTitle(t *testing.T) {
	str := func(s string) *string { return &s }
	field := func(c emergency.Candidate, key string) string {
		for _, f := range c.Fields {
			if f.Key == key {
				return f.Value
			}
		}
		return ""
	}
	scan := "20250101123456_001.pdf"
	cases := []struct {
		name          string
		doc           documents.Document
		title, issuer string
	}{
		{"model title over the scanner's file name",
			documents.Document{Filename: scan, Title: "20250101123456_001", ExtractedTitle: str("Versicherungsschein")},
			"Versicherungsschein", ""},
		{"the sender is the title, not a field as well",
			documents.Document{Filename: scan, Title: "20250101123456_001", Issuer: str("Beispiel Versicherung AG")},
			"Beispiel Versicherung AG", ""},
		{"an own title keeps the sender as a field",
			documents.Document{Filename: scan, Title: "Hausrat", Issuer: str("Beispiel Versicherung AG")},
			"Hausrat", "Beispiel Versicherung AG"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.doc.ID = uuid.New()
			c := emergencyDocCandidate(tc.doc, "insurance")
			if c.Title != tc.title || field(c, "provider") != tc.issuer || field(c, "doc_type") != "insurance" {
				t.Fatalf("got title %q provider %q fields %+v", c.Title, field(c, "provider"), c.Fields)
			}
		})
	}
}
