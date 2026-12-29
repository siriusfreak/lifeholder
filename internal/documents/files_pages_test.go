package documents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// septemberPrint is a DATEV September print after an RSU Rückrechnung: September on sheets 1-2,
// then the recomputed payslips of April to August, eight pages in all.
func septemberPrint(t testing.TB) []byte {
	return pdftest.Text(t, true, pdftest.DATEVPage("September 2026", 1, false), pdftest.DATEVPage("September 2026", 2, false),
		pdftest.DATEVPage("April 2026", 1, true), pdftest.DATEVPage("Mai 2026", 1, true), pdftest.DATEVPage("Juni 2026", 1, true),
		pdftest.DATEVPage("Juli 2026", 1, true), pdftest.DATEVPage("August 2026", 1, true), pdftest.DATEVPage("August 2026", 2, true))
}

// The pages of a payslip print are mapped to their months; Render keeps only the asked ones and
// Combine merges the selected pages of several documents. The stored file never changes.
func TestRenderPagesAndMonths(t *testing.T) {
	f := newFixture(t)
	f.svc.maxSize = 40 << 20
	ctx := context.Background()
	print := septemberPrint(t)
	slip := f.upload(t, f.hh.A, print, scope.Private)

	pm, err := f.svc.PageMonths(ctx, f.hh.A, slip.ID)
	if err != nil {
		t.Fatal(err)
	}
	own, ok := pm.OwnPages(septMonth)
	if !pm.Reliable || len(pm.Pages) != 8 || !ok || !slices.Equal(own, []int{1, 2}) || pm.Pages[2].Month != "2026-04" ||
		pm.Pages[7].Source != MonthContinued {
		t.Fatalf("page map %+v", pm)
	}
	r, err := f.svc.Render(ctx, f.hh.A, slip.ID, FileOptions{Pages: own})
	if err != nil {
		t.Fatal(err)
	}
	texts, err := pdfops.PageTexts(ctx, r.Data)
	if err != nil || len(texts) != 2 || !strings.Contains(texts[0], "September 2026") || strings.Contains(strings.Join(texts, ""), "April") {
		t.Fatalf("own pages: %q %v", texts, err)
	}
	if r.MIMEType != "application/pdf" || r.Filename != "scan_S1-2.pdf" || r.Compressed {
		t.Errorf("rendered %q %q compressed=%v", r.MIMEType, r.Filename, r.Compressed)
	}
	// Compressing a text PDF leaves it as it is.
	if c, err := f.svc.Render(ctx, f.hh.A, slip.ID, FileOptions{Pages: own, Compress: true, MaxBytes: 1}); err != nil ||
		c.Compressed || int64(len(c.Data)) != c.Before {
		t.Errorf("text PDF compressed: %v %v", c.Compressed, err)
	}
	if _, err := f.svc.Render(ctx, f.hh.A, slip.ID, FileOptions{Pages: []int{9}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("page 9 of 8: err = %v", err)
	}
	// The stored file is still the whole print.
	if data, _ := f.svc.readBlob(ctx, slip.BlobKey); !bytes.Equal(data, print) {
		t.Error("the stored file changed")
	}

	// The spouse sees neither the map nor the pages of the owner's private payslip.
	if _, err := f.svc.PageMonths(ctx, f.hh.B, slip.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse page map: err = %v", err)
	}
	if _, err := f.svc.Render(ctx, f.hh.B, slip.ID, FileOptions{Pages: own}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse render: err = %v", err)
	}

	// Combine: the September pages of the print plus page 2 of a two-page scan (the insurance
	// card without the old residence permit) and a photo.
	card := f.upload(t, f.hh.A, pdftest.Scan(t, pdftest.Letter(5, 9), pdftest.Letter(6, 3)), scope.Private)
	photo, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "pass.jpg", Data: pdftest.JPEG(t, pdftest.Letter(7, 4))})
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.svc.Combine(ctx, f.hh.A, []Part{{ID: slip.ID, Pages: own}, {ID: card.ID, Pages: []int{2}}, {ID: photo.ID, Pages: []int{1}}},
		"Nachweise", FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := pdfops.Inspect(ctx, c.Data); err != nil || info.Pages != 4 {
		t.Fatalf("combined: %+v %v", info, err)
	}
	// Pages come in the order asked, and one document may come twice: the payslip's sheet 2,
	// the card, then the payslip's sheet 1.
	c, err = f.svc.Combine(ctx, f.hh.A, []Part{{ID: slip.ID, Pages: []int{2}}, {ID: card.ID, Pages: []int{2}}, {ID: slip.ID, Pages: []int{1}}},
		"", FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if texts, err := pdfops.PageTexts(ctx, c.Data); err != nil || len(texts) != 3 || !strings.Contains(texts[0], "Blatt: 2") ||
		texts[1] != "" || !strings.Contains(texts[2], "Blatt: 1") {
		t.Fatalf("ordered combine: %q %v", texts, err)
	}
	if r, err := f.svc.Render(ctx, f.hh.A, slip.ID, FileOptions{Pages: []int{3, 1}}); err != nil {
		t.Fatal(err)
	} else if texts, _ := pdfops.PageTexts(ctx, r.Data); len(texts) != 2 || !strings.Contains(texts[0], "April") ||
		!strings.Contains(texts[1], "September") || r.Filename != "scan_S3,1.pdf" {
		t.Fatalf("pages 3,1: %q %q", texts, r.Filename)
	}
	if _, err := f.svc.Combine(ctx, f.hh.A, []Part{{ID: photo.ID, Pages: []int{2}}}, "", FileOptions{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("page 2 of a photo: err = %v", err)
	}
	locked := f.upload(t, f.hh.A, pdftest.Encrypt(t, pdftest.Scan(t, pdftest.Letter(4, 3)), "secret"), scope.Private)
	if _, err := f.svc.Render(ctx, f.hh.A, locked.ID, FileOptions{Pages: []int{1}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("locked PDF: err = %v", err)
	}
}

// Compression brings a color scan under a form's limit (the mildest step that fits), keeps its
// text layer, and turns a photo into a smaller JPEG.
func TestRenderCompress(t *testing.T) {
	f := newFixture(t)
	f.svc.maxSize = 40 << 20
	ctx := context.Background()
	scan := pdftest.Text(t, false, pdftest.TextPage{Scan: pdftest.Photo(1, 2480, 3508), Lines: []string{"Techniker Krankenkasse"}},
		pdftest.TextPage{Scan: pdftest.Photo(2, 2480, 3508), Lines: []string{"Aufenthaltstitel"}})
	doc := f.upload(t, f.hh.A, scan, scope.Private)
	limit := int64(len(scan) / 4)
	r, err := f.svc.Render(ctx, f.hh.A, doc.ID, FileOptions{Pages: []int{1}, Compress: true, MaxBytes: limit / 2})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Compressed || int64(len(r.Data)) > limit/2 || r.Before <= int64(len(r.Data)) {
		t.Fatalf("compressed %v: %d -> %d bytes (limit %d)", r.Compressed, r.Before, len(r.Data), limit/2)
	}
	texts, err := pdfops.PageTexts(ctx, r.Data)
	if err != nil || len(texts) != 1 || !strings.Contains(texts[0], "Techniker") {
		t.Fatalf("text layer after compression: %q %v", texts, err)
	}
	// A file that fits already is left alone.
	if r, err := f.svc.Render(ctx, f.hh.A, doc.ID, FileOptions{Compress: true, MaxBytes: int64(len(scan)) + 1}); err != nil ||
		r.Compressed || len(r.Data) != len(scan) {
		t.Errorf("fitting file compressed: %v %v", r.Compressed, err)
	}
	// The combined PDF compresses as a whole.
	c, err := f.svc.Combine(ctx, f.hh.A, []Part{{ID: doc.ID}}, "x", FileOptions{Compress: true, MaxBytes: limit})
	if err != nil || !c.Compressed || int64(len(c.Data)) > limit {
		t.Fatalf("combined compressed %v %d (limit %d) %v", c.Compressed, len(c.Data), limit, err)
	}

	var src bytes.Buffer
	if err := jpeg.Encode(&src, pdftest.Photo(3, 2480, 3508), &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	photo, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "pass.png", Data: src.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	r, err = f.svc.Render(ctx, f.hh.A, photo.ID, FileOptions{Compress: true})
	if err != nil || !r.Compressed || r.MIMEType != "image/jpeg" || len(r.Data) >= src.Len()/2 || r.Filename != "pass.png" &&
		r.Filename != "pass.jpg" {
		t.Fatalf("photo: %v %q %q %d -> %d", err, r.MIMEType, r.Filename, src.Len(), len(r.Data))
	}
}

// The tool resolves own_month from the page map, links only those pages, merges them and
// compresses the merged PDF when it is above max_mb; an unreliable map gives no combined link.
func TestGetFileToolPages(t *testing.T) {
	two, eight := 2, 8
	sepDoc := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "sep.pdf", MIMEType: "application/pdf", SizeBytes: 800 << 10, PageCount: &eight}
	augDoc := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "aug.pdf", MIMEType: "application/pdf", SizeBytes: 300 << 10, PageCount: &two}
	card := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "tk.pdf", MIMEType: "application/pdf", SizeBytes: 8 << 20, PageCount: &two}
	aug := septMonth.AddDate(0, -1, 0)
	sepRef, augRef := refs.Key{Kind: "payslip", ID: uuid.New()}, refs.Key{Kind: "payslip", ID: uuid.New()}
	cardRef := refs.Key{Kind: SubjectKind, ID: card.ID}
	sepMap := PageMap{Reliable: true, Pages: []PageMonth{{1, "2026-09", MonthFromHeader}, {2, "2026-09", MonthContinued},
		{3, "2026-04", MonthFromHeader}, {4, "2026-05", MonthFromHeader}, {5, "2026-06", MonthFromHeader}, {6, "2026-07", MonthFromHeader},
		{7, "2026-08", MonthFromHeader}, {8, "2026-08", MonthContinued}}}
	ff := &fakeFiler{found: []FileRef{{Ref: sepRef, Document: sepDoc, Month: &septMonth}, {Ref: augRef, Document: augDoc, Month: &aug},
		{Ref: cardRef, Document: card}},
		months: map[uuid.UUID]PageMap{sepDoc.ID: sepMap, augDoc.ID: {Reliable: true, Pages: []PageMonth{{1, "2026-08", MonthFromHeader},
			{2, "2026-08", MonthContinued}}}}}
	run := getFileTool(ff, "https://lh.example")
	out, err := run(context.Background(), me, GetFileInput{Refs: []string{sepRef.String(), augRef.String(), cardRef.String()},
		OwnMonthOnly: true, Pages: map[string]string{cardRef.String(): "2"}, Combine: true, MaxMB: 1})
	if err != nil {
		t.Fatal(err)
	}
	s, a, k := out.Files[0], out.Files[1], out.Files[2]
	if s.Pages != "1-2" || s.OwnMonth != "2026-09" || len(s.PageMonths) != 8 || s.ResultBytes != 200<<10 || s.Compressed ||
		s.DownloadURL != "https://lh.example/api/documents/"+sepDoc.ID.String()+"/content?pages=1-2" {
		t.Errorf("september = %+v", s)
	}
	if a.Pages != "1-2" || a.ResultBytes != 300<<10 {
		t.Errorf("august = %+v", a)
	}
	// Page 2 of the card scan is 4 MB, above the 1 MB limit: compressed to 1 MB.
	if k.Pages != "2" || !k.Compressed || k.ResultBytes != 1<<20 || k.OverLimit || k.PageMonths != nil ||
		k.DownloadURL != "https://lh.example/api/documents/"+card.ID.String()+"/content?compress=true&max_mb=1&pages=2" {
		t.Errorf("card = %+v", k)
	}
	c := out.Combined
	if c == nil || !c.Compressed || c.BeforeBytes != 200<<10+300<<10+4<<20 || c.OverLimit != (c.EstimatedBytes > 1<<20) {
		t.Fatalf("combined = %+v", c)
	}
	if !strings.Contains(c.DownloadURL, "pages=1-2%7C1-2%7C2") || !strings.Contains(c.DownloadURL, "compress=true") {
		t.Errorf("combined url %s", c.DownloadURL)
	}
	if len(ff.combine) != 3 || !slices.Equal(ff.combine[2].Pages, []int{2}) {
		t.Errorf("combined parts %+v", ff.combine)
	}

	// compress false: the card stays as it is and is flagged.
	no := false
	out, err = run(context.Background(), me, GetFileInput{Refs: []string{cardRef.String()}, Compress: &no, MaxMB: 1})
	if err != nil || out.Files[2].Compressed || !out.Files[2].OverLimit || out.Files[2].ResultBytes != 0 {
		t.Errorf("compress false: %+v %v", out.Files[2], err)
	}

	// A map that cannot be trusted: no own pages, the page list for the agent, no combined link.
	ff.months[sepDoc.ID] = PageMap{Pages: []PageMonth{{Page: 1}, {Page: 2, Month: "2026-09", Source: MonthFromHeader}}}
	out, err = run(context.Background(), me, GetFileInput{Refs: []string{sepRef.String(), augRef.String()},
		Pages: map[string]string{sepRef.String(): "own_month"}, Combine: true})
	if err != nil {
		t.Fatal(err)
	}
	if f0 := out.Files[0]; f0.Pages != "" || f0.PagesProblem == "" || len(f0.PageMonths) != 2 || out.Combined != nil ||
		!strings.Contains(out.Note, "No combined link") {
		t.Errorf("unreliable: %+v %+v", out.Files[0], out.Combined)
	}
	// Without own_month_only, the August payslip keeps all its pages.
	if out.Files[1].Pages != "" {
		t.Errorf("august without own_month: %+v", out.Files[1])
	}

	for name, in := range map[string]GetFileInput{
		"own_month on a document":  {Refs: []string{cardRef.String()}, Pages: map[string]string{cardRef.String(): "own_month"}},
		"pages for an unknown ref": {Refs: []string{cardRef.String()}, Pages: map[string]string{sepRef.String(): "1"}},
		"bad selection":            {Refs: []string{cardRef.String()}, Pages: map[string]string{cardRef.String(): "2-1"}},
	} {
		if _, err := run(context.Background(), me, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// A payslip PDF or a scan that cannot be read keeps its plain link with the problem noted; the
// other documents of the call are handed out as usual. Explicit pages and other failures still fail.
func TestGetFileToolUnreadable(t *testing.T) {
	two := 2
	slipDoc := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "slip.pdf", MIMEType: "application/pdf", SizeBytes: 300 << 10, PageCount: &two}
	big := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "scan.pdf", MIMEType: "application/pdf", SizeBytes: 8 << 20, PageCount: &two}
	ok := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "ok.pdf", MIMEType: "application/pdf", SizeBytes: 100 << 10, PageCount: &two}
	slipRef := refs.Key{Kind: "payslip", ID: uuid.New()}
	bigRef, okRef := refs.Key{Kind: SubjectKind, ID: big.ID}, refs.Key{Kind: SubjectKind, ID: ok.ID}
	broken := fmt.Errorf("%w: a PDF is locked or unreadable", ErrInvalid)
	ff := &fakeFiler{found: []FileRef{{Ref: slipRef, Document: slipDoc, Month: &septMonth}, {Ref: bigRef, Document: big}, {Ref: okRef, Document: ok}},
		monthsErr: map[uuid.UUID]error{slipDoc.ID: broken}, renderErr: map[uuid.UUID]error{big.ID: broken, slipDoc.ID: broken}}
	run := getFileTool(ff, "https://lh.example")
	ctx := context.Background()

	// No selection asked: the payslip's page map is left out, the big scan is flagged, not compressed.
	out, err := run(ctx, me, GetFileInput{Refs: []string{slipRef.String(), bigRef.String(), okRef.String()}, MaxMB: 5})
	if err != nil {
		t.Fatal(err)
	}
	s, b, o := out.Files[0], out.Files[1], out.Files[2]
	if s.PageMonths != nil || s.PagesProblem != "" || s.DownloadURL != "https://lh.example/api/documents/"+slipDoc.ID.String()+"/content" {
		t.Errorf("payslip = %+v", s)
	}
	if b.Compressed || !b.OverLimit || b.FileProblem == "" || b.DownloadURL != "https://lh.example/api/documents/"+big.ID.String()+"/content" {
		t.Errorf("big = %+v", b)
	}
	if o.FileProblem != "" || o.OverLimit {
		t.Errorf("ok = %+v", o)
	}

	// own_month on the unreadable payslip: the whole file with the problem, no combined link.
	out, err = run(ctx, me, GetFileInput{Refs: []string{slipRef.String(), okRef.String()}, OwnMonthOnly: true, Combine: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Files[0]; s.Pages != "" || s.PagesProblem == "" || out.Combined != nil {
		t.Errorf("own_month unreadable = %+v %+v", s, out.Combined)
	}

	// own_month pages resolved but the file cannot be cut: the whole file with the problem.
	ff.monthsErr = nil
	ff.months = map[uuid.UUID]PageMap{slipDoc.ID: {Reliable: true, Pages: []PageMonth{{1, "2026-09", MonthFromHeader}, {2, "2026-08", MonthFromHeader}}}}
	out, err = run(ctx, me, GetFileInput{Refs: []string{slipRef.String()}, OwnMonthOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Files[0]; s.Pages != "" || s.PagesProblem == "" || s.FileProblem == "" ||
		s.DownloadURL != "https://lh.example/api/documents/"+slipDoc.ID.String()+"/content" {
		t.Errorf("own_month uncut = %+v", s)
	}

	// Pages the caller wrote on a file that cannot be cut, and a storage failure, still fail.
	if _, err := run(ctx, me, GetFileInput{Refs: []string{bigRef.String()}, Pages: map[string]string{bigRef.String(): "1"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("explicit pages: err = %v", err)
	}
	ff.renderErr[big.ID] = errors.New("storage down")
	if _, err := run(ctx, me, GetFileInput{Refs: []string{bigRef.String()}, MaxMB: 5}); err == nil {
		t.Error("storage failure hidden")
	}
}
