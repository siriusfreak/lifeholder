package einvoice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// want is what a fixture must parse to, amounts as exact strings.
type want struct {
	format                                  Format
	profile, label                          string
	number, typeCode, issue, due, from, to  string
	currency, seller, vatID, iban, ref      string
	lineTotal, taxBasis, tax, grand, due2   string
	vat                                     []string // "rate:basis:amount"
	lines                                   []string // "text|qty|unit|amount|labour"
	creditNote, directDebit                 bool
	mandate, debtorIBAN, prepaid, allowance string
}

func TestParseFixtures(t *testing.T) {
	tests := []struct {
		file string
		want want
	}{
		{"zugferd_basic.xml", want{
			format: FormatCII, profile: "BASIC", label: "CII BASIC",
			number: "SAN-2026-0815", typeCode: "380", issue: "2026-11-14", due: "2026-12-05", from: "2026-11-10", to: "2026-11-11",
			currency: "EUR", seller: "Sanitär Beispiel GmbH", vatID: "DE123456789", iban: "DE02120300000000202051", ref: "SAN-2026-0815",
			lineTotal: "271", taxBasis: "271", tax: "51.49", grand: "322.49", due2: "322.49",
			vat: []string{"19:271:51.49"},
			lines: []string{"Arbeitszeit Geselle|3.5|HUR|203|true", "Anfahrtspauschale|1|C62|35|true",
				`Eckventil 1/2"|2|C62|24.9|false`, "Montagematerial pauschal|1|C62|8.1|false"},
			prepaid: "0", allowance: "0",
		}},
		{"zugferd_en16931.xml", want{
			format: FormatCII, profile: "EN16931", label: "CII EN16931",
			number: "STR-4711-2026-11", typeCode: "380", issue: "2026-11-02", due: "2026-11-16", from: "2026-10-01", to: "2026-10-31",
			currency: "EUR", seller: "Stadtwerke Beispielstadt GmbH", vatID: "DE987654321", ref: "Vertragskonto 700123",
			lineTotal: "115.71", taxBasis: "110.71", tax: "21.03", grand: "131.74", due2: "11.74",
			vat: []string{"19:110.71:21.03"},
			lines: []string{"Arbeitspreis Strom – Verbrauch 01.10.2026 bis 31.10.2026|312.5|KWH|102.81|false",
				"Grundpreis|1|MON|12.9|false"},
			directDebit: true, mandate: "MANDAT-700123", debtorIBAN: "DE75512108001245126199", prepaid: "120", allowance: "5",
		}},
		{"xrechnung_ubl.xml", want{
			format: FormatUBL, profile: "XRechnung 3.0", label: "XRechnung 3.0 (UBL)",
			number: "RE-2026-1142", typeCode: "380", issue: "2026-11-20", due: "2026-12-10", from: "2026-11-16", to: "2026-11-17",
			currency: "EUR", seller: "Grünpflege Beispiel", vatID: "DE111222333", iban: "DE89370400440532013000", ref: "RE-2026-1142",
			lineTotal: "212.5", taxBasis: "212.5", tax: "38.04", grand: "250.54", due2: "250.54",
			vat: []string{"19:193:36.67", "7:19.5:1.37"},
			lines: []string{"Gartenpflege – Hecke schneiden, Laub entfernen|4|HUR|168|true",
				"Grünschnitt Entsorgung|1|C62|25|false", "Staude Lavendel|3|C62|19.5|false"},
		}},
		{"xrechnung_cii.xml", want{
			format: FormatCII, profile: "XRechnung 3.0", label: "XRechnung 3.0 (CII)",
			number: "MF-26110042", typeCode: "380", issue: "2026-12-01", due: "2026-12-15", from: "2026-11-01", to: "2026-11-30",
			currency: "EUR", seller: "Mobilfunk Beispiel AG", vatID: "DE555666777", iban: "DE44500105175407324931", ref: "MF-26110042",
			lineTotal: "29.4", taxBasis: "29.4", tax: "5.59", grand: "34.99", due2: "34.99",
			vat:   []string{"19:29.4:5.59"},
			lines: []string{"Tarif Allnet M – Monatlicher Grundpreis|1|C62|25.2|false", "EU-Roaming Datenpaket|1|C62|4.2|false"},
		}},
		{"ubl_creditnote.xml", want{
			format: FormatUBL, profile: "EN16931", label: "UBL EN16931",
			number: "GS-77", typeCode: "381", issue: "2026-11-18",
			currency: "EUR", seller: "Versand Beispiel GmbH",
			lineTotal: "10", taxBasis: "10", tax: "1.9", grand: "11.9", due2: "11.9",
			vat:        []string{"19:10:1.9"},
			lines:      []string{"Erstattung Versandkosten|1|C62|10|false"},
			creditNote: true,
		}},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			inv, err := ParseXML(fixture(t, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			checkInvoice(t, inv, tc.want)
			if inv.Container != ContainerXML {
				t.Errorf("container = %s", inv.Container)
			}
		})
	}
}

func dateStr(p interface{ Format(string) string }) string { return p.Format("2006-01-02") }

func checkInvoice(t *testing.T, inv *Invoice, w want) {
	t.Helper()
	opt := func(p interface{ Format(string) string }, ok bool) string {
		if !ok {
			return ""
		}
		return dateStr(p)
	}
	got := want{
		format: inv.Format, profile: inv.Profile, label: inv.Label(),
		number: inv.Number, typeCode: inv.TypeCode, issue: dateStr(inv.IssueDate),
		currency: inv.Currency, seller: inv.Seller.Name, vatID: inv.Seller.VATID, iban: inv.Payment.IBAN, ref: inv.Payment.Reference,
		taxBasis: inv.Totals.TaxBasis.String(), grand: inv.Totals.GrandTotal.String(), due2: inv.Totals.DuePayable.String(),
		creditNote: inv.CreditNote, directDebit: inv.Payment.DirectDebit(), mandate: inv.Payment.MandateRef, debtorIBAN: inv.Payment.DebtorIBAN,
	}
	if inv.DueDate != nil {
		got.due = opt(*inv.DueDate, true)
	}
	if inv.PeriodStart != nil {
		got.from = opt(*inv.PeriodStart, true)
	}
	if inv.PeriodEnd != nil {
		got.to = opt(*inv.PeriodEnd, true)
	}
	if inv.Totals.LineTotal.Valid {
		got.lineTotal = inv.Totals.LineTotal.Decimal.String()
	}
	if inv.Totals.TaxTotal.Valid {
		got.tax = inv.Totals.TaxTotal.Decimal.String()
	}
	if inv.Totals.Prepaid.Valid {
		got.prepaid = inv.Totals.Prepaid.Decimal.String()
	}
	if inv.Totals.Allowances.Valid {
		got.allowance = inv.Totals.Allowances.Decimal.String()
	}
	for _, v := range inv.VAT {
		got.vat = append(got.vat, fmt.Sprintf("%s:%s:%s", v.Rate, v.Basis, v.Amount))
	}
	for _, l := range inv.Lines {
		got.lines = append(got.lines, fmt.Sprintf("%s|%s|%s|%s|%v", l.Text(), l.Quantity.Decimal, l.Unit, l.NetAmount, l.Labour))
	}
	if fmt.Sprint(got) != fmt.Sprint(w) {
		t.Errorf("parsed\n got %+v\nwant %+v", got, w)
	}
}

// mutate returns the fixture with one substring replaced (it must occur).
func mutate(t *testing.T, name, old, repl string) []byte {
	t.Helper()
	b := fixture(t, name)
	if !bytes.Contains(b, []byte(old)) {
		t.Fatalf("%s: %q not found", name, old)
	}
	return bytes.Replace(b, []byte(old), []byte(repl), 1)
}

func TestParseRejects(t *testing.T) {
	basic := fixture(t, "zugferd_basic.xml")
	tests := []struct {
		name   string
		data   []byte
		reason string // "" = ErrNotEInvoice
	}{
		{"truncated", basic[:len(basic)/2], "xml_malformed"},
		{"broken tag", mutate(t, "zugferd_basic.xml", "</ram:Name>", "</ram:Nam>"), "xml_malformed"},
		{"grand total off by a cent", mutate(t, "zugferd_basic.xml", "<ram:GrandTotalAmount>322.49", "<ram:GrandTotalAmount>322.50"), "totals_mismatch:BR-CO-15"},
		{"line sum off", mutate(t, "zugferd_basic.xml", "<ram:LineTotalAmount>24.90", "<ram:LineTotalAmount>24.00"), "totals_mismatch:BR-CO-10"},
		{"vat breakdown off", mutate(t, "xrechnung_ubl.xml", "<cbc:TaxAmount currencyID=\"EUR\">1.37", "<cbc:TaxAmount currencyID=\"EUR\">1.36"), "totals_mismatch:BR-CO-14"},
		{"payable off", mutate(t, "zugferd_en16931.xml", "<ram:DuePayableAmount>11.74", "<ram:DuePayableAmount>131.74"), "totals_mismatch:BR-CO-16"},
		{"no invoice number", mutate(t, "xrechnung_ubl.xml", "<cbc:ID>RE-2026-1142</cbc:ID>", ""), "missing_field:invoice_number"},
		{"no seller", mutate(t, "xrechnung_cii.xml", "<ram:Name>Mobilfunk Beispiel AG</ram:Name>", ""), "missing_field:seller_name"},
		{"bad amount", mutate(t, "xrechnung_cii.xml", "<ram:GrandTotalAmount>34.99", "<ram:GrandTotalAmount>34,99"), "invalid_amount:grand_total"},
		{"bad date", mutate(t, "xrechnung_cii.xml", ">20261215<", ">2026-13-45<"), "invalid_date:due_date"},
		{"month-only date", mutate(t, "xrechnung_cii.xml", `format="102">20261215`, `format="610">202612`), "invalid_date:due_date"},
		{"zugferd 1.0", fixture(t, "zugferd1.xml"), "unsupported:zugferd1"},
		{"camt.053", fixture(t, "camt053.xml"), ""},
		{"big camt.053", append(fixture(t, "camt053.xml"), bytes.Repeat([]byte(" "), MaxXMLBytes)...), ""},
		{"big e-invoice", append(basic, bytes.Repeat([]byte(" "), MaxXMLBytes)...), "too_large"},
		{"not xml", []byte("Rechnung Nr. 42"), ""},
		{"html", []byte("<html><body>Invoice</body></html>"), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseXML(tc.data)
			if err == nil {
				t.Fatal("parsed")
			}
			if got := Reason(err); got != tc.reason {
				t.Errorf("reason = %q (%v), want %q", got, err, tc.reason)
			}
			if tc.reason != "" && strings.Contains(err.Error(), "Mustermann") {
				t.Errorf("error leaks content: %v", err)
			}
		})
	}
}

func TestEntitiesAreNotExpanded(t *testing.T) {
	doc := []byte(`<?xml version="1.0"?><!DOCTYPE x [<!ENTITY e SYSTEM "file:///etc/passwd">]>` +
		`<rsm:CrossIndustryInvoice xmlns:rsm="` + nsCII + `"><rsm:ExchangedDocument><ID>&e;</ID></rsm:ExchangedDocument></rsm:CrossIndustryInvoice>`)
	if _, err := ParseXML(doc); Reason(err) != "xml_malformed" {
		t.Fatalf("err = %v", err)
	}
}

func TestLabour(t *testing.T) {
	tests := map[string]bool{
		"Arbeitslohn Monteur":         true,
		"Lohn":                        true,
		"Montage Waschtisch":          true,
		"Fahrtkosten":                 true,
		"Montagematerial":             false,
		"Arbeitspreis Strom":          false,
		"Ersatzteil Pumpe (Montage)":  false,
		"Kupferrohr 15 mm":            false,
		"Labour":                      true,
		"Entsorgung Altgerät, Arbeit": false,
		"Arbeit HT":                   false,
		"Arbeit NT":                   false,
		"Montageschaum":               false,
		"Montagekleber":               false,
		"Endmontage Küche":            true,
		"Montagekosten":               true,
		"Malerarbeiten Flur":          true,
	}
	for text, want := range tests {
		if got := isLabour(Line{Name: text, Unit: "C62"}); got != want {
			t.Errorf("isLabour(%q) = %v, want %v", text, got, want)
		}
	}
	if !isLabour(Line{Name: "Fliesen verlegen", Unit: "HUR"}) {
		t.Error("hours are labour")
	}
	for _, unit := range []string{"KWH", "kwh", "MTQ", "LTR"} {
		if isLabour(Line{Name: "Arbeitsleistung", Unit: unit}) {
			t.Errorf("a supply line in %s counted as labour", unit)
		}
	}
}

// minimalPDF builds a one-page PDF; with name set it embeds xml under that name the PDF/A-3 way
// (EmbeddedFiles name tree, /AF, /AFRelationship).
func minimalPDF(name string, xml []byte) []byte {
	var objs []string
	catalog := "<< /Type /Catalog /Pages 2 0 R >>"
	if name != "" {
		catalog = fmt.Sprintf("<< /Type /Catalog /Pages 2 0 R /Names << /EmbeddedFiles << /Names [(%s) 5 0 R] >> >> /AF [5 0 R] >>", name)
	}
	objs = append(objs, catalog,
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << >> >>",
		"<< /Length 5 >>\nstream\nBT ET\nendstream")
	if name != "" {
		objs = append(objs,
			fmt.Sprintf("<< /Type /Filespec /F (%s) /UF (%s) /AFRelationship /Alternative /Desc (Factur-X) /EF << /F 6 0 R /UF 6 0 R >> >>", name, name),
			fmt.Sprintf("<< /Type /EmbeddedFile /Subtype /text#2Fxml /Length %d >>\nstream\n%s\nendstream", len(xml), xml))
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestParsePDF(t *testing.T) {
	ctx := context.Background()
	basic := fixture(t, "zugferd_basic.xml")
	t.Run("factur-x.xml", func(t *testing.T) {
		inv, err := ParsePDF(ctx, minimalPDF("factur-x.xml", basic))
		if err != nil {
			t.Fatal(err)
		}
		if inv.Container != ContainerPDF || inv.Attachment != "factur-x.xml" || inv.Label() != "ZUGFeRD/Factur-X BASIC" ||
			inv.Totals.GrandTotal.String() != "322.49" {
			t.Errorf("invoice = %+v", inv)
		}
	})
	t.Run("xrechnung.xml hybrid", func(t *testing.T) {
		inv, err := ParsePDF(ctx, minimalPDF("xrechnung.xml", fixture(t, "xrechnung_ubl.xml")))
		if err != nil || inv.Format != FormatUBL || inv.Totals.DuePayable.String() != "250.54" {
			t.Fatalf("inv = %+v, err = %v", inv, err)
		}
	})
	t.Run("written by pdfcpu", func(t *testing.T) {
		// A real writer (object streams, compressed name tree) must work too.
		dir := t.TempDir()
		xmlPath := filepath.Join(dir, "factur-x.xml")
		if err := os.WriteFile(xmlPath, fixture(t, "zugferd_en16931.xml"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := api.AddAttachments(ctx, bytes.NewReader(minimalPDF("", nil)), &out, []string{xmlPath}, false,
			model.NewStatelessConfiguration()); err != nil {
			t.Fatal(err)
		}
		inv, err := ParsePDF(ctx, out.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if inv.Number != "STR-4711-2026-11" || inv.Totals.DuePayable.String() != "11.74" {
			t.Errorf("invoice = %+v", inv)
		}
	})
	tests := []struct {
		name   string
		pdf    []byte
		reason string
	}{
		{"scan without attachments", minimalPDF("", nil), ""},
		{"other attachment", minimalPDF("notes.txt", []byte("hello")), ""},
		{"other xml attachment", minimalPDF("data.xml", fixture(t, "camt053.xml")), ""},
		{"malformed factur-x.xml", minimalPDF("factur-x.xml", basic[:len(basic)/3]), "xml_malformed"},
		{"factur-x.xml not xml", minimalPDF("factur-x.xml", []byte("garbage")), "xml_malformed"},
		{"totals off", minimalPDF("factur-x.xml", bytes.Replace(basic, []byte(">322.49<"), []byte(">999.99<"), 1)), "totals_mismatch:BR-CO-15"},
		{"broken pdf naming factur-x", []byte("%PDF-1.7\n/EmbeddedFile (factur-x.xml) garbage"), "pdf_unreadable"},
		{"broken pdf", []byte("%PDF-1.7\n/ObjStm garbage"), ""},
		{"not a pdf", []byte("hello"), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePDF(ctx, tc.pdf)
			if err == nil {
				t.Fatal("parsed")
			}
			if got := Reason(err); got != tc.reason {
				t.Errorf("reason = %q (%v), want %q", got, err, tc.reason)
			}
		})
	}
}

func TestProfileOf(t *testing.T) {
	tests := map[string]string{
		"urn:factur-x.eu:1p0:minimum":                                                      "MINIMUM",
		"urn:factur-x.eu:1p0:basicwl":                                                      "BASIC WL",
		"urn:cen.eu:en16931:2017#compliant#urn:factur-x.eu:1p0:basic":                      "BASIC",
		"urn:cen.eu:en16931:2017#compliant#urn:zugferd.de:2p0:basic":                       "BASIC",
		"urn:cen.eu:en16931:2017#conformant#urn:factur-x.eu:1p0:extended":                  "EXTENDED",
		"urn:cen.eu:en16931:2017":                                                          "EN16931",
		"urn:cen.eu:en16931:2017#compliant#urn:xeinkauf.de:kosit:xrechnung_3.0":            "XRechnung 3.0",
		"urn:cen.eu:en16931:2017#compliant#urn:xeinkauf.de:kosit:xrechnung_2.3#conformant": "XRechnung 2.3",
		"urn:cen.eu:en16931:2017#compliant#urn:fdc:peppol.eu:2017:poacc:billing:3.0":       "Peppol BIS 3",
	}
	for g, want := range tests {
		if got := profileOf(FormatCII, g); got != want {
			t.Errorf("profileOf(%q) = %q, want %q", g, got, want)
		}
	}
}
