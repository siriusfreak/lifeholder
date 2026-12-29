package einvoice

import (
	"bytes"
	"encoding/xml"
	"strings"
	"time"
)

// Root namespaces of the supported syntaxes.
const (
	nsCII           = "urn:un:unece:uncefact:data:standard:CrossIndustryInvoice:100"
	nsUBLInvoice    = "urn:oasis:names:specification:ubl:schema:xsd:Invoice-2"
	nsUBLCreditNote = "urn:oasis:names:specification:ubl:schema:xsd:CreditNote-2"
	nsZUGFeRD1      = "urn:ferd:CrossIndustryDocument:invoice:1p0"
)

// kind is what the root element says the XML is.
type kind int

const (
	kindNone kind = iota
	kindCII
	kindUBLInvoice
	kindUBLCreditNote
	kindZUGFeRD1
)

// sniff reads up to the root element. A file that is not well-formed before its root but names an
// e-invoice namespace is reported as malformed; anything else is not an e-invoice.
func sniff(data []byte) (kind, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	for {
		tok, err := d.Token()
		if err != nil {
			if mentionsEInvoice(data) {
				return kindNone, reject("xml_malformed", err)
			}
			return kindNone, ErrNotEInvoice
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case se.Name.Local == "CrossIndustryInvoice" && se.Name.Space == nsCII:
			return kindCII, nil
		case se.Name.Local == "Invoice" && se.Name.Space == nsUBLInvoice:
			return kindUBLInvoice, nil
		case se.Name.Local == "CreditNote" && se.Name.Space == nsUBLCreditNote:
			return kindUBLCreditNote, nil
		case se.Name.Local == "CrossIndustryDocument" && se.Name.Space == nsZUGFeRD1:
			return kindZUGFeRD1, nil
		}
		return kindNone, ErrNotEInvoice
	}
}

func mentionsEInvoice(data []byte) bool {
	head := data[:min(len(data), 4096)]
	return bytes.Contains(head, []byte(nsCII)) || bytes.Contains(head, []byte(nsUBLInvoice)) ||
		bytes.Contains(head, []byte(nsUBLCreditNote))
}

// ParseXML reads one CII or UBL e-invoice. It returns ErrNotEInvoice for any other XML (a bank
// statement, a ZUGFeRD 1.0 file is reported as unsupported) and an *Error for an e-invoice that is
// malformed, incomplete or whose totals do not add up.
func ParseXML(data []byte) (*Invoice, error) {
	k, err := sniff(data)
	if err != nil {
		return nil, err
	}
	// Checked after sniffing, so a big XML that is not an e-invoice (a camt.053 statement) stays
	// ErrNotEInvoice and is not logged as a rejected e-invoice.
	if k != kindNone && len(data) > MaxXMLBytes {
		return nil, reject("too_large", nil)
	}
	var inv *Invoice
	switch k {
	case kindCII:
		inv, err = parseCII(data)
	case kindUBLInvoice, kindUBLCreditNote:
		inv, err = parseUBL(data, k == kindUBLCreditNote)
	case kindZUGFeRD1:
		return nil, reject("unsupported:zugferd1", nil)
	default:
		return nil, ErrNotEInvoice
	}
	if err != nil {
		return nil, err
	}
	inv.Container = ContainerXML
	if err := inv.finish(); err != nil {
		return nil, err
	}
	return inv, nil
}

// decode unmarshals the whole document strictly; any syntax error is "xml_malformed".
func decode(data []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	if err := d.Decode(v); err != nil {
		return reject("xml_malformed", err)
	}
	return nil
}

// date parses a mandatory date: CII format 102 (YYYYMMDD) or ISO (YYYY-MM-DD).
func date(field, s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, reject("missing_field:"+field, nil)
	}
	for _, layout := range []string{"20060102", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, reject("invalid_date:"+field, nil)
}

// optDate parses an optional date.
func optDate(field, s string) (*time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	t, err := date(field, s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}
