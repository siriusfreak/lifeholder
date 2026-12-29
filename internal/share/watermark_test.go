package share

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for x := range 120 {
		for y := range 80 {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// testStamper is the parse worker's stamping run in the test process: pdfcpu on the tests' own
// files. (Production never parses a stored file in the main process: Deps.Stamper.)
type testStamper struct{}

func (testStamper) Stamp(ctx context.Context, data []byte, text, desc string) ([]byte, error) {
	conf := model.NewStatelessConfiguration()
	wm, err := api.TextWatermark(ctx, text, desc, true, false, types.POINTS, conf)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := api.AddWatermarks(ctx, bytes.NewReader(data), &buf, nil, wm, conf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (testStamper) ImageToPDF(ctx context.Context, data []byte) ([]byte, error) {
	imp := pdfcpu.DefaultImportConfig()
	imp.Pos, imp.Scale = types.Center, 0.97
	var buf bytes.Buffer
	if err := api.ImportImages(ctx, nil, &buf, []io.Reader{bytes.NewReader(data)}, imp, model.NewStatelessConfiguration()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// stampRecorder records what the service hands the stamper.
type stampRecorder struct {
	testStamper
	texts []string
	descs []string
}

func (r *stampRecorder) Stamp(ctx context.Context, data []byte, text, desc string) ([]byte, error) {
	r.texts, r.descs = append(r.texts, text), append(r.descs, desc)
	return r.testStamper.Stamp(ctx, data, text, desc)
}

func TestImageToPDFAndStamp(t *testing.T) {
	ctx := context.Background()
	rec := &stampRecorder{}
	s := &Service{stamper: rec}
	pdf, err := s.imageToPDF(ctx, testPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Fatalf("not a pdf: %q", pdf[:8])
	}
	out, err := s.stampPDF(ctx, pdf, WatermarkText("Hausverwaltung Müller 100%", "21.11.2026"))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) <= len(pdf) {
		t.Fatalf("stamped pdf not bigger: %d <= %d", len(out), len(pdf))
	}
	n, err := api.PageCount(ctx, bytes.NewReader(out), model.NewStatelessConfiguration())
	if err != nil || n != 1 {
		t.Fatalf("pages = %d, %v", n, err)
	}
	if _, err := s.stampPDF(ctx, []byte("not a pdf"), "x"); err == nil {
		t.Fatal("garbage stamped")
	}
	if len(rec.texts) != 2 || rec.texts[0] != "Nur für Hausverwaltung Müller 100, 21.11.2026" || rec.descs[0] != stampDesc {
		t.Fatalf("stamper got %q %q", rec.texts, rec.descs)
	}
	// A file past the bound never reaches the stamper.
	if _, err := s.stampPDF(ctx, make([]byte, maxWatermarkBytes+1), "x"); err == nil || len(rec.texts) != 2 {
		t.Fatalf("too big: %v", err)
	}
}

func TestWatermarkText(t *testing.T) {
	for in, want := range map[string]string{
		"Hausverwaltung Müller": "Nur für Hausverwaltung Müller, 01.02.2026",
		"Иван Петров":           "Nur für Ivan Petrov, 01.02.2026",
		"Büro 100% \\ 李":        "Nur für Büro 100  ?, 01.02.2026",
	} {
		if got := WatermarkText(in, "01.02.2026"); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
