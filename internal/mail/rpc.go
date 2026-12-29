package mail

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	mailv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/mail/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/mail/v1/mailv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pagex "github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.mail.v1.MailService for the web app (ARCH-V2 §7.3, Этап 6) over the
// same use cases as the REST Server, which stays until the web app has moved over; the Google
// consent start and callback stay plain HTTP. It is served on the Public server only (the
// browser's session, never an agent token), so an approved Gmail change is always the owner's own
// click in the app. Request shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct {
	uc   InboxUseCases
	link Linker
}

var _ mailv1connect.MailServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc InboxUseCases, link Linker) *RPCServer { return &RPCServer{uc: uc, link: link} }

// Register adds MailService to server.
func (s *RPCServer) Register(server *connect.Server) {
	mailv1connect.RegisterMailServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := errProblem(err)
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

// before reads an optional request day; zero when unset.
func before(s string) (time.Time, error) {
	d, err := clock.ParseOptionalDate(s)
	if err != nil || d == nil {
		return time.Time{}, apperr.Under("before", err)
	}
	return *d, nil
}

func view(v mailv1.EmailView) View {
	if v == mailv1.EmailView_EMAIL_VIEW_UNSPECIFIED {
		return ViewTriage
	}
	return View(protoconv.Short(v))
}

func strOpt(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func extractionToProto(x Extraction, sc scope.Scope) *mailv1.Extraction {
	out := &mailv1.Extraction{Id: x.ID.String(), Kind: protoconv.Of[mailv1.ExtractionKind](string(x.Kind)), Merchant: x.Merchant,
		Currency: strOpt(x.Currency), OccurredOn: dayOpt(x.OccurredOn), OrderRef: x.OrderRef, Items: make([]*mailv1.Item, len(x.Items)),
		DiscountCode: x.DiscountCode, DiscountText: x.DiscountText, ValidUntil: dayOpt(x.ValidUntil),
		Visibility: scope.VisibilityToProto(x.Visibility), IsMine: x.OwnerID == sc.UserID, OwnerName: x.OwnerName,
		LlmModel: strOpt(x.LLMModel), CreatedAt: timestamppb.New(x.CreatedAt)}
	if x.Total != nil {
		// REST's decimal string as stored, with REST's currency.
		out.Total = &commonv1.Money{Amount: *x.Total, Currency: deref(x.Currency)}
	}
	for i, it := range x.Items {
		out.Items[i] = &mailv1.Item{Desc: it.Desc, Amount: strOpt(it.Amount)}
		if it.Qty != nil {
			q := float64(float32(*it.Qty)) // REST's number is a float32
			out.Items[i].Qty = &q
		}
	}
	if src := x.sourceFor(sc); src != nil {
		out.Source = &mailv1.EmailSource{EmailId: src.EmailID.String(), Subject: src.Subject, From: src.from(),
			ReceivedAt: timestamppb.New(src.InternalAt), Documents: make([]*mailv1.SourceDocument, len(src.Documents))}
		for i, d := range src.Documents {
			out.Source.Documents[i] = &mailv1.SourceDocument{Id: d.ID.String(), Filename: d.Filename}
		}
	}
	return out
}

func extractionsToProto(xs []Extraction, sc scope.Scope) []*mailv1.Extraction {
	out := make([]*mailv1.Extraction, len(xs))
	for i, x := range xs {
		out[i] = extractionToProto(x, sc)
	}
	return out
}

func kindOf(e Email) *mailv1.EmailKind {
	if e.Kind == nil {
		return nil
	}
	k := protoconv.Of[mailv1.EmailKind](string(*e.Kind))
	return &k
}

func classifiedBy(e Email) *mailv1.ClassifiedBy {
	if e.ClassifiedBy == nil {
		return nil
	}
	b := protoconv.Of[mailv1.ClassifiedBy](string(*e.ClassifiedBy))
	return &b
}

func summaryToProto(e Email, sc scope.Scope) *mailv1.EmailSummary {
	return &mailv1.EmailSummary{Id: e.ID.String(), AccountEmail: e.AccountEmail, GmailUrl: gmailURL(e.AccountEmail, e.GmailID),
		FromName: e.FromName, FromAddr: e.FromAddr, Subject: e.Subject, Snippet: e.Snippet, ReceivedAt: timestamppb.New(e.InternalAt),
		Kind: kindOf(e), ClassifiedBy: classifiedBy(e), Labels: e.Labels, InInbox: e.inInbox(), Done: e.DoneAt != nil,
		Extractions: extractionsToProto(e.Extractions, sc)}
}

func actionToProto(a ActionRef) *mailv1.MailAction {
	add, remove := a.labels()
	return &mailv1.MailAction{Id: a.ID.String(), Kind: a.Kind, Status: protoconv.Of[mailv1.ActionStatus](a.Status), Add: add,
		Remove: remove, CreatedAt: timestamppb.New(a.CreatedAt)}
}

func detailToProto(e Email, sc scope.Scope) *mailv1.EmailDetail {
	out := &mailv1.EmailDetail{Id: e.ID.String(), AccountEmail: e.AccountEmail, GmailUrl: gmailURL(e.AccountEmail, e.GmailID),
		FromName: e.FromName, FromAddr: e.FromAddr, Subject: e.Subject, Snippet: e.Snippet, ReceivedAt: timestamppb.New(e.InternalAt),
		Kind: kindOf(e), ClassifiedBy: classifiedBy(e), Labels: e.Labels, InInbox: e.inInbox(), Done: e.DoneAt != nil,
		Extractions: extractionsToProto(e.Extractions, sc), BodyText: e.BodyText, To: e.ToAddrs, LlmModel: strOpt(e.LLMModel),
		Attachments: make([]*mailv1.Attachment, len(e.Attachments)), Actions: make([]*mailv1.MailAction, len(e.Actions))}
	for i, a := range e.Attachments {
		x := &mailv1.Attachment{Id: a.ID.String(), Filename: a.Filename, MimeType: a.MIMEType, SizeBytes: int32(a.SizeBytes)}
		if a.DocumentID != nil {
			id := a.DocumentID.String()
			x.DocumentId = &id
		}
		out.Attachments[i] = x
	}
	for i, a := range e.Actions {
		out.Actions[i] = actionToProto(a)
	}
	return out
}

func monthsToProto(ms []MonthCount) []*mailv1.MonthCount {
	out := make([]*mailv1.MonthCount, len(ms))
	for i, m := range ms {
		out[i] = &mailv1.MonthCount{Month: m.Month, Count: int32(m.Count)}
	}
	return out
}

func extractionFilter(kind mailv1.ExtractionKind, ls commonv1.ListScope) ExtractionFilter {
	return ExtractionFilter{Kind: ExtractionKind(protoconv.Short(kind)), Scope: ListScope(protoconv.Short(ls))}
}

// ---- Google ----

// GetGoogleAccount implements mailv1connect.MailServiceHandler.
func (s *RPCServer) GetGoogleAccount(ctx context.Context, _ *mailv1.GetGoogleAccountRequest) (*mailv1.GetGoogleAccountResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.GetGoogleAccountResponse, error) {
		out := &mailv1.GoogleAccount{Configured: s.link.Configured()}
		acc, err := s.link.Status(ctx, sc)
		if errors.Is(err, ErrNotFound) {
			return &mailv1.GetGoogleAccountResponse{Account: out}, nil
		}
		if err != nil {
			return nil, err
		}
		st, bs := protoconv.Of[mailv1.AccountStatus](string(acc.Status)), protoconv.Of[mailv1.BackfillStatus](string(acc.BackfillStatus))
		count := int32(acc.BackfillCount)
		out.Linked, out.Email, out.Status, out.BackfillStatus, out.BackfillCount = true, &acc.Email, &st, &bs, &count
		if acc.LastSyncAt != nil {
			out.LastSyncAt = timestamppb.New(*acc.LastSyncAt)
		}
		if acc.LastError != "" {
			out.LastError = &acc.LastError
		}
		for _, c := range grantedCapabilities(acc.Scopes) {
			out.Capabilities = append(out.Capabilities, protoconv.Of[mailv1.Capability](string(c)))
		}
		return &mailv1.GetGoogleAccountResponse{Account: out}, nil
	})
}

// DisconnectGoogle implements mailv1connect.MailServiceHandler.
func (s *RPCServer) DisconnectGoogle(ctx context.Context, _ *mailv1.DisconnectGoogleRequest) (*mailv1.DisconnectGoogleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.DisconnectGoogleResponse, error) {
		return &mailv1.DisconnectGoogleResponse{}, s.link.Disconnect(ctx, sc)
	})
}

// SyncGoogle implements mailv1connect.MailServiceHandler.
func (s *RPCServer) SyncGoogle(ctx context.Context, _ *mailv1.SyncGoogleRequest) (*mailv1.SyncGoogleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.SyncGoogleResponse, error) {
		return &mailv1.SyncGoogleResponse{}, s.uc.SyncNow(ctx, sc)
	})
}

// ---- inbox ----

// GetMailSummary implements mailv1connect.MailServiceHandler.
func (s *RPCServer) GetMailSummary(ctx context.Context, _ *mailv1.GetMailSummaryRequest) (*mailv1.GetMailSummaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.GetMailSummaryResponse, error) {
		c, err := s.uc.Counts(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &mailv1.GetMailSummaryResponse{Summary: &mailv1.MailSummary{Triage: int32(c.Triage), Receipts: int32(c.Receipts),
			Orders: int32(c.Orders), Offers: int32(c.Offers), Invoices: int32(c.Invoices)}}, nil
	})
}

// ListEmails implements mailv1connect.MailServiceHandler.
func (s *RPCServer) ListEmails(ctx context.Context, req *mailv1.ListEmailsRequest) (*mailv1.ListEmailsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.ListEmailsResponse, error) {
		b, err := before(req.GetBefore())
		if err != nil {
			return nil, err
		}
		page, err := s.uc.ListEmails(ctx, sc, view(req.GetView()), req.GetPageToken(), b, int(req.GetPageSize()))
		if err != nil {
			return nil, err
		}
		out := &mailv1.ListEmailsResponse{Items: make([]*mailv1.EmailSummary, len(page.Items)), Page: pagex.Info(page.NextCursor, 0, false)}
		for i, e := range page.Items {
			out.Items[i] = summaryToProto(e, sc)
		}
		return out, nil
	})
}

// ListEmailMonths implements mailv1connect.MailServiceHandler.
func (s *RPCServer) ListEmailMonths(ctx context.Context, req *mailv1.ListEmailMonthsRequest) (*mailv1.ListEmailMonthsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.ListEmailMonthsResponse, error) {
		ms, err := s.uc.EmailMonths(ctx, sc, view(req.GetView()))
		if err != nil {
			return nil, err
		}
		return &mailv1.ListEmailMonthsResponse{Items: monthsToProto(ms)}, nil
	})
}

// email runs a use case answering one of the caller's emails.
func (s *RPCServer) email(ctx context.Context, id string, fn func(sc scope.Scope, id uuid.UUID) (Email, error)) (*mailv1.EmailDetail, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.EmailDetail, error) {
		eid, err := parseID("id", id)
		if err != nil {
			return nil, err
		}
		e, err := fn(sc, eid)
		if err != nil {
			return nil, err
		}
		return detailToProto(e, sc), nil
	})
}

// GetEmail implements mailv1connect.MailServiceHandler.
func (s *RPCServer) GetEmail(ctx context.Context, req *mailv1.GetEmailRequest) (*mailv1.GetEmailResponse, error) {
	e, err := s.email(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Email, error) { return s.uc.GetEmail(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &mailv1.GetEmailResponse{Email: e}, nil
}

// GetEmailHtml implements mailv1connect.MailServiceHandler: what the frame of the message will
// show, never the HTML itself.
func (s *RPCServer) GetEmailHtml(ctx context.Context, req *mailv1.GetEmailHtmlRequest) (*mailv1.GetEmailHtmlResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	return call(ctx, func(sc scope.Scope) (*mailv1.GetEmailHtmlResponse, error) {
		b, err := s.uc.EmailHTML(ctx, sc, id, false)
		if err != nil {
			return nil, err
		}
		return &mailv1.GetEmailHtmlResponse{HasHtml: b.HTML != "", RemoteImages: int32(min(b.RemoteImages, 1<<20)), //nolint:gosec // bounded
			Height: int32(b.Height)}, nil //nolint:gosec // bounded by maxHeightGuess
	})
}

// SetEmailDone implements mailv1connect.MailServiceHandler.
func (s *RPCServer) SetEmailDone(ctx context.Context, req *mailv1.SetEmailDoneRequest) (*mailv1.SetEmailDoneResponse, error) {
	e, err := s.email(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Email, error) {
		return s.uc.SetDone(ctx, sc, id, req.GetDone())
	})
	if err != nil {
		return nil, err
	}
	return &mailv1.SetEmailDoneResponse{Email: e}, nil
}

// RequestEmailAction implements mailv1connect.MailServiceHandler.
func (s *RPCServer) RequestEmailAction(ctx context.Context, req *mailv1.RequestEmailActionRequest) (*mailv1.RequestEmailActionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.RequestEmailActionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		r, err := actionRequest(req.GetKind(), req.GetAdd(), req.GetRemove(), req.GetApprove())
		if err != nil {
			return nil, err
		}
		a, err := s.uc.RequestAction(ctx, sc, id, r)
		if err != nil {
			return nil, err
		}
		return &mailv1.RequestEmailActionResponse{Action: actionToProto(a)}, nil
	})
}

// RevertEmailAction implements mailv1connect.MailServiceHandler.
func (s *RPCServer) RevertEmailAction(ctx context.Context, req *mailv1.RevertEmailActionRequest) (*mailv1.RevertEmailActionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.RevertEmailActionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &mailv1.RevertEmailActionResponse{}, s.uc.RevertAction(ctx, sc, id)
	})
}

// ListExtractions implements mailv1connect.MailServiceHandler.
func (s *RPCServer) ListExtractions(ctx context.Context, req *mailv1.ListExtractionsRequest) (*mailv1.ListExtractionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.ListExtractionsResponse, error) {
		f := extractionFilter(req.GetKind(), req.GetScope())
		var err error
		if f.Before, err = before(req.GetBefore()); err != nil {
			return nil, err
		}
		f.Cursor, f.Limit = req.GetPageToken(), int(req.GetPageSize())
		page, err := s.uc.ListExtractions(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		return &mailv1.ListExtractionsResponse{Items: extractionsToProto(page.Items, sc), Page: pagex.Info(page.NextCursor, 0, false)}, nil
	})
}

// ListExtractionMonths implements mailv1connect.MailServiceHandler.
func (s *RPCServer) ListExtractionMonths(ctx context.Context, req *mailv1.ListExtractionMonthsRequest) (*mailv1.ListExtractionMonthsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.ListExtractionMonthsResponse, error) {
		ms, err := s.uc.ExtractionMonths(ctx, sc, extractionFilter(req.GetKind(), req.GetScope()))
		if err != nil {
			return nil, err
		}
		return &mailv1.ListExtractionMonthsResponse{Items: monthsToProto(ms)}, nil
	})
}

// extraction runs a use case answering one extraction the caller sees.
func (s *RPCServer) extraction(ctx context.Context, id string, fn func(sc scope.Scope, id uuid.UUID) (Extraction, error)) (*mailv1.Extraction, error) {
	return call(ctx, func(sc scope.Scope) (*mailv1.Extraction, error) {
		xid, err := parseID("id", id)
		if err != nil {
			return nil, err
		}
		x, err := fn(sc, xid)
		if err != nil {
			return nil, err
		}
		return extractionToProto(x, sc), nil
	})
}

// GetExtraction implements mailv1connect.MailServiceHandler.
func (s *RPCServer) GetExtraction(ctx context.Context, req *mailv1.GetExtractionRequest) (*mailv1.GetExtractionResponse, error) {
	x, err := s.extraction(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Extraction, error) {
		return s.uc.GetExtraction(ctx, sc, id)
	})
	if err != nil {
		return nil, err
	}
	return &mailv1.GetExtractionResponse{Extraction: x}, nil
}

// UpdateExtraction implements mailv1connect.MailServiceHandler.
func (s *RPCServer) UpdateExtraction(ctx context.Context, req *mailv1.UpdateExtractionRequest) (*mailv1.UpdateExtractionResponse, error) {
	x, err := s.extraction(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Extraction, error) {
		v, err := scope.VisibilityFromProto(req.GetVisibility())
		if err != nil {
			return Extraction{}, apperr.Under("visibility", err)
		}
		return s.uc.ShareExtraction(ctx, sc, id, v)
	})
	if err != nil {
		return nil, err
	}
	return &mailv1.UpdateExtractionResponse{Extraction: x}, nil
}
