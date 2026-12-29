package identity

import (
	"context"
	"net/http"
	"slices"
	"testing"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1/identityv1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fixedUnits is a Units port that answers one enabled set, as the composition root's plan does.
type fixedUnits struct{ modules, packs []string }

func (u fixedUnits) EnabledModules(context.Context, scope.Scope) []string { return u.modules }
func (u fixedUnits) Packs(context.Context, scope.Scope) []string          { return u.packs }

// TestGetMeAnswersTheEnabledUnits: the web gates its modules on GetMe (ADR 0001 §10), over the
// Connect API, and counts the household's days in the household's zone: both APIs answer the Units
// port's modules and packs and the household's time zone alike, for either member.
func TestGetMeAnswersTheEnabledUnits(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	units := fixedUnits{modules: []string{"finance", "identity", "tasks"}, packs: []string{"de"}}
	svc := NewService(d, Config{Members: []string{owner}}, clock.System{}, discard, WithUnits(units))
	who := hh.A
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(svc)).Register(s.Public) })
	me := op("GET", "/api/identity/me", "", identityv1connect.IdentityServiceGetMeProcedure, &identityv1.GetMeRequest{},
		&identityv1.GetMeResponse{})
	for _, as := range []scope.Scope{hh.A, hh.B} {
		who = as
		got := rpctest.Same(t, h, "GetMe", me, rpctest.Shape{Wrap: "me"}).(map[string]any)
		if mods := stringList(got["enabled_modules"]); !slices.Equal(mods, units.modules) {
			t.Errorf("enabled_modules = %v, want %v", mods, units.modules)
		}
		if packs := stringList(got["packs"]); !slices.Equal(packs, units.packs) {
			t.Errorf("packs = %v, want %v", packs, units.packs)
		}
		if tz := got["household"].(map[string]any)["timezone"]; tz != "Europe/Berlin" {
			t.Errorf("household timezone = %v, want the default Europe/Berlin", tz)
		}
	}
}

func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}
