package pdfops_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

func pages(t *testing.T, pdf []byte) int {
	t.Helper()
	info, err := pdfops.Inspect(context.Background(), pdf)
	if err != nil {
		t.Fatal(err)
	}
	return info.Pages
}

func TestDecrypt(t *testing.T) {
	ctx := context.Background()
	plain := pdftest.Scan(t, pdftest.Letter(1, 8), pdftest.Letter(2, 4))
	locked := pdftest.Encrypt(t, plain, "19850314")
	if !pdfops.MaybeEncrypted(locked) || pdfops.MaybeEncrypted(plain) {
		t.Fatal("pre-check")
	}
	if _, err := pdfops.Inspect(ctx, locked); !errors.Is(err, pdfops.ErrNeedsPassword) {
		t.Fatalf("inspect locked: %v", err)
	}
	if _, _, err := pdfops.Decrypt(ctx, locked, []string{"wrong", "1985-03-14"}); !errors.Is(err, pdfops.ErrNeedsPassword) {
		t.Fatalf("wrong passwords: %v", err)
	}
	out, used, err := pdfops.Decrypt(ctx, locked, []string{"wrong", "19850314"})
	if err != nil || used != 1 {
		t.Fatalf("decrypt: used %d, %v", used, err)
	}
	if pdfops.MaybeEncrypted(out) || pages(t, out) != 2 {
		t.Fatal("decrypted copy still encrypted or lost pages")
	}
	// The owner password opens it too.
	if _, used, err := pdfops.Decrypt(ctx, locked, []string{"19850314-owner"}); err != nil || used != 0 {
		t.Fatalf("owner password: %d, %v", used, err)
	}
	// Permissions-only encryption (empty user password) needs no candidate.
	conf := model.NewAESConfiguration("", "owner-only", 256)
	var buf bytes.Buffer
	if err := api.Encrypt(ctx, bytes.NewReader(plain), &buf, conf); err != nil {
		t.Fatal(err)
	}
	if _, used, err := pdfops.Decrypt(ctx, buf.Bytes(), nil); err != nil || used != -1 {
		t.Fatalf("owner-only: %d, %v", used, err)
	}
	if _, _, err := pdfops.Decrypt(ctx, []byte("not a pdf"), nil); !errors.Is(err, pdfops.ErrUnreadable) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestPageOperations(t *testing.T) {
	ctx := context.Background()
	stack := pdftest.Scan(t, pdftest.Letter(1, 8), pdftest.Blank(2), pdftest.Letter(3, 12), pdftest.Letter(4, 2))
	if n := pages(t, stack); n != 4 {
		t.Fatalf("stack has %d pages", n)
	}
	rotated, err := pdfops.Rotate(ctx, stack, []int{2, 4}, 90)
	if err != nil || pages(t, rotated) != 4 || bytes.Equal(rotated, stack) {
		t.Fatalf("rotate: %v", err)
	}
	if _, err := pdfops.Rotate(ctx, stack, []int{1}, 45); !errors.Is(err, pdfops.ErrPages) {
		t.Fatalf("rotate 45: %v", err)
	}
	removed, err := pdfops.Remove(ctx, stack, []int{2})
	if err != nil || pages(t, removed) != 3 {
		t.Fatalf("remove: %v", err)
	}
	if _, err := pdfops.Remove(ctx, stack, []int{1, 2, 3, 4}); !errors.Is(err, pdfops.ErrPages) {
		t.Fatalf("remove all: %v", err)
	}
	if _, err := pdfops.Remove(ctx, stack, []int{5}); !errors.Is(err, pdfops.ErrPages) {
		t.Fatalf("remove page 5: %v", err)
	}
	part, err := pdfops.Select(ctx, stack, []int{3, 4})
	if err != nil || pages(t, part) != 2 {
		t.Fatalf("select: %v", err)
	}
	merged, err := pdfops.Merge(ctx, part, removed)
	if err != nil || pages(t, merged) != 5 {
		t.Fatalf("merge: %v", err)
	}
	photo, err := pdfops.ImageToPDF(ctx, pdftest.JPEG(t, pdftest.Letter(5, 3)))
	if err != nil || pages(t, photo) != 1 {
		t.Fatalf("photo: %v", err)
	}
}

func TestBlankPages(t *testing.T) {
	ctx := context.Background()
	// Three letters with blank duplex backs; the third letter has a single short line.
	short := pdftest.Letter(7, 1)
	stack := pdftest.Scan(t, pdftest.Letter(1, 20), pdftest.Blank(2), pdftest.Letter(3, 9), pdftest.Blank(4),
		short, pdftest.Blank(6))
	ps, err := pdfops.Pages(ctx, stack, pdfops.PageOptions{Images: true})
	if err != nil {
		t.Fatal(err)
	}
	var blank []int
	for _, p := range ps {
		if pdfops.Blank(p) {
			blank = append(blank, p.N)
		}
	}
	if fmt.Sprint(blank) != "[2 4 6]" {
		t.Fatalf("blank pages %v", blank)
	}
	// A page we did not decode is never called blank.
	ps, _ = pdfops.Pages(ctx, stack, pdfops.PageOptions{Only: []int{2}})
	if len(ps) != 1 || pdfops.Blank(ps[0]) {
		t.Fatalf("undecoded page: %+v", ps)
	}
}

// TestBlankPagesInkStreaming: the ink mode measures each image and keeps none of them (a long scan
// never sits in memory decoded), with the same verdicts; past InkMaxPages nothing is decoded.
func TestBlankPagesInkStreaming(t *testing.T) {
	ctx := context.Background()
	stack := pdftest.Scan(t, pdftest.Letter(1, 20), pdftest.Blank(2), pdftest.Letter(3, 9), pdftest.Blank(4))
	ps, err := pdfops.Pages(ctx, stack, pdfops.PageOptions{Ink: true, InkMaxPages: 4})
	if err != nil {
		t.Fatal(err)
	}
	var blank []int
	for _, p := range ps {
		if len(p.Images) != 0 || len(p.Inks) != 1 {
			t.Fatalf("page %d kept %d images, %d inks", p.N, len(p.Images), len(p.Inks))
		}
		if pdfops.Blank(p) {
			blank = append(blank, p.N)
		}
	}
	if fmt.Sprint(blank) != "[2 4]" {
		t.Fatalf("blank pages %v", blank)
	}
	ps, err = pdfops.Pages(ctx, stack, pdfops.PageOptions{Ink: true, InkMaxPages: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if len(p.Inks) != 0 || pdfops.Blank(p) {
			t.Fatalf("over the bound, page %d: %d inks, blank %v", p.N, len(p.Inks), pdfops.Blank(p))
		}
	}
}

// formPDF builds a two-page PDF: page 1 draws text and a rectangle only inside a (nested) form
// XObject, page 2 is empty.
func formPDF() []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 6 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /Fm1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /XObject /Subtype /Form /BBox [0 0 595 842] /Resources << /XObject << /Fm2 8 0 R >> /Font << /F1 9 0 R >> >> /Length 36 >>\nstream\nBT /F1 12 Tf 72 720 Td (Hallo) Tj ET\nendstream",
		"<< /Length 8 >>\nstream\n/Fm1 Do\nendstream",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 7 0 R >>",
		"<< /Length 0 >>\nstream\n\nendstream",
		"<< /Type /XObject /Subtype /Form /BBox [0 0 595 842] /Length 20 >>\nstream\n10 10 50 50 re f\nendstream",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// TestBlankFollowsForms: content drawn inside a form XObject (stamping, N-up, template engines)
// is content; only the really empty page is blank.
func TestBlankFollowsForms(t *testing.T) {
	ps, err := pdfops.Pages(context.Background(), formPDF(), pdfops.PageOptions{Ink: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 {
		t.Fatalf("pages = %d", len(ps))
	}
	if !ps[0].Text || ps[0].Paint == 0 || pdfops.Blank(ps[0]) {
		t.Fatalf("form page: %+v blank=%v", ps[0], pdfops.Blank(ps[0]))
	}
	if !pdfops.Blank(ps[1]) {
		t.Fatalf("empty page not blank: %+v", ps[1])
	}
}

func TestCollect(t *testing.T) {
	ctx := context.Background()
	doc := pdftest.Text(t, false,
		pdftest.TextPage{Lines: []string{"Seite eins"}},
		pdftest.TextPage{Lines: []string{"Seite zwei"}},
		pdftest.TextPage{Lines: []string{"Seite drei"}})
	out, err := pdfops.Collect(ctx, doc, []int{3, 1, 3})
	if err != nil {
		t.Fatal(err)
	}
	texts, err := pdfops.PageTexts(ctx, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(texts) != 3 || !strings.Contains(texts[0], "drei") || !strings.Contains(texts[1], "eins") || !strings.Contains(texts[2], "drei") {
		t.Fatalf("collected %q", texts)
	}
	for _, bad := range [][]int{nil, {0}, {4}, {2, 4}} {
		if _, err := pdfops.Collect(ctx, doc, bad); !errors.Is(err, pdfops.ErrPages) {
			t.Errorf("pages %v: %v", bad, err)
		}
	}
}

// Pages that all draw one image keep one copy of it, however their order is changed.
func TestCollectSharesResources(t *testing.T) {
	ctx := context.Background()
	one := pdftest.Scan(t, pdftest.Letter(1, 30))
	same := make([]int, 40)
	for i := range same {
		same[i] = 1
	}
	doc, err := pdfops.Collect(ctx, one, same) // 40 pages, one image
	if err != nil {
		t.Fatal(err)
	}
	if pages(t, doc) != 40 || len(doc) > 2*len(one) {
		t.Fatalf("%d pages, %d bytes from %d", pages(t, doc), len(doc), len(one))
	}
	rev := make([]int, 40)
	for i := range rev {
		rev[i] = 40 - i
	}
	out, err := pdfops.Collect(ctx, doc, rev)
	if err != nil {
		t.Fatal(err)
	}
	if pages(t, out) != 40 || len(out) > 2*len(one) {
		t.Fatalf("reversed: %d pages, %d bytes from %d", pages(t, out), len(out), len(one))
	}
}
