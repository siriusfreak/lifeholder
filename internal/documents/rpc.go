package documents

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	documentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1/documentsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	pagex "github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.documents.v1.DocumentService for the web app (ARCH-V2 §7.3, Этап 6) over
// the same use cases as the REST Server, which stays until the web app has moved over. The file
// bytes stay on the REST Server's plain HTTP routes (ARCH-V2 §2.5). Request shapes are
// protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct {
	uc     UseCases
	paper  PaperUseCases
	duplex DuplexUseCases
	bulk   BulkUseCases
	loc    *time.Location
}

var _ documentsv1connect.DocumentServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over what NewServer serves (the paper and duplex work
// when uc has them, the household zone when uc has one) and the bulk edit of BulkHandler when uc
// has it (the Service does).
func NewRPCServer(uc UseCases) *RPCServer {
	srv := NewServer(uc, 0)
	bulk, _ := uc.(BulkUseCases)
	return &RPCServer{uc: srv.uc, paper: srv.paper, duplex: srv.duplex, bulk: bulk, loc: srv.loc}
}

// Register adds DocumentService to server.
func (s *RPCServer) Register(server *connect.Server) {
	documentsv1connect.RegisterDocumentServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := duplexProblem(err)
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

// withID is call for a request naming one record by its id.
func withID[R any](ctx context.Context, id string, fn func(sc scope.Scope, id uuid.UUID) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		u, err := parseID("id", id)
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, u)
	})
}

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func idStr(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func dateStr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func int32Opt(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}

func ints32(v []int) []int32 {
	out := make([]int32, len(v))
	for i, x := range v {
		out[i] = int32(x)
	}
	return out
}

func ints(v []int32) []int {
	out := make([]int, len(v))
	for i, x := range v {
		out[i] = int(x)
	}
	return out
}

// ContentURL is where a document's file is served (plain HTTP, ARCH-V2 §2.5).
func ContentURL(id uuid.UUID) string { return "/api/documents/" + id.String() + "/content" }

// toProto is the RPC form of d (viewOf says what it shows to the caller).
func toProto(d Document, sc scope.Scope, loc *time.Location) *documentsv1.Document {
	v := viewOf(d, sc, loc)
	out := &documentsv1.Document{Id: d.ID.String(), OwnerId: d.OwnerID.String(), IsMine: d.OwnerID == sc.UserID,
		Visibility: scope.VisibilityToProto(d.Visibility), Title: d.Title, Label: d.Label(), Filename: d.Filename, MimeType: d.MIMEType,
		SizeBytes: d.SizeBytes, Sha256: hex.EncodeToString(d.SHA256), Source: protoconv.Of[documentsv1.Source](string(d.Source)), SourceKey: string(d.Source),
		Status: protoconv.Of[documentsv1.DocumentStatus](string(d.Status)), DocType: d.DocType, Issuer: d.Issuer,
		DocumentDate: dateStr(d.DocumentDate), Summary: d.Summary, Currency: d.Currency, TaxCategory: d.TaxCategory,
		EffectiveDate: clock.FormatDate(v.Effective), DateSource: documentsv1.DateSource_DATE_SOURCE_DOCUMENT, Copies: int32(v.Copies),
		ExtractionProvider: d.ExtractionProvider, ExtractionModel: d.ExtractionModel, CreatedAt: timestamppb.New(d.CreatedAt),
		UpdatedAt: timestamppb.New(d.UpdatedAt), ExtractedAt: ts(d.ExtractedAt), SupersedesId: idStr(d.SupersedesID),
		SupersededBy: idStr(d.SupersededBy), OriginalLocation: d.OriginalLocation, HasOriginal: v.HasOriginal, PdfUnlocked: v.Unlocked,
		PageCount: int32Opt(d.PageCount), ContentUrl: ContentURL(d.ID)}
	if v.Imported {
		out.DateSource = documentsv1.DateSource_DATE_SOURCE_IMPORTED
	}
	if d.Total != nil {
		cur := "EUR"
		if d.Currency != nil && *d.Currency != "" {
			cur = *d.Currency
		}
		out.Total = pmoney.ToProto(pmoney.New(d.Total.Round(2), cur))
	}
	for _, p := range d.Snippet {
		out.Snippet = append(out.Snippet, &documentsv1.SnippetPart{Text: p.Text, Hit: p.Hit})
	}
	if v.Extracted != nil {
		if st, err := structpb.NewStruct(v.Extracted); err == nil {
			out.Extracted = st
		}
	}
	if d.PagesState != nil {
		st := protoconv.Of[documentsv1.PagesState](*d.PagesState)
		out.PagesState = &st
	}
	if p := v.Proposal; p != nil {
		x := &documentsv1.PageProposal{Pages: int32(p.Pages), Drop: ints32(p.Drop), Blank: ints32(p.Blank),
			Source: protoconv.Of[documentsv1.PageProposalSource](p.Source), CreatedAt: timestamppb.New(p.CreatedAt)}
		if p.Provider != "" {
			x.Provider, x.Model = &p.Provider, &p.Model
		}
		for _, part := range p.Parts {
			x.Parts = append(x.Parts, &documentsv1.PagePart{Pages: ints32(part.Pages), Title: nonEmptyPtr(part.Title),
				Sender: nonEmptyPtr(part.Sender), Date: nonEmptyPtr(part.Date)})
		}
		out.PagesProposal = x
	}
	if f := v.EPC; f != nil {
		e := &documentsv1.Epc{Version: f.Version, Bic: nonEmptyPtr(f.BIC), Name: f.Name, Iban: f.IBAN, Purpose: nonEmptyPtr(f.Purpose),
			Reference: nonEmptyPtr(f.Reference), Text: nonEmptyPtr(f.Text), Info: nonEmptyPtr(f.Info),
			FoundIn: protoconv.Of[documentsv1.EpcFoundIn](string(f.Source))}
		if f.Amount != nil {
			e.Amount = pmoney.ToProto(pmoney.New(f.Amount.Round(2), "EUR"))
		}
		if f.Page > 0 {
			p := int32(f.Page)
			e.Page = &p
		}
		out.Epc = e
	}
	if v.Duplex != nil {
		out.Duplex = &documentsv1.DocumentDuplex{PairId: v.Duplex.PairID.String(), Role: protoconv.Of[documentsv1.DuplexRole](v.Duplex.Role),
			State: protoconv.Of[documentsv1.DuplexState](v.Duplex.State)}
	}
	return out
}

func (s *RPCServer) docs(ds []Document, sc scope.Scope) []*documentsv1.Document {
	out := make([]*documentsv1.Document, len(ds))
	for i, d := range ds {
		out[i] = toProto(d, sc, s.loc)
	}
	return out
}

func versionsToProto(vs []Version) []*documentsv1.Version {
	out := make([]*documentsv1.Version, len(vs))
	for i, v := range vs {
		out[i] = &documentsv1.Version{Id: v.ID.String(), Title: v.Title, Issuer: v.Issuer, DocType: v.DocType, DocumentDate: dateStr(v.Date),
			CreatedAt: timestamppb.New(v.CreatedAt), OriginalLocation: v.OriginalLocation, Current: v.Current}
		if v.Source != "" {
			src := protoconv.Of[documentsv1.VersionSource](v.Source)
			out[i].Source = &src
		}
	}
	return out
}

func passwordToProto(p PDFPassword) *documentsv1.PdfPassword {
	return &documentsv1.PdfPassword{Id: p.ID.String(), Label: p.Label, SenderMatch: p.SenderMatch, UsedCount: int32(p.UsedCount),
		LastUsedAt: ts(p.LastUsedAt), CreatedAt: timestamppb.New(p.CreatedAt)}
}

func pairToProto(p DuplexPair) *documentsv1.DuplexPair {
	out := &documentsv1.DuplexPair{Id: p.ID.String(), Order: protoconv.Of[documentsv1.DuplexOrder](p.Order),
		Confidence: protoconv.Of[documentsv1.DuplexConfidence](p.Confidence), DropBacks: ints32(p.DropBacks), RotateBacks: ints32(p.RotateBacks),
		State: protoconv.Of[documentsv1.DuplexState](p.State), Origin: protoconv.Of[documentsv1.DuplexOrigin](p.Origin), Pages: int32(p.Pages),
		PairScore: int32(p.PairScore), OrderScore: int32(p.OrderScore), MergedId: idStr(p.MergedID), CreatedAt: timestamppb.New(p.CreatedAt)}
	for _, sg := range p.Signals {
		x := &documentsv1.DuplexSignal{Code: sg.Code, Points: int32(sg.Points)}
		if sg.Order != "" {
			o := protoconv.Of[documentsv1.DuplexOrder](sg.Order)
			x.Order = &o
		}
		out.Signals = append(out.Signals, x)
	}
	for _, r := range p.Sequence() {
		x := &documentsv1.DuplexPage{Src: protoconv.Of[documentsv1.DuplexPageSrc](r.Src), Page: int32(r.Page)}
		if r.Rotate != 0 {
			rot := int32(r.Rotate)
			x.Rotate = &rot
		}
		out.Sequence = append(out.Sequence, x)
	}
	doc := func(d *PairDoc) *documentsv1.DuplexPairDoc {
		if d == nil {
			return nil
		}
		return &documentsv1.DuplexPairDoc{Id: d.ID.String(), Title: d.Title, Filename: d.Filename, PageCount: int32(d.PageCount),
			Sha256: d.SHA256, Status: protoconv.Of[documentsv1.DocumentStatus](string(d.Status))}
	}
	out.Fronts, out.Backs = doc(p.Fronts), doc(p.Backs)
	return out
}

func profileToProto(p ScanProfile) *documentsv1.ScanProfile {
	out := &documentsv1.ScanProfile{Enabled: p.Enabled, FilenamePattern: p.FilenamePattern, TsLayout: p.TSLayout, WindowS: int32(p.WindowS),
		CreatedWindowS: int32(p.CreatedWindowS), OrderPrior: protoconv.Of[documentsv1.DuplexOrder](p.OrderPrior), AutoMerge: p.AutoMerge,
		Accepted: int32(p.Accepted), Flipped: int32(p.Flipped), AutoMergeReady: p.AutoMergeReady(), Stored: p.Stored}
	for _, src := range p.Sources {
		out.Sources = append(out.Sources, protoconv.Of[documentsv1.Source](string(src)))
		out.SourceKeys = append(out.SourceKeys, string(src))
	}
	return out
}

func lineageToProto(ls []LineageLink) []*documentsv1.LineageLink {
	out := make([]*documentsv1.LineageLink, len(ls))
	for i, l := range ls {
		out[i] = &documentsv1.LineageLink{Id: l.ID.String(), Title: l.Title, Role: protoconv.Of[documentsv1.LineageRole](l.Role),
			Status: protoconv.Of[documentsv1.DocumentStatus](string(l.Status)), PageCount: int32Opt(l.Pages)}
	}
	return out
}

func facetsToProto(in []Facet) []*documentsv1.Facet {
	out := make([]*documentsv1.Facet, len(in))
	for i, f := range in {
		out[i] = &documentsv1.Facet{Value: f.Value, Count: int32(f.Count)}
	}
	return out
}

// ListDocuments implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) ListDocuments(ctx context.Context, req *documentsv1.ListDocumentsRequest) (*documentsv1.ListDocumentsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.ListDocumentsResponse, error) {
		ls, err := scope.ListScopeFromProto(req.GetScope())
		if err != nil {
			return nil, apperr.Under("scope", err)
		}
		p := listParams{Scope: ls, Source: protoconv.Short(req.GetSource()), Status: protoconv.Short(req.GetStatus()),
			Visibility: protoconv.Short(req.GetVisibility()), DocType: protoconv.Short(req.GetType()), Sort: protoconv.Short(req.GetSort()),
			Query: req.GetQ(), Merchant: req.GetMerchant(), Tax: req.GetTax(), AmountMin: req.AmountMin, AmountMax: req.AmountMax,
			CurrentOnly: req.GetCurrentOnly(), Cursor: req.GetPageToken(), Limit: pagex.Size(req.GetPageSize())}
		for _, d := range []struct {
			field, in string
			out       **time.Time
		}{{"from", req.GetFrom(), &p.From}, {"to", req.GetTo(), &p.To}} {
			if d.in == "" {
				continue
			}
			t, err := clock.ParseDate(d.in)
			if err != nil {
				return nil, apperr.Field(d.field, "lifeholder.iso_date", "must be a date YYYY-MM-DD")
			}
			*d.out = &t
		}
		f, err := p.filter()
		if err != nil {
			return nil, err
		}
		pg, err := s.uc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		return &documentsv1.ListDocumentsResponse{Items: s.docs(pg.Items, sc), Page: pagex.Info(pg.NextCursor, pg.Total, false)}, nil
	})
}

// GetDocumentFacets implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) GetDocumentFacets(ctx context.Context, req *documentsv1.GetDocumentFacetsRequest) (*documentsv1.GetDocumentFacetsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.GetDocumentFacetsResponse, error) {
		ls, err := scope.ListScopeFromProto(req.GetScope())
		if err != nil {
			return nil, apperr.Under("scope", err)
		}
		f, err := s.uc.Facets(ctx, sc, ListScope(ls))
		if err != nil {
			return nil, err
		}
		return &documentsv1.GetDocumentFacetsResponse{Merchants: facetsToProto(f.Merchants), Types: facetsToProto(f.DocTypes),
			TaxCategories: facetsToProto(f.TaxCategories)}, nil
	})
}

// GetDocument implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) GetDocument(ctx context.Context, req *documentsv1.GetDocumentRequest) (*documentsv1.GetDocumentResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.GetDocumentResponse, error) {
		d, copies, err := s.uc.Detail(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := toProto(d, sc, s.loc)
		for _, c := range copies {
			out.Duplicates = append(out.Duplicates, &documentsv1.DocumentCopy{Id: c.ID.String(), Title: c.Title, Filename: c.Filename,
				Source: protoconv.Of[documentsv1.Source](string(c.Source)), SizeBytes: c.SizeBytes, CreatedAt: timestamppb.New(c.CreatedAt),
				SourceKey: string(c.Source)})
		}
		return &documentsv1.GetDocumentResponse{Document: out}, nil
	})
}

// UpdateDocument implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) UpdateDocument(ctx context.Context, req *documentsv1.UpdateDocumentRequest) (*documentsv1.UpdateDocumentResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.UpdateDocumentResponse, error) {
		p := Patch{Title: req.Title, OriginalLocation: req.OriginalLocation}
		if req.Visibility != nil {
			v, err := scope.VisibilityFromProto(req.GetVisibility())
			if err != nil {
				return nil, apperr.Under("visibility", err)
			}
			p.Visibility = &v
		}
		d, err := s.uc.Update(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &documentsv1.UpdateDocumentResponse{Document: toProto(d, sc, s.loc)}, nil
	})
}

// DeleteDocument implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DeleteDocument(ctx context.Context, req *documentsv1.DeleteDocumentRequest) (*documentsv1.DeleteDocumentResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.DeleteDocumentResponse, error) {
		return &documentsv1.DeleteDocumentResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// ListRelatedDocumentRecords implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) ListRelatedDocumentRecords(ctx context.Context, req *documentsv1.ListRelatedDocumentRecordsRequest) (*documentsv1.ListRelatedDocumentRecordsResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.ListRelatedDocumentRecordsResponse, error) {
		rel, err := s.uc.Related(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &documentsv1.ListRelatedDocumentRecordsResponse{Items: make([]*documentsv1.Related, len(rel))}
		for i, r := range rel {
			out.Items[i] = &documentsv1.Related{Kind: r.Kind, Id: r.ID.String(), Title: r.Title, Url: r.URL,
				Visibility: scope.VisibilityToProto(r.Visibility), Role: relatedRole(r)}
		}
		return out, nil
	})
}

// GetDocumentVersions implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) GetDocumentVersions(ctx context.Context, req *documentsv1.GetDocumentVersionsRequest) (*documentsv1.GetDocumentVersionsResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.GetDocumentVersionsResponse, error) {
		v, err := s.uc.Versions(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &documentsv1.GetDocumentVersionsResponse{Chain: versionsToProto(v.Chain), Candidates: versionsToProto(v.Candidates)}
		if v.KeepOriginal != "" {
			k := protoconv.Of[documentsv1.KeepOriginal](v.KeepOriginal)
			out.KeepOriginal = &k
		}
		return out, nil
	})
}

// DetectDocumentVersions implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DetectDocumentVersions(ctx context.Context, _ *documentsv1.DetectDocumentVersionsRequest) (*documentsv1.DetectDocumentVersionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.DetectDocumentVersionsResponse, error) {
		n, err := s.uc.DetectVersions(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &documentsv1.DetectDocumentVersionsResponse{Changed: int32(n)}, nil
	})
}

// SetDocumentSupersedes implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) SetDocumentSupersedes(ctx context.Context, req *documentsv1.SetDocumentSupersedesRequest) (*documentsv1.SetDocumentSupersedesResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.SetDocumentSupersedesResponse, error) {
		var older *uuid.UUID
		if req.OlderId != nil {
			o, err := parseID("older_id", req.GetOlderId())
			if err != nil {
				return nil, err
			}
			older = &o
		}
		d, err := s.uc.SetSupersedes(ctx, sc, id, older)
		if err != nil {
			return nil, err
		}
		return &documentsv1.SetDocumentSupersedesResponse{Document: toProto(d, sc, s.loc)}, nil
	})
}

// ListPdfPasswords implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) ListPdfPasswords(ctx context.Context, _ *documentsv1.ListPdfPasswordsRequest) (*documentsv1.ListPdfPasswordsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.ListPdfPasswordsResponse, error) {
		ps, err := s.paper.PDFPasswords(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &documentsv1.ListPdfPasswordsResponse{Configured: s.paper.PDFPasswordsConfigured(), Items: make([]*documentsv1.PdfPassword, len(ps))}
		for i, p := range ps {
			out.Items[i] = passwordToProto(p)
		}
		return out, nil
	})
}

// AddPdfPassword implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) AddPdfPassword(ctx context.Context, req *documentsv1.AddPdfPasswordRequest) (*documentsv1.AddPdfPasswordResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.AddPdfPasswordResponse, error) {
		p, n, err := s.paper.AddPDFPassword(ctx, sc, NewPDFPassword{Label: req.GetLabel(), SenderMatch: req.GetSenderMatch(), Password: req.GetPassword()})
		if err != nil {
			return nil, err
		}
		return &documentsv1.AddPdfPasswordResponse{Password: passwordToProto(p), Retried: int32(n)}, nil
	})
}

// DeletePdfPassword implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DeletePdfPassword(ctx context.Context, req *documentsv1.DeletePdfPasswordRequest) (*documentsv1.DeletePdfPasswordResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.DeletePdfPasswordResponse, error) {
		return &documentsv1.DeletePdfPasswordResponse{}, s.paper.DeletePDFPassword(ctx, sc, id)
	})
}

// one runs a use case answering one document by the request's id.
func one[R any](s *RPCServer, ctx context.Context, id string, fn func(sc scope.Scope, id uuid.UUID) (Document, error),
	wrap func(*documentsv1.Document) R) (R, error) {
	return withID(ctx, id, func(sc scope.Scope, id uuid.UUID) (R, error) {
		d, err := fn(sc, id)
		if err != nil {
			var zero R
			return zero, err
		}
		return wrap(toProto(d, sc, s.loc)), nil
	})
}

// DetectDocumentPages implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DetectDocumentPages(ctx context.Context, req *documentsv1.DetectDocumentPagesRequest) (*documentsv1.DetectDocumentPagesResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) { return s.paper.DetectPages(ctx, sc, id) },
		func(d *documentsv1.Document) *documentsv1.DetectDocumentPagesResponse {
			return &documentsv1.DetectDocumentPagesResponse{Document: d}
		})
}

// AcceptDocumentPages implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) AcceptDocumentPages(ctx context.Context, req *documentsv1.AcceptDocumentPagesRequest) (*documentsv1.AcceptDocumentPagesResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.AcceptDocumentPagesResponse, error) {
		plan := PagePlan{Parts: make([]PagePart, len(req.GetParts())), Drop: ints(req.GetDrop()), SHA256: req.GetSha256()}
		for i, p := range req.GetParts() {
			plan.Parts[i] = PagePart{Pages: ints(p.GetPages()), Title: p.GetTitle()}
		}
		res, err := s.paper.AcceptPages(ctx, sc, id, plan)
		if err != nil {
			return nil, err
		}
		return &documentsv1.AcceptDocumentPagesResponse{Source: toProto(res.Source, sc, s.loc), Documents: s.docs(res.Children, sc)}, nil
	})
}

// DismissDocumentPages implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DismissDocumentPages(ctx context.Context, req *documentsv1.DismissDocumentPagesRequest) (*documentsv1.DismissDocumentPagesResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) { return s.paper.DismissPages(ctx, sc, id) },
		func(d *documentsv1.Document) *documentsv1.DismissDocumentPagesResponse {
			return &documentsv1.DismissDocumentPagesResponse{Document: d}
		})
}

// RotateDocumentPages implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) RotateDocumentPages(ctx context.Context, req *documentsv1.RotateDocumentPagesRequest) (*documentsv1.RotateDocumentPagesResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) {
		return s.paper.RotatePages(ctx, sc, id, ints(req.GetPages()), int(req.GetDegrees()), req.GetSha256())
	}, func(d *documentsv1.Document) *documentsv1.RotateDocumentPagesResponse {
		return &documentsv1.RotateDocumentPagesResponse{Document: d}
	})
}

// DeleteDocumentPages implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DeleteDocumentPages(ctx context.Context, req *documentsv1.DeleteDocumentPagesRequest) (*documentsv1.DeleteDocumentPagesResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) {
		return s.paper.DeletePages(ctx, sc, id, ints(req.GetPages()), req.GetSha256())
	}, func(d *documentsv1.Document) *documentsv1.DeleteDocumentPagesResponse {
		return &documentsv1.DeleteDocumentPagesResponse{Document: d}
	})
}

// MergeDocuments implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) MergeDocuments(ctx context.Context, req *documentsv1.MergeDocumentsRequest) (*documentsv1.MergeDocumentsResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) {
		other, err := parseID("other_id", req.GetOtherId())
		if err != nil {
			return Document{}, err
		}
		return s.paper.Merge(ctx, sc, id, other)
	}, func(d *documentsv1.Document) *documentsv1.MergeDocumentsResponse {
		return &documentsv1.MergeDocumentsResponse{Document: d}
	})
}

// ReactivateDocument implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) ReactivateDocument(ctx context.Context, req *documentsv1.ReactivateDocumentRequest) (*documentsv1.ReactivateDocumentResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) { return s.paper.Reactivate(ctx, sc, id) },
		func(d *documentsv1.Document) *documentsv1.ReactivateDocumentResponse {
			return &documentsv1.ReactivateDocumentResponse{Document: d}
		})
}

// RestoreDocumentOriginal implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) RestoreDocumentOriginal(ctx context.Context, req *documentsv1.RestoreDocumentOriginalRequest) (*documentsv1.RestoreDocumentOriginalResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) { return s.paper.RestoreOriginal(ctx, sc, id) },
		func(d *documentsv1.Document) *documentsv1.RestoreDocumentOriginalResponse {
			return &documentsv1.RestoreDocumentOriginalResponse{Document: d}
		})
}

// RetryDocumentExtraction implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) RetryDocumentExtraction(ctx context.Context, req *documentsv1.RetryDocumentExtractionRequest) (*documentsv1.RetryDocumentExtractionResponse, error) {
	return one(s, ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Document, error) { return s.paper.RetryExtraction(ctx, sc, id) },
		func(d *documentsv1.Document) *documentsv1.RetryDocumentExtractionResponse {
			return &documentsv1.RetryDocumentExtractionResponse{Document: d}
		})
}

// GetDocumentLineage implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) GetDocumentLineage(ctx context.Context, req *documentsv1.GetDocumentLineageRequest) (*documentsv1.GetDocumentLineageResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.GetDocumentLineageResponse, error) {
		l, err := s.paper.LineageOf(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &documentsv1.GetDocumentLineageResponse{From: lineageToProto(l.From), Made: lineageToProto(l.Made)}, nil
	})
}

// ListDuplexPairs implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) ListDuplexPairs(ctx context.Context, req *documentsv1.ListDuplexPairsRequest) (*documentsv1.ListDuplexPairsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.ListDuplexPairsResponse, error) {
		ps, err := s.duplex.DuplexPairs(ctx, sc, protoconv.Short(req.GetState()))
		if err != nil {
			return nil, err
		}
		out := &documentsv1.ListDuplexPairsResponse{Items: make([]*documentsv1.DuplexPair, len(ps))}
		for i, p := range ps {
			out.Items[i] = pairToProto(p)
		}
		return out, nil
	})
}

// CreateDuplexPair implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) CreateDuplexPair(ctx context.Context, req *documentsv1.CreateDuplexPairRequest) (*documentsv1.CreateDuplexPairResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.CreateDuplexPairResponse, error) {
		fronts, err := parseID("fronts_id", req.GetFrontsId())
		if err != nil {
			return nil, err
		}
		backs, err := parseID("backs_id", req.GetBacksId())
		if err != nil {
			return nil, err
		}
		p, err := s.duplex.CreateDuplex(ctx, sc, fronts, backs, OriginManual)
		if err != nil {
			return nil, err
		}
		return &documentsv1.CreateDuplexPairResponse{Pair: pairToProto(*p)}, nil
	})
}

// AcceptDuplexPair implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) AcceptDuplexPair(ctx context.Context, req *documentsv1.AcceptDuplexPairRequest) (*documentsv1.AcceptDuplexPairResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.AcceptDuplexPairResponse, error) {
		// Unset lists keep the pair's proposal (the blank backs dropped, the upside-down ones turned).
		plan := DuplexPlan{Order: protoconv.Short(req.GetOrder()), FrontsSHA: req.GetFrontsSha256(), BacksSHA: req.GetBacksSha256()}
		if req.DropBacks != nil {
			plan.DropBacks = ints(req.GetDropBacks().GetPages())
		}
		if req.RotateBacks != nil {
			plan.RotateBacks = ints(req.GetRotateBacks().GetPages())
		}
		d, created, err := s.duplex.MergeDuplex(ctx, sc, id, plan)
		if err != nil {
			return nil, err
		}
		return &documentsv1.AcceptDuplexPairResponse{Document: toProto(d, sc, s.loc), Created: created}, nil
	})
}

// DismissDuplexPair implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DismissDuplexPair(ctx context.Context, req *documentsv1.DismissDuplexPairRequest) (*documentsv1.DismissDuplexPairResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.DismissDuplexPairResponse, error) {
		p, err := s.duplex.DismissDuplex(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &documentsv1.DismissDuplexPairResponse{Pair: pairToProto(p)}, nil
	})
}

// UndoDuplexPair implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) UndoDuplexPair(ctx context.Context, req *documentsv1.UndoDuplexPairRequest) (*documentsv1.UndoDuplexPairResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.UndoDuplexPairResponse, error) {
		ds, err := s.duplex.UndoDuplex(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &documentsv1.UndoDuplexPairResponse{Items: s.docs(ds, sc)}, nil
	})
}

// DetectDocumentDuplex implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) DetectDocumentDuplex(ctx context.Context, req *documentsv1.DetectDocumentDuplexRequest) (*documentsv1.DetectDocumentDuplexResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*documentsv1.DetectDocumentDuplexResponse, error) {
		return &documentsv1.DetectDocumentDuplexResponse{}, s.duplex.DetectDuplex(ctx, sc, id)
	})
}

// GetScanProfile implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) GetScanProfile(ctx context.Context, _ *documentsv1.GetScanProfileRequest) (*documentsv1.GetScanProfileResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.GetScanProfileResponse, error) {
		p, err := s.duplex.ScanProfileOf(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &documentsv1.GetScanProfileResponse{Profile: profileToProto(p)}, nil
	})
}

// PutScanProfile implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) PutScanProfile(ctx context.Context, req *documentsv1.PutScanProfileRequest) (*documentsv1.PutScanProfileResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.PutScanProfileResponse, error) {
		in := ScanProfile{Enabled: req.GetEnabled(), FilenamePattern: req.GetFilenamePattern(), TSLayout: req.GetTsLayout(),
			WindowS: int(req.GetWindowS()), CreatedWindowS: int(req.GetCreatedWindowS()), OrderPrior: protoconv.Short(req.GetOrderPrior()),
			AutoMerge: req.GetAutoMerge()}
		for _, src := range req.GetSources() {
			in.Sources = append(in.Sources, Source(protoconv.Short(src)))
		}
		p, err := s.duplex.SaveScanProfile(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &documentsv1.PutScanProfileResponse{Profile: profileToProto(p)}, nil
	})
}

// BulkUpdateDocuments implements documentsv1connect.DocumentServiceHandler.
func (s *RPCServer) BulkUpdateDocuments(ctx context.Context, req *documentsv1.BulkUpdateDocumentsRequest) (*documentsv1.BulkUpdateDocumentsResponse, error) {
	if s.bulk == nil {
		// NewRPCServer over use cases without the bulk edit (the Service has it).
		return nil, connect.NewError(connect.CodeUnimplemented, "documents: bulk edit is not served")
	}
	return call(ctx, func(sc scope.Scope) (*documentsv1.BulkUpdateDocumentsResponse, error) {
		ids := make([]uuid.UUID, len(req.GetIds()))
		for i, raw := range req.GetIds() {
			id, err := parseID("ids", raw)
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		p := BulkPatch{OriginalLocation: req.OriginalLocation}
		if req.Visibility != nil {
			v, err := scope.VisibilityFromProto(req.GetVisibility())
			if err != nil {
				return nil, apperr.Under("visibility", err)
			}
			p.Visibility = &v
		}
		r, err := s.bulk.BulkUpdate(ctx, sc, ids, p)
		if err != nil {
			return nil, err
		}
		return &documentsv1.BulkUpdateDocumentsResponse{Matched: int32(r.Matched), Changed: int32(r.Changed),
			Unchanged: int32(r.Unchanged), Forbidden: int32(r.Forbidden), Missing: int32(r.Missing)}, nil
	})
}
