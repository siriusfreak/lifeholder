package share

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/share/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, sc scope.Scope) ([]Bundle, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error)
	Create(ctx context.Context, sc scope.Scope, in Input) (Created, error)
	Revoke(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error)
	Extend(ctx context.Context, sc scope.Scope, id uuid.UUID, days int) (Detail, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Candidates(ctx context.Context, sc scope.Scope, f DocFilter) ([]Candidate, error)
	SummaryOptions(ctx context.Context, sc scope.Scope) ([]SummaryOption, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(64 << 10)).Generated()},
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
	case errors.Is(err, ErrMailConfirm):
		return p(http.StatusConflict, "mail_confirm_required", "confirm each mail-derived document before sharing it")
	case errors.Is(err, ErrMailForeign):
		return p(http.StatusForbidden, "mail_foreign", "only the mailbox owner may share a mail-derived document")
	case errors.Is(err, ErrActive):
		return p(http.StatusConflict, "share_active", "revoke the link before removing it")
	case errors.Is(err, ErrEnded):
		return p(http.StatusConflict, "share_ended", "the link has ended")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func bundleToAPI(b Bundle) api.Bundle {
	return api.Bundle{Id: b.ID, Title: b.Title, Recipient: b.Recipient, Purpose: api.Purpose(b.Purpose), Note: b.Note,
		Lang: api.Lang(b.Lang), LangTag: &b.Lang, Status: api.Status(b.State), ExpiresAt: b.ExpiresAt, RevokedAt: b.RevokedAt,
		HasPin: b.HasPIN, Watermark: b.Watermark, TokenHint: b.TokenHint, Views: b.Views, Downloads: b.Downloads,
		LastAccessAt: b.LastAccessAt, Items: b.Items, CreatedAt: b.CreatedAt}
}

func detailToAPI(d Detail) api.BundleDetail {
	b := bundleToAPI(d.Bundle)
	out := api.BundleDetail{Id: b.Id, Title: b.Title, Recipient: b.Recipient, Purpose: b.Purpose, Note: b.Note,
		Lang: b.Lang, LangTag: b.LangTag, Status: b.Status, ExpiresAt: b.ExpiresAt, RevokedAt: b.RevokedAt, HasPin: b.HasPin,
		Watermark: b.Watermark, TokenHint: b.TokenHint, Views: b.Views, Downloads: b.Downloads,
		LastAccessAt: b.LastAccessAt, Items: len(d.Entries), CreatedAt: b.CreatedAt,
		Entries: make([]api.Item, 0, len(d.Entries)), Log: make([]api.Access, 0, len(d.Log))}
	for _, it := range d.Entries {
		ai := api.Item{Id: it.ID, Kind: api.ItemKind(it.Kind), DocumentId: it.DocumentID, Title: it.Title,
			Filename: it.Filename, Mime: it.MIMEType, Size: it.Size, FromMail: it.FromMail, Available: it.Available,
			Downloads: it.Downloads}
		if it.SummaryKind != "" {
			k := api.SummaryKind(it.SummaryKind)
			ai.SummaryKind = &k
		}
		out.Entries = append(out.Entries, ai)
	}
	for _, a := range d.Log {
		aa := api.Access{At: a.At, Action: api.AccessAction(a.Action), IpPrefix: a.IPPrefix, Watermarked: a.Watermarked}
		if a.ItemTitle != "" {
			t := a.ItemTitle
			aa.ItemTitle = &t
		}
		out.Log = append(out.Log, aa)
	}
	return out
}

// ListShareBundles implements api.StrictServerInterface.
func (s *Server) ListShareBundles(ctx context.Context, _ api.ListShareBundlesRequestObject) (api.ListShareBundlesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var bs []Bundle
		if bs, err = s.uc.List(ctx, sc); err == nil {
			out := api.ListShareBundles200JSONResponse{Items: make([]api.Bundle, 0, len(bs))}
			for _, b := range bs {
				out.Items = append(out.Items, bundleToAPI(b))
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListShareBundlesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetShareBundle implements api.StrictServerInterface.
func (s *Server) GetShareBundle(ctx context.Context, req api.GetShareBundleRequestObject) (api.GetShareBundleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d Detail
		if d, err = s.uc.Get(ctx, sc, req.Id); err == nil {
			return api.GetShareBundle200JSONResponse(detailToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetShareBundledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateShareBundle implements api.StrictServerInterface.
func (s *Server) CreateShareBundle(ctx context.Context, req api.CreateShareBundleRequestObject) (api.CreateShareBundleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		r := bundleRequest{Title: b.Title, Recipient: b.Recipient, Purpose: string(b.Purpose), Note: b.Note, Days: b.Days, PIN: b.Pin,
			Watermark: b.Watermark, Documents: b.Documents, ConfirmMail: deref(b.ConfirmMail)}
		if b.Lang != nil {
			l := string(*b.Lang)
			r.Lang = &l
		}
		r.LangTag = b.LangTag
		for _, x := range deref(b.Summaries) {
			r.Summaries = append(r.Summaries, SummaryRef{Kind: string(x.Kind), Key: x.Key})
		}
		var c Created
		if c, err = s.uc.Create(ctx, sc, r.input()); err == nil {
			return api.CreateShareBundle201JSONResponse{Bundle: detailToAPI(c.Detail), Url: c.URL}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateShareBundledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateShareBundle implements api.StrictServerInterface.
func (s *Server) UpdateShareBundle(ctx context.Context, req api.UpdateShareBundleRequestObject) (api.UpdateShareBundleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d Detail
		if d, err = s.uc.Extend(ctx, sc, req.Id, req.Body.Days); err == nil {
			return api.UpdateShareBundle200JSONResponse(detailToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateShareBundledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RevokeShareBundle implements api.StrictServerInterface.
func (s *Server) RevokeShareBundle(ctx context.Context, req api.RevokeShareBundleRequestObject) (api.RevokeShareBundleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d Detail
		if d, err = s.uc.Revoke(ctx, sc, req.Id); err == nil {
			return api.RevokeShareBundle200JSONResponse(detailToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.RevokeShareBundledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteShareBundle implements api.StrictServerInterface.
func (s *Server) DeleteShareBundle(ctx context.Context, req api.DeleteShareBundleRequestObject) (api.DeleteShareBundleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteShareBundle204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteShareBundledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListShareCandidates implements api.StrictServerInterface.
func (s *Server) ListShareCandidates(ctx context.Context, req api.ListShareCandidatesRequestObject) (api.ListShareCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		f := DocFilter{Query: deref(req.Params.Q), DocType: deref(req.Params.DocType), TaxYear: deref(req.Params.TaxYear)}
		var cs []Candidate
		if cs, err = s.uc.Candidates(ctx, sc, f); err == nil {
			out := api.ListShareCandidates200JSONResponse{Items: make([]api.Candidate, 0, len(cs))}
			for _, c := range cs {
				ac := api.Candidate{Id: c.ID, Title: c.Title, Mime: c.MIMEType, Size: c.Size, Mine: c.Mine, Shared: c.Shared,
					FromMail: c.FromMail, Allowed: c.Allowed}
				if c.DocType != "" {
					ac.DocType = &c.DocType
				}
				if c.Issuer != "" {
					ac.Issuer = &c.Issuer
				}
				if c.Date != nil {
					ac.Date = &openapi_types.Date{Time: *c.Date}
				}
				out.Items = append(out.Items, ac)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListShareCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListShareSummaries implements api.StrictServerInterface.
func (s *Server) ListShareSummaries(ctx context.Context, _ api.ListShareSummariesRequestObject) (api.ListShareSummariesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var opts []SummaryOption
		if opts, err = s.uc.SummaryOptions(ctx, sc); err == nil {
			out := api.ListShareSummaries200JSONResponse{Items: make([]api.SummaryOption, 0, len(opts))}
			for _, o := range opts {
				out.Items = append(out.Items, api.SummaryOption{Kind: api.SummaryKind(o.Kind), Key: o.Key, Label: o.Label})
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListShareSummariesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
