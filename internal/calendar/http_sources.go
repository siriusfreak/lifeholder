package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/calendar/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SourceUseCases is what the HTTP layer needs for the imported evidence (§9.73).
type SourceUseCases interface {
	Sources(ctx context.Context, sc scope.Scope) (Sources, error)
	RequestEvidenceRefresh(ctx context.Context, sc scope.Scope) error
	SetHiBobFeed(ctx context.Context, sc scope.Scope, raw string) (Sources, error)
	ImportHiBobFile(ctx context.Context, sc scope.Scope, filename string, data []byte) (ImportResult, error)
	// ImportSession is the time-off session sync (timeoff_session.go); REST and RPC name it
	// ImportHiBobCurl.
	ImportSession(ctx context.Context, sc scope.Scope, text string) (SessionImportResult, error)
}

func sourcesToAPI(s Sources) api.WorkdaySources {
	out := api.WorkdaySources{FeedConfigured: s.FeedConfigured, FeedHost: s.FeedHost,
		FeedStatus: api.WorkdaySourcesFeedStatus(s.FeedStatus), FeedFetchedAt: s.FeedFetchedAt, FileName: s.FileName,
		FileAt: s.FileAt, MailRefreshedAt: s.MailRefreshed, ApiSyncedAt: s.APISyncedAt, SessionSync: s.SessionSync,
		Evidence: make([]api.WorkdayEvidence, len(s.Evidence))}
	if s.FeedError != "" {
		out.FeedError = &s.FeedError
	}
	for i, e := range s.Evidence {
		out.Evidence[i] = api.WorkdayEvidence{Id: e.ID, Source: api.WorkdayEvidenceSource(e.Source),
			Origin: api.WorkdayEvidenceOrigin(e.Origin), Kind: api.DayKind(e.Kind), From: openapi_types.Date{Time: e.From},
			To: openapi_types.Date{Time: e.To}, HalfDay: e.HalfDay, Label: e.Label, Location: e.Location}
	}
	return out
}

func (s *Server) sources() (SourceUseCases, error) {
	if u, ok := s.uc.(SourceUseCases); ok {
		return u, nil
	}
	return nil, errors.New("calendar: imports not available")
}

// GetWorkdaySources implements api.StrictServerInterface.
func (s *Server) GetWorkdaySources(ctx context.Context, _ api.GetWorkdaySourcesRequestObject) (api.GetWorkdaySourcesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var uc SourceUseCases
		if uc, err = s.sources(); err == nil {
			var out Sources
			if out, err = uc.Sources(ctx, sc); err == nil {
				return api.GetWorkdaySources200JSONResponse(sourcesToAPI(out)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetWorkdaySourcesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RefreshWorkdaySources implements api.StrictServerInterface.
func (s *Server) RefreshWorkdaySources(ctx context.Context, _ api.RefreshWorkdaySourcesRequestObject) (api.RefreshWorkdaySourcesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var uc SourceUseCases
		if uc, err = s.sources(); err == nil {
			if err = uc.RequestEvidenceRefresh(ctx, sc); err == nil {
				return api.RefreshWorkdaySources202Response{}, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.RefreshWorkdaySourcesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetHiBobFeed implements api.StrictServerInterface.
func (s *Server) SetHiBobFeed(ctx context.Context, req api.SetHiBobFeedRequestObject) (api.SetHiBobFeedResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && (req.Body == nil || req.Body.Url == "") {
		err = fmt.Errorf("%w: url", ErrInvalid)
	}
	if err == nil {
		var uc SourceUseCases
		if uc, err = s.sources(); err == nil {
			var out Sources
			if out, err = uc.SetHiBobFeed(ctx, sc, req.Body.Url); err == nil {
				return api.SetHiBobFeed200JSONResponse(sourcesToAPI(out)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetHiBobFeeddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RemoveHiBobFeed implements api.StrictServerInterface.
func (s *Server) RemoveHiBobFeed(ctx context.Context, _ api.RemoveHiBobFeedRequestObject) (api.RemoveHiBobFeedResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var uc SourceUseCases
		if uc, err = s.sources(); err == nil {
			var out Sources
			if out, err = uc.SetHiBobFeed(ctx, sc, ""); err == nil {
				return api.RemoveHiBobFeed200JSONResponse(sourcesToAPI(out)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.RemoveHiBobFeeddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ImportHiBobFile implements api.StrictServerInterface.
func (s *Server) ImportHiBobFile(ctx context.Context, req api.ImportHiBobFileRequestObject) (api.ImportHiBobFileResponseObject, error) {
	sc, err := scope.Require(ctx)
	var name string
	var data []byte
	if err == nil {
		name, data, err = readUpload(req)
	}
	if err == nil {
		var uc SourceUseCases
		if uc, err = s.sources(); err == nil {
			var r ImportResult
			if r, err = uc.ImportHiBobFile(ctx, sc, name, data); err == nil {
				out := api.ImportHiBobFile200JSONResponse{Rows: r.Rows, Imported: r.Imported, Skipped: r.Skipped, Removed: r.Removed}
				if r.From != nil {
					out.From = &openapi_types.Date{Time: *r.From}
				}
				if r.To != nil {
					out.To = &openapi_types.Date{Time: *r.To}
				}
				return out, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.ImportHiBobFiledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ImportHiBobCurl implements api.StrictServerInterface: the time-off session sync. The pasted text
// carries session cookies: it goes to the service and nowhere else (no log, no error, no response).
func (s *Server) ImportHiBobCurl(ctx context.Context, req api.ImportHiBobCurlRequestObject) (api.ImportHiBobCurlResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && (req.Body == nil || req.Body.Curl == "") {
		err = fmt.Errorf("%w: curl", ErrInvalid)
	}
	if err == nil {
		var uc SourceUseCases
		if uc, err = s.sources(); err == nil {
			var r SessionImportResult
			if r, err = uc.ImportSession(ctx, sc, req.Body.Curl); err == nil {
				out := api.ImportHiBobCurl200JSONResponse{Pages: r.Pages, Policies: r.Policies, Requests: r.Requests,
					Imported: r.Imported, Removed: r.Removed, Skipped: r.Skipped, Years: r.Years}
				if out.Policies == nil {
					out.Policies = []string{}
				}
				if out.Years == nil {
					out.Years = []int{}
				}
				if r.From != nil {
					out.From = &openapi_types.Date{Time: *r.From}
				}
				if r.To != nil {
					out.To = &openapi_types.Date{Time: *r.To}
				}
				return out, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.ImportHiBobCurldefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func readUpload(req api.ImportHiBobFileRequestObject) (string, []byte, error) {
	return readFilePart(req.Body)
}

// readFilePart reads the `file` part of a HiBob export form (the REST import and the upload).
func readFilePart(mr *multipart.Reader) (string, []byte, error) {
	if mr == nil {
		return "", nil, fmt.Errorf("%w: multipart body", ErrInvalid)
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return "", nil, fmt.Errorf("%w: file part missing", ErrInvalid)
		}
		if err != nil {
			return "", nil, fmt.Errorf("%w: multipart body", ErrInvalid)
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, MaxExportBytes+1))
		_ = part.Close()
		if err != nil {
			return "", nil, fmt.Errorf("%w: upload", ErrInvalid)
		}
		if len(data) > MaxExportBytes {
			return "", nil, fmt.Errorf("%w: the file is larger than 2 MiB", ErrInvalid)
		}
		return truncate(part.FileName(), 255), data, nil
	}
}
