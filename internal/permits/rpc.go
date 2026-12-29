package permits

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	permitsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1/permitsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.permits.v1.PermitsService for the web app (ARCH-V2 §7.3, Этап 6) over
// the same use cases as the REST Server, which stays until the web app has moved over. Request
// shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct {
	uc  UseCases
	now func() time.Time
}

var _ permitsv1connect.PermitsServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc, now: time.Now} }

// Register adds PermitsService to server.
func (s *RPCServer) Register(server *connect.Server) {
	permitsv1connect.RegisterPermitsServiceHandler(server, s)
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

func parseIDOpt(field string, s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := parseID(field, *s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// days reads optional request days as REST does (civil days; "" is unset).
func days(fields map[string]string) (map[string]*time.Time, error) {
	out := make(map[string]*time.Time, len(fields))
	for f, v := range fields {
		d, err := clock.ParseOptionalDate(v)
		if err != nil {
			return nil, apperr.Under(f, err)
		}
		if d != nil {
			c := civil(*d)
			d = &c
		}
		out[f] = d
	}
	return out, nil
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

func int32Opt(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}

func checksToProto(cs []Check) []*permitsv1.Check {
	out := make([]*permitsv1.Check, len(cs))
	for i, c := range cs {
		x := &permitsv1.Check{Key: c.Key, Ok: c.OK, Have: int32Opt(c.Have), Need: int32Opt(c.Need)}
		if c.Level != "" {
			l := c.Level
			x.Level = &l
		}
		out[i] = x
	}
	return out
}

func readinessToProto(r Readiness) *permitsv1.Readiness {
	a := r.Abroad
	out := &permitsv1.Readiness{Settled: r.Settled, Abroad: &permitsv1.Abroad{LimitMonths: int32(a.LimitMonths), LimitBasis: a.LimitBasis,
		DaysLast_12Months: int32(a.DaysLast12Months), DaysSinceStart: int32(a.DaysSinceStart), LongestDays: int32(a.LongestDays),
		TripsCounted: int32(a.TripsCounted), Proposed: int32(a.Proposed), CurrentTripId: idOpt(a.CurrentTripID),
		ReturnBy: dayOpt(a.ReturnBy)}}
	if c := r.Current; c != nil {
		k := protoconv.Of[permitsv1.DocKind](string(c.Kind))
		id := c.ID.String()
		out.CurrentKind, out.CurrentDocumentId, out.CurrentValidUntil = &k, &id, dayOpt(c.ValidUntil())
	}
	if s := r.NE; s != nil {
		out.Ne = &permitsv1.SettlementReadiness{Track: protoconv.Of[permitsv1.SettlementTrack](s.Track), Basis: s.Basis,
			Since: dayOpt(s.Since), RequiredMonths: int32(s.RequiredMonths), TitleMonths: int32(s.TitleMonths), RvMonths: int32(s.RVMonths),
			RvFromPayslips: int32(s.RVFromPayslips), ReadyOn: dayOpt(s.ReadyOn), Checks: checksToProto(s.Checks), Ready: s.Ready}
	}
	if n := r.Naturalisation; n != nil {
		out.Naturalisation = &permitsv1.NaturalisationReadiness{ResidenceStart: dayOpt(n.ResidenceStart),
			InterruptedBy: idOpt(n.InterruptedBy), ResidenceMonths: int32(n.ResidenceMonths), RequiredMonths: int32(n.RequiredMonths),
			ReadyOn: dayOpt(n.ReadyOn), Checks: checksToProto(n.Checks), Ready: n.Ready}
	}
	return out
}

func holderToProto(h Holder, r Readiness) *permitsv1.Holder {
	return &permitsv1.Holder{Id: h.ID.String(), Name: h.Name, IsSelf: h.IsSelf, Aliases: h.Aliases, ResidentSince: dayOpt(h.ResidentSince),
		BlueCardSince: dayOpt(h.BlueCardSince), GermanLevel: h.GermanLevel, TestPassedOn: dayOpt(h.TestPassedOn),
		LivelihoodOk: h.LivelihoodOK, RvMonthsManual: int32(h.RVMonthsManual), RvManualThrough: dayOpt(h.RVManualThrough),
		Readiness: readinessToProto(r)}
}

func documentToProto(v DocumentView) *permitsv1.Document {
	d := v.shown()
	return &permitsv1.Document{Id: d.ID.String(), HolderId: idOpt(d.HolderID), HolderName: d.HolderName, HolderHint: d.HolderHint,
		Kind: protoconv.Of[permitsv1.DocKind](string(d.Kind)), Title: d.Title, Country: d.Country, NumberTail: d.NumberTail,
		IssuedOn: dayOpt(d.IssuedOn), ExpiresOn: dayOpt(d.ExpiresOn), TitleValidUntil: dayOpt(d.TitleValidUntil), Unlimited: d.Unlimited,
		LegalBasis: d.LegalBasis, DocumentId: idOpt(d.DocumentID), Source: protoconv.Of[permitsv1.DocumentSource](d.Source),
		Status: protoconv.Of[permitsv1.ItemStatus](d.Status), Notes: d.Notes, Visibility: scope.VisibilityToProto(d.Visibility),
		IsMine: v.Mine, State: protoconv.Of[permitsv1.DocState](v.State), DueOn: dayOpt(v.DueOn)}
}

func tripToProto(t Trip, today time.Time) *permitsv1.Trip {
	return &permitsv1.Trip{Id: t.ID.String(), HolderId: t.HolderID.String(), LeftOn: clock.FormatDate(t.LeftOn),
		ReturnedOn: dayOpt(t.ReturnedOn), Destination: t.Destination, Source: protoconv.Of[permitsv1.TripSource](t.Source),
		Status: protoconv.Of[permitsv1.ItemStatus](t.Status), Days: int32(t.Days(today))}
}

func holderInputOf(in *permitsv1.HolderInput) (HolderInput, error) {
	ds, err := days(map[string]string{"holder.resident_since": in.GetResidentSince(), "holder.blue_card_since": in.GetBlueCardSince(),
		"holder.test_passed_on": in.GetTestPassedOn(), "holder.rv_manual_through": in.GetRvManualThrough()})
	if err != nil {
		return HolderInput{}, err
	}
	return HolderInput{Name: in.GetName(), ResidentSince: ds["holder.resident_since"], BlueCardSince: ds["holder.blue_card_since"],
		GermanLevel: in.GetGermanLevel(), TestPassedOn: ds["holder.test_passed_on"], LivelihoodOK: in.GetLivelihoodOk(),
		RVMonthsManual: int(in.GetRvMonthsManual()), RVManualThrough: ds["holder.rv_manual_through"]}, nil
}

func documentInputOf(in *permitsv1.DocumentInput) (DocumentInput, error) {
	holder, err := parseID("document.holder_id", in.GetHolderId())
	if err != nil {
		return DocumentInput{}, err
	}
	doc, err := parseIDOpt("document.document_id", in.DocumentId)
	if err != nil {
		return DocumentInput{}, err
	}
	ds, err := days(map[string]string{"document.issued_on": in.GetIssuedOn(), "document.expires_on": in.GetExpiresOn(),
		"document.title_valid_until": in.GetTitleValidUntil()})
	if err != nil {
		return DocumentInput{}, err
	}
	return DocumentInput{HolderID: holder, Kind: Kind(protoconv.Short(in.GetKind())), Title: in.GetTitle(), Country: in.GetCountry(),
		NumberTail: in.GetNumberTail(), IssuedOn: ds["document.issued_on"], ExpiresOn: ds["document.expires_on"],
		TitleValidUntil: ds["document.title_valid_until"], Unlimited: in.GetUnlimited(), LegalBasis: in.GetLegalBasis(), DocumentID: doc,
		Notes: in.GetNotes()}, nil
}

func tripInputOf(in *permitsv1.TripInput) (TripInput, error) {
	holder, err := parseID("trip.holder_id", in.GetHolderId())
	if err != nil {
		return TripInput{}, err
	}
	ds, err := days(map[string]string{"trip.left_on": in.GetLeftOn(), "trip.returned_on": in.GetReturnedOn()})
	if err != nil {
		return TripInput{}, err
	}
	if ds["trip.left_on"] == nil {
		return TripInput{}, apperr.Field("trip.left_on", clock.RuleRequired, "a date is required")
	}
	return TripInput{HolderID: holder, LeftOn: *ds["trip.left_on"], ReturnedOn: ds["trip.returned_on"], Destination: in.GetDestination(),
		StillAbroad: in.GetStillAbroad()}, nil
}

// GetPermitsOverview implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) GetPermitsOverview(ctx context.Context, _ *permitsv1.GetPermitsOverviewRequest) (*permitsv1.GetPermitsOverviewResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.GetPermitsOverviewResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &permitsv1.Overview{Today: clock.FormatDate(o.Today), Holders: make([]*permitsv1.Holder, len(o.Holders)),
			Documents: make([]*permitsv1.Document, len(o.Documents)), Shared: make([]*permitsv1.Document, len(o.Shared)),
			Trips: make([]*permitsv1.Trip, len(o.Trips)), Sources: make([]*permitsv1.Source, len(o.Sources))}
		for i, h := range o.Holders {
			out.Holders[i] = holderToProto(h.Holder, h.Readiness)
		}
		for i, d := range o.Documents {
			out.Documents[i] = documentToProto(d)
		}
		for i, d := range o.Shared {
			out.Shared[i] = documentToProto(d)
		}
		for i, t := range o.Trips {
			out.Trips[i] = tripToProto(t, o.Today)
		}
		for i, src := range o.Sources {
			out.Sources[i] = &permitsv1.Source{Key: src.Key, Label: src.Label, Url: src.URL}
		}
		return &permitsv1.GetPermitsOverviewResponse{Overview: out}, nil
	})
}

// AddPermitHolder implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) AddPermitHolder(ctx context.Context, req *permitsv1.AddPermitHolderRequest) (*permitsv1.AddPermitHolderResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.AddPermitHolderResponse, error) {
		in, err := holderInputOf(req.GetHolder())
		if err != nil {
			return nil, err
		}
		h, err := s.uc.AddHolder(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &permitsv1.AddPermitHolderResponse{Holder: holderToProto(h, s.uc.InitialReadiness(ctx, sc))}, nil
	})
}

// SavePermitHolder implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) SavePermitHolder(ctx context.Context, req *permitsv1.SavePermitHolderRequest) (*permitsv1.SavePermitHolderResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.SavePermitHolderResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		in, err := holderInputOf(req.GetHolder())
		if err != nil {
			return nil, err
		}
		h, err := s.uc.SaveHolder(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &permitsv1.SavePermitHolderResponse{Holder: holderToProto(h, s.uc.InitialReadiness(ctx, sc))}, nil
	})
}

// DeletePermitHolder implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) DeletePermitHolder(ctx context.Context, req *permitsv1.DeletePermitHolderRequest) (*permitsv1.DeletePermitHolderResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.DeletePermitHolderResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &permitsv1.DeletePermitHolderResponse{}, s.uc.DeleteHolder(ctx, sc, id)
	})
}

// AddPermitDocument implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) AddPermitDocument(ctx context.Context, req *permitsv1.AddPermitDocumentRequest) (*permitsv1.AddPermitDocumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.AddPermitDocumentResponse, error) {
		in, err := documentInputOf(req.GetDocument())
		if err != nil {
			return nil, err
		}
		d, err := s.uc.AddDocument(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &permitsv1.AddPermitDocumentResponse{Document: documentToProto(d)}, nil
	})
}

// SavePermitDocument implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) SavePermitDocument(ctx context.Context, req *permitsv1.SavePermitDocumentRequest) (*permitsv1.SavePermitDocumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.SavePermitDocumentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		in, err := documentInputOf(req.GetDocument())
		if err != nil {
			return nil, err
		}
		d, err := s.uc.SaveDocument(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &permitsv1.SavePermitDocumentResponse{Document: documentToProto(d)}, nil
	})
}

// DeletePermitDocument implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) DeletePermitDocument(ctx context.Context, req *permitsv1.DeletePermitDocumentRequest) (*permitsv1.DeletePermitDocumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.DeletePermitDocumentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &permitsv1.DeletePermitDocumentResponse{}, s.uc.DeleteDocument(ctx, sc, id)
	})
}

// SetPermitDocumentStatus implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) SetPermitDocumentStatus(ctx context.Context, req *permitsv1.SetPermitDocumentStatusRequest) (*permitsv1.SetPermitDocumentStatusResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.SetPermitDocumentStatusResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		holder, err := parseIDOpt("holder_id", req.HolderId)
		if err != nil {
			return nil, err
		}
		d, err := s.uc.SetStatus(ctx, sc, id, StatusInput{Status: protoconv.Short(req.GetStatus()), HolderID: holder,
			NewHolderName: req.GetNewHolderName()})
		if err != nil {
			return nil, err
		}
		return &permitsv1.SetPermitDocumentStatusResponse{Document: documentToProto(d)}, nil
	})
}

// SetPermitDocumentVisibility implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) SetPermitDocumentVisibility(ctx context.Context, req *permitsv1.SetPermitDocumentVisibilityRequest) (*permitsv1.SetPermitDocumentVisibilityResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.SetPermitDocumentVisibilityResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		v, err := scope.VisibilityFromProto(req.GetVisibility())
		if err != nil {
			return nil, err
		}
		d, err := s.uc.SetVisibility(ctx, sc, id, v)
		if err != nil {
			return nil, err
		}
		return &permitsv1.SetPermitDocumentVisibilityResponse{Document: documentToProto(d)}, nil
	})
}

// AddPermitTrip implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) AddPermitTrip(ctx context.Context, req *permitsv1.AddPermitTripRequest) (*permitsv1.AddPermitTripResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.AddPermitTripResponse, error) {
		in, err := tripInputOf(req.GetTrip())
		if err != nil {
			return nil, err
		}
		t, err := s.uc.AddTrip(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &permitsv1.AddPermitTripResponse{Trip: tripToProto(t, civil(s.now()))}, nil
	})
}

// SavePermitTrip implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) SavePermitTrip(ctx context.Context, req *permitsv1.SavePermitTripRequest) (*permitsv1.SavePermitTripResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.SavePermitTripResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		in, err := tripInputOf(req.GetTrip())
		if err != nil {
			return nil, err
		}
		t, err := s.uc.SaveTrip(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &permitsv1.SavePermitTripResponse{Trip: tripToProto(t, civil(s.now()))}, nil
	})
}

// DeletePermitTrip implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) DeletePermitTrip(ctx context.Context, req *permitsv1.DeletePermitTripRequest) (*permitsv1.DeletePermitTripResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.DeletePermitTripResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &permitsv1.DeletePermitTripResponse{}, s.uc.DeleteTrip(ctx, sc, id)
	})
}

// CheckPermits implements permitsv1connect.PermitsServiceHandler.
func (s *RPCServer) CheckPermits(ctx context.Context, _ *permitsv1.CheckPermitsRequest) (*permitsv1.CheckPermitsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.CheckPermitsResponse, error) {
		return &permitsv1.CheckPermitsResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}
