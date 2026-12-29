package comments

import (
	"context"

	"connectrpc.com/connect/v2"

	commentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/comments/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/comments/v1/commentsv1connect"
	"github.com/siriusfreak/lifeholder/internal/comments/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// RPCServer is lifeholder.comments.v1.CommentService for the web app (ARCH-V2 §7.3, Этап 8),
// generated once from api/comments.yaml and kept by hand. Every RPC fills its REST operation's
// request object, runs the REST handler and answers with what it returned (restbridge), so both
// APIs answer alike, with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ commentsv1connect.CommentServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds CommentService to server.
func (s *RPCServer) Register(server *connect.Server) {
	commentsv1connect.RegisterCommentServiceHandler(server, s)
}

// GetCommentsInbox implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) GetCommentsInbox(ctx context.Context, req *commentsv1.GetCommentsInboxRequest) (*commentsv1.GetCommentsInboxResponse, error) {
	out, err := s.rest.GetCommentsInbox(ctx, api.GetCommentsInboxRequestObject{})
	return restbridge.Answer(out, err, "", &commentsv1.GetCommentsInboxResponse{})
}

// GetCommentsSummary implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) GetCommentsSummary(ctx context.Context, req *commentsv1.GetCommentsSummaryRequest) (*commentsv1.GetCommentsSummaryResponse, error) {
	out, err := s.rest.GetCommentsSummary(ctx, api.GetCommentsSummaryRequestObject{})
	return restbridge.Answer(out, err, "", &commentsv1.GetCommentsSummaryResponse{})
}

// GetSubjectComments implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) GetSubjectComments(ctx context.Context, req *commentsv1.GetSubjectCommentsRequest) (*commentsv1.GetSubjectCommentsResponse, error) {
	id, err := restbridge.ID("subject_id", req.GetSubjectId())
	if err != nil {
		return nil, err
	}
	in := api.GetSubjectCommentsRequestObject{Kind: api.SubjectKind(protoconv.Short(req.GetSubjectKind())), Id: id}
	if err := restbridge.Request(req, []string{"subject_kind", "subject_id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.GetSubjectComments(ctx, in)
	return restbridge.Answer(out, err, "", &commentsv1.GetSubjectCommentsResponse{})
}

// PostComment implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) PostComment(ctx context.Context, req *commentsv1.PostCommentRequest) (*commentsv1.PostCommentResponse, error) {
	id, err := restbridge.ID("subject_id", req.GetSubjectId())
	if err != nil {
		return nil, err
	}
	in := api.PostCommentRequestObject{Kind: api.SubjectKind(protoconv.Short(req.GetSubjectKind())), Id: id, Body: new(api.PostCommentJSONRequestBody)}
	if err := restbridge.Request(req, []string{"subject_kind", "subject_id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.PostComment(ctx, in)
	return restbridge.Answer(out, err, "comment", &commentsv1.PostCommentResponse{})
}

// OpenCommentRequest implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) OpenCommentRequest(ctx context.Context, req *commentsv1.OpenCommentRequestRequest) (*commentsv1.OpenCommentRequestResponse, error) {
	id, err := restbridge.ID("subject_id", req.GetSubjectId())
	if err != nil {
		return nil, err
	}
	in := api.PostCommentRequestRequestObject{Kind: api.SubjectKind(protoconv.Short(req.GetSubjectKind())), Id: id, Body: new(api.PostCommentRequestJSONRequestBody)}
	if err := restbridge.Request(req, []string{"subject_kind", "subject_id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.PostCommentRequest(ctx, in)
	return restbridge.Answer(out, err, "comment_request", &commentsv1.OpenCommentRequestResponse{})
}

// ReadSubjectComments implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) ReadSubjectComments(ctx context.Context, req *commentsv1.ReadSubjectCommentsRequest) (*commentsv1.ReadSubjectCommentsResponse, error) {
	id, err := restbridge.ID("subject_id", req.GetSubjectId())
	if err != nil {
		return nil, err
	}
	in := api.ReadSubjectCommentsRequestObject{Kind: api.SubjectKind(protoconv.Short(req.GetSubjectKind())), Id: id}
	if err := restbridge.Request(req, []string{"subject_kind", "subject_id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ReadSubjectComments(ctx, in)
	return restbridge.Answer(out, err, "", &commentsv1.ReadSubjectCommentsResponse{})
}

// EditComment implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) EditComment(ctx context.Context, req *commentsv1.EditCommentRequest) (*commentsv1.EditCommentResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.EditCommentRequestObject{Id: id, Body: new(api.EditCommentJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.EditComment(ctx, in)
	return restbridge.Answer(out, err, "comment", &commentsv1.EditCommentResponse{})
}

// DeleteComment implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) DeleteComment(ctx context.Context, req *commentsv1.DeleteCommentRequest) (*commentsv1.DeleteCommentResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.DeleteCommentRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DeleteComment(ctx, in)
	return restbridge.Answer(out, err, "", &commentsv1.DeleteCommentResponse{})
}

// CloseCommentRequest implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) CloseCommentRequest(ctx context.Context, req *commentsv1.CloseCommentRequestRequest) (*commentsv1.CloseCommentRequestResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.CloseCommentRequestRequestObject{Id: id, Body: new(api.CloseCommentRequestJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CloseCommentRequest(ctx, in)
	return restbridge.Answer(out, err, "comment_request", &commentsv1.CloseCommentRequestResponse{})
}

// ResolveCommentThread implements commentsv1connect.CommentServiceHandler.
func (s *RPCServer) ResolveCommentThread(ctx context.Context, req *commentsv1.ResolveCommentThreadRequest) (*commentsv1.ResolveCommentThreadResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.ResolveCommentThreadRequestObject{Id: id, Body: new(api.ResolveCommentThreadJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ResolveCommentThread(ctx, in)
	return restbridge.Answer(out, err, "thread_head", &commentsv1.ResolveCommentThreadResponse{})
}
