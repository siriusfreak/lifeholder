package shipments

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{"defaults", nil, Config{PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays}, false},
		{"set", map[string]string{"SHIPMENTS_POLL_INTERVAL": "3h"},
			Config{PollInterval: 3 * time.Hour, RefundAlertDays: DefaultRefundAlertDays}, false},
		{"refund alert", map[string]string{"SHIPMENTS_REFUND_ALERT_DAYS": "30"}, Config{PollInterval: DefaultPollInterval,
			RefundAlertDays: 30}, false},
		{"refund alert too short", map[string]string{"SHIPMENTS_REFUND_ALERT_DAYS": "1"}, Config{}, true},
		{"poll too often", map[string]string{"SHIPMENTS_POLL_INTERVAL": "1m"}, Config{}, true},
		{"poll not a duration", map[string]string{"SHIPMENTS_POLL_INTERVAL": "often"}, Config{}, true},
		// The carrier plugins read their own keys (plugins/dhl, gls, track17): the module ignores them.
		{"carrier keys", map[string]string{"SHIPMENTS_DHL_RECIPIENT_PLZ": "10115", "SHIPMENTS_DHL_DAILY_LIMIT": "0",
			"SHIPMENTS_GLS_USER": "u", "SHIPMENTS_17TRACK_API_KEY": "t", "SHIPMENTS_17TRACK_CARRIERS": "dhl"},
			Config{RecipientPLZ: "10115", PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays}, false},
		{"plz", map[string]string{"SHIPMENTS_DHL_RECIPIENT_PLZ": "1011"}, Config{}, true},
		{"plz new name", map[string]string{"SHIPMENTS_RECIPIENT_PLZ": "10115"},
			Config{RecipientPLZ: "10115", PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays}, false},
		// An optional adapter's switch is its own (AdapterFactory): the module ignores it.
		{"optional adapter switch", map[string]string{"SHIPMENTS_EXAMPLE_ENABLED": "maybe"},
			Config{PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays}, false},
		{"plz both names agree", map[string]string{"SHIPMENTS_RECIPIENT_PLZ": "10115", "SHIPMENTS_DHL_RECIPIENT_PLZ": "10115"},
			Config{RecipientPLZ: "10115", PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays}, false},
		{"plz both names differ", map[string]string{"SHIPMENTS_RECIPIENT_PLZ": "10115", "SHIPMENTS_DHL_RECIPIENT_PLZ": "10117"}, Config{}, true},
		{"plz new name bad", map[string]string{"SHIPMENTS_RECIPIENT_PLZ": "D-10115"}, Config{}, true},
		{"cadence", map[string]string{"SHIPMENTS_POLL_CADENCE": "in_transit=4h, out_for_delivery=30m"},
			Config{PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays,
				Cadence: func() map[StatusCode]time.Duration {
					c := DefaultCadence()
					c[StatusInTransit], c[StatusOutForDelivery] = 4*time.Hour, 30*time.Minute
					return c
				}()}, false},
		{"cadence terminal", map[string]string{"SHIPMENTS_POLL_CADENCE": "delivered=1h"}, Config{}, true},
		{"cadence too fast", map[string]string{"SHIPMENTS_POLL_CADENCE": "in_transit=1m"}, Config{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadConfig(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}

// nopDB satisfies ModuleDB for wiring tests that never touch the database.
type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func TestModuleWiring(t *testing.T) {
	m, err := NewModule(Config{}, Deps{DB: nopDB{}, Jobs: &recordingInserter{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 2 { // poll, expire
		t.Errorf("periodic jobs = %d", len(c.Periodic()))
	}
	// Without a key the operator sees DHL as not configured.
	st := m.CarrierStates()
	var services []string
	for _, s := range st {
		if s.State != GateNotConfigured {
			t.Errorf("carrier state = %+v", s)
		}
		services = append(services, s.Service)
	}
	if strings.Join(services, ",") != "dhl,gls,17track" {
		t.Errorf("carrier states = %+v", st)
	}
	if tr := m.Triggers(); len(tr) != 1 || tr[0].Name != "shipments.expire" {
		t.Errorf("triggers = %+v", tr)
	}
	tools, err := set.ToolRegistry()
	if err != nil || tools == nil {
		t.Fatalf("tools: %v", err)
	}
	if _, err := set.RefRegistry(); err != nil {
		t.Fatal(err)
	}
	if m.Service() == nil || len(m.Tools()) != 1 || m.Tools()[0].Name() != "list_shipments" || m.Tools()[0].Mutating() {
		t.Error("list_shipments tool missing or mutating")
	}
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{withScope(me)})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/shipments/carriers", nil))
	if rec.Code != 200 {
		t.Fatalf("carriers route: %d %s", rec.Code, rec.Body)
	}
}

type fakeLister struct {
	page Page
	got  ListFilter
}

func (f *fakeLister) List(_ context.Context, _ scope.Scope, fl ListFilter) (Page, error) {
	f.got = fl
	return f.page, nil
}

func TestListForAgent(t *testing.T) {
	sh := sampleShipment()
	shared := sampleShipment()
	shared.OwnerID, shared.Visibility, shared.Order, shared.Carrier = uuid.New(), scope.Household, nil, Hermes
	l := &fakeLister{page: Page{Items: []Shipment{sh, shared}}}
	now := sh.CreatedAt.Add(50 * time.Hour)
	out, err := listForAgent(context.Background(), l, me, ListShipmentsInput{ActiveOnly: true, Limit: 500}, now)
	if err != nil {
		t.Fatal(err)
	}
	if l.got != (ListFilter{Scope: ListAll, ActiveOnly: true, HideExpired: true, Limit: 50}) {
		t.Errorf("filter = %+v", l.got)
	}
	a, b := out.Shipments[0], out.Shipments[1]
	if a.Ref != "shipment:"+sh.ID.String() || a.Carrier != "DHL" || a.Shop != "Amazon" || a.Status != "out_for_delivery" || !a.Mine || a.Shared {
		t.Errorf("own parcel = %+v", a)
	}
	if b.Mine || !b.Shared || b.Carrier != "Hermes" || b.Shop != "" {
		t.Errorf("spouse's shared parcel = %+v", b)
	}
	if a.DaysSinceNews != sh.DaysSinceNews(now) {
		t.Errorf("days since news = %d", a.DaysSinceNews)
	}
	if _, err := listForAgent(context.Background(), l, me, ListShipmentsInput{}, now); err != nil || l.got.Limit != 20 {
		t.Errorf("default limit = %d %v", l.got.Limit, err)
	}
	if _, err := listForAgent(context.Background(), l, me, ListShipmentsInput{IncludeStale: true}, now); err != nil || l.got.HideExpired {
		t.Errorf("include_stale: %+v %v", l.got, err)
	}
}
