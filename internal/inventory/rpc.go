package inventory

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	invv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/inventory/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/inventory/v1/inventoryv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.inventory.v1.InventoryService for the web app (ARCH-V2 §7.3, Этап 4)
// over the same use cases as the REST Server, which stays until the web app has moved over; the
// claim pack stays a REST download. Request shapes are protovalidate's; errors carry the codes of
// REST's problems.
type RPCServer struct {
	uc  UseCases
	now func() time.Time
}

var _ inventoryv1connect.InventoryServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(svc *Service) *RPCServer {
	return &RPCServer{uc: svc, now: func() time.Time { return svc.today() }}
}

// Register adds InventoryService to server.
func (s *RPCServer) Register(server *connect.Server) {
	inventoryv1connect.RegisterInventoryServiceHandler(server, s)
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

// withID is call for a request on one item: its id parsed first.
func withID[R any](ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, id)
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

func parseOptionalID(field string, s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := parseID(field, *s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func parseOptionalDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseOptionalDate(*s)
	if err != nil || d == nil {
		return nil, apperr.Under(field, err)
	}
	c := civil(*d)
	return &c, nil
}

// euros is an amount in euros with two decimals, as REST writes it.
func euros(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func eurosOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return euros(*d)
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func idOpt(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func visibilityOf(v scope.Visibility) commonv1.Visibility {
	return protoconv.Of[commonv1.Visibility](string(v))
}

func (s *RPCServer) itemToProto(it Item, sc scope.Scope) *invv1.Item {
	out := &invv1.Item{Id: it.ID.String(), Mine: it.OwnerID == sc.UserID, Visibility: visibilityOf(it.Visibility), Name: it.Name,
		Room: it.Room, Category: protoconv.Of[invv1.Category](string(it.Category)), Valuable: it.Valuable, Quantity: int32(it.Quantity),
		Merchant: it.Merchant, Brand: it.Brand, Model: it.Model, SerialNo: it.SerialNo, PurchasedOn: dayOpt(it.PurchasedOn),
		PurchasePrice: eurosOpt(it.PurchasePrice), ReplacementValue: eurosOpt(it.ReplacementValue), Value: euros(it.Value()), Total: euros(it.Total()),
		WarrantyUntil: dayOpt(it.WarrantyUntil), GarantieUntil: dayOpt(it.GarantieUntil), WarrantyActive: it.WarrantyActive(s.now()),
		Notes: it.Notes, SourceKind: protoconv.Of[invv1.SourceKind](it.SourceKind), OrderReturned: it.OrderReturned,
		DisposedOn: dayOpt(it.DisposedOn), Attachments: make([]*invv1.Attachment, len(it.Attachments)), CreatedAt: timestamppb.New(it.CreatedAt)}
	if it.WarrantySource != "" {
		ws := protoconv.Of[invv1.WarrantySource](it.WarrantySource)
		out.WarrantySource = &ws
	}
	for i, a := range it.Attachments {
		out.Attachments[i] = &invv1.Attachment{Id: a.ID.String(), DocumentId: a.DocumentID.String(), Role: protoconv.Of[invv1.AttachmentRole](a.Role),
			Title: a.Title, MimeType: a.MIMEType, Auto: a.Auto, Mine: a.OwnerID == sc.UserID}
	}
	return out
}

func hausratToProto(v HausratView) *invv1.Hausrat {
	st, t, a := v.Settings, v.Totals, v.Assessment
	out := &invv1.Hausrat{Configured: st.Configured, InsuredSum: eurosOpt(st.InsuredSum), SumDocumentId: idOpt(st.SumDocumentID),
		LivingAreaM2: livingArea(st.LivingArea), AreaDocumentId: idOpt(st.AreaDocumentID), PerM2: money(st.PerM2), Verzicht: st.Verzicht,
		ValuablesCapPct: money(st.ValuablesCapPct), ContractId: idOpt(st.ContractID), InsuranceId: idOpt(st.InsuranceID),
		ItemsCount: int32(t.ItemsCount), HouseholdTotal: euros(t.HouseholdTotal), SharedPrivateTotal: euros(t.SharedPrivateTotal),
		SharedPrivateMembers: int32(t.SharedPrivateMembers), OwnPrivateTotal: euros(t.OwnPrivateTotal), OwnPrivateCount: int32(t.OwnPrivateCount),
		OwnSharePrivate: t.OwnSharePrivate, Total: euros(t.Total()), ValuablesTotal: euros(t.Valuables()), RecommendedSum: eurosOpt(a.Recommended),
		SuggestedSum: eurosOpt(a.Suggested), Ratio: ratio(a.Ratio), Findings: make([]*invv1.Finding, len(a.Findings)),
		Policies: make([]*invv1.Policy, len(v.Policies)), Suggestions: make([]*invv1.Suggestion, len(v.Suggestions))}
	for i, f := range a.Findings {
		out.Findings[i] = &invv1.Finding{Code: protoconv.Of[invv1.FindingCode](f.Code), Severity: protoconv.Of[invv1.FindingSeverity](f.Severity),
			Amount: eurosOpt(f.Amount), Limit: eurosOpt(f.Limit)}
	}
	for i, p := range v.Policies {
		out.Policies[i] = &invv1.Policy{Id: p.ID.String(), Kind: protoconv.Of[invv1.PolicyKind](p.Kind), Name: p.Name, Insurer: p.Insurer,
			Yearly: eurosOpt(p.Yearly), NumberTail: p.NumberTail, Documents: int32(len(p.DocumentIDs)), Linked: p.Linked}
	}
	for i, g := range v.Suggestions {
		out.Suggestions[i] = &invv1.Suggestion{Field: protoconv.Of[invv1.SuggestionField](g.Field), Value: suggestionValue(g),
			DocumentId: g.DocumentID.String(), Source: g.Source}
	}
	return out
}

func candidateToProto(c Candidate, sc scope.Scope) *invv1.Candidate {
	out := &invv1.Candidate{Key: c.Key, Kind: protoconv.Of[invv1.CandidateKind](c.Kind), Name: c.Name, Merchant: c.Merchant,
		PurchasedOn: dayOpt(c.Day), Price: eurosOpt(c.Price), Quantity: int32(c.Quantity), Visibility: visibilityOf(c.Visibility),
		SharedPayment: c.SharedPayment, WarrantyUntil: dayOpt(c.WarrantyUntil), GarantieUntil: dayOpt(c.GarantieUntil),
		Documents: int32(len(c.DocumentIDs)), Mine: c.OwnerID == sc.UserID}
	if c.Category != "" {
		cat := protoconv.Of[invv1.Category](string(c.Category))
		out.Category = &cat
	}
	return out
}

func itemInputOf(b *invv1.ItemFields) (ItemInput, error) {
	if b == nil {
		return ItemInput{}, ErrInvalid
	}
	in := ItemInput{Name: b.GetName(), Room: b.GetRoom(), Category: Category(protoconv.Short(b.GetCategory())), Valuable: b.Valuable,
		Quantity: int(b.GetQuantity()), Merchant: b.GetMerchant(), Brand: b.GetBrand(), Model: b.GetModel(), SerialNo: b.GetSerialNo(),
		Notes: b.GetNotes(), Visibility: scope.Visibility(protoconv.Short(b.GetVisibility()))}
	if b.Quantity != nil && in.Quantity == 0 {
		return in, ErrInvalid
	}
	var err error
	for _, d := range []struct {
		field string
		src   *string
		dst   **time.Time
	}{{"item.purchased_on", b.PurchasedOn, &in.PurchasedOn}, {"item.warranty_until", b.WarrantyUntil, &in.WarrantyUntil},
		{"item.garantie_until", b.GarantieUntil, &in.GarantieUntil}, {"item.disposed_on", b.DisposedOn, &in.DisposedOn}} {
		if *d.dst, err = parseOptionalDay(d.field, d.src); err != nil {
			return in, err
		}
	}
	if in.PurchasePrice, err = parseAmount(b.PurchasePrice); err != nil {
		return in, err
	}
	in.ReplacementValue, err = parseAmount(b.ReplacementValue)
	return in, err
}

// answer runs a use case that answers with an item.
func (s *RPCServer) answer(ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (Item, error)) (*invv1.Item, error) {
	return withID(ctx, rawID, func(sc scope.Scope, id uuid.UUID) (*invv1.Item, error) {
		it, err := fn(sc, id)
		if err != nil {
			return nil, err
		}
		return s.itemToProto(it, sc), nil
	})
}

// ListInventoryItems implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) ListInventoryItems(ctx context.Context, req *invv1.ListInventoryItemsRequest) (*invv1.ListInventoryItemsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.ListInventoryItemsResponse, error) {
		l, err := s.uc.List(ctx, sc, req.GetDisposed())
		if err != nil {
			return nil, err
		}
		out := &invv1.ListInventoryItemsResponse{Items: make([]*invv1.Item, len(l.Items)), Rooms: l.Rooms, Count: int32(l.Count),
			Total: euros(l.Total), ValuablesTotal: euros(l.Valuables), Unvalued: int32(l.Unvalued)}
		for i, it := range l.Items {
			out.Items[i] = s.itemToProto(it, sc)
		}
		return out, nil
	})
}

// CreateInventoryItem implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) CreateInventoryItem(ctx context.Context, req *invv1.CreateInventoryItemRequest) (*invv1.CreateInventoryItemResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.CreateInventoryItemResponse, error) {
		in, err := itemInputOf(req.GetItem())
		if err != nil {
			return nil, err
		}
		it, err := s.uc.Create(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &invv1.CreateInventoryItemResponse{Item: s.itemToProto(it, sc)}, nil
	})
}

// UpdateInventoryItem implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) UpdateInventoryItem(ctx context.Context, req *invv1.UpdateInventoryItemRequest) (*invv1.UpdateInventoryItemResponse, error) {
	it, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Item, error) {
		in, err := itemInputOf(req.GetItem())
		if err != nil {
			return Item{}, err
		}
		return s.uc.Update(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &invv1.UpdateInventoryItemResponse{Item: it}, nil
}

// DeleteInventoryItem implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) DeleteInventoryItem(ctx context.Context, req *invv1.DeleteInventoryItemRequest) (*invv1.DeleteInventoryItemResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*invv1.DeleteInventoryItemResponse, error) {
		return &invv1.DeleteInventoryItemResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// SetInventoryItemVisibility implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) SetInventoryItemVisibility(ctx context.Context, req *invv1.SetInventoryItemVisibilityRequest) (*invv1.SetInventoryItemVisibilityResponse, error) {
	it, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Item, error) {
		return s.uc.SetVisibility(ctx, sc, id, scope.Visibility(protoconv.Short(req.GetVisibility())))
	})
	if err != nil {
		return nil, err
	}
	return &invv1.SetInventoryItemVisibilityResponse{Item: it}, nil
}

// AddInventoryAttachment implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) AddInventoryAttachment(ctx context.Context, req *invv1.AddInventoryAttachmentRequest) (*invv1.AddInventoryAttachmentResponse, error) {
	it, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Item, error) {
		doc, err := parseID("document_id", req.GetDocumentId())
		if err != nil {
			return Item{}, err
		}
		return s.uc.AddAttachment(ctx, sc, id, doc, protoconv.Short(req.GetRole()))
	})
	if err != nil {
		return nil, err
	}
	return &invv1.AddInventoryAttachmentResponse{Item: it}, nil
}

// DeleteInventoryAttachment implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) DeleteInventoryAttachment(ctx context.Context, req *invv1.DeleteInventoryAttachmentRequest) (*invv1.DeleteInventoryAttachmentResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*invv1.DeleteInventoryAttachmentResponse, error) {
		att, err := parseID("attachment_id", req.GetAttachmentId())
		if err != nil {
			return nil, err
		}
		return &invv1.DeleteInventoryAttachmentResponse{}, s.uc.DeleteAttachment(ctx, sc, id, att)
	})
}

// ListInventoryCandidates implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) ListInventoryCandidates(ctx context.Context, req *invv1.ListInventoryCandidatesRequest) (*invv1.ListInventoryCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.ListInventoryCandidatesResponse, error) {
		min := int64(defaultCandidateMin)
		if req.Min != nil {
			min = int64(req.GetMin())
		}
		cs, err := s.uc.Candidates(ctx, sc, decimal.NewFromInt(min))
		if err != nil {
			return nil, err
		}
		out := &invv1.ListInventoryCandidatesResponse{Items: make([]*invv1.Candidate, len(cs))}
		for i, c := range cs {
			out.Items[i] = candidateToProto(c, sc)
		}
		return out, nil
	})
}

// ImportInventoryCandidates implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) ImportInventoryCandidates(ctx context.Context, req *invv1.ImportInventoryCandidatesRequest) (*invv1.ImportInventoryCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.ImportInventoryCandidatesResponse, error) {
		choices := make([]ImportChoice, len(req.GetItems()))
		for i, it := range req.GetItems() {
			choices[i] = ImportChoice{Key: it.GetKey(), Room: it.GetRoom(), Visibility: scope.Visibility(protoconv.Short(it.GetVisibility()))}
		}
		created, skipped, err := s.uc.Import(ctx, sc, choices)
		if err != nil {
			return nil, err
		}
		return &invv1.ImportInventoryCandidatesResponse{Created: int32(created), Skipped: int32(skipped)}, nil
	})
}

// GetInventoryHausrat implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) GetInventoryHausrat(ctx context.Context, _ *invv1.GetInventoryHausratRequest) (*invv1.GetInventoryHausratResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.GetInventoryHausratResponse, error) {
		v, err := s.uc.Hausrat(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &invv1.GetInventoryHausratResponse{Hausrat: hausratToProto(v)}, nil
	})
}

// SaveInventoryHausrat implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) SaveInventoryHausrat(ctx context.Context, req *invv1.SaveInventoryHausratRequest) (*invv1.SaveInventoryHausratResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.SaveInventoryHausratResponse, error) {
		in := HausratInput{Verzicht: req.GetVerzicht()}
		var err error
		for _, x := range []struct {
			field string
			src   *string
			dst   **uuid.UUID
		}{{"sum_document_id", req.SumDocumentId, &in.SumDocumentID}, {"area_document_id", req.AreaDocumentId, &in.AreaDocumentID},
			{"contract_id", req.ContractId, &in.ContractID}, {"insurance_id", req.InsuranceId, &in.InsuranceID}} {
			if *x.dst, err = parseOptionalID(x.field, x.src); err != nil {
				return nil, err
			}
		}
		for _, f := range []struct {
			src *string
			dst **decimal.Decimal
		}{{req.InsuredSum, &in.InsuredSum}, {req.LivingAreaM2, &in.LivingArea}, {req.PerM2, &in.PerM2},
			{req.ValuablesCapPct, &in.ValuablesCapPct}} {
			if *f.dst, err = parseAmount(f.src); err != nil {
				return nil, err
			}
		}
		v, err := s.uc.SaveHausrat(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &invv1.SaveInventoryHausratResponse{Hausrat: hausratToProto(v)}, nil
	})
}

// SetInventoryPrivateShare implements inventoryv1connect.InventoryServiceHandler.
func (s *RPCServer) SetInventoryPrivateShare(ctx context.Context, req *invv1.SetInventoryPrivateShareRequest) (*invv1.SetInventoryPrivateShareResponse, error) {
	return call(ctx, func(sc scope.Scope) (*invv1.SetInventoryPrivateShareResponse, error) {
		v, err := s.uc.SetPrivateShare(ctx, sc, req.GetShare())
		if err != nil {
			return nil, err
		}
		return &invv1.SetInventoryPrivateShareResponse{Hausrat: hausratToProto(v)}, nil
	})
}
