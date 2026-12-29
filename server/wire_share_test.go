package server

import (
	"testing"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A document from a mail attachment is flagged as mail-derived (§9.11), so share asks for the owner's
// confirmation and refuses it to the spouse.
func TestShareDocInfoMailFlag(t *testing.T) {
	typ := "payslip"
	for src, mail := range map[documents.Source]bool{documents.SourceGmail: true, documents.SourceUpload: false,
		documents.SourceDrive: false} {
		d := shareDocInfo(documents.Document{Source: src, Visibility: scope.Household, DocType: &typ})
		if d.FromMail != mail || !d.Shared || d.DocType != "payslip" {
			t.Errorf("%s: %+v", src, d)
		}
	}
}
