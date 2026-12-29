package notify

import (
	"context"

	"connectrpc.com/connect/v2"

	notifyv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/notify/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/notify/v1/notifyv1connect"
	"github.com/siriusfreak/lifeholder/internal/notify/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
)

// RPCServer is lifeholder.notify.v1.NotifyService for the web app (ARCH-V2 §7.3, Этап 8), generated
// once from api/notify.yaml and kept by hand. Every RPC fills its REST operation's request object,
// runs the REST handler and answers with what it returned (restbridge), so both APIs answer alike,
// with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ notifyv1connect.NotifyServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds NotifyService to server.
func (s *RPCServer) Register(server *connect.Server) {
	notifyv1connect.RegisterNotifyServiceHandler(server, s)
}

// GetNotifySettings implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) GetNotifySettings(ctx context.Context, req *notifyv1.GetNotifySettingsRequest) (*notifyv1.GetNotifySettingsResponse, error) {
	out, err := s.rest.GetNotifySettings(ctx, api.GetNotifySettingsRequestObject{})
	return restbridge.Answer(out, err, "", &notifyv1.GetNotifySettingsResponse{})
}

// SaveNotifyPrefs implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) SaveNotifyPrefs(ctx context.Context, req *notifyv1.SaveNotifyPrefsRequest) (*notifyv1.SaveNotifyPrefsResponse, error) {
	in := api.SaveNotifyPrefsRequestObject{Body: new(api.SaveNotifyPrefsJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.SaveNotifyPrefs(ctx, in)
	return restbridge.Answer(out, err, "notify_prefs", &notifyv1.SaveNotifyPrefsResponse{})
}

// CreateNotifyChannel implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) CreateNotifyChannel(ctx context.Context, req *notifyv1.CreateNotifyChannelRequest) (*notifyv1.CreateNotifyChannelResponse, error) {
	in := api.CreateNotifyChannelRequestObject{Body: new(api.CreateNotifyChannelJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CreateNotifyChannel(ctx, in)
	return restbridge.Answer(out, err, "notify_channel", &notifyv1.CreateNotifyChannelResponse{})
}

// UpdateNotifyChannel implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) UpdateNotifyChannel(ctx context.Context, req *notifyv1.UpdateNotifyChannelRequest) (*notifyv1.UpdateNotifyChannelResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateNotifyChannelRequestObject{Id: id, Body: new(api.UpdateNotifyChannelJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.UpdateNotifyChannel(ctx, in)
	return restbridge.Answer(out, err, "notify_channel", &notifyv1.UpdateNotifyChannelResponse{})
}

// DeleteNotifyChannel implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) DeleteNotifyChannel(ctx context.Context, req *notifyv1.DeleteNotifyChannelRequest) (*notifyv1.DeleteNotifyChannelResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.DeleteNotifyChannelRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DeleteNotifyChannel(ctx, in)
	return restbridge.Answer(out, err, "", &notifyv1.DeleteNotifyChannelResponse{})
}

// TestNotifyChannel implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) TestNotifyChannel(ctx context.Context, req *notifyv1.TestNotifyChannelRequest) (*notifyv1.TestNotifyChannelResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.TestNotifyChannelRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.TestNotifyChannel(ctx, in)
	return restbridge.Answer(out, err, "", &notifyv1.TestNotifyChannelResponse{})
}

// CreateNotifyFeed implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) CreateNotifyFeed(ctx context.Context, req *notifyv1.CreateNotifyFeedRequest) (*notifyv1.CreateNotifyFeedResponse, error) {
	in := api.CreateNotifyFeedRequestObject{Body: new(api.CreateNotifyFeedJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CreateNotifyFeed(ctx, in)
	return restbridge.Answer(out, err, "", &notifyv1.CreateNotifyFeedResponse{})
}

// RevokeNotifyFeed implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) RevokeNotifyFeed(ctx context.Context, req *notifyv1.RevokeNotifyFeedRequest) (*notifyv1.RevokeNotifyFeedResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.RevokeNotifyFeedRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.RevokeNotifyFeed(ctx, in)
	return restbridge.Answer(out, err, "", &notifyv1.RevokeNotifyFeedResponse{})
}

// SetNotifyMute implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) SetNotifyMute(ctx context.Context, req *notifyv1.SetNotifyMuteRequest) (*notifyv1.SetNotifyMuteResponse, error) {
	in := api.SetNotifyMuteRequestObject{Topic: req.GetTopic(), Body: new(api.SetNotifyMuteJSONRequestBody)}
	if err := restbridge.Request(req, []string{"topic"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.SetNotifyMute(ctx, in)
	return restbridge.Answer(out, err, "notify_mute", &notifyv1.SetNotifyMuteResponse{})
}

// ClearNotifyMute implements notifyv1connect.NotifyServiceHandler.
func (s *RPCServer) ClearNotifyMute(ctx context.Context, req *notifyv1.ClearNotifyMuteRequest) (*notifyv1.ClearNotifyMuteResponse, error) {
	in := api.ClearNotifyMuteRequestObject{Topic: req.GetTopic()}
	if err := restbridge.Request(req, []string{"topic"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ClearNotifyMute(ctx, in)
	return restbridge.Answer(out, err, "", &notifyv1.ClearNotifyMuteResponse{})
}
