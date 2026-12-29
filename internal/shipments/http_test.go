package shipments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	sh      Shipment
	created bool
	err     error
	added   AddInput
	filter  ListFilter
	patch   Patch
	calls   []string
}

func (f *fakeUseCases) Add(_ context.Context, _ scope.Scope, in AddInput) (Shipment, bool, error) {
	f.added = in
	return f.sh, f.created, f.err
}
func (f *fakeUseCases) List(_ context.Context, _ scope.Scope, fl ListFilter) (Page, error) {
	f.filter = fl
	return Page{Items: []Shipment{f.sh}, NextCursor: "next"}, f.err
}
func (f *fakeUseCases) Get(context.Context, scope.Scope, uuid.UUID) (Shipment, error) {
	return f.sh, f.err
}
func (f *fakeUseCases) Update(_ context.Context, _ scope.Scope, _ uuid.UUID, p Patch) (Shipment, error) {
	f.patch = p
	return f.sh, f.err
}
func (f *fakeUseCases) Delete(context.Context, scope.Scope, uuid.UUID) error {
	f.calls = append(f.calls, "delete")
	return f.err
}
func (f *fakeUseCases) Refresh(context.Context, scope.Scope, uuid.UUID) (Shipment, error) {
	f.calls = append(f.calls, "refresh")
	return f.sh, f.err
}
func (f *fakeUseCases) Carriers() Carriers {
	return NewCarriers(&fakeCarrier{id: DHL}, &fakeCarrier{id: DeutschePost})
}

const origin = "https://lh.example.test"

var me = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func withScope(s scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func newHTTP(uc UseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s), httpx.CSRF(origin)}, NewServer(uc), discard)
	return mux
}

func sampleShipment() Shipment {
	eta := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	return Shipment{ID: uuid.New(), OwnerID: me.UserID, HouseholdID: me.HouseholdID, Visibility: scope.Private,
		Carrier: DHL, TrackingNumber: "00340434161094000501", Label: "Schuhe", Status: StatusOutForDelivery,
		StatusText: "In Zustellung", ETAFrom: &eta, Source: SourceManual, Order: &Order{Shop: "amazon", OrderRef: "302-1"},
		Events: []Event{{At: eta, Code: StatusOutForDelivery, Description: "In Zustellung", Location: "Berlin"}}}
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPRoutes(t *testing.T) {
	sh := sampleShipment()
	tests := []struct {
		name, method, target, body string
		uc                         *fakeUseCases
		want                       int
		check                      func(t *testing.T, uc *fakeUseCases, body map[string]any)
	}{
		{"list", "GET", "/api/shipments?scope=mine&active=true&limit=5", "", &fakeUseCases{sh: sh}, 200,
			func(t *testing.T, uc *fakeUseCases, body map[string]any) {
				if uc.filter != (ListFilter{Scope: ListMine, ActiveOnly: true, Limit: 5}) || body["next_cursor"] != "next" {
					t.Errorf("filter %+v body %v", uc.filter, body)
				}
				item := body["items"].([]any)[0].(map[string]any)
				if item["carrier_name"] != "DHL" || item["api_tracking"] != true || item["is_mine"] != true ||
					!strings.Contains(item["tracking_url"].(string), "00340434161094000501") || item["events"] != nil {
					t.Errorf("item %v", item)
				}
			}},
		{"list bad scope", "GET", "/api/shipments?scope=everyone", "", &fakeUseCases{}, 400, nil},
		{"add created", "POST", "/api/shipments", `{"tracking_number":"1Z 999","carrier":"ups","label":"x","shop":"Amazon","order_ref":"1"}`,
			&fakeUseCases{sh: sh, created: true}, 201, func(t *testing.T, uc *fakeUseCases, _ map[string]any) {
				if uc.added != (AddInput{TrackingNumber: "1Z 999", Carrier: UPS, Label: "x", Shop: "Amazon", OrderRef: "1"}) {
					t.Errorf("added %+v", uc.added)
				}
			}},
		{"add existing", "POST", "/api/shipments", `{"tracking_number":"00340434161094000501"}`, &fakeUseCases{sh: sh}, 200, nil},
		{"add bad number", "POST", "/api/shipments", `{"tracking_number":"123456"}`, &fakeUseCases{err: ErrBadNumber}, 422,
			func(t *testing.T, _ *fakeUseCases, body map[string]any) {
				if body["code"] != "bad_tracking_number" {
					t.Errorf("code %v", body["code"])
				}
			}},
		{"add unknown carrier", "POST", "/api/shipments", `{"tracking_number":"ABCDEFGH1"}`, &fakeUseCases{err: ErrUnknownCarrier}, 422, nil},
		{"add malformed json", "POST", "/api/shipments", `{"tracking_number":`, &fakeUseCases{}, 400, nil},
		{"get with history", "GET", "/api/shipments/" + sh.ID.String(), "", &fakeUseCases{sh: sh}, 200,
			func(t *testing.T, _ *fakeUseCases, body map[string]any) {
				evs := body["events"].([]any)
				if len(evs) != 1 || evs[0].(map[string]any)["location"] != "Berlin" || body["order"].(map[string]any)["shop_name"] != "Amazon" {
					t.Errorf("body %v", body)
				}
			}},
		{"get missing", "GET", "/api/shipments/" + sh.ID.String(), "", &fakeUseCases{err: ErrNotFound}, 404, nil},
		{"patch", "PATCH", "/api/shipments/" + sh.ID.String(), `{"label":"Jacke","carrier":"gls","visibility":"household"}`,
			&fakeUseCases{sh: sh}, 200, func(t *testing.T, uc *fakeUseCases, _ map[string]any) {
				if *uc.patch.Label != "Jacke" || *uc.patch.Carrier != GLS || *uc.patch.Visibility != scope.Household {
					t.Errorf("patch %+v", uc.patch)
				}
			}},
		{"patch not owner", "PATCH", "/api/shipments/" + sh.ID.String(), `{"label":"x"}`, &fakeUseCases{err: ErrForbidden}, 403, nil},
		{"delete", "DELETE", "/api/shipments/" + sh.ID.String(), "", &fakeUseCases{}, 204, nil},
		{"refresh", "POST", "/api/shipments/" + sh.ID.String() + "/refresh", "", &fakeUseCases{sh: sh}, 202, nil},
		{"carriers", "GET", "/api/shipments/carriers", "", &fakeUseCases{}, 200, nil},
		{"detect", "GET", "/api/shipments/detect?number=01234%20567890123", "", &fakeUseCases{}, 200,
			func(t *testing.T, _ *fakeUseCases, body map[string]any) {
				cs := body["carriers"].([]any)
				if body["number"] != "01234567890123" || body["valid"] != true || len(cs) != 2 || cs[0] != "hermes" {
					t.Errorf("detect %v", body)
				}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, newHTTP(tc.uc, me), tc.method, tc.target, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
			}
			var body map[string]any
			if strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "{") {
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
			}
			if tc.check != nil {
				tc.check(t, tc.uc, body)
			}
		})
	}
}

func TestHTTPCarriersList(t *testing.T) {
	rec := do(t, newHTTP(&fakeUseCases{}, me), "GET", "/api/shipments/carriers", "")
	var cs []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &cs); err != nil {
		t.Fatal(err)
	}
	if len(cs) != len(AllCarriers) || cs[0]["id"] != "dhl" || cs[0]["api_tracking"] != true || cs[2]["api_tracking"] != false {
		t.Fatalf("carriers = %v", cs)
	}
}

func TestHTTPRequiresScopeAndCSRF(t *testing.T) {
	uc := &fakeUseCases{sh: sampleShipment()}
	if rec := do(t, newHTTP(uc, scope.Scope{}), "GET", "/api/shipments", ""); rec.Code != 401 {
		t.Errorf("no scope: %d", rec.Code)
	}
	if rec := do(t, newHTTP(uc, scope.Scope{}), "GET", "/api/shipments/carriers", ""); rec.Code != 401 {
		t.Errorf("no scope carriers: %d", rec.Code)
	}
	req := httptest.NewRequest("POST", "/api/shipments", strings.NewReader(`{"tracking_number":"1Z999AA10123456784"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	newHTTP(uc, me).ServeHTTP(rec, req)
	if rec.Code != 403 || uc.added.TrackingNumber != "" {
		t.Errorf("cross-origin add: %d", rec.Code)
	}
	big := `{"tracking_number":"` + strings.Repeat("1", maxBody) + `"}`
	if rec := do(t, newHTTP(uc, me), "POST", "/api/shipments", big); rec.Code != 413 {
		t.Errorf("oversized body: %d", rec.Code)
	}
}
