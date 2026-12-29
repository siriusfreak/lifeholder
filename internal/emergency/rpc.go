package emergency

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	emergencyv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/emergency/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/emergency/v1/emergencyv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.emergency.v1.EmergencyService for the web app (ARCH-V2 §7.3, Этап 6)
// over the same use cases as the REST Server, which stays until the web app has moved over; the
// printable binder stays plain HTTP. Request shapes are protovalidate's; errors carry the codes of
// REST's problems.
type RPCServer struct{ uc UseCases }

var _ emergencyv1connect.EmergencyServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds EmergencyService to server.
func (s *RPCServer) Register(server *connect.Server) {
	emergencyv1connect.RegisterEmergencyServiceHandler(server, s)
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

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func fieldsToProto(fs []Field) []*emergencyv1.Field {
	out := make([]*emergencyv1.Field, len(fs))
	for i, f := range fs {
		out[i] = &emergencyv1.Field{Key: f.Key, Value: f.Value, Type: protoconv.Of[emergencyv1.FieldType](string(fieldTypes[f.Key]))}
	}
	return out
}

func fieldsFromProto(fs []*emergencyv1.Field) []Field {
	out := make([]Field, len(fs))
	for i, f := range fs {
		out[i] = Field{Key: f.GetKey(), Value: f.GetValue()}
	}
	return out
}

func itemToProto(it Item) *emergencyv1.Item {
	return &emergencyv1.Item{Id: it.ID.String(), OwnerId: it.OwnerID.String(), OwnerName: it.OwnerName, Mine: it.Mine,
		Visibility: scope.VisibilityToProto(it.Visibility), SourceKey: it.SourceKey,
		Section: protoconv.Of[emergencyv1.Section](string(it.Section)), Title: it.Title, Fields: fieldsToProto(it.Fields), Note: it.Note,
		Location: it.Location, Manual: it.Manual, Gone: it.Gone, AsOf: timestamppb.New(it.AsOf)}
}

func settingsToProto(s Settings) *emergencyv1.Settings {
	out := &emergencyv1.Settings{LastSeenAt: ts(s.LastSeenAt), ReleasedAt: ts(s.ReleasedAt), ReleaseAt: ts(s.ReleaseAt()),
		WarnAt: ts(s.WarnAt()), ReviewedOn: dayOpt(s.ReviewedOn), Armed: s.Armed(), Released: s.ReleasedAt != nil}
	if s.DeadmanDays != nil {
		d := int32(*s.DeadmanDays)
		out.DeadmanDays = &d
	}
	return out
}

// GetEmergencyOverview implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) GetEmergencyOverview(ctx context.Context, _ *emergencyv1.GetEmergencyOverviewRequest) (*emergencyv1.GetEmergencyOverviewResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.GetEmergencyOverviewResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &emergencyv1.Overview{Settings: settingsToProto(o.Settings), Items: make([]*emergencyv1.Item, len(o.Items)),
			Releases: make([]*emergencyv1.Release, len(o.Releases)), Partners: make([]*emergencyv1.Partner, len(o.Partners)),
			ReviewDue: dayOpt(o.ReviewDue), DeadmanChoices: make([]int32, len(DeadmanChoices))}
		for i, it := range o.Items {
			out.Items[i] = itemToProto(it)
		}
		for i, r := range o.Releases {
			out.Releases[i] = &emergencyv1.Release{Id: r.ID.String(), OwnerId: r.OwnerID.String(), OwnerName: r.OwnerName,
				Mine: r.OwnerID == sc.UserID, ReleasedAt: timestamppb.New(r.ReleasedAt), LastSeenAt: timestamppb.New(r.LastSeenAt),
				Days: int32(r.Days)}
		}
		for i, m := range o.Partners {
			out.Partners[i] = &emergencyv1.Partner{Id: m.ID.String(), Name: m.Name}
		}
		for i, d := range DeadmanChoices {
			out.DeadmanChoices[i] = int32(d)
		}
		return &emergencyv1.GetEmergencyOverviewResponse{Overview: out}, nil
	})
}

// ListEmergencyCandidates implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) ListEmergencyCandidates(ctx context.Context, _ *emergencyv1.ListEmergencyCandidatesRequest) (*emergencyv1.ListEmergencyCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.ListEmergencyCandidatesResponse, error) {
		cs, err := s.uc.Candidates(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &emergencyv1.ListEmergencyCandidatesResponse{Items: make([]*emergencyv1.Candidate, len(cs))}
		for i, c := range cs {
			x := &emergencyv1.Candidate{SourceKey: c.SourceKey, Section: protoconv.Of[emergencyv1.Section](string(c.Section)),
				Title: c.Title, Fields: fieldsToProto(c.Fields), Shared: c.Shared, Mine: c.OwnerID == sc.UserID}
			if c.ItemID != nil {
				id := c.ItemID.String()
				x.ItemId = &id
			}
			out.Items[i] = x
		}
		return out, nil
	})
}

// AddEmergencyItem implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) AddEmergencyItem(ctx context.Context, req *emergencyv1.AddEmergencyItemRequest) (*emergencyv1.AddEmergencyItemResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.AddEmergencyItemResponse, error) {
		in := ItemInput{SourceKey: req.GetSourceKey(), Note: req.GetNote(), Location: req.GetLocation()}
		if m := req.GetManual(); m != nil {
			in.Manual = &ManualInput{Section: Section(protoconv.Short(m.GetSection())), Title: m.GetTitle(),
				Fields: fieldsFromProto(m.GetFields())}
		}
		it, err := s.uc.AddItem(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &emergencyv1.AddEmergencyItemResponse{Item: itemToProto(it)}, nil
	})
}

// UpdateEmergencyItem implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) UpdateEmergencyItem(ctx context.Context, req *emergencyv1.UpdateEmergencyItemRequest) (*emergencyv1.UpdateEmergencyItemResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.UpdateEmergencyItemResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := ItemPatch{Note: req.Note, Location: req.Location, Title: req.Title}
		if req.Section != nil {
			sec := Section(protoconv.Short(req.GetSection()))
			p.Section = &sec
		}
		if req.Fields != nil {
			fs := fieldsFromProto(req.GetFields().GetItems())
			p.Fields = &fs
		}
		it, err := s.uc.UpdateItem(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &emergencyv1.UpdateEmergencyItemResponse{Item: itemToProto(it)}, nil
	})
}

// DeleteEmergencyItem implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) DeleteEmergencyItem(ctx context.Context, req *emergencyv1.DeleteEmergencyItemRequest) (*emergencyv1.DeleteEmergencyItemResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.DeleteEmergencyItemResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &emergencyv1.DeleteEmergencyItemResponse{}, s.uc.DeleteItem(ctx, sc, id)
	})
}

// SaveEmergencySettings implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) SaveEmergencySettings(ctx context.Context, req *emergencyv1.SaveEmergencySettingsRequest) (*emergencyv1.SaveEmergencySettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.SaveEmergencySettingsResponse, error) {
		var days *int
		if req.DeadmanDays != nil {
			d := int(req.GetDeadmanDays())
			days = &d
		}
		st, err := s.uc.SaveSettings(ctx, sc, days)
		if err != nil {
			return nil, err
		}
		return &emergencyv1.SaveEmergencySettingsResponse{Settings: settingsToProto(st)}, nil
	})
}

// EmergencyPresence implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) EmergencyPresence(ctx context.Context, _ *emergencyv1.EmergencyPresenceRequest) (*emergencyv1.EmergencyPresenceResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.EmergencyPresenceResponse, error) {
		return &emergencyv1.EmergencyPresenceResponse{}, s.uc.Presence(ctx, sc)
	})
}

// ReviewEmergencyBinder implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) ReviewEmergencyBinder(ctx context.Context, _ *emergencyv1.ReviewEmergencyBinderRequest) (*emergencyv1.ReviewEmergencyBinderResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.ReviewEmergencyBinderResponse, error) {
		st, err := s.uc.Review(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &emergencyv1.ReviewEmergencyBinderResponse{Settings: settingsToProto(st)}, nil
	})
}

// RefreshEmergencyBinder implements emergencyv1connect.EmergencyServiceHandler.
func (s *RPCServer) RefreshEmergencyBinder(ctx context.Context, _ *emergencyv1.RefreshEmergencyBinderRequest) (*emergencyv1.RefreshEmergencyBinderResponse, error) {
	return call(ctx, func(sc scope.Scope) (*emergencyv1.RefreshEmergencyBinderResponse, error) {
		r, err := s.uc.Refresh(ctx, sc, "user")
		if err != nil {
			return nil, err
		}
		return &emergencyv1.RefreshEmergencyBinderResponse{Updated: int32(r.Updated), Gone: int32(r.Gone)}, nil
	})
}
