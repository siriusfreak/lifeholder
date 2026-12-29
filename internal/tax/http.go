package tax

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The tax module's plain HTTP routes: the filing sheet's CSV and printable HTML downloads, which a
// browser fetches by their address (§2.5). They are the only operations of api/tax.yaml still
// served over HTTP: the JSON operations were the REST twin of the lifeholder.tax*.v1 services and
// are retired (ADR 0006 §6, owner decision 1 of the R2 roadmap), so /api/tax/* answers nothing
// else, for every register alike. api/tax.yaml stays the internal schema of the views (views*.go)
// the RPCs run (rpc*.go) until those answer in proto.

// SheetPaths are the two routes Mount registers.
var SheetPaths = []string{"GET /api/tax/years/{year}/sheet.csv", "GET /api/tax/years/{year}/sheet.html"}

// downloads serves the sheet downloads through the generated strict handler, which binds the year
// and answers its problems as every module does. It implements only the two download operations of
// api.StrictServerInterface; the embedded interface is nil, and Mount routes no other operation.
type downloads struct {
	api.StrictServerInterface
	uc UseCases
}

// maxBody bounds request bodies (the downloads take none).
const maxBody = 16 << 10

// Mount registers the sheet downloads under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, uc UseCases, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(downloads{uc: uc}, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	w := api.ServerInterfaceWrapper{
		Handler:            strict,
		HandlerMiddlewares: []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc:   httpx.RequestError,
	}
	mux.HandleFunc(SheetPaths[0], w.ExportTaxSheetCsv)
	mux.HandleFunc(SheetPaths[1], w.ExportTaxSheetHtml)
}

// ExportTaxSheetCsv implements api.StrictServerInterface.
func (s downloads) ExportTaxSheetCsv(ctx context.Context, req api.ExportTaxSheetCsvRequestObject) (api.ExportTaxSheetCsvResponseObject, error) {
	wrap := func(p problem) api.ExportTaxSheetCsvResponseObject {
		return api.ExportTaxSheetCsvdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	sh, persons, err := s.uc.Sheet(ctx, sc, int(req.Year))
	if err != nil {
		return fail(err, wrap)
	}
	var buf bytes.Buffer
	if err := WriteSheetCSV(&buf, sh, persons); err != nil {
		return nil, err
	}
	return csvDownload{download{contentType: "text/csv; charset=utf-8",
		filename: fmt.Sprintf("lifeholder-est-%d.csv", sh.Year), body: buf.Bytes()}}, nil
}

// ExportTaxSheetHtml implements api.StrictServerInterface.
func (s downloads) ExportTaxSheetHtml(ctx context.Context, req api.ExportTaxSheetHtmlRequestObject) (api.ExportTaxSheetHtmlResponseObject, error) {
	wrap := func(p problem) api.ExportTaxSheetHtmlResponseObject {
		return api.ExportTaxSheetHtmldefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	sh, persons, err := s.uc.Sheet(ctx, sc, int(req.Year))
	if err != nil {
		return fail(err, wrap)
	}
	var buf bytes.Buffer
	if err := WriteSheetHTML(&buf, sh, persons); err != nil {
		return nil, err
	}
	return htmlPage{download{contentType: "text/html; charset=utf-8", body: buf.Bytes()}}, nil
}

// fail turns err into the operation's problem response, or returns it for a 500.
func fail[R any](err error, wrap func(problem) R) (R, error) {
	if pr, ok := errProblem(err); ok {
		return wrap(pr), nil
	}
	var zero R
	return zero, err
}

type csvDownload struct{ download }

func (d csvDownload) VisitExportTaxSheetCsvResponse(w http.ResponseWriter) error { return d.write(w) }

type htmlPage struct{ download }

// VisitExportTaxSheetHtmlResponse serves the page inline (for printing) under the default CSP.
func (d htmlPage) VisitExportTaxSheetHtmlResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", d.contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(d.body)
	return err
}

// download is a file response with an explicit charset and file name.
type download struct {
	contentType, filename string
	body                  []byte
}

func (d download) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", d.contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", d.filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(d.body)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(d.body)
	return err
}
