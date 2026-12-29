package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/drive"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Adapters from documents.Service to the document ports other modules declare (§9.7). Each call
// runs in the caller's scope, so RLS decides what a module may read or write.

// rejectedUpload reports errors documents returns for a file it will never accept.
func rejectedUpload(err error) bool {
	return errors.Is(err, documents.ErrEmpty) || errors.Is(err, documents.ErrUnsupportedType) ||
		errors.Is(err, documents.ErrTooLarge)
}

// driveDocumentSink is drive.DocumentSink: an imported Drive file becomes a document (source drive).
type driveDocumentSink struct{ docs *documents.Service }

func (a driveDocumentSink) Upload(ctx context.Context, s scope.Scope, f drive.ImportedFile) (uuid.UUID, bool, error) {
	doc, created, err := a.docs.Upload(ctx, s, documents.UploadInput{Filename: f.Filename, Data: f.Data,
		Visibility: f.Visibility, Source: documents.SourceDrive, SourceRef: f.SourceRef})
	if rejectedUpload(err) {
		return uuid.Nil, false, fmt.Errorf("%w: %w", drive.ErrRejectedFile, err)
	}
	return doc.ID, created, err
}

// investDocumentSink is invest.DocumentSink: broker PDFs are documents of the uploader (source
// broker), read back for extraction.
type investDocumentSink struct{ docs *documents.Service }

func (a investDocumentSink) StoreBrokerFile(ctx context.Context, s scope.Scope, f invest.BrokerFile) (uuid.UUID, error) {
	doc, _, err := a.docs.Upload(ctx, s, documents.UploadInput{Filename: f.Filename, Data: f.Data,
		Visibility: f.Visibility, Source: documents.SourceBroker})
	if rejectedUpload(err) {
		return uuid.Nil, fmt.Errorf("%w: %w", invest.ErrBadFile, err)
	}
	return doc.ID, err
}

// maxBrokerFile bounds what is read back into memory for the extractor.
const maxBrokerFile = documents.DefaultMaxUploadBytes

func (a investDocumentSink) OpenBrokerFile(ctx context.Context, s scope.Scope, id uuid.UUID) ([]byte, string, error) {
	c, err := a.docs.Open(ctx, s, id)
	if errors.Is(err, documents.ErrNotFound) {
		return nil, "", fmt.Errorf("%w: %w", invest.ErrNotFound, err)
	}
	if err != nil {
		return nil, "", err
	}
	defer c.Body.Close()
	data, err := io.ReadAll(io.LimitReader(c.Body, maxBrokerFile+1))
	if err != nil {
		return nil, "", fmt.Errorf("documents: read broker file: %w", err)
	}
	if len(data) > maxBrokerFile {
		return nil, "", fmt.Errorf("%w: %w", invest.ErrBadFile, documents.ErrTooLarge)
	}
	return data, c.MIMEType, nil
}

// PDFPageTexts implements invest.PDFTextReader: the text layer of a broker PDF (an EquatePlus
// confirmation of transfer is read without the LLM).
func (a investDocumentSink) PDFPageTexts(ctx context.Context, data []byte) ([]string, error) {
	return a.docs.PDFPageTexts(ctx, data)
}

var _ invest.PDFTextReader = investDocumentSink{}

// payrollDocumentReader is payroll.DocumentReader: doc_type and full_text from the extraction.
type payrollDocumentReader struct{ docs *documents.Service }

func (a payrollDocumentReader) Document(ctx context.Context, s scope.Scope, id uuid.UUID) (payroll.SourceDocument, error) {
	d, err := a.docs.Get(ctx, s, id)
	if errors.Is(err, documents.ErrNotFound) {
		return payroll.SourceDocument{}, fmt.Errorf("%w: %w", payroll.ErrDocumentNotFound, err)
	}
	if err != nil {
		return payroll.SourceDocument{}, err
	}
	out := payroll.SourceDocument{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Title: d.Title}
	if len(d.Extracted) > 0 {
		var x struct {
			DocType  string `json:"doc_type"`
			FullText string `json:"full_text"`
		}
		if err := json.Unmarshal(d.Extracted, &x); err != nil {
			return payroll.SourceDocument{}, fmt.Errorf("documents: extraction of %s: %w", id, err)
		}
		out.DocType, out.Text = x.DocType, x.FullText
	}
	return out, nil
}

// taxDocumentSource is tax.DocumentSource over the documents the extraction tied to a tax year.
type taxDocumentSource struct{ docs *documents.Service }

func (a taxDocumentSource) TaxDocuments(ctx context.Context, s scope.Scope, year int) ([]tax.TaxDocument, error) {
	docs, err := a.docs.TaxDocuments(ctx, s, year)
	if err != nil {
		return nil, err
	}
	out := make([]tax.TaxDocument, 0, len(docs))
	for _, d := range docs {
		out = append(out, tax.TaxDocument{ID: d.ID, UserID: d.OwnerID, DocType: taxDocType(d), Title: d.Title,
			IssuedOn: d.Date, Amount: d.Total, Visibility: d.Visibility})
	}
	return out, nil
}

// taxDocType maps the generic extraction (doc_type + tax_relevance.category) to the document
// kinds the tax rules look for. The extraction schema has no dedicated kinds for these, so the
// title and issuer decide; anything else keeps the extraction's doc_type.
func taxDocType(d documents.TaxDocument) string {
	text := strings.ToLower(d.Title + " " + d.Issuer)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("lohnsteuerbescheinigung"):
		return "lstb"
	case has("nebenkostenabrechnung", "betriebskostenabrechnung", "nebenkosten", "betriebskosten"):
		return "nk_abrechnung"
	case d.TaxCategory == "Sonderausgaben" && has("zuwendungsbestätigung", "spendenbescheinigung", "spende", "zuwendung"):
		return "spende"
	case d.TaxCategory == "Handwerkerleistung_35a" || d.TaxCategory == "haushaltsnahe_DL_35a":
		return "invoice_service"
	}
	return d.DocType
}

var (
	_ drive.DocumentSink     = driveDocumentSink{}
	_ invest.DocumentSink    = investDocumentSink{}
	_ payroll.DocumentReader = payrollDocumentReader{}
	_ tax.DocumentSource     = taxDocumentSource{}
)
