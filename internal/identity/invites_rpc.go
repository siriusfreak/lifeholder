package identity

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/internal/identity/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The household administration RPCs (invites, persons, relationships): RPC only, no REST twin, over Service's
// use cases. RPCServer reaches them through the REST server it adapts (the Service is its Profiles).

// Administration is the part of Service the administration RPCs need.
type Administration interface {
	InviteMember(ctx context.Context, sc scope.Scope, in InviteInput) (InviteResult, error)
	ListInvites(ctx context.Context, sc scope.Scope) ([]Invite, []PendingInvite, error)
	RevokeInvite(ctx context.Context, sc scope.Scope, id uuid.UUID) (Invite, error)
	AddPerson(ctx context.Context, sc scope.Scope, in PersonInput) (Me, error)
	UpdatePerson(ctx context.Context, sc scope.Scope, id uuid.UUID, p PersonPatch) (PersonResult, error)
	RemovePerson(ctx context.Context, sc scope.Scope, id uuid.UUID) (Me, error)
	SaveRelationship(ctx context.Context, sc scope.Scope, in RelationshipInput) (RelationshipResult, error)
	// now is the service's clock (an invite's status depends on it).
	now() time.Time
}

var _ Administration = (*Service)(nil)

// admin is the administration use cases behind s, with the caller's scope.
func (s *RPCServer) admin(ctx context.Context) (Administration, scope.Scope, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, scope.Scope{}, apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	}
	if srv, ok := s.rest.(*Server); ok {
		if a, ok := srv.profiles.(Administration); ok {
			return a, sc, nil
		}
	}
	return nil, sc, apperr.New(commonv1.AppError_APP_ERROR_UNAVAILABLE, "household administration is not available")
}

// adminError gives the use cases' errors their catalogue codes.
func adminError(err error) error {
	var ve *ValidationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ve):
		fields := make([]error, len(ve.Fields))
		for i, f := range ve.Fields {
			fields[i] = apperr.Field(f.Field, "lifeholder.identity", f.Message)
		}
		return errors.Join(fields...)
	case errors.Is(err, ErrOwnerOnly):
		return apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN, "only a member with the owner role does this").WithCause(err)
	case errors.Is(err, ErrNotFound), errors.Is(err, actions.ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrInviteClosed):
		return apperr.Conflict.WithMessage("the invite is accepted or revoked already").WithCause(err)
	case errors.Is(err, ErrPlannerMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAVAILABLE, "the decision engine is not connected").WithCause(err)
	case errors.Is(err, actions.ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN, "not allowed here").WithCause(err)
	case errors.Is(err, actions.ErrConflict):
		return apperr.Conflict.WithMessage("another change is in the way").WithCause(err)
	case errors.Is(err, actions.ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_INVALID, err.Error()).WithCause(err)
	}
	return err
}

// meResponse fills resp's me with me as GetMe answers it.
func meResponse[M proto.Message](me Me, err error, resp M) (M, error) {
	if err != nil {
		var zero M
		return zero, adminError(err)
	}
	return restbridge.Answer(api.GetMe200JSONResponse(toAPI(me)), nil, "me", resp)
}

func inviteProto(i Invite, now time.Time) *identityv1.Invite {
	out := &identityv1.Invite{Id: i.ID.String(), Email: i.Email, DisplayName: i.DisplayName, Role: roleProto(i.Role),
		InvitedBy: i.InvitedBy.String(), Status: i.Status(now), CreatedAt: timestamppb.New(i.CreatedAt),
		ExpiresAt: timestamppb.New(i.ExpiresAt), AcceptedBy: optID(i.AcceptedBy), RevokedBy: optID(i.RevokedBy),
		PlanId: optID(i.ProposalID)}
	if i.AcceptedAt != nil {
		out.AcceptedAt = timestamppb.New(*i.AcceptedAt)
	}
	if i.RevokedAt != nil {
		out.RevokedAt = timestamppb.New(*i.RevokedAt)
	}
	return out
}

func roleProto(r Role) identityv1.Role {
	if r == RoleOwner {
		return identityv1.Role_ROLE_OWNER
	}
	return identityv1.Role_ROLE_MEMBER
}

func optID(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	s := id.String()
	return &s
}

func parseID(field, v string) (uuid.UUID, error) {
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func parseDate(field string, v *string) (*time.Time, error) {
	if v == nil {
		return nil, nil
	}
	d, err := time.Parse(time.DateOnly, *v)
	if err != nil {
		return nil, apperr.Field(field, "lifeholder.iso_date", "must be a date YYYY-MM-DD")
	}
	return &d, nil
}

// InviteMember implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) InviteMember(ctx context.Context, req *identityv1.InviteMemberRequest) (*identityv1.InviteMemberResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	res, err := a.InviteMember(ctx, sc, InviteInput{Email: req.GetEmail(), DisplayName: req.GetDisplayName(), Days: int(req.GetDays())})
	if err != nil {
		return nil, adminError(err)
	}
	out := &identityv1.InviteMemberResponse{Token: res.Token}
	if res.Invite != nil {
		out.Invite = inviteProto(*res.Invite, a.now())
	}
	if res.Plan != nil {
		out.PlanId = optID(res.Plan.ID)
		out.ApprovalsNeeded = int32(res.Plan.ApprovalsNeeded)
	}
	return out, nil
}

// ListInvites implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) ListInvites(ctx context.Context, _ *identityv1.ListInvitesRequest) (*identityv1.ListInvitesResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	invites, pending, err := a.ListInvites(ctx, sc)
	if err != nil {
		return nil, adminError(err)
	}
	now := a.now()
	out := &identityv1.ListInvitesResponse{Invites: make([]*identityv1.Invite, len(invites)),
		Pending: make([]*identityv1.PendingInvite, len(pending))}
	for i, inv := range invites {
		out.Invites[i] = inviteProto(inv, now)
	}
	for i, p := range pending {
		out.Pending[i] = &identityv1.PendingInvite{PlanId: p.PlanID.String(), Email: p.Email, InvitedBy: p.InvitedBy.String(),
			CreatedAt: timestamppb.New(p.CreatedAt)}
		if p.ExpiresAt != nil {
			out.Pending[i].ExpiresAt = timestamppb.New(*p.ExpiresAt)
		}
	}
	return out, nil
}

// RevokeInvite implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) RevokeInvite(ctx context.Context, req *identityv1.RevokeInviteRequest) (*identityv1.RevokeInviteResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	inv, err := a.RevokeInvite(ctx, sc, id)
	if err != nil {
		return nil, adminError(err)
	}
	return &identityv1.RevokeInviteResponse{Invite: inviteProto(inv, a.now())}, nil
}

// AddPerson implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) AddPerson(ctx context.Context, req *identityv1.AddPersonRequest) (*identityv1.AddPersonResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	birth, err := parseDate("birth_date", req.BirthDate)
	if err != nil {
		return nil, err
	}
	me, err := a.AddPerson(ctx, sc, PersonInput{Kind: req.GetKind(), DisplayName: req.GetDisplayName(), BirthDate: birth})
	return meResponse(me, err, &identityv1.AddPersonResponse{})
}

// UpdatePerson implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) UpdatePerson(ctx context.Context, req *identityv1.UpdatePersonRequest) (*identityv1.UpdatePersonResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	birth, err := parseDate("birth_date", req.BirthDate)
	if err != nil {
		return nil, err
	}
	res, err := a.UpdatePerson(ctx, sc, id, PersonPatch{DisplayName: req.DisplayName, Kind: req.Kind, BirthDate: birth,
		ClearBirthDate: req.GetClearBirthDate()})
	out, err := meResponse(res.Me, err, &identityv1.UpdatePersonResponse{})
	if err != nil {
		return nil, err
	}
	if res.Plan != nil {
		out.PlanId = optID(res.Plan.ID)
	}
	return out, nil
}

// RemovePerson implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) RemovePerson(ctx context.Context, req *identityv1.RemovePersonRequest) (*identityv1.RemovePersonResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	me, err := a.RemovePerson(ctx, sc, id)
	return meResponse(me, err, &identityv1.RemovePersonResponse{})
}

// SaveRelationship implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) SaveRelationship(ctx context.Context, req *identityv1.SaveRelationshipRequest) (*identityv1.SaveRelationshipResponse, error) {
	a, sc, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	var in RelationshipInput
	ids := []struct {
		field string
		v     *string
		dst   *uuid.UUID
	}{{"id", req.Id, &in.ID}, {"person_id", req.PersonId, &in.PersonA}, {"other_person_id", req.OtherPersonId, &in.PersonB}}
	for _, x := range ids {
		if x.v == nil {
			continue
		}
		if *x.dst, err = parseID(x.field, *x.v); err != nil {
			return nil, err
		}
	}
	in.Kind = req.GetKind()
	if in.ValidFrom, err = parseDate("valid_from", req.ValidFrom); err != nil {
		return nil, err
	}
	if in.ValidTo, err = parseDate("valid_to", req.ValidTo); err != nil {
		return nil, err
	}
	res, err := a.SaveRelationship(ctx, sc, in)
	out, err := meResponse(res.Me, err, &identityv1.SaveRelationshipResponse{})
	if err != nil {
		return nil, err
	}
	if res.Plan != nil {
		out.PlanId = optID(res.Plan.ID)
	}
	return out, nil
}
