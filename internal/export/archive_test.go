package export

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var (
	me      = uuid.MustParse("00000000-0000-0000-0000-0000000000a1")
	partner = uuid.MustParse("00000000-0000-0000-0000-0000000000b2")
	hh      = uuid.MustParse("00000000-0000-0000-0000-0000000000c3")
	scMe    = scope.Scope{UserID: me, HouseholdID: hh}
	now     = time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
)

func dec(s string) *decimal.Decimal { d := decimal.RequireFromString(s); return &d }

// fakeSource emits a bookings table with own, shared and (wrongly delivered) private partner rows, and
// a mail table with own and partner rows.
type fakeSource struct {
	name string
	fail bool
}

func (f fakeSource) Name() string { return f.name }

func (f fakeSource) Export(_ context.Context, _ scope.Scope, q Query, out Sink) error {
	if f.fail {
		return errors.New("boom")
	}
	rows, err := out.Table(TableSpec{Name: "finance/bookings", Title: L{RU: "Списания", EN: "Bookings", DE: "Buchungen"},
		Columns: []Column{
			{Key: "day", Type: TypeDate, Label: L{DE: "Tag", EN: "Day", RU: "День"}},
			{Key: "amount", Type: TypeMoney, Label: L{DE: "Betrag", EN: "Amount", RU: "Сумма"}},
			{Key: "purpose", Type: TypeText, Label: L{DE: "Zweck", EN: "Purpose", RU: "Назначение"}},
			{Key: "tags", Type: TypeList, Label: L{DE: "Tags", EN: "Tags", RU: "Метки"}},
			{Key: "confidence", Type: TypeNumber, Label: L{DE: "Sicherheit", EN: "Confidence", RU: "Уверенность"}},
		}})
	if err != nil {
		return err
	}
	day := time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)
	var noConf *float64
	for _, r := range []Row{
		{OwnerID: me, Values: []any{day, dec("-12.5"), "=HYPERLINK(\"x\")", []string{"a", "b"}, 0.75}},
		{OwnerID: partner, Shared: true, Values: []any{day, decimal.RequireFromString("1000"), "Miete; Mai", nil, noConf}},
		{OwnerID: partner, Shared: false, Values: []any{day, dec("1"), "partner private", nil, nil}},
	} {
		if err := rows.Add(r); err != nil {
			return err
		}
	}
	mail, err := out.Table(TableSpec{Name: "mail/emails", Mail: true, Title: L{DE: "E-Mails", EN: "Mail", RU: "Почта"},
		Columns: []Column{{Key: "subject", Type: TypeText, Label: L{DE: "Betreff", EN: "Subject", RU: "Тема"}}}})
	if err != nil {
		return err
	}
	for _, r := range []Row{{OwnerID: me, Values: []any{"my mail"}}, {OwnerID: partner, Shared: true, Values: []any{"their mail"}}} {
		if err := mail.Add(r); err != nil {
			return err
		}
	}
	_ = q
	return nil
}

type fakeDocs struct {
	docs  []Doc
	files map[uuid.UUID][]byte
}

func (f fakeDocs) Each(_ context.Context, _ scope.Scope, _ Query, fn func(Doc) error) error {
	for _, d := range f.docs {
		if err := fn(d); err != nil {
			return err
		}
	}
	return nil
}

func (f fakeDocs) Open(_ context.Context, _ scope.Scope, id uuid.UUID) (io.ReadCloser, error) {
	b, ok := f.files[id]
	if !ok {
		return nil, errors.New("gone")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

type fakeSummaries struct{}

func (fakeSummaries) Summaries(_ context.Context, _ scope.Scope, q Query) ([]Summary, error) {
	return []Summary{{Name: "ausfuellhilfe-est-2025.html", Title: L{DE: "Ausfüllhilfe"}, HTML: []byte("<!doctype html><p>sheet</p>")}}, nil
}

func testDocs() fakeDocs {
	d1, d2, d3, d4, d5 := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	date := time.Date(2025, 6, 14, 0, 0, 0, 0, time.UTC)
	return fakeDocs{
		docs: []Doc{
			{ID: d1, OwnerID: me, Title: "Malerbetrieb Schulz — Rechnung", Filename: "scan.pdf", MIMEType: "application/pdf",
				DocType: "invoice", Date: &date, CreatedAt: now, Total: dec("480"), Size: 9},
			{ID: d2, OwnerID: partner, Shared: true, Title: "Mietvertrag", MIMEType: "application/pdf", DocType: "contract",
				CreatedAt: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), Size: 9},
			{ID: d3, OwnerID: partner, Title: "partner private", MIMEType: "application/pdf", CreatedAt: now},
			{ID: d4, OwnerID: me, Title: "Amazon Rechnung", MIMEType: "application/pdf", FromMail: true, CreatedAt: now, Size: 9},
			{ID: d5, OwnerID: partner, Shared: true, Title: "their mail invoice", MIMEType: "application/pdf", FromMail: true, CreatedAt: now},
		},
		files: map[uuid.UUID][]byte{d1: []byte("%PDF-1 d1"), d2: []byte("%PDF-1 d2"), d3: []byte("%PDF-1 d3"),
			d4: []byte("%PDF-1 d4"), d5: []byte("%PDF-1 d5")},
	}
}

func buildZip(t *testing.T, run Run, srcs []Source, docs Documents) (Archive, []byte) {
	t.Helper()
	var buf bytes.Buffer
	q := Query{Preset: run.Preset, Mail: run.IncludeMail, Household: run.IncludeHousehold, Lang: run.Lang, Now: now}
	if run.TaxYear != nil {
		q.Year = *run.TaxYear
	}
	b := newBuilder(context.Background(), &buf, run, q, newPeople(me, []member{{me, "Anna"}, {partner, "Boris"}}), t.TempDir())
	for _, s := range srcs {
		if err := b.source(scMe, s); err != nil {
			t.Fatal(err)
		}
	}
	if docs != nil {
		if err := b.documents(scMe, docs); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.summaries(scMe, fakeSummaries{}); err != nil {
		t.Fatal(err)
	}
	if err := b.finish(); err != nil {
		t.Fatal(err)
	}
	a, err := ReadArchive(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("restore-readability: %v", err)
	}
	return a, buf.Bytes()
}

func zipFile(t *testing.T, data []byte, name string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == name {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			return string(b)
		}
	}
	t.Fatalf("%s not in the archive", name)
	return ""
}

func TestArchiveFullRoundTrip(t *testing.T) {
	run := Run{Preset: PresetFull, Lang: "de", IncludeHousehold: true, IncludeFiles: true}
	a, data := buildZip(t, run, []Source{fakeSource{name: "finance"}}, testDocs())

	if a.Manifest.SchemaVersion != 1 || a.Manifest.Format != "lifeholder-export" || a.Manifest.Person != "Anna" {
		t.Fatalf("manifest: %+v", a.Manifest)
	}
	rows := a.Tables["finance/bookings"]
	if len(rows) != 2 {
		t.Fatalf("bookings: own + shared only, got %d: %v", len(rows), rows)
	}
	if rows[0]["owner"] != "me" || rows[1]["owner"] != "Boris" || rows[1]["shared"] != true {
		t.Fatalf("owner columns: %v", rows)
	}
	if rows[0]["amount"] != "-12.50" || rows[0]["day"] != "2025-03-04" || rows[0]["purpose"] != `=HYPERLINK("x")` {
		t.Fatalf("exact JSON values: %v", rows[0])
	}
	if rows[1]["confidence"] != nil || rows[1]["tags"] == nil {
		t.Fatalf("null and empty list: %v", rows[1])
	}
	if _, ok := a.Tables["mail/emails"]; ok {
		t.Fatal("mail table without the tick")
	}
	csv := zipFile(t, data, "finance/bookings.csv")
	if !strings.HasPrefix(csv, "\uFEFFWem;Gemeinsam;Tag;Betrag;Zweck") {
		t.Fatalf("CSV header (BOM, German labels): %q", csv[:60])
	}
	if !strings.Contains(csv, `"'=HYPERLINK(""x"")"`) || !strings.Contains(csv, "-12,50") || !strings.Contains(csv, `"Miete; Mai"`) {
		t.Fatalf("CSV cells (formula-safe, decimal comma, quoting): %s", csv)
	}
	if strings.Contains(csv, "partner private") {
		t.Fatal("the partner's private row reached the archive")
	}
	// Documents: own and shared, not the partner's private one, no mail document without the tick.
	idx := a.Tables["documents/index"]
	if len(idx) != 2 {
		t.Fatalf("documents index: %v", idx)
	}
	if got := idx[0]["file"].(string); !strings.HasPrefix(got, "documents/2025/invoice/2025-06-14_Malerbetrieb-Schulz-Rechnung_") ||
		!strings.HasSuffix(got, ".pdf") || !a.Files[got] {
		t.Fatalf("document path: %q", got)
	}
	if !strings.HasPrefix(idx[1]["file"].(string), "documents/2024/contract/2024-01-02_Mietvertrag_") {
		t.Fatalf("shared document path: %v", idx[1]["file"])
	}
	if a.Manifest.Documents.Files != 2 || len(a.Manifest.Summaries) != 1 {
		t.Fatalf("documents/summaries: %+v %+v", a.Manifest.Documents, a.Manifest.Summaries)
	}
	if len(a.Manifest.Skipped) != 1 || a.Manifest.Skipped[0].Reason != SkipMail {
		t.Fatalf("own mail document listed as skipped (and not the partner's): %+v", a.Manifest.Skipped)
	}
	for _, lang := range Langs {
		r := zipFile(t, data, "README."+lang+".md")
		if !strings.Contains(r, "schema_version: 1") || !strings.Contains(r, "finance/bookings") ||
			!strings.Contains(r, "manifest.json") {
			t.Fatalf("README.%s: %s", lang, r)
		}
	}
	if !strings.Contains(zipFile(t, data, SchemaPath), `"schema_version": {"const": 1}`) {
		t.Fatal("JSON Schema missing the version")
	}
}

func TestArchiveScopeChoices(t *testing.T) {
	t.Run("own data only", func(t *testing.T) {
		a, _ := buildZip(t, Run{Preset: PresetFull, Lang: "en", IncludeFiles: true}, []Source{fakeSource{name: "f"}}, testDocs())
		if rows := a.Tables["finance/bookings"]; len(rows) != 1 || rows[0]["owner"] != "me" {
			t.Fatalf("bookings: %v", rows)
		}
		if len(a.Tables["documents/index"]) != 1 {
			t.Fatalf("documents: %v", a.Tables["documents/index"])
		}
	})
	t.Run("mail ticked: own mail only", func(t *testing.T) {
		a, data := buildZip(t, Run{Preset: PresetFull, Lang: "en", IncludeHousehold: true, IncludeFiles: true, IncludeMail: true},
			[]Source{fakeSource{name: "f"}}, testDocs())
		mail := a.Tables["mail/emails"]
		if len(mail) != 1 || mail[0]["subject"] != "my mail" {
			t.Fatalf("mail: %v", mail)
		}
		var titles []string
		for _, r := range a.Tables["documents/index"] {
			titles = append(titles, r["title"].(string))
		}
		if strings.Join(titles, "|") != "Malerbetrieb Schulz — Rechnung|Mietvertrag|Amazon Rechnung" {
			t.Fatalf("documents with mail: %v", titles)
		}
		if strings.Contains(string(data), "their mail") {
			t.Fatal("the partner's mail reached the archive")
		}
		csv := zipFile(t, data, "finance/bookings.csv")
		if !strings.Contains(csv, "-12.50") || !strings.Contains(csv, "Owner;Shared;Day") {
			t.Fatalf("English CSV: %s", csv)
		}
	})
	t.Run("no files: the index only", func(t *testing.T) {
		a, _ := buildZip(t, Run{Preset: PresetFull, Lang: "ru", IncludeHousehold: true}, nil, testDocs())
		for _, r := range a.Tables["documents/index"] {
			if r["file"] != "" || r["skipped"] != SkipNoFiles {
				t.Fatalf("index row: %v", r)
			}
		}
		if a.Manifest.Documents.Files != 0 {
			t.Fatal("files written")
		}
	})
	t.Run("a failing module is skipped, the rest stays", func(t *testing.T) {
		a, _ := buildZip(t, Run{Preset: PresetFull, Lang: "de", IncludeFiles: true}, []Source{fakeSource{name: "broken", fail: true}}, testDocs())
		if len(a.Manifest.Skipped) == 0 || a.Manifest.Skipped[0].ID != "broken" || a.Manifest.Skipped[0].Reason != SkipSource {
			t.Fatalf("skipped: %+v", a.Manifest.Skipped)
		}
		if len(a.Tables["documents/index"]) != 1 {
			t.Fatal("documents lost")
		}
	})
}

func TestTaxAdvisorReadme(t *testing.T) {
	y := 2025
	_, data := buildZip(t, Run{Preset: PresetTaxAdvisor, TaxYear: &y, Lang: "de", IncludeFiles: true}, nil, nil)
	de := zipFile(t, data, "README.de.md")
	for _, want := range []string{"für den Steuerberater, Steuerjahr 2025", "01.03.2027 (§ 149 Abs. 3 AO)",
		"31.07.2026 (§ 149 Abs. 2 Satz 1 AO)", "§ 57 Abs. 1 StBerG", "§ 147a", "gesetze-im-internet.de/ao_1977/__149.html"} {
		if !strings.Contains(de, want) {
			t.Fatalf("README.de lacks %q:\n%s", want, de)
		}
	}
	if !strings.Contains(zipFile(t, data, "README.ru.md"), "Срок подачи с Steuerberater: 01.03.2027") {
		t.Fatal("ru deadline")
	}
}

func TestDeadlines(t *testing.T) {
	cases := []struct {
		year     int
		advisor  string
		own      string
		ownKnown bool
	}{
		{2023, "2025-06-02", "", false}, // 31.05.2025 is a Saturday (§ 108 Abs. 3 AO)
		{2024, "2026-04-30", "", false},
		{2025, "2027-03-01", "2026-07-31", true}, // 28.02.2027 is a Sunday
		{2026, "2028-02-29", "2027-07-31", true}, // leap year; 31.07.2027 is a Saturday → 02.08.2027
	}
	for _, c := range cases {
		d, ok := AdvisorDeadline(c.year)
		if !ok || d.Format("2006-01-02") != c.advisor {
			t.Errorf("%d advisor: %s %v", c.year, d.Format("2006-01-02"), ok)
		}
		o, ok := OwnDeadline(c.year)
		if ok != c.ownKnown {
			t.Errorf("%d own known: %v", c.year, ok)
		}
		if ok && c.year == 2025 && o.Format("2006-01-02") != c.own {
			t.Errorf("%d own: %s", c.year, o.Format("2006-01-02"))
		}
		if ok && c.year == 2026 && o.Format("2006-01-02") != "2027-08-02" {
			t.Errorf("2026 own: %s", o.Format("2006-01-02"))
		}
	}
	if _, ok := AdvisorDeadline(2021); ok {
		t.Error("2021 should defer to the EGAO table")
	}
}

func TestReadArchiveRefusesTamperingAndNewerSchema(t *testing.T) {
	_, data := buildZip(t, Run{Preset: PresetFull, Lang: "de", IncludeHousehold: true, IncludeFiles: true},
		[]Source{fakeSource{name: "f"}}, testDocs())
	rewrite := func(edit func(name string, b []byte) []byte) []byte {
		zr, _ := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		for _, f := range zr.File {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			w, _ := zw.Create(f.Name)
			w.Write(edit(f.Name, b))
		}
		zw.Close()
		return out.Bytes()
	}
	bad := rewrite(func(name string, b []byte) []byte {
		if name == "finance/bookings.csv" {
			return append(b, []byte("x;y\r\n")...)
		}
		return b
	})
	if _, err := ReadArchive(bytes.NewReader(bad), int64(len(bad))); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered file: %v", err)
	}
	newer := rewrite(func(name string, b []byte) []byte {
		if name == ManifestPath {
			return bytes.Replace(b, []byte(`"schema_version": 1`), []byte(`"schema_version": 2`), 1)
		}
		return b
	})
	if _, err := ReadArchive(bytes.NewReader(newer), int64(len(newer))); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("newer schema: %v", err)
	}
}

func TestFormatCell(t *testing.T) {
	id := uuid.New()
	var nilID *uuid.UUID
	type tag string
	cases := []struct {
		v        any
		typ      ColType
		lang     string
		csv      string
		json     any
		mustFail bool
	}{
		{tag("work.union"), TypeText, "de", "work.union", "work.union", false},
		{"+49 30", TypeText, "de", "'+49 30", "+49 30", false},
		{decimal.RequireFromString("1234.5"), TypeMoney, "ru", "1234,50", "1234.50", false},
		{0.1, TypeNumber, "en", "0.1", "0.1", false},
		{true, TypeBool, "ru", "да", true, false},
		{id, TypeID, "de", id.String(), id.String(), false},
		{nilID, TypeID, "de", "", nil, false},
		{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), TypeDateTime, "de", "2026-01-02T03:04:05Z", "2026-01-02T03:04:05Z", false},
		{int64(7), TypeInt, "de", "7", int64(7), false},
		{"x", TypeMoney, "de", "", nil, true},
		{3, TypeText, "de", "", nil, true},
	}
	for i, c := range cases {
		got, err := formatCell(c.v, c.typ, c.lang)
		if c.mustFail {
			if err == nil {
				t.Errorf("%d: want an error", i)
			}
			continue
		}
		if err != nil || got.csv != c.csv || got.json != c.json {
			t.Errorf("%d: %+v %v, want %q %v", i, got, err, c.csv, c.json)
		}
	}
}

func TestSlugAndPath(t *testing.T) {
	if got := slug("Счёт Müller & Söhne / 2025", 60); got != "Schet-Mueller-Soehne-2025" {
		t.Fatalf("slug: %q", got)
	}
	id := uuid.MustParse("12345678-0000-0000-0000-000000000000")
	got := DocPath(Doc{ID: id, Title: "../../etc/passwd", Filename: "x.PDF", CreatedAt: now})
	if got != "documents/2026/other/2026-11-22_etc-passwd_12345678.pdf" {
		t.Fatalf("path: %q", got)
	}
	if got := DocPath(Doc{ID: id, MIMEType: "image/jpeg", Filename: "a.e x e", CreatedAt: now}); !strings.HasSuffix(got, "_document_12345678.jpg") {
		t.Fatalf("ext fallback: %q", got)
	}
}

func TestTableRules(t *testing.T) {
	var buf bytes.Buffer
	b := newBuilder(context.Background(), &buf, Run{Lang: "de", Preset: PresetFull}, Query{Now: now}, people{me: me}, t.TempDir())
	if _, err := b.Table(TableSpec{Name: "../x"}); err == nil {
		t.Fatal("unsafe name")
	}
	if _, err := b.Table(TableSpec{Name: "documents/other"}); err == nil {
		t.Fatal("documents/ is reserved")
	}
	if _, err := b.Table(TableSpec{Name: "a/b", Columns: []Column{{Key: "owner", Type: TypeText}}}); err == nil {
		t.Fatal("reserved column")
	}
	rows, err := b.Table(TableSpec{Name: "a/b", Columns: []Column{{Key: "x", Type: TypeText}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Add(Row{OwnerID: me, Values: []any{"a", "b"}}); err == nil {
		t.Fatal("value count")
	}
	if _, err := b.Table(TableSpec{Name: "a/b", Columns: []Column{{Key: "x", Type: TypeText}}}); err == nil {
		t.Fatal("a table twice")
	}
}

func TestPartsSplitAndJoin(t *testing.T) {
	store := blob.NewMemory(nil)
	var keys []uuid.UUID
	var sizes []int64
	pw := &partWriter{ctx: context.Background(), blobs: store, size: 1000, onPart: func(k uuid.UUID, n int64) error {
		keys, sizes = append(keys, k), append(sizes, n)
		return nil
	}}
	data := bytes.Repeat([]byte("0123456789abcdefg"), 250) // 4250 bytes
	for i := 0; i < len(data); i += 333 {
		if _, err := pw.Write(data[i:min(i+333, len(data))]); err != nil {
			t.Fatal(err)
		}
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 5 || sizes[0] != 1000 || sizes[4] != 250 || pw.total != 4250 {
		t.Fatalf("parts: %d %v", len(keys), sizes)
	}
	released := false
	r := &partsReader{ctx: context.Background(), blobs: store, keys: keys, done: func() { released = true }}
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("joined: %v %d", err, len(got))
	}
	r.Close()
	if !released {
		t.Fatal("slot not released")
	}
}

// householdSummaries is a summary source with one own summary and one holding the spouse's records.
type householdSummaries struct{ saw *bool }

func (s householdSummaries) Summaries(_ context.Context, _ scope.Scope, q Query) ([]Summary, error) {
	*s.saw = q.Household
	return []Summary{
		{Name: "notfallordner.html", Title: L{DE: "Notfallordner"}, HTML: []byte("<p>own</p>")},
		{Name: "ausfuellhilfe-est-2025.html", Title: L{DE: "Ausfüllhilfe 2025", EN: "Filling sheet 2025"},
			HTML: []byte("<p>joint</p>"), Household: true},
	}, nil
}

// cappedSource exports a table its module could read only in part and says so.
type cappedSource struct{}

func (cappedSource) Name() string { return "tasks" }

func (cappedSource) Export(_ context.Context, _ scope.Scope, _ Query, out Sink) error {
	if _, err := out.Table(TableSpec{Name: "tasks/tasks", Columns: []Column{{Key: "id", Type: TypeID}}}); err != nil {
		return err
	}
	out.Skip(Skipped{Kind: "table", ID: "tasks/tasks:closed", Reason: SkipLimit})
	return nil
}

// Review finding: unticking household data left the spouse's records in the summaries. A summary
// marked Household is now left out and listed as skipped; the source is told the choice; a capped
// table is listed as skipped too.
func TestSummariesFollowHouseholdChoice(t *testing.T) {
	for _, hh := range []bool{false, true} {
		var buf bytes.Buffer
		run := Run{Preset: PresetFull, Lang: "en", IncludeHousehold: hh}
		q := Query{Preset: run.Preset, Household: hh, Lang: run.Lang, Now: now}
		b := newBuilder(context.Background(), &buf, run, q, newPeople(me, []member{{me, "Anna"}}), t.TempDir())
		if err := b.source(scMe, cappedSource{}); err != nil {
			t.Fatal(err)
		}
		var saw bool
		if err := b.summaries(scMe, householdSummaries{saw: &saw}); err != nil {
			t.Fatal(err)
		}
		if err := b.finish(); err != nil {
			t.Fatal(err)
		}
		a, err := ReadArchive(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		if saw != hh {
			t.Fatalf("household %v: the source saw %v", hh, saw)
		}
		var names, reasons []string
		for _, f := range a.Manifest.Summaries {
			names = append(names, f.Path)
		}
		for _, s := range a.Manifest.Skipped {
			reasons = append(reasons, s.Reason+":"+s.ID)
		}
		readme := zipFile(t, buf.Bytes(), "README.en.md")
		if hh {
			if len(names) != 2 || strings.Join(reasons, ",") != "limit:tasks/tasks:closed" {
				t.Fatalf("household: %v %v", names, reasons)
			}
			continue
		}
		if strings.Join(names, ",") != "summaries/notfallordner.html" ||
			strings.Join(reasons, ",") != "limit:tasks/tasks:closed,household:summaries/ausfuellhilfe-est-2025.html" {
			t.Fatalf("own data: %v %v", names, reasons)
		}
		if a.Files["summaries/ausfuellhilfe-est-2025.html"] || !strings.Contains(readme, "household data not ticked") ||
			!strings.Contains(readme, "module read limit") {
			t.Fatalf("own data README: %s", readme)
		}
	}
}
