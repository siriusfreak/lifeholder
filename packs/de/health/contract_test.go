package health

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	healthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/health/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/health/v1/healthv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/health and lifeholder.health.v1.HealthService (ARCH-V2 §7.2): Anna's
// saved Nordlicht profile with her member number, payslips with a Zusatzbeitrag rise, calendar
// proposals (one dismissed), a manual entry, a matched bonus payout; Boris's own AOK profile, one
// manual entry and a flat rate. Every year's overview through both APIs as Anna and as Boris, the
// answers in the REST shape and refusals by their code. Health is private per person: neither API
// gives the spouse the other's insurer, entries, rates, payout or a count of them, nor lets him
// change or delete her entries.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// wholeEuros writes REST's whole-euro yearly figures with two decimals, as Money carries them.
func wholeEuros(v any) any {
	o, _ := v.(map[string]any)
	if o == nil {
		return v
	}
	if z, ok := o["zusatz"].(map[string]any); ok {
		for _, k := range []string{"per_year_vs_average", "per_year_change"} {
			if s, ok := z[k].(string); ok && !strings.Contains(s, ".") {
				z[k] = s + ".00"
			}
		}
	}
	return v
}

func TestContractHealth(t *testing.T) {
	f := newFixture(t, at("2025-12-01"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.SaveProfile(ctx, a, Profile{InsurerName: "Nordlicht Krankenkasse", InsurerIBAN: "DE02120300000000202051",
		MemberNo: "A123456789", BonusProgramme: true, WatchZusatz: true, BonusDeadlineMonth: 3, BonusDeadlineDay: 31,
		Bonusheft: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveProfile(ctx, b, Profile{InsurerName: "AOK Muster", BonusProgramme: true, BonusDeadlineMonth: 6,
		BonusDeadlineDay: 30}); err != nil {
		t.Fatal(err)
	}
	f.kv.by[a.UserID] = []payport.KVContribution{slip(month(2025, 10), "2.5"), slip(month(2025, 11), "2.5"),
		slip(month(2025, 12), "2.9"), slip(month(2026, 1), "3.3")}
	f.kv.by[b.UserID] = []payport.KVContribution{slip(month(2025, 11), "1.7")}
	f.cal.by[a.UserID] = []CalendarEvent{
		{Ref: "ev1", Summary: "Zahnarzt Kontrolle", Day: mustDay("2025-03-10")},
		{Ref: "ev2", Summary: "Grippeimpfung", Day: mustDay("2025-10-20")},
		{Ref: "ev3", Summary: "Check-up Hausarzt", Day: mustDay("2025-11-05")},
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	o, err := f.svc.Overview(ctx, a, 2025)
	if err != nil || len(o.Entries) != 3 {
		t.Fatalf("proposals: %v %+v", err, o.Entries)
	}
	if err := f.svc.DeleteEntry(ctx, a, o.Entries[1].ID); err != nil {
		t.Fatal(err)
	}
	sports, err := f.svc.AddEntry(ctx, a, EntryInput{Kind: KindSports, DoneOn: mustDay("2025-06-01"), Title: "Sportverein"})
	if err != nil {
		t.Fatal(err)
	}
	borisEntry, err := f.svc.AddEntry(ctx, b, EntryInput{Kind: KindCourse, DoneOn: mustDay("2025-05-12"), Title: "Rückenkurs"})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Set(at("2026-04-20"))
	f.bookings.by[a.UserID] = []finport.Booking{{ID: uuid.New(), OwnerID: a.UserID, BookingDate: mustDay("2026-04-15"),
		Amount: d("150.00"), Currency: "EUR", Name: "NORDLICHT KRANKENKASSE", Purpose: "Bonusprogramm 2025"}}
	if res, err := f.svc.Check(ctx, a); err != nil || res.Paid != 1 {
		t.Fatalf("payout: %v %v", res, err)
	}
	anna := []uuid.UUID{o.Entries[0].ID, o.Entries[1].ID, o.Entries[2].ID, sports.ID}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	overview := func(year int32) rpctest.Op {
		return op("GET", "/api/health/overview?year="+strconv.Itoa(int(year)), "", healthv1connect.HealthServiceGetHealthOverviewProcedure,
			&healthv1.GetHealthOverviewRequest{Year: year}, &healthv1.GetHealthOverviewResponse{})
	}
	overviewShape := rpctest.Shape{Wrap: "overview", Rest: wholeEuros}
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		for _, year := range []int32{2024, 2025, 2026} {
			got := rpctest.Same(t, h, "GetHealthOverview "+strconv.Itoa(int(year))+" as "+as.name, overview(year), overviewShape).(map[string]any)
			if as.name == "Anna" && year == 2025 {
				if es, _ := got["entries"].([]any); len(es) != 4 {
					t.Errorf("Anna's 2025 entries: %v", es)
				}
				if bonus := got["bonus"].(map[string]any); bonus["payout_amount"] != "150.00" {
					t.Errorf("Anna's payout: %v", bonus)
				}
			}
		}
	}

	// Private per person: nothing of Anna's reaches Boris through either API, not even a count.
	who = b
	for _, year := range []int32{2025, 2026} {
		o := overview(year)
		code, body := rpctest.Do(t, h, o.Method, o.Target, "")
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("overview as Boris: REST %d, RPC %d %q", code, rc, reason)
		}
		rpcBody := asJSON(t, o.Resp)
		for _, secret := range []string{"Nordlicht", "A123456789", "DE02120300000000202051", "Sportverein", "Zahnarzt", "Check-up",
			"150.00", "3.30", anna[0].String(), anna[3].String()} {
			if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
				t.Errorf("overview %d: Boris sees Anna's %s", year, secret)
			}
		}
		resp := o.Resp.(*healthv1.GetHealthOverviewResponse)
		if n := len(resp.GetOverview().GetEntries()); year == 2025 && n != 1 {
			t.Errorf("Boris's 2025 entries: %d, want his one", n)
		}
	}
	for _, id := range anna {
		rpctest.Fails(t, h, "UpdateHealthEntry of Anna's as Boris", "not_found", op("PATCH", "/api/health/entries/"+id.String(),
			`{"status":"confirmed"}`, healthv1connect.HealthServiceUpdateHealthEntryProcedure,
			&healthv1.UpdateHealthEntryRequest{Id: id.String(), Status: healthv1.EntryStatus_ENTRY_STATUS_CONFIRMED.Enum()},
			&healthv1.UpdateHealthEntryResponse{}))
		rpctest.Fails(t, h, "DeleteHealthEntry of Anna's as Boris", "not_found", op("DELETE", "/api/health/entries/"+id.String(), "",
			healthv1connect.HealthServiceDeleteHealthEntryProcedure, &healthv1.DeleteHealthEntryRequest{Id: id.String()},
			&healthv1.DeleteHealthEntryResponse{}))
	}

	// Changes through both APIs, as Anna. A profile save answers the same; an entry through each.
	who = a
	rpctest.Same(t, h, "SaveHealthProfile", op("PUT", "/api/health/profile",
		`{"insurer_name":"Nordlicht Krankenkasse","insurer_iban":"DE02120300000000202051","member_no":"A123456789",`+
			`"watch_zusatz":true,"bonus_programme":true,"bonus_deadline_month":4,"bonus_deadline_day":30,"bonusheft":false}`,
		healthv1connect.HealthServiceSaveHealthProfileProcedure, &healthv1.SaveHealthProfileRequest{InsurerName: "Nordlicht Krankenkasse",
			InsurerIban: "DE02120300000000202051", MemberNo: "A123456789", WatchZusatz: true, BonusProgramme: true, BonusDeadlineMonth: 4,
			BonusDeadlineDay: 30}, &healthv1.SaveHealthProfileResponse{}), rpctest.Shape{Wrap: "profile"})
	title := "Yoga"
	rpctest.Same(t, h, "AddHealthEntry", op("POST", "/api/health/entries", `{"kind":"course","done_on":"2026-02-03","title":"Yoga"}`,
		healthv1connect.HealthServiceAddHealthEntryProcedure, &healthv1.AddHealthEntryRequest{Kind: healthv1.Kind_KIND_COURSE,
			DoneOn: "2026-02-03", Title: &title}, &healthv1.AddHealthEntryResponse{}), rpctest.Shape{Wrap: "entry", Ignore: []string{"id"}})
	rpctest.Fails(t, h, "AddHealthEntry too old", "bad_request", op("POST", "/api/health/entries", `{"kind":"course","done_on":"1999-02-03"}`,
		healthv1connect.HealthServiceAddHealthEntryProcedure, &healthv1.AddHealthEntryRequest{Kind: healthv1.Kind_KIND_COURSE,
			DoneOn: "1999-02-03"}, &healthv1.AddHealthEntryResponse{}))
	// Confirming the dentist proposal through each API leaves the same entry.
	rpctest.Same(t, h, "UpdateHealthEntry", op("PATCH", "/api/health/entries/"+anna[0].String(), `{"status":"confirmed","title":"Zahnarzt"}`,
		healthv1connect.HealthServiceUpdateHealthEntryProcedure, &healthv1.UpdateHealthEntryRequest{Id: anna[0].String(),
			Status: healthv1.EntryStatus_ENTRY_STATUS_CONFIRMED.Enum(), Title: proto.String("Zahnarzt")},
		&healthv1.UpdateHealthEntryResponse{}), rpctest.Shape{Wrap: "entry"})
	rpctest.Same(t, h, "UpdateHealthEntry kind and day", op("PATCH", "/api/health/entries/"+sports.ID.String(),
		`{"kind":"other","done_on":"2025-06-02"}`, healthv1connect.HealthServiceUpdateHealthEntryProcedure,
		&healthv1.UpdateHealthEntryRequest{Id: sports.ID.String(), Kind: healthv1.Kind_KIND_OTHER.Enum(), DoneOn: proto.String("2025-06-02")},
		&healthv1.UpdateHealthEntryResponse{}), rpctest.Shape{Wrap: "entry"})
	// The bonus year: the hand-in, then a manual payout, through both.
	rpctest.Same(t, h, "SaveHealthBonusYear", op("PUT", "/api/health/bonus-years/2025", `{"submitted_on":"2026-02-10"}`,
		healthv1connect.HealthServiceSaveHealthBonusYearProcedure, &healthv1.SaveHealthBonusYearRequest{Year: 2025,
			SubmittedOn: proto.String("2026-02-10")}, &healthv1.SaveHealthBonusYearResponse{}), rpctest.Shape{Wrap: "bonus"})
	rpctest.Same(t, h, "SaveHealthBonusYear manual", op("PUT", "/api/health/bonus-years/2025",
		`{"submitted_on":"2026-02-10","manual_payout":true,"payout_amount":"120.5","paid_on":"2026-04-01"}`,
		healthv1connect.HealthServiceSaveHealthBonusYearProcedure, &healthv1.SaveHealthBonusYearRequest{Year: 2025,
			SubmittedOn: proto.String("2026-02-10"), ManualPayout: true, PayoutAmount: proto.String("120.5"), PaidOn: proto.String("2026-04-01")},
		&healthv1.SaveHealthBonusYearResponse{}), rpctest.Shape{Wrap: "bonus"})
	rpctest.Fails(t, h, "SaveHealthBonusYear amount without a day", "bad_request", op("PUT", "/api/health/bonus-years/2025",
		`{"manual_payout":true,"payout_amount":"120.5"}`, healthv1connect.HealthServiceSaveHealthBonusYearProcedure,
		&healthv1.SaveHealthBonusYearRequest{Year: 2025, ManualPayout: true, PayoutAmount: proto.String("120.5")},
		&healthv1.SaveHealthBonusYearResponse{}))
	rpctest.Same(t, h, "GetHealthOverview after the changes", overview(2025), overviewShape)
	// Deleting: the manual entry through REST, the confirmed calendar one (dismissed) through the RPC.
	if code, body := rpctest.Do(t, h, "DELETE", "/api/health/entries/"+sports.ID.String(), ""); code != http.StatusNoContent {
		t.Fatalf("REST delete: %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, healthv1connect.HealthServiceDeleteHealthEntryProcedure,
		&healthv1.DeleteHealthEntryRequest{Id: anna[0].String()}, &healthv1.DeleteHealthEntryResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete: %d %s", code, reason)
	}
	rpctest.Fails(t, h, "UpdateHealthEntry deleted", "not_found", op("PATCH", "/api/health/entries/"+sports.ID.String(), `{"title":"x"}`,
		healthv1connect.HealthServiceUpdateHealthEntryProcedure, &healthv1.UpdateHealthEntryRequest{Id: sports.ID.String(),
			Title: proto.String("x")}, &healthv1.UpdateHealthEntryResponse{}))
	rpctest.Same(t, h, "GetHealthOverview after the deletes", overview(2025), overviewShape)
	// The check queues through both.
	before := len(f.jobs.checks())
	rpctest.Same(t, h, "CheckHealth", op("POST", "/api/health/check", "", healthv1connect.HealthServiceCheckHealthProcedure,
		&healthv1.CheckHealthRequest{}, &healthv1.CheckHealthResponse{}), rpctest.Shape{})
	if n := len(f.jobs.checks()) - before; n != 2 {
		t.Errorf("checks queued: %d, want 2", n)
	}
	// Boris's own entry is untouched by all of it.
	who = b
	resp := &healthv1.GetHealthOverviewResponse{}
	if code, reason := rpctest.Call(t, h, healthv1connect.HealthServiceGetHealthOverviewProcedure, &healthv1.GetHealthOverviewRequest{Year: 2025},
		resp); code != http.StatusOK || len(resp.GetOverview().GetEntries()) != 1 ||
		resp.GetOverview().GetEntries()[0].GetId() != borisEntry.ID.String() || resp.GetOverview().GetProfile().GetInsurerName() != "AOK Muster" {
		t.Errorf("Boris's overview: %d %q %v", code, reason, resp)
	}
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
