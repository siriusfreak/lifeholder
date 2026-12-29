package server

import (
	"net/http"
	"os"
	"testing"
)

// The statement plugins in the official build (roadmap X7): amex, klarna and paypal are on without
// configuration, and an American Express or PayPal download reaches finance's importers through them.
// finance.New builds the service before Bind hands it the plugins' formats, so this is the check that
// the composed server reads them (the review of X7 found it refusing both with 415 unknown_format).
func TestStatementPlugins(t *testing.T) {
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	amex := read("../plugins/amex/testdata/amex_de_aktivitaet.csv")
	paypal := read("../plugins/paypal/testdata/paypal_aktivitaeten.csv")
	type imported struct {
		Format     string `json:"format"`
		Imported   int    `json:"imported"`
		SkippedOld int    `json:"skipped_old"`
		Duplicates int    `json:"duplicates"`
	}
	t.Run("enabled", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())})
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		for _, id := range []string{"amex", "klarna", "paypal"} {
			u := reportUnit(t, rep, id)
			if u.Kind != "plugin" || u.Status != unitEnabled || len(u.Egress) != 0 ||
				u.Package != "github.com/siriusfreak/lifeholder/plugins/"+id+"/register" {
				t.Fatalf("the report's plugin %s: %+v", id, u)
			}
		}
		for _, c := range []struct {
			name, format string
			data         []byte
		}{{"amex.csv", "csv:amex", amex}, {"paypal.csv", "csv:paypal", paypal}} {
			var im imported
			anna.upload("/api/finance/imports", c.name, c.data, map[string]string{"visibility": "private"},
				http.StatusCreated, &im)
			if im.Format != c.format || im.Imported+im.SkippedOld+im.Duplicates == 0 {
				t.Fatalf("import of %s = %+v", c.name, im)
			}
		}
	})
	t.Run("amex disabled", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())}, disableEnv, "amex")
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		if u := reportUnit(t, rep, "amex"); u.Status != unitDisabled {
			t.Fatalf("the report's plugin: %+v", u)
		}
		for _, id := range []string{"klarna", "paypal"} {
			if u := reportUnit(t, rep, id); u.Status != unitEnabled {
				t.Fatalf("%s: %+v", id, u)
			}
		}
		anna.upload("/api/finance/imports", "amex.csv", amex, map[string]string{"visibility": "private"},
			http.StatusUnsupportedMediaType, nil)
		var im imported
		anna.upload("/api/finance/imports", "paypal.csv", paypal, map[string]string{"visibility": "private"},
			http.StatusCreated, &im)
		if im.Format != "csv:paypal" {
			t.Fatalf("import of paypal.csv = %+v", im)
		}
	})
}
