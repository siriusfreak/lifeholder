package tax

import (
	"encoding/csv"
	"html/template"
	"io"
	"strings"

	"github.com/shopspring/decimal"
)

// Exports of the filling sheet: CSV for a spreadsheet next to Mein ELSTER, and a printable HTML page.
// Both are built from the viewer's sheet, so they contain only what the viewer may see.

var formNames = map[Form]string{
	FormMain:         "Hauptvordruck (ESt 1 A)",
	FormN:            "Anlage N",
	FormKAP:          "Anlage KAP",
	FormKAPINV:       "Anlage KAP-INV",
	FormVorsorge:     "Anlage Vorsorgeaufwand",
	FormSonder:       "Anlage Sonderausgaben",
	FormHaushaltsnah: "Anlage Haushaltsnahe Aufwendungen",
}

// FormName is the German name of an Anlage.
func FormName(f Form) string { return formNames[f] }

func sourcesText(cs []Citation) string {
	parts := make([]string, 0, len(cs))
	for _, c := range cs {
		switch {
		case c.Ref != "":
			parts = append(parts, c.Ref)
		case c.Label != "":
			parts = append(parts, c.Label)
		}
	}
	return strings.Join(parts, " | ")
}

// csvSafe keeps a cell from being read as a spreadsheet formula (CSV injection): labels come from
// counterparties and documents.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		if _, err := decimal.NewFromString(strings.Replace(s, ",", ".", 1)); err == nil {
			return s // a negative amount stays a number
		}
		return "'" + s
	}
	return s
}

// WriteSheetCSV writes the sheet as semicolon-separated UTF-8 with a BOM (Excel/LibreOffice in a
// German locale open it directly).
func WriteSheetCSV(w io.Writer, sh Sheet, persons []Person) error {
	if _, err := io.WriteString(w, "\ufeff"); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	if err := cw.Write([]string{"Anlage", "Person", "Kz", "Kz geprüft", "Feld", "Wert", "Einheit", "Quellen"}); err != nil {
		return err
	}
	for _, l := range sh.Lines {
		checked := "nein"
		if l.KzVerified {
			checked = "ja"
		}
		value := l.Value
		if l.Unit == "EUR" {
			value = strings.Replace(value, ".", ",", 1)
		}
		row := []string{FormName(l.Form), csvSafe(personLabel(persons, l.Person)), l.Kz, checked, l.Label,
			csvSafe(value), l.Unit, csvSafe(sourcesText(l.Sources))}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

type htmlLine struct {
	Kz, Label, Value, Unit, Sources string
	Unverified                      bool
}

type htmlForm struct {
	Title string
	Lines []htmlLine
}

var sheetPage = template.Must(template.New("sheet").Parse(`<!doctype html>
<html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Ausfüllhilfe Einkommensteuer {{.Year}}</title>
<style>
body{font:13px/1.45 system-ui,sans-serif;color:#17181a;margin:24px;max-width:960px}
h1{font-size:20px;margin:0 0 4px}h2{font-size:15px;margin:22px 0 6px}
p.note{color:#5f6268;font-size:12px;border:1px dashed #dad8d0;padding:8px 10px;border-radius:8px}
table{width:100%;border-collapse:collapse}th,td{text-align:left;padding:5px 6px;border-bottom:1px solid #e3e1da;vertical-align:top}
th{font-weight:500;color:#5f6268;font-size:12px}td.kz{font-family:ui-monospace,monospace;width:56px}
td.v{text-align:right;white-space:nowrap;font-variant-numeric:tabular-nums}td.s{color:#5f6268;font-size:11px;word-break:break-all}
span.u{color:#8a4a0b}@media print{body{margin:0}h2{break-after:avoid}tr{break-inside:avoid}}
</style></head><body>
<h1>Ausfüllhilfe Einkommensteuererklärung {{.Year}} · {{.Assessment}}</h1>
<p class="note">Informationswerkzeug zur Selbsterstellung der Steuererklärung des eigenen Haushalts (§6 Nr. 2 StBerG), keine
Steuerberatung. Werte werden in Mein ELSTER selbst eingetragen und geprüft; die Verantwortung für die Erklärung liegt bei
den Steuerpflichtigen (§150 Abs. 2 AO). Kennzahlen mit * sind für dieses Jahr noch nicht gegen das amtliche Formular geprüft.</p>
{{range .Forms}}<h2>{{.Title}}</h2>
<table><thead><tr><th>Kz</th><th>Feld</th><th>Wert</th><th>Quellen</th></tr></thead><tbody>
{{range .Lines}}<tr><td class="kz">{{.Kz}}{{if .Unverified}}<span class="u">*</span>{{end}}</td><td>{{.Label}}</td><td class="v">{{.Value}}{{if eq .Unit "EUR"}} €{{end}}{{if eq .Unit "km"}} km{{end}}</td><td class="s">{{.Sources}}</td></tr>
{{end}}</tbody></table>
{{end}}</body></html>
`))

// WriteSheetHTML writes a self-contained printable page (escaped by html/template).
func WriteSheetHTML(w io.Writer, sh Sheet, persons []Person) error {
	var forms []htmlForm
	index := map[string]int{}
	for _, l := range sh.Lines {
		title := FormName(l.Form)
		if name := personLabel(persons, l.Person); name != "" && l.Form != FormMain {
			title += " · " + name
		}
		i, ok := index[title]
		if !ok {
			i = len(forms)
			index[title] = i
			forms = append(forms, htmlForm{Title: title})
		}
		value := l.Value
		if l.Unit == "EUR" {
			value = strings.Replace(value, ".", ",", 1)
		}
		label := l.Label
		if l.Form == FormMain && l.Person != nil {
			label += " (" + personLabel(persons, l.Person) + ")"
		}
		forms[i].Lines = append(forms[i].Lines, htmlLine{Kz: l.Kz, Label: label, Value: value, Unit: l.Unit,
			Sources: sourcesText(l.Sources), Unverified: l.Kz != "" && !l.KzVerified})
	}
	assessment := "Einzelveranlagung"
	if sh.Assessment == AssessJoint {
		assessment = "Zusammenveranlagung"
	}
	return sheetPage.Execute(w, struct {
		Year       int
		Assessment string
		Forms      []htmlForm
	}{sh.Year, assessment, forms})
}
