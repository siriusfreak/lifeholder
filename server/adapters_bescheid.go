package server

import (
	"context"
	"strings"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// taxNoticeDocuments is tax.NoticeDocumentSource (§9.37): the caller's OWN extracted documents
// that may be Einkommensteuer notices (a tax_notice, or a Bescheid/Vorauszahlung text naming the
// Einkommensteuer), with their transcription. The tax module parses them deterministically.
type taxNoticeDocuments struct{ docs *documents.Service }

func (a taxNoticeDocuments) OwnNoticeDocuments(ctx context.Context, s scope.Scope) ([]tax.NoticeDocument, error) {
	docs, err := a.docs.DeadlineDocuments(ctx, s, true)
	if err != nil {
		return nil, err
	}
	var out []tax.NoticeDocument
	for _, d := range docs {
		if d.DocType != "tax_notice" && !strings.Contains(strings.ToLower(d.Text), "einkommensteuer") {
			continue
		}
		out = append(out, tax.NoticeDocument{ID: d.ID, Visibility: d.Visibility, Title: d.Title, DocType: d.DocType,
			Date: d.Date, Text: d.Text, FromMail: d.Source == documents.SourceGmail})
	}
	return out, nil
}

var _ tax.NoticeDocumentSource = taxNoticeDocuments{}
