package export

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/export/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	Create(ctx context.Context, sc scope.Scope, in Input) (Run, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Download(ctx context.Context, sc scope.Scope, id uuid.UUID) (Download, error)
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct {
	uc     UseCases
	logger *slog.Logger
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases, logger *slog.Logger) *Server { return &Server{uc: uc, logger: logger} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxRPCBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

func problem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, ErrMailConfirm):
		return p(http.StatusUnprocessableEntity, "mail_confirm_required", "")
	case errors.Is(err, ErrRunning):
		return p(http.StatusConflict, "already_running", "")
	case errors.Is(err, ErrNotReady):
		return p(http.StatusConflict, "not_ready", "")
	case errors.Is(err, ErrExpired):
		return p(http.StatusGone, "expired", "")
	case errors.Is(err, ErrBusy):
		return p(http.StatusServiceUnavailable, "busy", "")
	}
	return problemResponse{}, false
}

// requestLang is the archive language a request names: the tag when it has one (the deprecated
// enum, given too, must name the same language), else the enum; "" (DefaultLang) for neither.
func requestLang(enum *api.Lang, tag *string) (string, error) {
	switch {
	case tag != nil && enum != nil:
		l, err := ParseLang(*tag)
		if err != nil {
			return "", err
		}
		if l != string(*enum) {
			return "", fmt.Errorf("%w: lang_tag must name the same language as lang", ErrInvalid)
		}
		return l, nil
	case tag != nil:
		return *tag, nil
	case enum != nil:
		return string(*enum), nil
	}
	return "", nil
}

func runToAPI(r Run) api.Run {
	out := api.Run{Id: r.ID, Preset: api.Preset(r.Preset), TaxYear: r.TaxYear, Lang: api.Lang(r.Lang), LangTag: &r.Lang,
		IncludeHousehold: r.IncludeHousehold, IncludeFiles: r.IncludeFiles, IncludeMail: r.IncludeMail,
		Status: api.Status(r.Status), SizeBytes: r.SizeBytes, TableCount: r.TableCount, RowCount: r.RowCount,
		FileCount: r.FileCount, SkippedCount: r.SkippedCount, Downloads: r.Downloads, CreatedAt: r.CreatedAt,
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, ExpiresAt: r.ExpiresAt, LastDownloadAt: r.LastDownloadAt}
	if r.ErrorClass != "" {
		c := r.ErrorClass
		out.ErrorClass = &c
	}
	return out
}

func orTrue(b *bool) bool  { return b == nil || *b }
func orFalse(b *bool) bool { return b != nil && *b }

// GetExportOverview implements api.StrictServerInterface.
func (s *Server) GetExportOverview(ctx context.Context, _ api.GetExportOverviewRequestObject) (api.GetExportOverviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			out := api.GetExportOverview200JSONResponse{Runs: make([]api.Run, 0, len(o.Runs)), TaxYears: o.TaxYears,
				HasMail: o.HasMail, ExpiryDays: ExpiryDays, SchemaVersion: SchemaVersion}
			for _, r := range o.Runs {
				out.Runs = append(out.Runs, runToAPI(r))
			}
			if out.TaxYears == nil {
				out.TaxYears = []int{}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetExportOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateExportRun implements api.StrictServerInterface.
func (s *Server) CreateExportRun(ctx context.Context, req api.CreateExportRunRequestObject) (api.CreateExportRunResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		in := Input{Preset: string(b.Preset), TaxYear: b.TaxYear,
			IncludeHousehold: orTrue(b.IncludeHousehold), IncludeFiles: orTrue(b.IncludeFiles),
			IncludeMail: orFalse(b.IncludeMail), ConfirmMail: orFalse(b.ConfirmMail)}
		var r Run
		if in.Lang, err = requestLang(b.Lang, b.LangTag); err == nil {
			if r, err = s.uc.Create(ctx, sc, in); err == nil {
				return api.CreateExportRun202JSONResponse(runToAPI(r)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateExportRundefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteExportRun implements api.StrictServerInterface.
func (s *Server) DeleteExportRun(ctx context.Context, req api.DeleteExportRunRequestObject) (api.DeleteExportRunResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteExportRun204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteExportRundefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DownloadExportRun implements api.StrictServerInterface.
func (s *Server) DownloadExportRun(ctx context.Context, req api.DownloadExportRunRequestObject) (api.DownloadExportRunResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d Download
		if d, err = s.uc.Download(ctx, sc, req.Id); err == nil {
			disp := mime.FormatMediaType("attachment", map[string]string{"filename": d.Filename})
			return zipDownload{body: d.Body, size: d.Size, disposition: disp, logger: s.logger}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DownloadExportRundefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// zipDownload streams the archive. The server's WriteTimeout (sized for ordinary requests) would cut a
// large archive on a slow VPN link, so each chunk moves the write deadline on (as the SSE stream does).
type zipDownload struct {
	body        io.ReadCloser
	size        int64
	disposition string
	logger      *slog.Logger
}

const chunk = 1 << 20

func (z zipDownload) VisitDownloadExportRunResponse(w http.ResponseWriter) error {
	defer z.body.Close()
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", z.disposition)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	if z.size > 0 {
		h.Set("Content-Length", itoa(z.size))
	}
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	buf := make([]byte, chunk)
	for {
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))
		n, err := z.body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			// Headers are out: the client sees a cut download (Content-Length does not match).
			z.logger.Warn("export: download cut", "err_class", "storage")
			return err
		}
	}
}

func itoa(n int64) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = digits[n%10]
		n /= 10
	}
	return string(b[i:])
}
