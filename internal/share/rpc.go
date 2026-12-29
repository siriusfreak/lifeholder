package share

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	sharev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/share/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/share/v1/sharev1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.share.v1.ShareService for the web app (ARCH-V2 §7.3, Этап 6) over the
// same use cases as the REST Server, which stays until the web app has moved over; the recipient's
// link pages (/share/…) stay plain HTTP. Request shapes are protovalidate's; errors carry the codes
// of REST's problems.
type RPCServer struct{ uc UseCases }

var _ sharev1connect.ShareServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds ShareService to server.
func (s *RPCServer) Register(server *connect.Server) {
	sharev1connect.RegisterShareServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := problem(err)
	if !ok || pr.body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*pr.body.Code)
	if !ok {
		return err
	}
	msg := ""
	if pr.body.Detail != nil {
		msg = *pr.body.Detail
	}
	return apperr.New(spec.Code, msg).WithCause(err)
}

// call runs fn in the caller's scope and maps its error.
func call[R any](ctx context.Context, fn func(sc scope.Scope) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r R
		if r, err = fn(sc); err == nil {
			return r, nil
		}
	}
	var zero R
	return zero, rpcError(err)
}

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func parseIDs(field string, ss []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, len(ss))
	for i, s := range ss {
		id, err := parseID(field, s)
		if err != nil {
			return nil, err
		}
		out[i] = id
	}
	return out, nil
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func bundleToProto(b Bundle) *sharev1.Bundle {
	return &sharev1.Bundle{Id: b.ID.String(), Title: b.Title, Recipient: b.Recipient, Purpose: protoconv.Of[sharev1.Purpose](b.Purpose),
		Note: b.Note, Lang: protoconv.Of[sharev1.Lang](b.Lang), LangTag: b.Lang, Status: protoconv.Of[sharev1.BundleStatus](b.State),
		ExpiresAt: timestamppb.New(b.ExpiresAt), RevokedAt: ts(b.RevokedAt), HasPin: b.HasPIN, Watermark: b.Watermark,
		TokenHint: b.TokenHint, Views: int32(b.Views), Downloads: int32(b.Downloads), LastAccessAt: ts(b.LastAccessAt),
		Items: int32(b.Items), CreatedAt: timestamppb.New(b.CreatedAt)}
}

func detailToProto(d Detail) *sharev1.BundleDetail {
	b := bundleToProto(d.Bundle)
	out := &sharev1.BundleDetail{Id: b.Id, Title: b.Title, Recipient: b.Recipient, Purpose: b.Purpose, Note: b.Note, Lang: b.Lang,
		LangTag: b.LangTag,
		Status:  b.Status, ExpiresAt: b.ExpiresAt, RevokedAt: b.RevokedAt, HasPin: b.HasPin, Watermark: b.Watermark,
		TokenHint: b.TokenHint, Views: b.Views, Downloads: b.Downloads, LastAccessAt: b.LastAccessAt, Items: int32(len(d.Entries)),
		CreatedAt: b.CreatedAt, Entries: make([]*sharev1.Item, len(d.Entries)), Log: make([]*sharev1.Access, len(d.Log))}
	for i, it := range d.Entries {
		x := &sharev1.Item{Id: it.ID.String(), Kind: protoconv.Of[sharev1.ItemKind](it.Kind), Title: it.Title, Filename: it.Filename,
			Mime: it.MIMEType, Size: it.Size, FromMail: it.FromMail, Available: it.Available, Downloads: int32(it.Downloads)}
		if it.DocumentID != nil {
			id := it.DocumentID.String()
			x.DocumentId = &id
		}
		if it.SummaryKind != "" {
			k := protoconv.Of[sharev1.SummaryKind](it.SummaryKind)
			x.SummaryKind = &k
		}
		out.Entries[i] = x
	}
	for i, a := range d.Log {
		x := &sharev1.Access{At: timestamppb.New(a.At), Action: protoconv.Of[sharev1.AccessAction](a.Action), IpPrefix: a.IPPrefix,
			Watermarked: a.Watermarked}
		if a.ItemTitle != "" {
			t := a.ItemTitle
			x.ItemTitle = &t
		}
		out.Log[i] = x
	}
	return out
}

// ListShareBundles implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) ListShareBundles(ctx context.Context, _ *sharev1.ListShareBundlesRequest) (*sharev1.ListShareBundlesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*sharev1.ListShareBundlesResponse, error) {
		bs, err := s.uc.List(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &sharev1.ListShareBundlesResponse{Items: make([]*sharev1.Bundle, len(bs))}
		for i, b := range bs {
			out.Items[i] = bundleToProto(b)
		}
		return out, nil
	})
}

// CreateShareBundle implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) CreateShareBundle(ctx context.Context, req *sharev1.CreateShareBundleRequest) (*sharev1.CreateShareBundleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*sharev1.CreateShareBundleResponse, error) {
		docs, err := parseIDs("documents", req.GetDocuments())
		if err != nil {
			return nil, err
		}
		confirm, err := parseIDs("confirm_mail", req.GetConfirmMail())
		if err != nil {
			return nil, err
		}
		r := bundleRequest{Title: req.Title, Recipient: req.GetRecipient(), Purpose: protoconv.Short(req.GetPurpose()), Note: req.Note,
			PIN: req.Pin, Watermark: req.Watermark, Documents: docs, ConfirmMail: confirm}
		if req.Lang != nil {
			l := protoconv.Short(req.GetLang())
			r.Lang = &l
		}
		r.LangTag = req.LangTag
		if req.Days != nil {
			d := int(req.GetDays())
			r.Days = &d
		}
		for _, x := range req.GetSummaries() {
			r.Summaries = append(r.Summaries, SummaryRef{Kind: protoconv.Short(x.GetKind()), Key: x.GetKey()})
		}
		c, err := s.uc.Create(ctx, sc, r.input())
		if err != nil {
			return nil, err
		}
		return &sharev1.CreateShareBundleResponse{Bundle: detailToProto(c.Detail), Url: c.URL}, nil
	})
}

// detail runs a use case answering one bundle by its id.
func (s *RPCServer) detail(ctx context.Context, id string, fn func(sc scope.Scope, id uuid.UUID) (Detail, error)) (*sharev1.BundleDetail, error) {
	return call(ctx, func(sc scope.Scope) (*sharev1.BundleDetail, error) {
		bid, err := parseID("id", id)
		if err != nil {
			return nil, err
		}
		d, err := fn(sc, bid)
		if err != nil {
			return nil, err
		}
		return detailToProto(d), nil
	})
}

// GetShareBundle implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) GetShareBundle(ctx context.Context, req *sharev1.GetShareBundleRequest) (*sharev1.GetShareBundleResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) { return s.uc.Get(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &sharev1.GetShareBundleResponse{Bundle: d}, nil
}

// UpdateShareBundle implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) UpdateShareBundle(ctx context.Context, req *sharev1.UpdateShareBundleRequest) (*sharev1.UpdateShareBundleResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) {
		return s.uc.Extend(ctx, sc, id, int(req.GetDays()))
	})
	if err != nil {
		return nil, err
	}
	return &sharev1.UpdateShareBundleResponse{Bundle: d}, nil
}

// RevokeShareBundle implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) RevokeShareBundle(ctx context.Context, req *sharev1.RevokeShareBundleRequest) (*sharev1.RevokeShareBundleResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) { return s.uc.Revoke(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &sharev1.RevokeShareBundleResponse{Bundle: d}, nil
}

// DeleteShareBundle implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) DeleteShareBundle(ctx context.Context, req *sharev1.DeleteShareBundleRequest) (*sharev1.DeleteShareBundleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*sharev1.DeleteShareBundleResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &sharev1.DeleteShareBundleResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// ListShareCandidates implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) ListShareCandidates(ctx context.Context, req *sharev1.ListShareCandidatesRequest) (*sharev1.ListShareCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*sharev1.ListShareCandidatesResponse, error) {
		cs, err := s.uc.Candidates(ctx, sc, DocFilter{Query: req.GetQ(), DocType: req.GetDocType(), TaxYear: int(req.GetTaxYear())})
		if err != nil {
			return nil, err
		}
		out := &sharev1.ListShareCandidatesResponse{Items: make([]*sharev1.Candidate, len(cs))}
		for i, c := range cs {
			x := &sharev1.Candidate{Id: c.ID.String(), Title: c.Title, Mime: c.MIMEType, Size: c.Size, Mine: c.Mine, Shared: c.Shared,
				FromMail: c.FromMail, Allowed: c.Allowed}
			if c.DocType != "" {
				x.DocType = &c.DocType
			}
			if c.Issuer != "" {
				x.Issuer = &c.Issuer
			}
			if c.Date != nil {
				d := clock.FormatDate(*c.Date)
				x.Date = &d
			}
			out.Items[i] = x
		}
		return out, nil
	})
}

// ListShareSummaries implements sharev1connect.ShareServiceHandler.
func (s *RPCServer) ListShareSummaries(ctx context.Context, _ *sharev1.ListShareSummariesRequest) (*sharev1.ListShareSummariesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*sharev1.ListShareSummariesResponse, error) {
		opts, err := s.uc.SummaryOptions(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &sharev1.ListShareSummariesResponse{Items: make([]*sharev1.SummaryOption, len(opts))}
		for i, o := range opts {
			out.Items[i] = &sharev1.SummaryOption{Kind: protoconv.Of[sharev1.SummaryKind](o.Kind), Key: o.Key, Label: o.Label}
		}
		return out, nil
	})
}
