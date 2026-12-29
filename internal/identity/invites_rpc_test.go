package identity

import (
	"net/http"
	"testing"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1/identityv1connect"
	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The administration RPCs over the use cases: answers, codes and field violations.
func TestAdministrationRPC(t *testing.T) {
	e := inviteSetup(t)
	h := e.d.SeedHouseholdN(t, 2, 0)
	who := h.Owner()
	srv := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(e.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(e.svc)).Register(s.Public) })

	var inv identityv1.InviteMemberResponse
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceInviteMemberProcedure,
		&identityv1.InviteMemberRequest{Email: "dora@example.test"}, &inv); code != http.StatusOK {
		t.Fatalf("invite: %d %s", code, reason)
	}
	if inv.GetPlanId() == "" || inv.GetApprovalsNeeded() != 1 || inv.GetInvite() != nil || inv.GetToken() == "" {
		t.Fatalf("invite answer %+v", &inv)
	}
	var list identityv1.ListInvitesResponse
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceListInvitesProcedure, &identityv1.ListInvitesRequest{}, &list); code != http.StatusOK ||
		len(list.GetPending()) != 1 || list.GetPending()[0].GetPlanId() != inv.GetPlanId() {
		t.Fatalf("list: %d %s %+v", code, reason, &list)
	}
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceInviteMemberProcedure,
		&identityv1.InviteMemberRequest{Email: "not an address"}, &inv); code != http.StatusBadRequest || reason != "invalid_argument" {
		t.Fatalf("a bad address: %d %s", code, reason)
	}
	who = h.Adults[1]
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceInviteMemberProcedure,
		&identityv1.InviteMemberRequest{Email: "eve@example.test"}, &inv); code != http.StatusForbidden || reason != "forbidden" {
		t.Fatalf("a member without the owner role: %d %s", code, reason)
	}
	var added identityv1.AddPersonResponse
	birth := "2020-02-29"
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceAddPersonProcedure,
		&identityv1.AddPersonRequest{Kind: port.PersonChild, DisplayName: "Kid", BirthDate: &birth}, &added); code != http.StatusOK {
		t.Fatalf("add person: %d %s", code, reason)
	}
	persons := added.GetMe().GetHousehold().GetPersons()
	if len(persons) != 3 || persons[2].GetDisplayName() != "Kid" || persons[2].GetBirthDate() != birth {
		t.Fatalf("persons %+v", persons)
	}
	var rel identityv1.SaveRelationshipResponse
	var parent string
	for _, p := range persons {
		if p.GetUserId() == who.UserID.String() {
			parent = p.GetId()
		}
	}
	kid := persons[2].GetId()
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceSaveRelationshipProcedure,
		&identityv1.SaveRelationshipRequest{PersonId: &parent, OtherPersonId: &kid, Kind: port.RelationshipParentOf}, &rel); code != http.StatusOK ||
		rel.PlanId != nil || len(rel.GetMe().GetHousehold().GetPersons()) != 3 {
		t.Fatalf("relationship: %d %s %+v", code, reason, &rel)
	}
	var removed identityv1.RemovePersonResponse
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceRemovePersonProcedure,
		&identityv1.RemovePersonRequest{Id: kid}, &removed); code != http.StatusBadRequest || reason != "invalid_argument" {
		t.Fatalf("remove a person in a relationship: %d %s", code, reason)
	}
}
