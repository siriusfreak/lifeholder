package einvoice

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// knownNames are the embedded file names the standards prescribe: Factur-X / ZUGFeRD 2.1+
// (factur-x.xml), ZUGFeRD 2.0 (zugferd-invoice.xml), XRechnung in a hybrid PDF (xrechnung.xml).
var knownNames = []string{"factur-x.xml", "zugferd-invoice.xml", "xrechnung.xml"}

// mayHaveAttachments is a cheap pre-check so a scan without embedded files is never parsed:
// embedded file streams carry /Type /EmbeddedFile, and with object streams the name tree may be
// compressed, so those PDFs are opened as well.
func mayHaveAttachments(data []byte) bool {
	return bytes.Contains(data, []byte("/EmbeddedFile")) || bytes.Contains(data, []byte("/ObjStm"))
}

// ParsePDF reads the e-invoice embedded in a PDF (ZUGFeRD 2.x / Factur-X / XRechnung hybrid). It
// returns ErrNotEInvoice for a PDF without invoice XML (a scan, an ordinary PDF), and an *Error
// for an unreadable PDF that announces one or for an embedded invoice that cannot be used.
func ParsePDF(ctx context.Context, data []byte) (inv *Invoice, err error) {
	return ParsePDFWith(ctx, data, EmbeddedXML)
}

// ParsePDFWith is ParsePDF reading the PDF's embedded invoice XML with embedded (EmbeddedXML, or
// the same run in a worker process); only the PDF part runs there, the XML is parsed here.
func ParsePDFWith(ctx context.Context, data []byte, embedded func(context.Context, []byte) (string, []byte, error)) (inv *Invoice, err error) {
	if !mayHaveAttachments(data) {
		return nil, ErrNotEInvoice
	}
	name, xmlData, err := embedded(ctx, data)
	if err != nil {
		return nil, err
	}
	inv, err = ParseXML(xmlData)
	if err != nil {
		return nil, err
	}
	inv.Container, inv.Attachment = ContainerPDF, name
	return inv, nil
}

// EmbeddedXML picks the invoice XML among the PDF's embedded files: a standard name first, else
// any .xml whose root is CII or UBL. Errors are ErrNotEInvoice or an *Error.
func EmbeddedXML(ctx context.Context, data []byte) (name string, xmlData []byte, err error) {
	defer func() {
		// pdfcpu works on hostile input; a panic deep inside it must not take the worker down.
		if r := recover(); r != nil {
			name, xmlData, err = "", nil, reject("pdf_unreadable", fmt.Errorf("panic: %v", r))
		}
	}()
	// Relaxed validation (the stateless default) reads the PDFs real-world software writes.
	atts, err := api.ExtractAttachmentsRaw(ctx, bytes.NewReader(data), "", nil, model.NewStatelessConfiguration())
	if err != nil || len(atts) == 0 {
		// An unreadable PDF, or one without attachments ("no attachments available").
		if err != nil && announcesInvoice(data) {
			return "", nil, reject("pdf_unreadable", err)
		}
		return "", nil, ErrNotEInvoice
	}
	rank := func(a model.Attachment) int {
		n := strings.ToLower(a.FileName)
		if i := slices.Index(knownNames, n); i >= 0 {
			return i
		}
		if strings.HasSuffix(n, ".xml") {
			return len(knownNames)
		}
		return -1
	}
	slices.SortStableFunc(atts, func(a, b model.Attachment) int { return rank(a) - rank(b) })
	var firstErr error
	for _, a := range atts {
		r := rank(a)
		if r < 0 || a.Reader == nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(a.Reader, MaxXMLBytes+1))
		if err != nil {
			if r < len(knownNames) && firstErr == nil {
				firstErr = reject("pdf_attachment_unreadable", err)
			}
			continue
		}
		if len(b) > MaxXMLBytes {
			if r < len(knownNames) && firstErr == nil {
				firstErr = reject("too_large", nil)
			}
			continue
		}
		k, err := sniff(b)
		if err != nil {
			// A standard name that is not even XML is a broken e-invoice; another .xml is just not one.
			if r < len(knownNames) && firstErr == nil {
				if Reason(err) == "" {
					err = reject("xml_malformed", nil)
				}
				firstErr = err
			}
			continue
		}
		if k == kindNone {
			continue
		}
		return a.FileName, b, nil
	}
	if firstErr != nil {
		return "", nil, firstErr
	}
	return "", nil, ErrNotEInvoice
}

// announcesInvoice reports whether the raw PDF names a standard e-invoice attachment or the
// Factur-X XMP schema, so a failure to read it is worth a logged reason.
func announcesInvoice(data []byte) bool {
	lower := bytes.ToLower(data)
	for _, s := range []string{"factur-x.xml", "zugferd-invoice.xml", "xrechnung.xml", "urn:factur-x:pdfa:crossindustrydocument", "urn:zugferd:pdfa:crossindustrydocument"} {
		if bytes.Contains(lower, []byte(s)) {
			return true
		}
	}
	return false
}
