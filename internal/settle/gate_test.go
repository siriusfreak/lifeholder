package settle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	settlev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1/settlev1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The settle gate (gate.go, ADR 0008 §5): a household of one gets settle_needs_two_adults from every
// operation of both APIs and from settle_balance, with the household's size as the message's
// parameter; two members pass as before. A household of three passes the RPC API (the N-way
// settle-up) and still gets the answer from REST and settle_balance, which keep the two-member shape.
// The runs are not gated and open no to-do in a household of one.

// seedMembers adds a household of n members to d (dbtest.SeedHouseholdN replaces it once it exists).
func seedMembers(t *testing.T, d *dbtest.DB, n int) []scope.Scope {
	t.Helper()
	ctx := context.Background()
	hh := uuid.New()
	out := make([]scope.Scope, n)
	err := d.AsSystem(ctx, "settle gate test seed", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO households (id, name, country, timezone) VALUES ($1, 'gate test household', 'DE', 'Europe/Berlin')`, hh); err != nil {
			return err
		}
		for i := range out {
			id, role := uuid.New(), "member"
			if i == 0 {
				role = "owner"
			}
			if _, err := tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name, role) VALUES ($1, $2, $3, $4, $5)`,
				id, hh, id.String()+"@example.test", fmt.Sprintf("M%d", i+1), role); err != nil {
				return err
			}
			out[i] = scope.Scope{UserID: id, HouseholdID: hh}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSettleGate(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	ctx := context.Background()
	id, other := uuid.NewString(), uuid.NewString()
	ops := map[string]rpctest.Op{
		"UpdateSettleSettings": op("PUT", "/api/settle/settings", `{"mode":"equal"}`,
			settlev1connect.SettleServiceUpdateSettleSettingsProcedure,
			&settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_EQUAL}, &settlev1.UpdateSettleSettingsResponse{}),
		"CheckSettle": op("POST", "/api/settle/check", "", settlev1connect.SettleServiceCheckSettleProcedure,
			&settlev1.CheckSettleRequest{}, &settlev1.CheckSettleResponse{}),
		"SetSettleAccountMode": op("PUT", "/api/settle/accounts/"+id, `{"mode":"payer"}`,
			settlev1connect.SettleServiceSetSettleAccountModeProcedure,
			&settlev1.SetSettleAccountModeRequest{Id: id, Mode: settlev1.AccountMode_ACCOUNT_MODE_PAYER},
			&settlev1.SetSettleAccountModeResponse{}),
		"CreateSettleEntry": op("POST", "/api/settle/entries",
			`{"kind":"adjustment","payer_id":"`+id+`","payee_id":"`+other+`","amount":"10.00","day":"2026-11-20"}`,
			settlev1connect.SettleServiceCreateSettleEntryProcedure,
			&settlev1.CreateSettleEntryRequest{Kind: settlev1.EntryKind_ENTRY_KIND_ADJUSTMENT, PayerId: id, PayeeId: other,
				Amount: "10.00", Day: "2026-11-20"}, &settlev1.CreateSettleEntryResponse{}),
		"DeleteSettleEntry": op("DELETE", "/api/settle/entries/"+id, "", settlev1connect.SettleServiceDeleteSettleEntryProcedure,
			&settlev1.DeleteSettleEntryRequest{Id: id}, &settlev1.DeleteSettleEntryResponse{}),
		"ListSettleBookings": op("GET", "/api/settle/bookings?month=2026-11-01", "",
			settlev1connect.SettleServiceListSettleBookingsProcedure,
			&settlev1.ListSettleBookingsRequest{Month: "2026-11-01"}, &settlev1.ListSettleBookingsResponse{}),
		"SetSettleOverride": op("PUT", "/api/settle/bookings/"+id+"/override", `{"mode":"include"}`,
			settlev1connect.SettleServiceSetSettleOverrideProcedure,
			&settlev1.SetSettleOverrideRequest{Id: id, Mode: settlev1.OverrideMode_OVERRIDE_MODE_INCLUDE},
			&settlev1.SetSettleOverrideResponse{}),
	}
	getSettle := op("GET", "/api/settle", "", settlev1connect.SettleServiceGetSettleProcedure, &settlev1.GetSettleRequest{},
		&settlev1.GetSettleResponse{})

	for _, tc := range []struct {
		name    string
		members []scope.Scope
	}{
		{"one member", seedMembers(t, f.db, 1)},
		{"two members", []scope.Scope{f.hh.A, f.hh.B}},
		{"three members", seedMembers(t, f.db, 3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			who := tc.members[0]
			h := rpctest.Mount(t, &who, f.mod.Routes, f.mod.RPC)
			agent := &AgentServer{uc: f.mod.useCases()}
			_, toolErr := agent.SettleBalance(scope.With(ctx, who), &settlev1.SettleAgentServiceSettleBalanceRequest{})

			if len(tc.members) == 2 {
				for _, s := range tc.members {
					who = s
					ov := rpctest.Same(t, h, "GetSettle", getSettle, rpctest.Shape{Ignore: []string{"net", "transfers"}}).(map[string]any)
					if len(ov["members"].([]any)) != 2 {
						t.Fatalf("members = %v", ov["members"])
					}
				}
				if toolErr != nil {
					t.Fatalf("settle_balance: %v", toolErr)
				}
				for name, o := range ops {
					if c, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); reason == "settle_needs_two_adults" {
						t.Errorf("%s: two members stopped at the gate (%d)", name, c)
					}
				}
				return
			}

			var ae *apperr.Error
			if len(tc.members) > 2 {
				for name, o := range ops {
					if c, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); reason == "settle_needs_two_adults" {
						t.Errorf("%s: three members stopped at the RPC gate (%d)", name, c)
					}
					if code, body := rpctest.Do(t, h, o.Method, o.Target, o.Body); code != http.StatusConflict {
						t.Errorf("%s: REST status %d %s", name, code, body)
					}
				}
				for _, s := range tc.members {
					who = s
					if c, reason := rpctest.Call(t, h, getSettle.Procedure, getSettle.Req, getSettle.Resp); reason != "" {
						t.Fatalf("GetSettle as a member of three: %d %s", c, reason)
					}
				}
				if !errors.Is(toolErr, ErrNeedsTwoAdults) || !errors.As(toolErr, &ae) || ae.Params["adults"] != "3" {
					t.Fatalf("settle_balance = %v", toolErr)
				}
				if code, body := rpctest.Do(t, h, "GET", "/api/settle", ""); code != http.StatusConflict {
					t.Fatalf("REST status %d %s", code, body)
				}
				return
			}
			for _, s := range tc.members {
				who = s
				rpctest.Fails(t, h, "GetSettle", "settle_needs_two_adults", getSettle)
			}
			for name, o := range ops {
				rpctest.Fails(t, h, name, "settle_needs_two_adults", o)
			}
			if !errors.Is(toolErr, ErrNeedsTwoAdults) || !errors.As(toolErr, &ae) ||
				ae.Params["adults"] != fmt.Sprint(len(tc.members)) {
				t.Fatalf("settle_balance = %v", toolErr)
			}
			if _, err := f.mod.useCasesN().Overview(ctx, who); !errors.As(err, &ae) ||
				ae.Params["adults"] != fmt.Sprint(len(tc.members)) || ae.Detail().GetReason() != "settle_needs_two_adults" {
				t.Fatalf("overview = %v", err)
			}
			// The service itself and the runs stay ungated: no error, no to-do.
			for _, s := range tc.members {
				if _, err := f.svc.Run(ctx, s); err != nil {
					t.Fatalf("run: %v", err)
				}
				if open := f.tasks.open(s); len(open) != 0 {
					t.Fatalf("to-do in a household of %d: %+v", len(tc.members), open)
				}
			}
			if code, body := rpctest.Do(t, h, "GET", "/api/settle", ""); code != http.StatusConflict {
				t.Fatalf("REST status %d %s", code, body)
			}
		})
	}
}
