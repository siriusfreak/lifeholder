package server

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// An invented EquatePlus release confirmation in euros (100 shares, 45 sold to cover) and a schedule
// of one future vest.
const (
	eqpRelease  = "Release date;Shares released;FMV per share;Currency;Shares sold to cover;Sale price;ISIN\n16.03.2026;100;110,00;EUR;45;109,50;US00000EQP03\n"
	eqpSchedule = "\"Plan\",\"Available from\",\"Instrument type\",\"Quantity\",\"Current value\",\"Current value (unit)\"\n" +
		"\"Restricted Stock\",\"15 Sept 2099\",\"restricted stock unit\",\"40\",3600.00,\"€\"\n"
)

// The broker plugins in the official build (roadmap X5): ibkr, traderepublic and equateplus are on
// without configuration and invest imports through them; a disabled one turns its imports off and
// leaves the others alone.
func TestBrokerPlugins(t *testing.T) {
	csv, err := os.ReadFile("../plugins/traderepublic/testdata/tr_export.csv")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("enabled", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())})
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		for id, egress := range map[string][]string{"ibkr": {"*.interactivebrokers.com"}, "traderepublic": nil, "equateplus": nil} {
			u := reportUnit(t, rep, id)
			if u.Kind != "plugin" || u.Status != unitEnabled || !slices.Equal(u.Egress, egress) ||
				u.Package != "github.com/siriusfreak/lifeholder/plugins/"+id+"/register" {
				t.Fatalf("the report's plugin %s: %+v", id, u)
			}
		}
		var im struct {
			Added  int    `json:"added"`
			Status string `json:"status"`
		}
		anna.upload("/api/invest/imports/tr-csv", "tr.csv", csv, nil, http.StatusCreated, &im)
		if im.Added == 0 || im.Status != "done" {
			t.Fatalf("Trade Republic import = %+v", im)
		}
		// EquatePlus's files are read by its plugin: a release in euros and its sell to cover, and
		// the schedule of future vests.
		im.Added, im.Status = 0, ""
		anna.upload("/api/invest/imports/equateplus-csv", "release.csv", []byte(eqpRelease), nil, http.StatusCreated, &im)
		if im.Added != 2 || im.Status != "done" {
			t.Fatalf("EquatePlus import = %+v", im)
		}
		var sched struct {
			Items []struct {
				Shares string `json:"shares"`
			} `json:"items"`
		}
		anna.upload("/api/invest/upcoming-vests", "UPCOMING_ASSET_AVAILABILITY.csv", []byte(eqpSchedule), nil, http.StatusOK, &sched)
		if len(sched.Items) != 1 || sched.Items[0].Shares != "40" {
			t.Fatalf("EquatePlus schedule = %+v", sched)
		}
	})
	t.Run("equateplus disabled", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())}, disableEnv, "equateplus")
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		anna.upload("/api/invest/imports/equateplus-csv", "release.csv", []byte(eqpRelease), nil, http.StatusServiceUnavailable, nil)
		anna.upload("/api/invest/upcoming-vests", "UPCOMING_ASSET_AVAILABILITY.csv", []byte(eqpSchedule), nil,
			http.StatusServiceUnavailable, nil)
	})
	t.Run("traderepublic disabled", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())}, disableEnv, "traderepublic")
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		if u := reportUnit(t, rep, "traderepublic"); u.Status != unitDisabled {
			t.Fatalf("the report's plugin: %+v", u)
		}
		if u := reportUnit(t, rep, "ibkr"); u.Status != unitEnabled {
			t.Fatalf("ibkr: %+v", u)
		}
		anna.upload("/api/invest/imports/tr-csv", "tr.csv", csv, nil, http.StatusServiceUnavailable, nil)
		// The broker is unknown for a new account; the core's "other" stays.
		anna.json(http.MethodPost, "/api/invest/accounts", strings.NewReader(`{"broker":"trade_republic","label":"TR"}`),
			"application/json", http.StatusBadRequest, nil)
		anna.json(http.MethodPost, "/api/invest/accounts", strings.NewReader(`{"broker":"other","label":"Depot"}`),
			"application/json", http.StatusCreated, nil)
	})
}
