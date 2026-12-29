package finance

import (
	"context"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SavedViewService of RPCServer (rpc.go).

// viewsCall is call with the saved-view use cases; missing is the error when they are not wired
// (the REST adapters answer bad_request for the writes and not_found for the rest).
func viewsCall[R any](ctx context.Context, s *RPCServer, missing error, fn func(sc scope.Scope, uc ViewUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		if s.srv.views == nil {
			var zero R
			return zero, missing
		}
		return fn(sc, s.srv.views)
	})
}

// ListSavedViews implements financev1connect.SavedViewServiceHandler.
func (s *RPCServer) ListSavedViews(ctx context.Context, req *financev1.ListSavedViewsRequest) (*financev1.ListSavedViewsResponse, error) {
	return viewsCall(ctx, s, ErrNotFound, func(sc scope.Scope, uc ViewUseCases) (*financev1.ListSavedViewsResponse, error) {
		var m ViewModule
		if req.Module != nil {
			m = ViewModule(protoconv.Short(req.GetModule()))
		}
		vs, err := uc.ListViews(ctx, sc, m, req.GetPinned())
		if err != nil {
			return nil, err
		}
		out := &financev1.ListSavedViewsResponse{Views: make([]*financev1.SavedView, len(vs))}
		for i, v := range vs {
			if out.Views[i], err = viewToProto(v); err != nil {
				return nil, err
			}
		}
		return out, nil
	})
}

// CreateSavedView implements financev1connect.SavedViewServiceHandler.
func (s *RPCServer) CreateSavedView(ctx context.Context, req *financev1.CreateSavedViewRequest) (*financev1.CreateSavedViewResponse, error) {
	return viewsCall(ctx, s, errBody("body"), func(sc scope.Scope, uc ViewUseCases) (*financev1.CreateSavedViewResponse, error) {
		vis, err := visibilityOf("visibility", req.Visibility)
		if err != nil {
			return nil, err
		}
		v, err := uc.CreateView(ctx, sc, ViewModule(protoconv.Short(req.GetModule())), req.GetName(), req.GetFilter().AsMap(),
			req.GetPinned(), derefVisibility(vis))
		if err != nil {
			return nil, err
		}
		pv, err := viewToProto(v)
		if err != nil {
			return nil, err
		}
		return &financev1.CreateSavedViewResponse{View: pv}, nil
	})
}

// UpdateSavedView implements financev1connect.SavedViewServiceHandler.
func (s *RPCServer) UpdateSavedView(ctx context.Context, req *financev1.UpdateSavedViewRequest) (*financev1.UpdateSavedViewResponse, error) {
	return viewsCall(ctx, s, errBody("body"), func(sc scope.Scope, uc ViewUseCases) (*financev1.UpdateSavedViewResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := SavedViewPatch{Name: req.Name, Pinned: req.Pinned}
		if req.GetFilter() != nil {
			p.Filter = req.GetFilter().AsMap()
		}
		if p.Visibility, err = visibilityOf("visibility", req.Visibility); err != nil {
			return nil, err
		}
		v, err := uc.UpdateView(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		pv, err := viewToProto(v)
		if err != nil {
			return nil, err
		}
		return &financev1.UpdateSavedViewResponse{View: pv}, nil
	})
}

// DeleteSavedView implements financev1connect.SavedViewServiceHandler.
func (s *RPCServer) DeleteSavedView(ctx context.Context, req *financev1.DeleteSavedViewRequest) (*financev1.DeleteSavedViewResponse, error) {
	return viewsCall(ctx, s, ErrNotFound, func(sc scope.Scope, uc ViewUseCases) (*financev1.DeleteSavedViewResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.DeleteSavedViewResponse{}, uc.DeleteView(ctx, sc, id)
	})
}
