package pdfops

import (
	"bytes"
	"context"
	"errors"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// errStampDesc: pdfcpu refused a stamp's text or description (the caller's, not the file's).
var errStampDesc = errors.New("pdfops: invalid stamp")

// Stamp draws text on every page, on top of the content, as pdfcpu's watermark description desc
// lays it out (font, size, angle, opacity): the share module's «Nur für …» line. The file is read
// under the same bounds as every other page operation here.
func Stamp(ctx context.Context, data []byte, text, desc string) (out []byte, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	_, c, err := pageCount(ctx, data)
	if err != nil {
		return nil, err
	}
	wm, err := api.TextWatermark(ctx, text, desc, true, false, types.POINTS, c)
	if err != nil {
		// Never pdfcpu's text: it quotes the stamp, a recipient's name.
		return nil, errStampDesc
	}
	var buf bytes.Buffer
	if err := api.AddWatermarks(bounded(ctx), bytes.NewReader(data), &buf, nil, wm, c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}
