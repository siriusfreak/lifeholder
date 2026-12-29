package export

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Manifest is manifest.json: what the archive holds, readable by any program (schema_version first).
type Manifest struct {
	SchemaVersion int    `json:"schema_version"`
	Format        string `json:"format"`
	GeneratedAt   string `json:"generated_at"`
	Preset        string `json:"preset"`
	TaxYear       *int   `json:"tax_year"`
	Lang          string `json:"lang"`
	Person        string `json:"person"`
	// Partner is the other member's name in a household of two. Deprecated: Members, which names every
	// member of any household; filled for the readers of the archives before it.
	Partner string `json:"partner,omitempty"`
	// Members are the household's members in member order: whose rows the owner column labels how.
	Members          []ManifestMember `json:"members"`
	IncludeHousehold bool             `json:"include_household"`
	IncludeMail      bool             `json:"include_mail"`
	IncludeFiles     bool             `json:"include_files"`
	CSV              CSVDialect       `json:"csv"`
	Tables           []ManifestTable  `json:"tables"`
	Documents        ManifestDocs     `json:"documents"`
	Summaries        []ManifestFile   `json:"summaries"`
	Files            []ManifestFile   `json:"files"`
	Skipped          []Skipped        `json:"skipped"`
}

// CSVDialect says how the CSV files are written.
type CSVDialect struct {
	Delimiter        string `json:"delimiter"`
	Encoding         string `json:"encoding"`
	DecimalSeparator string `json:"decimal_separator"`
	Header           bool   `json:"header"`
}

// ManifestTable is one table: its two files, columns and row count.
type ManifestTable struct {
	Name    string           `json:"name"`
	Title   string           `json:"title"`
	CSV     string           `json:"csv"`
	JSON    string           `json:"json"`
	Rows    int              `json:"rows"`
	Columns []ManifestColumn `json:"columns"`
}

// ManifestColumn describes one column.
type ManifestColumn struct {
	Key   string  `json:"key"`
	Type  ColType `json:"type"`
	Label string  `json:"label"`
}

// ManifestDocs counts the document files.
type ManifestDocs struct {
	Index string `json:"index"`
	Count int    `json:"count"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// ManifestMember is one member of the household in the manifest: their id, display name and the value
// of the owner column on their rows ("me" for the member the archive is for, else their name, unique in
// the archive).
type ManifestMember struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	Me    bool   `json:"me"`
}

// ManifestFile is one file with its checksum.
type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Table file layout (schema/export-v1.schema.json, "table").
type tableFile struct {
	SchemaVersion int      `json:"schema_version"`
	Table         string   `json:"table"`
	Columns       []string `json:"columns"`
}

// Skip reasons.
const (
	SkipTooLarge   = "too_large"  // the archive limit is reached
	SkipUnreadable = "unreadable" // the file could not be read
	SkipMail       = "mail"       // a mail document left out (mail not ticked, or not the member's own mail)
	SkipSource     = "source"     // a module failed; its tables are missing
	SkipSummary    = "summary"    // a summary could not be rendered
	SkipNoFiles    = "files_off"  // files not requested: the index lists them only
	SkipHousehold  = "household"  // a summary holding other members' records, household data not ticked
	SkipLimit      = "limit"      // a table capped by the module's read limit (older records left out)
	maxSkippedList = 500
)

// OwnerMe is the owner column's value on the rows of the member the archive is for; another member's
// rows carry that member's name (ManifestMember.Owner).
const OwnerMe = "me"

// member is one member of the household as the archive names them.
type member struct {
	id   uuid.UUID
	name string
}

// people are the household's members for the owner column, the manifest and the README: me is the
// member the archive is for, name their display name, partner the other member's in a household of two
// (Manifest.Partner), list every member in member order and labels the owner column of each.
type people struct {
	me      uuid.UUID
	name    string
	partner string
	list    []member
	labels  map[uuid.UUID]string
}

// newPeople labels the members of a household: OwnerMe for me, every other member by name, made unique
// in the archive (a second "Anna" is "Anna (2)", a member without a name "member 3", by member order).
func newPeople(me uuid.UUID, ms []member) people {
	p := people{me: me, list: ms, labels: map[uuid.UUID]string{}}
	taken := map[string]bool{OwnerMe: true}
	others := 0
	for i, m := range ms {
		if m.id == me {
			p.name = m.name
			p.labels[m.id] = OwnerMe
			continue
		}
		others++
		base := m.name
		if base == "" {
			base = fmt.Sprintf("member %d", i+1)
		}
		label := base
		for n := 2; taken[strings.ToLower(label)]; n++ {
			label = fmt.Sprintf("%s (%d)", base, n)
		}
		taken[strings.ToLower(label)] = true
		p.labels[m.id] = label
	}
	if others == 1 {
		for _, m := range ms {
			if m.id != me {
				p.partner = m.name
			}
		}
	}
	return p
}

// owner is the owner column's value on a row of id: OwnerMe, a member's label, or "member" for an
// owner who is not (or no longer) a member of the household.
func (p people) owner(id uuid.UUID) string {
	if l, ok := p.labels[id]; ok {
		return l
	}
	if id == p.me {
		return OwnerMe
	}
	return "member"
}

// manifest lists the members for manifest.json.
func (p people) manifest() []ManifestMember {
	out := make([]ManifestMember, 0, len(p.list))
	for _, m := range p.list {
		out = append(out, ManifestMember{ID: m.id.String(), Name: m.name, Owner: p.owner(m.id), Me: m.id == p.me})
	}
	return out
}

// MemberLabel is the owner column's value for member id in the archive out is writing: OwnerMe for the
// member the archive is for, another member's name as the manifest lists it. A source labels a person
// column with it (tax items' person), so every column names members alike. A Sink that is no archive
// (a test's) answers OwnerMe for nobody and "member" for everybody.
func MemberLabel(out Sink, id uuid.UUID) string {
	if b, ok := out.(*builder); ok {
		return b.who.owner(id)
	}
	return "member"
}

// builder writes one archive into w (a zip stream: no seeking, so it can go straight to parts).
type builder struct {
	ctx     context.Context
	zw      *zip.Writer
	run     Run
	q       Query
	who     people
	tmpDir  string
	limit   int64
	written int64

	m        Manifest
	names    map[string]bool
	tables   map[string]bool
	open     *tableWriter
	rowTotal int
	skipped  int
}

func newBuilder(ctx context.Context, w io.Writer, run Run, q Query, who people, tmpDir string) *builder {
	dec := ","
	if run.Lang == "en" {
		dec = "."
	}
	b := &builder{ctx: ctx, zw: zip.NewWriter(w), run: run, q: q, who: who, tmpDir: tmpDir, limit: maxArchive,
		names: map[string]bool{}, tables: map[string]bool{}}
	b.m = Manifest{SchemaVersion: SchemaVersion, Format: "lifeholder-export", GeneratedAt: q.Now.UTC().Format(time.RFC3339),
		Preset: run.Preset, TaxYear: run.TaxYear, Lang: run.Lang, Person: who.name, Partner: who.partner, Members: who.manifest(),
		IncludeHousehold: run.IncludeHousehold, IncludeMail: run.IncludeMail, IncludeFiles: run.IncludeFiles,
		CSV:    CSVDialect{Delimiter: ";", Encoding: "UTF-8 with BOM", DecimalSeparator: dec, Header: true},
		Tables: []ManifestTable{}, Summaries: []ManifestFile{}, Files: []ManifestFile{}, Skipped: []Skipped{}}
	return b
}

// keeps says whether a row of owner/shared belongs in this member's archive: own rows always, another
// member's only when shared and the household was ticked; a mail row only the member's own (§9.11).
func (b *builder) keeps(owner uuid.UUID, shared, mail bool) bool {
	if owner == b.who.me {
		return true
	}
	if mail {
		return false
	}
	return shared && b.run.IncludeHousehold
}

// Skip is Sink.Skip.
func (b *builder) Skip(s Skipped) { b.skip(s) }

func (b *builder) skip(s Skipped) {
	b.skipped++
	if len(b.m.Skipped) < maxSkippedList {
		b.m.Skipped = append(b.m.Skipped, s)
	}
}

// entry writes one file into the zip, hashing it; store skips compression (PDF, images: already packed).
func (b *builder) entry(name string, store bool, modified time.Time, write func(io.Writer) error) (ManifestFile, error) {
	if b.names[name] {
		return ManifestFile{}, fmt.Errorf("export: duplicate file %s", name)
	}
	b.names[name] = true
	method := zip.Deflate
	if store {
		method = zip.Store
	}
	if modified.IsZero() {
		modified = b.q.Now
	}
	fw, err := b.zw.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: modified.UTC()})
	if err != nil {
		return ManifestFile{}, err
	}
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(fw, h)}
	if err := write(cw); err != nil {
		return ManifestFile{}, err
	}
	b.written += cw.n
	f := ManifestFile{Path: name, Size: cw.n, SHA256: hex.EncodeToString(h.Sum(nil))}
	b.m.Files = append(b.m.Files, f)
	return f, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// ---- tables ----

// tableWriter buffers one table in two temporary files (the zip has one open entry at a time, and the
// documents' files go into the zip while their index is still being written).
type tableWriter struct {
	b        *builder
	spec     TableSpec
	cols     []Column
	off      bool
	csvFile  *os.File
	jsonFile *os.File
	csvW     *csv.Writer
	jsonW    *bufio.Writer
	rows     int
}

var ownerColumns = []Column{
	{Key: "owner", Type: TypeText, Label: L{RU: "Чьё", EN: "Owner", DE: "Wem"}},
	{Key: "shared", Type: TypeBool, Label: L{RU: "Общее", EN: "Shared", DE: "Gemeinsam"}},
}

var tableName = func() func(string) bool {
	return func(s string) bool {
		if s == "" || strings.HasPrefix(s, "/") || strings.Contains(s, "..") || len(s) > 80 {
			return false
		}
		for _, r := range s {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '/' || r == '-') {
				return false
			}
		}
		return true
	}
}()

// Table implements Sink.
func (b *builder) Table(spec TableSpec) (Rows, error) {
	if err := b.closeTable(); err != nil {
		return nil, err
	}
	if !tableName(spec.Name) || strings.HasPrefix(spec.Name, "documents/") && spec.Name != "documents/index" {
		return nil, fmt.Errorf("export: table name %q", spec.Name)
	}
	if b.names[spec.Name+".csv"] || b.tables[spec.Name] {
		return nil, fmt.Errorf("export: table %s twice", spec.Name)
	}
	seen := map[string]bool{"owner": true, "shared": true}
	for _, c := range spec.Columns {
		if seen[c.Key] || c.Key == "" {
			return nil, fmt.Errorf("export: table %s: column %q twice or reserved", spec.Name, c.Key)
		}
		seen[c.Key] = true
	}
	b.tables[spec.Name] = true
	if spec.Mail && !b.run.IncludeMail {
		return &tableWriter{b: b, spec: spec, off: true}, nil
	}
	cf, err := os.CreateTemp(b.tmpDir, "export-*.csv")
	if err != nil {
		return nil, err
	}
	jf, err := os.CreateTemp(b.tmpDir, "export-*.json")
	if err != nil {
		cf.Close()
		os.Remove(cf.Name())
		return nil, err
	}
	tw := &tableWriter{b: b, spec: spec, cols: slices.Concat(ownerColumns, spec.Columns), csvFile: cf, jsonFile: jf}
	tw.csvW = csv.NewWriter(cf) // buffered by csv itself; Flush writes to the file
	tw.csvW.Comma = ';'
	tw.csvW.UseCRLF = true
	tw.jsonW = bufio.NewWriter(jf)
	header := make([]string, len(tw.cols))
	keys := make([]string, len(tw.cols))
	for i, c := range tw.cols {
		header[i] = c.Label.In(b.run.Lang)
		if header[i] == "" {
			header[i] = c.Key
		}
		keys[i] = c.Key
	}
	if err := tw.csvW.Write(header); err != nil {
		tw.discard()
		return nil, err
	}
	head, err := json.Marshal(tableFile{SchemaVersion: SchemaVersion, Table: spec.Name, Columns: keys})
	if err != nil {
		tw.discard()
		return nil, err
	}
	// {"schema_version":1,"table":"…","columns":[…]} → open the rows array after the columns.
	if _, err := tw.jsonW.WriteString(strings.TrimSuffix(string(head), "}") + `,"rows":[` + "\n"); err != nil {
		tw.discard()
		return nil, err
	}
	b.open = tw
	return tw, nil
}

// Add implements Rows.
func (t *tableWriter) Add(r Row) error {
	if t.off || !t.b.keeps(r.OwnerID, r.Shared, t.spec.Mail) {
		return nil
	}
	if t.b.open != t {
		return fmt.Errorf("export: table %s is closed", t.spec.Name)
	}
	if len(r.Values) != len(t.spec.Columns) {
		return fmt.Errorf("export: table %s: %d values for %d columns", t.spec.Name, len(r.Values), len(t.spec.Columns))
	}
	vals := slices.Concat([]any{t.b.who.owner(r.OwnerID), r.Shared}, r.Values)
	cells := make([]cell, len(vals))
	rec := make([]string, len(vals))
	for i, v := range vals {
		c, err := formatCell(v, t.cols[i].Type, t.b.run.Lang)
		if err != nil {
			return fmt.Errorf("%w (table %s, column %s)", err, t.spec.Name, t.cols[i].Key)
		}
		cells[i], rec[i] = c, c.csv
	}
	if err := t.csvW.Write(rec); err != nil {
		return err
	}
	js, err := jsonRow(t.cols, cells)
	if err != nil {
		return err
	}
	if t.rows > 0 {
		if _, err := t.jsonW.WriteString(",\n"); err != nil {
			return err
		}
	}
	if _, err := t.jsonW.Write(js); err != nil {
		return err
	}
	t.rows++
	return nil
}

func (t *tableWriter) discard() {
	for _, f := range []*os.File{t.csvFile, t.jsonFile} {
		if f != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}
}

// closeTable copies the open table's two files into the zip.
func (b *builder) closeTable() error {
	t := b.open
	if t == nil {
		return nil
	}
	b.open = nil
	defer t.discard()
	t.csvW.Flush()
	if err := t.csvW.Error(); err != nil {
		return err
	}
	if _, err := t.jsonW.WriteString("\n]}\n"); err != nil {
		return err
	}
	if err := t.jsonW.Flush(); err != nil {
		return err
	}
	csvName, jsonName := t.spec.Name+".csv", t.spec.Name+".json"
	if _, err := b.entry(csvName, false, time.Time{}, func(w io.Writer) error {
		if _, err := w.Write([]byte("\uFEFF")); err != nil {
			return err
		}
		return copyFile(w, t.csvFile)
	}); err != nil {
		return err
	}
	if _, err := b.entry(jsonName, false, time.Time{}, func(w io.Writer) error { return copyFile(w, t.jsonFile) }); err != nil {
		return err
	}
	mt := ManifestTable{Name: t.spec.Name, Title: t.spec.Title.In(b.run.Lang), CSV: csvName, JSON: jsonName, Rows: t.rows}
	for _, c := range t.cols {
		mt.Columns = append(mt.Columns, ManifestColumn{Key: c.Key, Type: c.Type, Label: c.Label.In(b.run.Lang)})
	}
	b.m.Tables = append(b.m.Tables, mt)
	b.rowTotal += t.rows
	return nil
}

func copyFile(w io.Writer, f *os.File) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := io.Copy(w, f)
	return err
}

// ---- sources ----

// source runs one module's export; a failing module is recorded as skipped and the rest goes on, so one
// broken adapter never costs the member the whole archive.
func (b *builder) source(sc scope.Scope, s Source) error {
	err := s.Export(b.ctx, sc, b.q, b)
	if cerr := b.closeTable(); err == nil {
		err = cerr
	}
	if err != nil {
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		b.skip(Skipped{Kind: "module", ID: s.Name(), Reason: SkipSource})
		return nil
	}
	return nil
}

// ---- documents ----

var documentColumns = []Column{
	{Key: "id", Type: TypeID, Label: L{RU: "ID", EN: "ID", DE: "ID"}},
	{Key: "title", Type: TypeText, Label: L{RU: "Название", EN: "Title", DE: "Titel"}},
	{Key: "doc_type", Type: TypeText, Label: L{RU: "Тип", EN: "Type", DE: "Art"}},
	{Key: "issuer", Type: TypeText, Label: L{RU: "Отправитель", EN: "Issuer", DE: "Aussteller"}},
	{Key: "date", Type: TypeDate, Label: L{RU: "Дата", EN: "Date", DE: "Datum"}},
	{Key: "total", Type: TypeMoney, Label: L{RU: "Сумма", EN: "Total", DE: "Betrag"}},
	{Key: "currency", Type: TypeText, Label: L{RU: "Валюта", EN: "Currency", DE: "Währung"}},
	{Key: "tax_category", Type: TypeText, Label: L{RU: "Налоговая категория", EN: "Tax category", DE: "Steuerkategorie"}},
	{Key: "status", Type: TypeText, Label: L{RU: "Статус", EN: "Status", DE: "Status"}},
	{Key: "source", Type: TypeText, Label: L{RU: "Откуда", EN: "Source", DE: "Quelle"}},
	{Key: "original_location", Type: TypeText, Label: L{RU: "Где бумага", EN: "Paper original", DE: "Papieroriginal"}},
	{Key: "filename", Type: TypeText, Label: L{RU: "Имя файла", EN: "File name", DE: "Dateiname"}},
	{Key: "mime_type", Type: TypeText, Label: L{RU: "Формат", EN: "Media type", DE: "Format"}},
	{Key: "size_bytes", Type: TypeInt, Label: L{RU: "Размер, байт", EN: "Size, bytes", DE: "Größe, Bytes"}},
	{Key: "sha256", Type: TypeText, Label: L{RU: "SHA-256", EN: "SHA-256", DE: "SHA-256"}},
	{Key: "added_at", Type: TypeDateTime, Label: L{RU: "Добавлен", EN: "Added", DE: "Hinzugefügt"}},
	{Key: "file", Type: TypeText, Label: L{RU: "Файл в архиве", EN: "File in archive", DE: "Datei im Archiv"}},
	{Key: "skipped", Type: TypeText, Label: L{RU: "Пропущен", EN: "Skipped", DE: "Ausgelassen"}},
}

// documents writes documents/index.{csv,json} and, when files were asked for, each file into the tree
// documents/<year>/<type>/<date>_<title>_<id>.<ext>.
func (b *builder) documents(sc scope.Scope, docs Documents) error {
	rows, err := b.Table(TableSpec{Name: "documents/index", Title: L{RU: "Документы", EN: "Documents", DE: "Dokumente"},
		Columns: documentColumns})
	if err != nil {
		return err
	}
	b.m.Documents.Index = "documents/index.csv"
	err = docs.Each(b.ctx, sc, b.q, func(d Doc) error {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if !b.keeps(d.OwnerID, d.Shared, false) {
			return nil
		}
		// §9.11: a document made from mail only for its mailbox owner, and only when mail was ticked.
		if d.FromMail && (!b.run.IncludeMail || d.OwnerID != b.who.me) {
			if d.OwnerID == b.who.me {
				b.skip(Skipped{Kind: "document", ID: d.ID.String(), Reason: SkipMail})
			}
			return nil
		}
		b.m.Documents.Count++
		file, skipped := "", ""
		switch {
		case !b.run.IncludeFiles:
			skipped = SkipNoFiles
		case b.written+d.Size > b.limit:
			skipped = SkipTooLarge
			b.skip(Skipped{Kind: "document", ID: d.ID.String(), Title: d.Title, Reason: SkipTooLarge})
		default:
			p, err := b.docFile(sc, docs, d)
			if err != nil {
				if b.ctx.Err() != nil {
					return b.ctx.Err()
				}
				skipped = SkipUnreadable
				b.skip(Skipped{Kind: "document", ID: d.ID.String(), Title: d.Title, Reason: SkipUnreadable})
			} else {
				file = p
			}
		}
		sum := ""
		if len(d.SHA256) > 0 {
			sum = hex.EncodeToString(d.SHA256)
		}
		return rows.Add(Row{OwnerID: d.OwnerID, Shared: d.Shared, Values: []any{d.ID, d.Title, d.DocType, d.Issuer, d.Date,
			d.Total, d.Currency, d.TaxCategory, d.Status, d.Source, d.OriginalLocation, d.Filename, d.MIMEType, d.Size,
			sum, d.CreatedAt, file, skipped}})
	})
	if cerr := b.closeTable(); err == nil {
		err = cerr
	}
	return err
}

// docFile copies one document into the tree. The open table's files are temporary files, so the zip is
// free for this entry.
func (b *builder) docFile(sc scope.Scope, docs Documents, d Doc) (string, error) {
	rc, err := docs.Open(b.ctx, sc, d.ID)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	name := DocPath(d)
	var tmp *os.File
	// Read the file fully before the zip entry exists: a read error must not leave half an entry behind.
	tmp, err = os.CreateTemp(b.tmpDir, "export-doc-*")
	if err != nil {
		return "", err
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, rc); err != nil {
		return "", err
	}
	modified := d.CreatedAt
	if d.Date != nil {
		modified = *d.Date
	}
	f, err := b.entry(name, packed(d.MIMEType), modified, func(w io.Writer) error { return copyFile(w, tmp) })
	if err != nil {
		return "", errors.Join(errArchive, err)
	}
	b.m.Documents.Files++
	b.m.Documents.Bytes += f.Size
	return name, nil
}

// errArchive marks a failure of the zip stream itself (not of one source file): the build stops.
var errArchive = errors.New("export: archive write failed")

func packed(mime string) bool {
	switch {
	case mime == "application/pdf", strings.HasPrefix(mime, "image/jpeg"), strings.HasPrefix(mime, "image/png"),
		strings.HasPrefix(mime, "image/heic"), strings.HasPrefix(mime, "image/webp"), mime == "application/zip":
		return true
	}
	return false
}

// DocPath is a document's place in the tree: documents/<year>/<type>/<YYYY-MM-DD>_<title>_<id8>.<ext>,
// by the document's date (else the day it was added). Names are ASCII-safe on every file system.
func DocPath(d Doc) string {
	day := d.CreatedAt
	if d.Date != nil && !d.Date.IsZero() {
		day = *d.Date
	}
	typ := slug(d.DocType, 30)
	if typ == "" {
		typ = "other"
	}
	title := slug(d.Title, 60)
	if title == "" {
		title = "document"
	}
	return path.Join("documents", day.Format("2006"), typ,
		fmt.Sprintf("%s_%s_%s%s", day.Format("2006-01-02"), title, d.ID.String()[:8], docExt(d)))
}

func docExt(d Doc) string {
	if e := strings.ToLower(path.Ext(d.Filename)); e != "" && len(e) <= 6 && slug(e[1:], 5) == e[1:] {
		return e
	}
	switch {
	case d.MIMEType == "application/pdf":
		return ".pdf"
	case strings.HasPrefix(d.MIMEType, "image/jpeg"):
		return ".jpg"
	case strings.HasPrefix(d.MIMEType, "image/png"):
		return ".png"
	case strings.HasPrefix(d.MIMEType, "text/plain"):
		return ".txt"
	case strings.HasPrefix(d.MIMEType, "text/html"):
		return ".html"
	case strings.Contains(d.MIMEType, "xml"):
		return ".xml"
	}
	return ".bin"
}

var translit = map[rune]string{'ä': "ae", 'ö': "oe", 'ü': "ue", 'ß': "ss", 'Ä': "Ae", 'Ö': "Oe", 'Ü': "Ue",
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i", 'й': "y",
	'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f",
	'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya"}

// slug keeps letters and digits (umlauts and Cyrillic transliterated), joins the rest with '-'.
func slug(s string, max int) string {
	var b strings.Builder
	dash := false
	for _, r := range s {
		lower := unicode.ToLower(r)
		var part string
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			part = string(r)
		case translit[r] != "" || translit[lower] != "":
			if t, ok := translit[r]; ok {
				part = t
			} else {
				part = translit[lower]
				if part != "" {
					part = strings.ToUpper(part[:1]) + part[1:]
				}
			}
		default:
			if b.Len() > 0 {
				dash = true
			}
			continue
		}
		if dash {
			b.WriteByte('-')
			dash = false
		}
		b.WriteString(part)
		if b.Len() >= max {
			break
		}
	}
	out := b.String()
	if len(out) > max {
		out = strings.TrimRight(out[:max], "-")
	}
	return out
}

// ---- summaries ----

func (b *builder) summaries(sc scope.Scope, s Summaries) error {
	xs, err := s.Summaries(b.ctx, sc, b.q)
	if err != nil {
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		b.skip(Skipped{Kind: "summary", Reason: SkipSummary})
		return nil
	}
	for _, x := range xs {
		name := "summaries/" + slug(strings.TrimSuffix(x.Name, ".html"), 80) + ".html"
		if x.Household && !b.run.IncludeHousehold {
			b.skip(Skipped{Kind: "summary", ID: name, Title: x.Title.In(b.run.Lang), Reason: SkipHousehold})
			continue
		}
		f, err := b.entry(name, false, time.Time{}, func(w io.Writer) error { _, err := w.Write(x.HTML); return err })
		if err != nil {
			return errors.Join(errArchive, err)
		}
		b.m.Summaries = append(b.m.Summaries, f)
	}
	return nil
}

// ---- finish ----

// finish writes the README files, the JSON Schema and the manifest (last: it lists every other file
// with its checksum) and closes the zip.
func (b *builder) finish() error {
	if err := b.closeTable(); err != nil {
		return err
	}
	for _, lang := range Langs {
		text := readme(lang, b.m, b.q.Now)
		if _, err := b.entry("README."+lang+".md", false, time.Time{}, func(w io.Writer) error {
			_, err := io.WriteString(w, text)
			return err
		}); err != nil {
			return err
		}
	}
	if _, err := b.entry(SchemaPath, false, time.Time{}, func(w io.Writer) error {
		_, err := io.WriteString(w, schemaJSON)
		return err
	}); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(b.m, "", "  ")
	if err != nil {
		return err
	}
	if b.names[ManifestPath] {
		return errors.New("export: manifest twice")
	}
	b.names[ManifestPath] = true
	fw, err := b.zw.CreateHeader(&zip.FileHeader{Name: ManifestPath, Method: zip.Deflate, Modified: b.q.Now.UTC()})
	if err != nil {
		return err
	}
	if _, err := fw.Write(append(raw, '\n')); err != nil {
		return err
	}
	return b.zw.Close()
}

// Paths of the archive's fixed files.
const (
	ManifestPath = "manifest.json"
	SchemaPath   = "schema/export-v1.schema.json"
)
