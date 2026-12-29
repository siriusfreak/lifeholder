package drive

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/siriusfreak/lifeholder/internal/drive/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Settings(ctx context.Context, sc scope.Scope) (Settings, error)
	SaveSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error)
	RequestSync(ctx context.Context, sc scope.Scope) error
	Imports(ctx context.Context, sc scope.Scope, limit int) ([]Import, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

const maxBody = 4 << 10

// Mount registers the drive routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// problem maps domain errors to problems with stable codes the UI translates; ok is false for
// unexpected errors (500, logged).
func problem(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotConfigured):
		return p(http.StatusConflict, "drive_not_configured", "save the Drive folder settings first")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

// GetDriveSettings implements api.StrictServerInterface.
func (s *Server) GetDriveSettings(ctx context.Context, _ api.GetDriveSettingsRequestObject) (api.GetDriveSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var st Settings
		if st, err = s.uc.Settings(ctx, sc); err == nil {
			return api.GetDriveSettings200JSONResponse(toAPI(st)), nil
		}
	}
	if code, body, ok := problem(err); ok {
		return api.GetDriveSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: body}, nil
	}
	return nil, err
}

// SaveDriveSettings implements api.StrictServerInterface.
func (s *Server) SaveDriveSettings(ctx context.Context, req api.SaveDriveSettingsRequestObject) (api.SaveDriveSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = errors.Join(ErrInvalid, errors.New("body"))
	}
	if err == nil {
		var st Settings
		st, err = s.uc.SaveSettings(ctx, sc, SettingsInput{Enabled: req.Body.Enabled, FolderName: req.Body.FolderName,
			DefaultVisibility: scope.Visibility(req.Body.DefaultVisibility)})
		if err == nil {
			return api.SaveDriveSettings200JSONResponse(toAPI(st)), nil
		}
	}
	if code, body, ok := problem(err); ok {
		return api.SaveDriveSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: body}, nil
	}
	return nil, err
}

// SyncDrive implements api.StrictServerInterface.
func (s *Server) SyncDrive(ctx context.Context, _ api.SyncDriveRequestObject) (api.SyncDriveResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestSync(ctx, sc); err == nil {
			return api.SyncDrive202Response{}, nil
		}
	}
	if code, body, ok := problem(err); ok {
		return api.SyncDrivedefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: body}, nil
	}
	return nil, err
}

// ListDriveImports implements api.StrictServerInterface.
func (s *Server) ListDriveImports(ctx context.Context, req api.ListDriveImportsRequestObject) (api.ListDriveImportsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		limit := 0
		if req.Params.Limit != nil {
			limit = int(*req.Params.Limit)
		}
		var items []Import
		if items, err = s.uc.Imports(ctx, sc, limit); err == nil {
			out := make(api.ListDriveImports200JSONResponse, len(items))
			for i, it := range items {
				out[i] = api.DriveImport{Id: it.ID, Name: it.Name, MimeType: it.MIMEType, SizeBytes: it.SizeBytes,
					Status: api.DriveImportStatus(it.Status), DocumentId: it.DocumentID, ImportedAt: it.ImportedAt}
				if it.SkipReason != "" {
					r := api.DriveImportSkipReason(it.SkipReason)
					out[i].SkipReason = &r
				}
			}
			return out, nil
		}
	}
	if code, body, ok := problem(err); ok {
		return api.ListDriveImportsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: body}, nil
	}
	return nil, err
}

func toAPI(st Settings) api.DriveSettings {
	out := api.DriveSettings{Configured: st.Configured, Enabled: st.Enabled, FolderName: st.FolderName,
		DefaultVisibility: apicommon.Visibility(st.DefaultVisibility), Status: api.SyncStatus(st.Status),
		LastSyncAt: st.LastSyncAt, ImportedCount: st.ImportedCount, Connection: api.Connection(st.Connection)}
	if st.FolderID != "" {
		out.FolderId = &st.FolderID
	}
	if st.LastError != "" {
		out.LastError = &st.LastError
	}
	return out
}
