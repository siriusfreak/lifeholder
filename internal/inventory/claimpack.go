package inventory

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"fmt"
	"html/template"
	"io"
	"mime"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The claim pack (Schadenaufstellung / Stehlgutliste) for a burglary, a fire or water damage: what
// the insurer and the police ask for. It is German whatever the UI language (the reader is a German
// insurer), and holds only what the caller may see.

// ClaimPack is the list of items with the policy data.
type ClaimPack struct {
	Items    []Item
	Settings HausratSettings
	Policy   *Policy
	Created  time.Time
	Total    decimal.Decimal
}

// ClaimPack collects the items (ids: those, gone ones included; none: every item not gone; room
// narrows) with their attachments, and the household's policy.
func (s *Service) ClaimPack(ctx context.Context, sc scope.Scope, ids []uuid.UUID, room string) (ClaimPack, error) {
	if len(ids) > 500 {
		return ClaimPack{}, fmt.Errorf("%w: too many items", ErrInvalid)
	}
	p := ClaimPack{Created: s.today()}
	room = strings.TrimSpace(room)
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var items []Item
		var err error
		if len(ids) > 0 {
			items, err = listItems(ctx, tx, true, ids)
		} else {
			items, err = listItems(ctx, tx, false, nil)
		}
		if err != nil {
			return err
		}
		for _, it := range items {
			if room == "" || strings.EqualFold(it.Room, room) {
				p.Items = append(p.Items, it)
				p.Total = p.Total.Add(it.Total())
			}
		}
		if err := withAttachments(ctx, tx, p.Items); err != nil {
			return err
		}
		p.Settings, err = getHausrat(ctx, tx, false)
		return err
	})
	if err != nil {
		return p, err
	}
	if s.src.Policies != nil && (p.Settings.ContractID != nil || p.Settings.InsuranceID != nil) {
		if ps, err := s.src.Policies.HausratPolicies(ctx, sc); err == nil {
			for i := range ps {
				if (p.Settings.ContractID != nil && ps[i].ID == *p.Settings.ContractID) ||
					(p.Settings.InsuranceID != nil && ps[i].ID == *p.Settings.InsuranceID) {
					p.Policy = &ps[i]
					break
				}
			}
		}
	}
	return p, nil
}

// ---- formatting (German) ----

func deMoney(d decimal.Decimal) string {
	s := d.StringFixed(2)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, cents, _ := strings.Cut(s, ".")
	var groups []string
	for len(whole) > 3 {
		groups = append([]string{whole[len(whole)-3:]}, groups...)
		whole = whole[:len(whole)-3]
	}
	groups = append([]string{whole}, groups...)
	out := strings.Join(groups, ".") + "," + cents + " €"
	if neg {
		out = "-" + out
	}
	return out
}

func deDate(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("02.01.2006")
}

var categoryDE = map[Category]string{"electronics": "Elektronik", "computer": "Computer", "phone": "Telefon",
	"appliance": "Haushaltsgerät", "kitchen": "Küche", "furniture": "Möbel", "textiles": "Heimtextilien",
	"clothing": "Kleidung", "jewellery": "Schmuck", "watch": "Uhr", "art": "Kunst", "bike": "Fahrrad",
	"sports": "Sport", "tools": "Werkzeug", "media": "Bücher/Medien", "music": "Musikinstrument", "baby": "Kinder",
	"other": "Sonstiges"}

var roleDE = map[string]string{"photo": "Foto", "receipt": "Beleg", "manual": "Anleitung", "other": "Dokument"}

// fileRef is an attachment as the pack names it: a path inside the ZIP, or the app's content URL.
type fileRef struct {
	Label string
	Href  string
	Photo bool
}

type packRow struct {
	No                                         int
	Name, Detail, Category, Room, Serial, Date string
	Merchant, Qty, Price, Value, Total, Gone   string
	Valuable                                   bool
	Files                                      []fileRef
}

type packPage struct {
	Created, Policy, Insurer, Number, Sum, Total, Valuables string
	Rows                                                    []packRow
	Missing                                                 []string
	Inline                                                  bool
}

var claimTemplate = template.Must(template.New("claim").Parse(`<!doctype html>
<html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Schadenaufstellung Hausrat – {{.Created}}</title>
<style>
body{font:13px/1.4 system-ui,-apple-system,"Segoe UI",sans-serif;margin:24px;color:#111}
h1{font-size:20px;margin:0 0 4px}
.meta{display:grid;grid-template-columns:max-content 1fr;gap:2px 12px;margin:12px 0}
.meta div:nth-child(odd){color:#555}
.blank{border-bottom:1px solid #999;min-width:200px;display:inline-block}
table{border-collapse:collapse;width:100%;margin-top:12px}
th,td{border:1px solid #bbb;padding:4px 6px;vertical-align:top;text-align:left}
th{background:#f1f1f1}
td.num,th.num{text-align:right;white-space:nowrap}
tfoot td{font-weight:600}
.small{color:#555;font-size:11px}
img.thumb{max-width:120px;max-height:90px;display:block;margin:2px 0}
.gone{color:#777;text-decoration:line-through}
@media print{body{margin:10mm}a{color:inherit;text-decoration:none}.noprint{display:none}}
@media (max-width:600px){body{margin:12px}table{font-size:11px}}
</style></head><body>
<h1>Schadenaufstellung / Stehlgutliste (Hausrat)</h1>
<p class="small">Erstellt am {{.Created}} mit Lifeholder. Neuwert = Wiederbeschaffungspreis für Sachen gleicher Art und Güte im neuwertigen Zustand.</p>
<div class="meta">
<div>Versicherung</div><div>{{if .Policy}}{{.Policy}}{{if .Insurer}} ({{.Insurer}}){{end}}{{else}}<span class="blank">&nbsp;</span>{{end}}</div>
<div>Versicherungsnummer</div><div>{{if .Number}}…{{.Number}}{{else}}<span class="blank">&nbsp;</span>{{end}}</div>
<div>Versicherungssumme</div><div>{{if .Sum}}{{.Sum}}{{else}}<span class="blank">&nbsp;</span>{{end}}</div>
<div>Schadennummer</div><div><span class="blank">&nbsp;</span></div>
<div>Schadentag / Ort</div><div><span class="blank">&nbsp;</span></div>
<div>Polizeiliches Aktenzeichen</div><div><span class="blank">&nbsp;</span></div>
</div>
<table>
<thead><tr><th>Nr.</th><th>Gegenstand</th><th>Raum</th><th>Seriennummer</th><th>Kaufdatum</th><th>Händler</th>
<th class="num">Menge</th><th class="num">Kaufpreis</th><th class="num">Neuwert je Stück</th><th class="num">Neuwert gesamt</th><th>Belege / Fotos</th></tr></thead>
<tbody>
{{range .Rows}}<tr{{if .Gone}} class="gone"{{end}}><td>{{.No}}</td>
<td><strong>{{.Name}}</strong>{{if .Detail}}<br><span class="small">{{.Detail}}</span>{{end}}<br><span class="small">{{.Category}}{{if .Valuable}} · Wertsache{{end}}{{if .Gone}} · nicht mehr vorhanden seit {{.Gone}}{{end}}</span></td>
<td>{{.Room}}</td><td>{{.Serial}}</td><td>{{.Date}}</td><td>{{.Merchant}}</td>
<td class="num">{{.Qty}}</td><td class="num">{{.Price}}</td><td class="num">{{.Value}}</td><td class="num">{{.Total}}</td>
<td>{{range .Files}}{{if .Photo}}<a href="{{.Href}}"><img class="thumb" src="{{.Href}}" alt="{{.Label}}"></a>{{else}}<a href="{{.Href}}">{{.Label}}</a><br>{{end}}{{end}}</td></tr>
{{end}}</tbody>
<tfoot><tr><td colspan="9">Summe Neuwert{{if .Valuables}} (davon Wertsachen {{.Valuables}}){{end}}</td><td class="num">{{.Total}}</td><td></td></tr></tfoot>
</table>
{{if .Missing}}<p class="small">Nicht beigefügt (Datei nicht lesbar oder zu groß): {{range $i, $m := .Missing}}{{if $i}}, {{end}}{{$m}}{{end}}</p>{{end}}
<p class="small">Ich versichere, dass die Angaben nach bestem Wissen gemacht sind. Ort, Datum, Unterschrift: <span class="blank">&nbsp;</span></p>
</body></html>
`))

func (p ClaimPack) page(files map[uuid.UUID][]fileRef, missing []string, inline bool) packPage {
	pg := packPage{Created: p.Created.Format("02.01.2006"), Total: deMoney(p.Total), Missing: missing, Inline: inline}
	if p.Policy != nil {
		pg.Policy, pg.Insurer, pg.Number = p.Policy.Name, p.Policy.Insurer, p.Policy.NumberTail
	}
	if p.Settings.InsuredSum != nil {
		pg.Sum = deMoney(*p.Settings.InsuredSum)
	}
	var valuables decimal.Decimal
	for i, it := range p.Items {
		var detail []string
		for _, x := range []string{it.Brand, it.Model} {
			if x != "" {
				detail = append(detail, x)
			}
		}
		r := packRow{No: i + 1, Name: it.Name, Detail: strings.Join(detail, " "), Category: categoryDE[it.Category],
			Room: it.Room, Serial: it.SerialNo, Date: deDate(it.PurchasedOn), Merchant: it.Merchant,
			Qty: strconv.Itoa(it.Quantity), Value: deMoney(it.Value()), Total: deMoney(it.Total()), Valuable: it.Valuable,
			Gone: deDate(it.DisposedOn), Files: files[it.ID]}
		if it.PurchasePrice != nil {
			r.Price = deMoney(*it.PurchasePrice)
		}
		if it.Valuable {
			valuables = valuables.Add(it.Total())
		}
		pg.Rows = append(pg.Rows, r)
	}
	if valuables.IsPositive() {
		pg.Valuables = deMoney(valuables)
	}
	return pg
}

// WriteClaimHTML writes the printable page; files link to the app's document content URLs.
func WriteClaimHTML(w io.Writer, p ClaimPack) error {
	files := map[uuid.UUID][]fileRef{}
	for _, it := range p.Items {
		for _, a := range it.Attachments {
			href := "/api/documents/" + a.DocumentID.String() + "/content?disposition=inline"
			files[it.ID] = append(files[it.ID], fileRef{Label: roleDE[a.Role] + ": " + a.Title, Href: href,
				Photo: a.Role == "photo" && strings.HasPrefix(a.MIMEType, "image/")})
		}
	}
	return claimTemplate.Execute(w, p.page(files, nil, true))
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// fileName is a safe archive name: «012-beleg-rechnung.pdf».
func fileName(no int, role, filename, mimeType string, seq int) string {
	base := filename
	ext := path.Ext(base)
	base = strings.TrimSuffix(base, ext)
	if ext == "" {
		if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
			ext = exts[0]
		}
	}
	base = strings.Trim(unsafeName.ReplaceAllString(base, "_"), "_.")
	if len(base) > 50 {
		base = base[:50]
	}
	ext = unsafeName.ReplaceAllString(strings.ToLower(ext), "")
	tag := strings.ToLower(roleDE[role])
	if tag == "" {
		tag = "dokument"
	}
	name := fmt.Sprintf("%03d-%s-%d", no, tag, seq)
	if base != "" {
		name += "-" + base
	}
	return name + ext
}

// maxPackBytes bounds the files of one ZIP (documents are at most 50 MB each).
const maxPackBytes = 400 << 20

// WriteClaimZip streams the pack: every attachment the caller can open (receipts under belege/,
// photos under fotos/), then the list as index.html (linking them) and inventar.csv. A file that
// cannot be read or would pass the size bound is named on the list as not included.
func (s *Service) WriteClaimZip(ctx context.Context, sc scope.Scope, w io.Writer, p ClaimPack) error {
	zw := zip.NewWriter(w)
	files := map[uuid.UUID][]fileRef{}
	var missing []string
	var written int64
	done := map[uuid.UUID]string{} // a document linked to several items is stored once
	for i, it := range p.Items {
		for j, a := range it.Attachments {
			label := roleDE[a.Role] + ": " + a.Title
			if name, ok := done[a.DocumentID]; ok {
				files[it.ID] = append(files[it.ID], fileRef{Label: label, Href: name, Photo: strings.HasPrefix(name, "fotos/")})
				continue
			}
			if s.src.Files == nil {
				missing = append(missing, fmt.Sprintf("%d: %s", i+1, a.Title))
				continue
			}
			f, err := s.src.Files.OpenDocument(ctx, sc, a.DocumentID)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				missing = append(missing, fmt.Sprintf("%d: %s", i+1, a.Title))
				continue
			}
			if written+f.Size > maxPackBytes {
				_ = f.Body.Close()
				missing = append(missing, fmt.Sprintf("%d: %s", i+1, a.Title))
				continue
			}
			dir := "belege/"
			photo := a.Role == "photo" && strings.HasPrefix(f.MIMEType, "image/")
			if photo {
				dir = "fotos/"
			}
			name := dir + fileName(i+1, a.Role, f.Filename, f.MIMEType, j+1)
			fw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: p.Created})
			if err != nil {
				_ = f.Body.Close()
				return err
			}
			n, err := io.Copy(fw, f.Body)
			_ = f.Body.Close()
			if err != nil {
				return err
			}
			written += n
			done[a.DocumentID] = name
			files[it.ID] = append(files[it.ID], fileRef{Label: label, Href: name, Photo: photo})
		}
	}
	hw, err := zw.CreateHeader(&zip.FileHeader{Name: "index.html", Method: zip.Deflate, Modified: p.Created})
	if err != nil {
		return err
	}
	if err := claimTemplate.Execute(hw, p.page(files, missing, false)); err != nil {
		return err
	}
	cw, err := zw.CreateHeader(&zip.FileHeader{Name: "inventar.csv", Method: zip.Deflate, Modified: p.Created})
	if err != nil {
		return err
	}
	if err := writeClaimCSV(cw, p, files); err != nil {
		return err
	}
	return zw.Close()
}

// csvSafe keeps a cell from being read as a spreadsheet formula (names come from shops and people).
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func writeClaimCSV(w io.Writer, p ClaimPack, files map[uuid.UUID][]fileRef) error {
	if _, err := io.WriteString(w, "\ufeff"); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	_ = cw.Write([]string{"Nr", "Gegenstand", "Marke", "Modell", "Kategorie", "Wertsache", "Raum", "Seriennummer", "Kaufdatum",
		"Händler", "Menge", "Kaufpreis", "Neuwert je Stück", "Neuwert gesamt", "Dateien"})
	for i, it := range p.Items {
		price := ""
		if it.PurchasePrice != nil {
			price = strings.Replace(it.PurchasePrice.StringFixed(2), ".", ",", 1)
		}
		var names []string
		for _, f := range files[it.ID] {
			names = append(names, f.Href)
		}
		valuable := "nein"
		if it.Valuable {
			valuable = "ja"
		}
		_ = cw.Write([]string{strconv.Itoa(i + 1), csvSafe(it.Name), csvSafe(it.Brand), csvSafe(it.Model), categoryDE[it.Category],
			valuable, csvSafe(it.Room), csvSafe(it.SerialNo), deDate(it.PurchasedOn), csvSafe(it.Merchant),
			strconv.Itoa(it.Quantity), price, strings.Replace(it.Value().StringFixed(2), ".", ",", 1),
			strings.Replace(it.Total().StringFixed(2), ".", ",", 1), strings.Join(names, ", ")})
	}
	cw.Flush()
	return cw.Error()
}
