package inventory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/inventory/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, sc scope.Scope, withGone bool) (ItemList, error)
	Create(ctx context.Context, sc scope.Scope, in ItemInput) (Item, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in ItemInput) (Item, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Item, error)
	AddAttachment(ctx context.Context, sc scope.Scope, id, docID uuid.UUID, role string) (Item, error)
	DeleteAttachment(ctx context.Context, sc scope.Scope, id, attID uuid.UUID) error
	Candidates(ctx context.Context, sc scope.Scope, min decimal.Decimal) ([]Candidate, error)
	Import(ctx context.Context, sc scope.Scope, choices []ImportChoice) (int, int, error)
	Hausrat(ctx context.Context, sc scope.Scope) (HausratView, error)
	SaveHausrat(ctx context.Context, sc scope.Scope, in HausratInput) (HausratView, error)
	SetPrivateShare(ctx context.Context, sc scope.Scope, share bool) (HausratView, error)
	ClaimPack(ctx context.Context, sc scope.Scope, ids []uuid.UUID, room string) (ClaimPack, error)
	WriteClaimZip(ctx context.Context, sc scope.Scope, w io.Writer, p ClaimPack) error
}

// Server implements the generated strict server.
type Server struct {
	uc  UseCases
	now func() time.Time
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(svc *Service) *Server {
	return &Server{uc: svc, now: func() time.Time { return svc.today() }}
}

// Mount registers the inventory routes under /api on mux behind mw plus a body limit.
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
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "forbidden", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ---- mapping ----

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	d := date(*t)
	return &d
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := civil(d.Time)
	return &t
}

func money(d decimal.Decimal) string { return d.StringFixed(2) }

func moneyPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := money(*d)
	return &s
}

func parseAmount(s *string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, fmt.Errorf("%w: amount", ErrInvalid)
	}
	return &d, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (s *Server) itemToAPI(it Item, sc scope.Scope) api.Item {
	out := api.Item{Id: it.ID, Mine: it.OwnerID == sc.UserID, Visibility: apicommon.Visibility(it.Visibility), Name: it.Name,
		Room: it.Room, Category: api.Category(it.Category), Valuable: it.Valuable, Quantity: it.Quantity, Merchant: it.Merchant,
		Brand: it.Brand, Model: it.Model, SerialNo: it.SerialNo, PurchasedOn: datePtr(it.PurchasedOn),
		PurchasePrice: moneyPtr(it.PurchasePrice), ReplacementValue: moneyPtr(it.ReplacementValue), Value: money(it.Value()),
		Total: money(it.Total()), WarrantyUntil: datePtr(it.WarrantyUntil), GarantieUntil: datePtr(it.GarantieUntil),
		WarrantyActive: it.WarrantyActive(s.now()), Notes: it.Notes, SourceKind: api.SourceKind(it.SourceKind), OrderReturned: it.OrderReturned,
		DisposedOn: datePtr(it.DisposedOn), Attachments: make([]api.Attachment, 0, len(it.Attachments)), CreatedAt: it.CreatedAt}
	if it.WarrantySource != "" {
		ws := api.ItemWarrantySource(it.WarrantySource)
		out.WarrantySource = &ws
	}
	for _, a := range it.Attachments {
		out.Attachments = append(out.Attachments, api.Attachment{Id: a.ID, DocumentId: a.DocumentID, Role: api.AttachmentRole(a.Role),
			Title: a.Title, MimeType: a.MIMEType, Auto: a.Auto, Mine: a.OwnerID == sc.UserID})
	}
	return out
}

func itemInput(b *api.ItemInput) (ItemInput, error) {
	if b == nil {
		return ItemInput{}, ErrInvalid
	}
	in := ItemInput{Name: b.Name, Room: deref(b.Room), Valuable: b.Valuable, Merchant: deref(b.Merchant), Brand: deref(b.Brand),
		Model: deref(b.Model), SerialNo: deref(b.SerialNo), Notes: deref(b.Notes), PurchasedOn: fromDate(b.PurchasedOn),
		WarrantyUntil: fromDate(b.WarrantyUntil), GarantieUntil: fromDate(b.GarantieUntil), DisposedOn: fromDate(b.DisposedOn)}
	if b.Category != nil {
		in.Category = Category(*b.Category)
	}
	if b.Quantity != nil {
		in.Quantity = *b.Quantity
		if in.Quantity == 0 {
			return in, fmt.Errorf("%w: quantity", ErrInvalid)
		}
	}
	if b.Visibility != nil {
		in.Visibility = scope.Visibility(*b.Visibility)
	}
	var err error
	if in.PurchasePrice, err = parseAmount(b.PurchasePrice); err != nil {
		return in, err
	}
	in.ReplacementValue, err = parseAmount(b.ReplacementValue)
	return in, err
}

func (s *Server) hausratToAPI(v HausratView) api.Hausrat {
	st, t, a := v.Settings, v.Totals, v.Assessment
	out := api.Hausrat{Configured: st.Configured, InsuredSum: moneyPtr(st.InsuredSum), SumDocumentId: st.SumDocumentID,
		AreaDocumentId: st.AreaDocumentID, PerM2: money(st.PerM2), Verzicht: st.Verzicht,
		ValuablesCapPct: money(st.ValuablesCapPct), ContractId: st.ContractID, InsuranceId: st.InsuranceID,
		ItemsCount: t.ItemsCount, HouseholdTotal: money(t.HouseholdTotal), SharedPrivateTotal: money(t.SharedPrivateTotal),
		SharedPrivateMembers: t.SharedPrivateMembers, OwnPrivateTotal: money(t.OwnPrivateTotal), OwnPrivateCount: t.OwnPrivateCount,
		OwnSharePrivate: t.OwnSharePrivate, Total: money(t.Total()), ValuablesTotal: money(t.Valuables()),
		RecommendedSum: moneyPtr(a.Recommended), SuggestedSum: moneyPtr(a.Suggested),
		Findings: make([]api.Finding, 0, len(a.Findings)), Policies: make([]api.Policy, 0, len(v.Policies)),
		Suggestions: make([]api.Suggestion, 0, len(v.Suggestions))}
	out.LivingAreaM2, out.Ratio = livingArea(st.LivingArea), ratio(a.Ratio)
	for _, f := range a.Findings {
		out.Findings = append(out.Findings, api.Finding{Code: api.FindingCode(f.Code), Severity: api.FindingSeverity(f.Severity),
			Amount: moneyPtr(f.Amount), Limit: moneyPtr(f.Limit)})
	}
	for _, p := range v.Policies {
		out.Policies = append(out.Policies, api.Policy{Id: p.ID, Kind: api.PolicyKind(p.Kind), Name: p.Name, Insurer: p.Insurer,
			Yearly: moneyPtr(p.Yearly), NumberTail: p.NumberTail, Documents: len(p.DocumentIDs), Linked: p.Linked})
	}
	for _, g := range v.Suggestions {
		out.Suggestions = append(out.Suggestions, api.Suggestion{Field: api.SuggestionField(g.Field), Value: suggestionValue(g),
			DocumentId: g.DocumentID, Source: g.Source})
	}
	return out
}

func candidateToAPI(c Candidate, sc scope.Scope) api.Candidate {
	cat := api.Category(c.Category)
	return api.Candidate{Key: c.Key, Kind: api.CandidateKind(c.Kind), Name: c.Name, Merchant: c.Merchant,
		PurchasedOn: datePtr(c.Day), Price: moneyPtr(c.Price), Quantity: c.Quantity, Visibility: apicommon.Visibility(c.Visibility),
		SharedPayment: c.SharedPayment, WarrantyUntil: datePtr(c.WarrantyUntil), GarantieUntil: datePtr(c.GarantieUntil),
		Category: &cat, Documents: len(c.DocumentIDs), Mine: c.OwnerID == sc.UserID}
}

// ---- handlers ----

// ListInventoryItems implements api.StrictServerInterface.
func (s *Server) ListInventoryItems(ctx context.Context, req api.ListInventoryItemsRequestObject) (api.ListInventoryItemsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var l ItemList
		if l, err = s.uc.List(ctx, sc, req.Params.Disposed != nil && *req.Params.Disposed); err == nil {
			out := api.ItemList{Items: make([]api.Item, 0, len(l.Items)), Rooms: l.Rooms, Count: l.Count, Total: money(l.Total),
				ValuablesTotal: money(l.Valuables), Unvalued: l.Unvalued}
			if out.Rooms == nil {
				out.Rooms = []string{}
			}
			for _, it := range l.Items {
				out.Items = append(out.Items, s.itemToAPI(it, sc))
			}
			return api.ListInventoryItems200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListInventoryItemsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateInventoryItem implements api.StrictServerInterface.
func (s *Server) CreateInventoryItem(ctx context.Context, req api.CreateInventoryItemRequestObject) (api.CreateInventoryItemResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in ItemInput
		if in, err = itemInput(req.Body); err == nil {
			var it Item
			if it, err = s.uc.Create(ctx, sc, in); err == nil {
				return api.CreateInventoryItem201JSONResponse(s.itemToAPI(it, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateInventoryItemdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateInventoryItem implements api.StrictServerInterface.
func (s *Server) UpdateInventoryItem(ctx context.Context, req api.UpdateInventoryItemRequestObject) (api.UpdateInventoryItemResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in ItemInput
		if in, err = itemInput(req.Body); err == nil {
			var it Item
			if it, err = s.uc.Update(ctx, sc, req.Id, in); err == nil {
				return api.UpdateInventoryItem200JSONResponse(s.itemToAPI(it, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateInventoryItemdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteInventoryItem implements api.StrictServerInterface.
func (s *Server) DeleteInventoryItem(ctx context.Context, req api.DeleteInventoryItemRequestObject) (api.DeleteInventoryItemResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteInventoryItem204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteInventoryItemdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetInventoryItemVisibility implements api.StrictServerInterface.
func (s *Server) SetInventoryItemVisibility(ctx context.Context, req api.SetInventoryItemVisibilityRequestObject) (api.SetInventoryItemVisibilityResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var it Item
		if it, err = s.uc.SetVisibility(ctx, sc, req.Id, scope.Visibility(req.Body.Visibility)); err == nil {
			return api.SetInventoryItemVisibility200JSONResponse(s.itemToAPI(it, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetInventoryItemVisibilitydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddInventoryAttachment implements api.StrictServerInterface.
func (s *Server) AddInventoryAttachment(ctx context.Context, req api.AddInventoryAttachmentRequestObject) (api.AddInventoryAttachmentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var it Item
		if it, err = s.uc.AddAttachment(ctx, sc, req.Id, req.Body.DocumentId, string(req.Body.Role)); err == nil {
			return api.AddInventoryAttachment201JSONResponse(s.itemToAPI(it, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddInventoryAttachmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteInventoryAttachment implements api.StrictServerInterface.
func (s *Server) DeleteInventoryAttachment(ctx context.Context, req api.DeleteInventoryAttachmentRequestObject) (api.DeleteInventoryAttachmentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteAttachment(ctx, sc, req.Id, req.AttachmentId); err == nil {
			return api.DeleteInventoryAttachment204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteInventoryAttachmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// defaultCandidateMin is the smallest price per piece offered by default (EUR).
const defaultCandidateMin = 50

// ListInventoryCandidates implements api.StrictServerInterface.
func (s *Server) ListInventoryCandidates(ctx context.Context, req api.ListInventoryCandidatesRequestObject) (api.ListInventoryCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		min := int64(defaultCandidateMin)
		if req.Params.Min != nil {
			min = int64(*req.Params.Min)
		}
		var cs []Candidate
		if cs, err = s.uc.Candidates(ctx, sc, decimal.NewFromInt(min)); err == nil {
			out := api.CandidateList{Items: make([]api.Candidate, 0, len(cs))}
			for _, c := range cs {
				out.Items = append(out.Items, candidateToAPI(c, sc))
			}
			return api.ListInventoryCandidates200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListInventoryCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ImportInventoryCandidates implements api.StrictServerInterface.
func (s *Server) ImportInventoryCandidates(ctx context.Context, req api.ImportInventoryCandidatesRequestObject) (api.ImportInventoryCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		choices := make([]ImportChoice, 0, len(req.Body.Items))
		for _, it := range req.Body.Items {
			ch := ImportChoice{Key: it.Key, Room: deref(it.Room)}
			if it.Visibility != nil {
				ch.Visibility = scope.Visibility(*it.Visibility)
			}
			choices = append(choices, ch)
		}
		var created, skipped int
		if created, skipped, err = s.uc.Import(ctx, sc, choices); err == nil {
			return api.ImportInventoryCandidates200JSONResponse(api.ImportResult{Created: created, Skipped: skipped}), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ImportInventoryCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetInventoryHausrat implements api.StrictServerInterface.
func (s *Server) GetInventoryHausrat(ctx context.Context, _ api.GetInventoryHausratRequestObject) (api.GetInventoryHausratResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var v HausratView
		if v, err = s.uc.Hausrat(ctx, sc); err == nil {
			return api.GetInventoryHausrat200JSONResponse(s.hausratToAPI(v)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetInventoryHausratdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveInventoryHausrat implements api.StrictServerInterface.
func (s *Server) SaveInventoryHausrat(ctx context.Context, req api.SaveInventoryHausratRequestObject) (api.SaveInventoryHausratResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		in := HausratInput{SumDocumentID: b.SumDocumentId, AreaDocumentID: b.AreaDocumentId, Verzicht: b.Verzicht,
			ContractID: b.ContractId, InsuranceID: b.InsuranceId}
		for _, f := range []struct {
			src *string
			dst **decimal.Decimal
		}{{b.InsuredSum, &in.InsuredSum}, {b.LivingAreaM2, &in.LivingArea}, {b.PerM2, &in.PerM2},
			{b.ValuablesCapPct, &in.ValuablesCapPct}} {
			if err == nil {
				*f.dst, err = parseAmount(f.src)
			}
		}
		if err == nil {
			var v HausratView
			if v, err = s.uc.SaveHausrat(ctx, sc, in); err == nil {
				return api.SaveInventoryHausrat200JSONResponse(s.hausratToAPI(v)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveInventoryHausratdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetInventoryPrivateShare implements api.StrictServerInterface.
func (s *Server) SetInventoryPrivateShare(ctx context.Context, req api.SetInventoryPrivateShareRequestObject) (api.SetInventoryPrivateShareResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var v HausratView
		if v, err = s.uc.SetPrivateShare(ctx, sc, req.Body.Share); err == nil {
			return api.SetInventoryPrivateShare200JSONResponse(s.hausratToAPI(v)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetInventoryPrivateSharedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func idsOf(p *api.Ids) []uuid.UUID {
	if p == nil {
		return nil
	}
	return *p
}

// claimHTML serves the list inline (for printing to PDF) under the default CSP.
type claimHTML struct{ body []byte }

// VisitInventoryClaimPackHtmlResponse implements api.InventoryClaimPackHtmlResponseObject.
func (c claimHTML) VisitInventoryClaimPackHtmlResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(c.body)
	return err
}

// InventoryClaimPackHtml implements api.StrictServerInterface.
func (s *Server) InventoryClaimPackHtml(ctx context.Context, req api.InventoryClaimPackHtmlRequestObject) (api.InventoryClaimPackHtmlResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var p ClaimPack
		if p, err = s.uc.ClaimPack(ctx, sc, idsOf(req.Params.Ids), deref(req.Params.Room)); err == nil {
			var buf bytes.Buffer
			if err := WriteClaimHTML(&buf, p); err != nil {
				return nil, err
			}
			return claimHTML{body: buf.Bytes()}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.InventoryClaimPackHtmldefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// claimZip streams the archive; an error after the first byte can only cut the download short.
type claimZip struct {
	ctx  context.Context
	sc   scope.Scope
	uc   UseCases
	pack ClaimPack
}

// VisitInventoryClaimPackZipResponse implements api.InventoryClaimPackZipResponseObject.
func (c claimZip) VisitInventoryClaimPackZipResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q",
		"schadenaufstellung-hausrat-"+c.pack.Created.Format("2006-01-02")+".zip"))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	return c.uc.WriteClaimZip(c.ctx, c.sc, w, c.pack)
}

// InventoryClaimPackZip implements api.StrictServerInterface.
func (s *Server) InventoryClaimPackZip(ctx context.Context, req api.InventoryClaimPackZipRequestObject) (api.InventoryClaimPackZipResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var p ClaimPack
		if p, err = s.uc.ClaimPack(ctx, sc, idsOf(req.Params.Ids), deref(req.Params.Room)); err == nil {
			return claimZip{ctx: ctx, sc: sc, uc: s.uc, pack: p}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.InventoryClaimPackZipdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
