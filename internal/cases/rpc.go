package cases

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	casesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1/casesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.cases.v1.CasesService for the web app (ARCH-V2 §7.3, Этап 6) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ casesv1connect.CasesServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds CasesService to server.
func (s *RPCServer) Register(server *connect.Server) {
	casesv1connect.RegisterCasesServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	_, pr, ok := problem(err)
	if !ok || pr.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*pr.Code)
	if !ok {
		return err
	}
	msg := ""
	if pr.Detail != nil {
		msg = *pr.Detail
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

// parseDay reads an optional request day; nil stays nil.
func parseDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseDate(*s)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	return &d, nil
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func visibility(v scope.Visibility) commonv1.Visibility { return scope.VisibilityToProto(v) }

func caseToProto(c Case, sc scope.Scope) *casesv1.Case {
	return &casesv1.Case{Id: c.ID.String(), IsMine: c.OwnerID == sc.UserID, Visibility: visibility(c.Visibility), Title: c.Title,
		Kind: protoconv.Of[casesv1.Kind](string(c.Kind)), Status: protoconv.Of[casesv1.Status](string(c.Status)),
		Reference: c.Reference, Notes: c.Notes, OpenedOn: clock.FormatDate(c.OpenedOn), ClosedOn: dayOpt(c.ClosedOn),
		Items: int32(c.Items), LastActivity: timestamppb.New(c.LastActivity), CreatedAt: timestamppb.New(c.CreatedAt),
		UpdatedAt: timestamppb.New(c.UpdatedAt)}
}

func casesToProto(cs []Case, sc scope.Scope) []*casesv1.Case {
	out := make([]*casesv1.Case, len(cs))
	for i, c := range cs {
		out[i] = caseToProto(c, sc)
	}
	return out
}

func detailToProto(d Detail, sc scope.Scope) *casesv1.CaseDetail {
	c := caseToProto(d.Case, sc)
	out := &casesv1.CaseDetail{Id: c.Id, IsMine: c.IsMine, Visibility: c.Visibility, Title: c.Title, Kind: c.Kind, Status: c.Status,
		Reference: c.Reference, Notes: c.Notes, OpenedOn: c.OpenedOn, ClosedOn: c.ClosedOn, Items: c.Items,
		LastActivity: timestamppb.New(d.lastActivity()), CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		Timeline: make([]*casesv1.Item, len(d.Items))}
	for i, it := range d.Items {
		x := &casesv1.Item{Id: it.ID.String(), Kind: protoconv.Of[casesv1.ItemKind](it.Kind), IsMine: it.OwnerID == sc.UserID,
			Visibility: visibility(it.Visibility), Title: it.Title, Url: it.URL, Note: it.Note, OccurredOn: dayOpt(it.OccurredOn),
			Origin: protoconv.Of[casesv1.ItemOrigin](it.Origin), CreatedAt: timestamppb.New(it.CreatedAt), Unavailable: it.Unavailable}
		if it.SubjectID != nil {
			id := it.SubjectID.String()
			x.SubjectId = &id
		}
		out.Timeline[i] = x
	}
	return out
}

// detail runs a use case answering one case.
func (s *RPCServer) detail(ctx context.Context, id string, fn func(sc scope.Scope, id uuid.UUID) (Detail, error)) (*casesv1.CaseDetail, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.CaseDetail, error) {
		cid, err := parseID("id", id)
		if err != nil {
			return nil, err
		}
		d, err := fn(sc, cid)
		if err != nil {
			return nil, err
		}
		return detailToProto(d, sc), nil
	})
}

// caseInput is a create or edit request's fields; nil stays.
func caseInput(title *string, kind *casesv1.Kind, status *casesv1.Status, ref, notes, opened *string) (Input, error) {
	on, err := parseDay("opened_on", opened)
	if err != nil {
		return Input{}, err
	}
	in := Input{Title: title, Reference: ref, Notes: notes, OpenedOn: on}
	if kind != nil {
		k := Kind(protoconv.Short(*kind))
		in.Kind = &k
	}
	if status != nil {
		st := Status(protoconv.Short(*status))
		in.Status = &st
	}
	return in, nil
}

// ListCases implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) ListCases(ctx context.Context, req *casesv1.ListCasesRequest) (*casesv1.ListCasesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.ListCasesResponse, error) {
		var st Status
		if req.Status != nil {
			st = Status(protoconv.Short(req.GetStatus()))
		}
		cs, err := s.uc.List(ctx, sc, st)
		if err != nil {
			return nil, err
		}
		return &casesv1.ListCasesResponse{Items: casesToProto(cs, sc)}, nil
	})
}

// CreateCase implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) CreateCase(ctx context.Context, req *casesv1.CreateCaseRequest) (*casesv1.CreateCaseResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.CreateCaseResponse, error) {
		title := req.GetTitle()
		in, err := caseInput(&title, req.Kind, req.Status, req.Reference, req.Notes, req.OpenedOn)
		if err != nil {
			return nil, err
		}
		if req.Visibility != nil {
			v, err := scope.VisibilityFromProto(req.GetVisibility())
			if err != nil {
				return nil, apperr.Under("visibility", err)
			}
			in.Visibility = &v
		}
		d, err := s.uc.Create(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &casesv1.CreateCaseResponse{Case: detailToProto(d, sc)}, nil
	})
}

// CasesForSubject implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) CasesForSubject(ctx context.Context, req *casesv1.CasesForSubjectRequest) (*casesv1.CasesForSubjectResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.CasesForSubjectResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		cs, err := s.uc.ForSubject(ctx, sc, protoconv.Short(req.GetKind()), id)
		if err != nil {
			return nil, err
		}
		return &casesv1.CasesForSubjectResponse{Items: casesToProto(cs, sc)}, nil
	})
}

// ListCaseSuggestions implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) ListCaseSuggestions(ctx context.Context, _ *casesv1.ListCaseSuggestionsRequest) (*casesv1.ListCaseSuggestionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.ListCaseSuggestionsResponse, error) {
		list, err := s.uc.Suggestions(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &casesv1.ListCaseSuggestionsResponse{Items: make([]*casesv1.Suggestion, len(list))}
		for i, sg := range list {
			x := &casesv1.Suggestion{Key: sg.Key, Title: sg.Title, Kind: protoconv.Of[casesv1.Kind](string(sg.Kind)),
				Reference: sg.Reference, RefKind: protoconv.Of[casesv1.RefKind](sg.RefKind),
				Records: make([]*casesv1.SuggestedRecord, len(sg.Records))}
			for j, r := range sg.Records {
				rec := &casesv1.SuggestedRecord{Kind: protoconv.Of[casesv1.ItemKind](r.Kind), Id: r.ID.String(), Title: r.Title,
					Date: dayOpt(r.Date), Visibility: visibility(r.Visibility)}
				if r.URL != "" {
					u := r.URL
					rec.Url = &u
				}
				x.Records[j] = rec
			}
			if sg.Issuer != "" {
				issuer := sg.Issuer
				x.Issuer = &issuer
			}
			if sg.Year != 0 {
				year := int32(sg.Year)
				x.Year = &year
			}
			if sg.CaseID != nil {
				id, t := sg.CaseID.String(), sg.CaseTitle
				x.CaseId, x.CaseTitle = &id, &t
			}
			out.Items[i] = x
		}
		return out, nil
	})
}

// AcceptCaseSuggestion implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) AcceptCaseSuggestion(ctx context.Context, req *casesv1.AcceptCaseSuggestionRequest) (*casesv1.AcceptCaseSuggestionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.AcceptCaseSuggestionResponse, error) {
		in := AcceptInput{Key: req.GetKey(), Title: req.GetTitle()}
		if req.Kind != nil {
			k := Kind(protoconv.Short(req.GetKind()))
			in.Kind = &k
		}
		if req.GetVisibility() != commonv1.Visibility_VISIBILITY_UNSPECIFIED {
			v, err := scope.VisibilityFromProto(req.GetVisibility())
			if err != nil {
				return nil, apperr.Under("visibility", err)
			}
			in.Visibility = v
		}
		d, err := s.uc.AcceptSuggestion(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &casesv1.AcceptCaseSuggestionResponse{Case: detailToProto(d, sc)}, nil
	})
}

// DismissCaseSuggestion implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) DismissCaseSuggestion(ctx context.Context, req *casesv1.DismissCaseSuggestionRequest) (*casesv1.DismissCaseSuggestionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.DismissCaseSuggestionResponse, error) {
		return &casesv1.DismissCaseSuggestionResponse{}, s.uc.DismissSuggestion(ctx, sc, req.GetKey())
	})
}

// GetCase implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) GetCase(ctx context.Context, req *casesv1.GetCaseRequest) (*casesv1.GetCaseResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) { return s.uc.Get(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &casesv1.GetCaseResponse{Case: d}, nil
}

// UpdateCase implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) UpdateCase(ctx context.Context, req *casesv1.UpdateCaseRequest) (*casesv1.UpdateCaseResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) {
		in, err := caseInput(req.Title, req.Kind, req.Status, req.Reference, req.Notes, req.OpenedOn)
		if err != nil {
			return Detail{}, err
		}
		return s.uc.Update(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &casesv1.UpdateCaseResponse{Case: d}, nil
}

// DeleteCase implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) DeleteCase(ctx context.Context, req *casesv1.DeleteCaseRequest) (*casesv1.DeleteCaseResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.DeleteCaseResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &casesv1.DeleteCaseResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// SetCaseVisibility implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) SetCaseVisibility(ctx context.Context, req *casesv1.SetCaseVisibilityRequest) (*casesv1.SetCaseVisibilityResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) {
		v, err := scope.VisibilityFromProto(req.GetVisibility())
		if err != nil {
			return Detail{}, apperr.Under("visibility", err)
		}
		return s.uc.SetVisibility(ctx, sc, id, v)
	})
	if err != nil {
		return nil, err
	}
	return &casesv1.SetCaseVisibilityResponse{Case: d}, nil
}

// AddCaseItem implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) AddCaseItem(ctx context.Context, req *casesv1.AddCaseItemRequest) (*casesv1.AddCaseItemResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) {
		in := ItemInput{Kind: protoconv.Short(req.GetKind()), Note: req.GetNote()}
		if req.SubjectId != nil {
			sid, err := parseID("subject_id", req.GetSubjectId())
			if err != nil {
				return Detail{}, err
			}
			in.SubjectID = &sid
		}
		on, err := parseDay("occurred_on", req.OccurredOn)
		if err != nil {
			return Detail{}, err
		}
		in.OccurredOn = on
		return s.uc.AddItem(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &casesv1.AddCaseItemResponse{Case: d}, nil
}

// RemoveCaseItem implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) RemoveCaseItem(ctx context.Context, req *casesv1.RemoveCaseItemRequest) (*casesv1.RemoveCaseItemResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.RemoveCaseItemResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		item, err := parseID("item_id", req.GetItemId())
		if err != nil {
			return nil, err
		}
		return &casesv1.RemoveCaseItemResponse{}, s.uc.RemoveItem(ctx, sc, id, item)
	})
}

// AddCaseTask implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) AddCaseTask(ctx context.Context, req *casesv1.AddCaseTaskRequest) (*casesv1.AddCaseTaskResponse, error) {
	d, err := s.detail(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Detail, error) {
		due, err := parseDay("due_on", req.DueOn)
		if err != nil {
			return Detail{}, err
		}
		return s.uc.AddTask(ctx, sc, id, NewTask{Title: req.GetTitle(), Notes: req.GetNotes(), Due: due})
	})
	if err != nil {
		return nil, err
	}
	return &casesv1.AddCaseTaskResponse{Case: d}, nil
}

// CaseSteps implements casesv1connect.CasesServiceHandler.
func (s *RPCServer) CaseSteps(ctx context.Context, req *casesv1.CaseStepsRequest) (*casesv1.CaseStepsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.CaseStepsResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		steps, err := s.uc.Steps(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &casesv1.CaseStepsResponse{Items: make([]*casesv1.Step, len(steps))}
		for i, st := range steps {
			out.Items[i] = &casesv1.Step{Key: st.Key, Title: st.Title, Notes: st.Notes, Law: st.Law, Url: st.URL, DueOn: dayOpt(st.Due)}
		}
		return out, nil
	})
}
