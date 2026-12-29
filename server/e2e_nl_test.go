package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// profileNL is the core with the Dutch pack (roadmap §11, NL-0: "profile core+nl builds and
// boots"): no German pack module, LIFEHOLDER_PACKS=nl.
var profileNL = buildProfile{name: "core+nl", has: func(c component) bool { return c.pack == "" || c.pack == "nl" }, packs: "nl"}

// TestNLCatalogues: every Dutch catalogue passes its consumer's full checks with every module
// linked (the pack's own test sees the module kinds' envelopes only, ADR 0004 §9), and the prompt
// fragments fit their bases.
func TestNLCatalogues(t *testing.T) {
	t.Cleanup(region.EnableAll)
	t.Cleanup(func() {
		set, err := pack.Enable([]string{"de"}, pack.Options{})
		if err == nil {
			err = errors.Join(installCatalogs(set), bindCatalogs(set))
		}
		if err != nil {
			t.Error(err)
		}
	})
	set, err := pack.Enable([]string{"nl"}, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(installCatalogs(set), bindCatalogs(set), prompts.Check(set)); err != nil {
		t.Fatal(err)
	}
}

// TestNLProof is NL-0's exit criterion (roadmap §11) on the HTTP surface: the core+nl profile boots
// for a Dutch household; it imports an ING CSV, an ABN AMRO TAB file and a Rabobank CSV; the bank
// list of Enable Banking is the Dutch one; a tax notice's objection deadline runs over
// Ascension and the equated 15 May 2026 (Algemene termijnenwet); a consumer contract of 2015 is
// cancellable any time with a month's notice (Wet van Dam), where German law would renew it by a
// year; the household's content languages are Dutch (full-text search follows them); and no German
// unit answers: no German pack module, every tax register says tax.not_applicable.
func TestNLProof(t *testing.T) {
	t.Cleanup(region.EnableAll)
	t.Cleanup(func() {
		set, err := pack.Enable([]string{"de"}, pack.Options{})
		if err == nil {
			err = errors.Join(installCatalogs(set), bindCatalogs(set))
		}
		if err != nil {
			t.Error(err)
		}
	})
	// Enable Banking behind the plugins' egress check: the bank list of the country asked.
	var asked []string
	var mu sync.Mutex
	eb := handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api.enablebanking.com" || r.URL.Path != "/aspsps" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		c := r.URL.Query().Get("country")
		mu.Lock()
		asked = append(asked, c)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"aspsps":[{"name":"ING","country":%q},{"name":"ABN AMRO","country":%q}]}`, c, c)
	})}
	e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), withProfile(profileNL), withPluginTransport(eb)},
		"HOUSEHOLD_COUNTRY", "NL", "HOUSEHOLD_TZ", "Europe/Amsterdam",
		"ENABLEBANKING_APP_ID", "app-1", "ENABLEBANKING_KEY_PATH", ebKeyFile(t))
	if err := e.app.start(e.ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	resp, err := http.Get(e.srv.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/readyz = %d", resp.StatusCode)
	}
	if got := region.Default().Code; got != "NL" {
		t.Errorf("region.Default() = %s", got)
	}
	if got := e.app.loc.String(); got != "Europe/Amsterdam" {
		t.Errorf("zone %s", got)
	}
	for _, m := range e.app.modules.Names() {
		if p := packModules(e.app.modules)[m]; p != "" && p != "nl" {
			t.Errorf("module %s of pack %s runs in core+nl", m, p)
		}
	}

	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var me struct {
		Packs     []string `json:"packs"`
		Household struct {
			Country          string   `json:"country"`
			Region           string   `json:"region"`
			Timezone         string   `json:"timezone"`
			ContentLanguages []string `json:"content_languages"`
		} `json:"household"`
	}
	anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
	if !slices.Equal(me.Packs, []string{"nl"}) || me.Household.Country != "NL" || me.Household.Region != "NL" {
		t.Errorf("me: packs %v, household %+v", me.Packs, me.Household)
	}
	// Full-text search reads the household's content languages (sdk/index: nl is
	// Postgres's dutch configuration): the pack's language comes first.
	if len(me.Household.ContentLanguages) == 0 || me.Household.ContentLanguages[0] != "nl" {
		t.Errorf("content languages %v, want nl first", me.Household.ContentLanguages)
	}

	// No German tax register answers a Dutch household (ADR 0004 §6, K10).
	year := tax.SupportedYears()[len(tax.SupportedYears())-1]
	for _, proc := range registerProcedures {
		if status, reason := registerCall(t, anna, proc, fmt.Sprintf(`{"year":%d}`, year)); status != http.StatusBadRequest ||
			reason != "tax.not_applicable" {
			t.Errorf("%s: %d %q, want 400 tax.not_applicable", proc, status, reason)
		}
	}

	// The Dutch banks' exports (synthetic) import into new accounts: ING's CSV with the sign in «Af
	// Bij» and YYYYMMDD days, ABN AMRO's TAB file without a header, Rabobank's CSV.
	for _, f := range []struct{ file, name, format string }{
		{"ing.csv", "NL20INGB0001234567_01-01-2026_31-01-2026.csv", "csv:ing"},
		{"TXT260131.TAB", "TXT260131.TAB", "csv:abnamro_tab"},
		{"rabobank.csv", "CSV_A_20260131.csv", "csv:rabobank"},
	} {
		data, err := os.ReadFile("../packs/nl/testdata/" + f.file)
		if err != nil {
			t.Fatal(err)
		}
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("visibility", "household")
		fw, _ := mw.CreateFormFile("file", f.name)
		_, _ = fw.Write(data)
		_ = mw.Close()
		var imported map[string]any
		anna.json(http.MethodPost, "/api/finance/imports", &body, mw.FormDataContentType(), http.StatusCreated, &imported)
		if s := fmt.Sprint(imported); !strings.Contains(s, f.format) {
			t.Errorf("import of %s: %v", f.file, imported)
		}
	}
	// ING's debit of 1.250,00 «Af» is an outflow, as in the two signed exports: three rents of -1250.
	var txs struct {
		Items []struct {
			Amount struct {
				Amount string `json:"amount"`
			} `json:"amount"`
			Counterparty string `json:"counterparty"`
		} `json:"items"`
	}
	anna.json(http.MethodGet, "/api/finance/transactions?limit=100", nil, "", http.StatusOK, &txs)
	rents := 0
	for _, it := range txs.Items {
		if strings.HasPrefix(it.Counterparty, "Woningstichting") && it.Amount.Amount == "-1250.00" {
			rents++
		}
	}
	if rents != 3 {
		t.Errorf("%d rents of -1250 in %+v, want 3", rents, txs.Items)
	}

	// Enable Banking lists the banks of the household's country.
	var banks []struct {
		Name    string `json:"name"`
		Country string `json:"country"`
	}
	anna.json(http.MethodGet, "/api/finance/bank/aspsps", nil, "", http.StatusOK, &banks)
	mu.Lock()
	if len(banks) == 0 || banks[0].Country != "NL" || !slices.Equal(asked, []string{"NL"}) {
		t.Errorf("banks %+v, countries asked %v, want NL", banks, asked)
	}
	mu.Unlock()

	var body bytes.Buffer
	var mw *multipart.Writer
	var fw io.Writer

	// The objection against an assessment dated Thursday 2 April 2026 ends six weeks later on
	// Ascension (14 May), and 15 May is equated with a holiday (Stcrt. 2025, 24713): Monday 18 May.
	pdf := []byte("%PDF-1.4\n% lifeholder nl e2e\n%%EOF\n")
	mw = multipart.NewWriter(&body)
	_ = mw.WriteField("visibility", "household")
	fw, _ = mw.CreateFormFile("file", "aanslag.pdf")
	_, _ = fw.Write(pdf)
	_ = mw.Close()
	var doc struct {
		ID string `json:"id"`
	}
	anna.json(http.MethodPost, "/api/documents", &body, mw.FormDataContentType(), http.StatusCreated, &doc)
	anna.json(http.MethodPatch, "/api/documents/"+doc.ID, strings.NewReader(`{"title":"Aanslag inkomstenbelasting 2025"}`),
		"application/json", http.StatusOK, nil)
	// Dutch text is found: the document by the words of its Dutch title and their plurals, over the
	// household's search configurations (nl first: Postgres's dutch).
	for _, q := range []string{"aanslag", "inkomstenbelasting", "aanslagen", "inkomstenbelastingen"} {
		var found listJSON
		anna.json(http.MethodGet, "/api/documents?scope=household&q="+q, nil, "", http.StatusOK, &found)
		if _, ok := found.find(doc.ID); !ok {
			t.Errorf("search %q: %+v, want the aanslag", q, found.Items)
		}
	}
	var kase struct {
		ID string `json:"id"`
	}
	anna.json(http.MethodPost, "/api/cases", strings.NewReader(`{"title":"Aanslag IB 2025","kind":"tax","visibility":"household"}`),
		"application/json", http.StatusCreated, &kase)
	anna.json(http.MethodPost, "/api/cases/"+kase.ID+"/items",
		strings.NewReader(`{"kind":"document","subject_id":"`+doc.ID+`","occurred_on":"2026-04-02"}`), "application/json", http.StatusOK, nil)
	var steps struct {
		Items []struct {
			Key string  `json:"key"`
			Due *string `json:"due_on"`
			Law string  `json:"law"`
		} `json:"items"`
	}
	anna.json(http.MethodGet, "/api/cases/"+kase.ID+"/steps", nil, "", http.StatusOK, &steps)

	if len(steps.Items) != 1 || steps.Items[0].Key != "bezwaar" || steps.Items[0].Due == nil || *steps.Items[0].Due != "2026-05-18" {
		t.Errorf("steps %+v", steps.Items)
	}

	// A gym contract of 2015 with three months' notice and a yearly renewal: the Wet van Dam makes it
	// indefinite after the first year, cancellable any time with one month's notice. (German law
	// before 2022 would renew it by a year.)
	var sub struct {
		ID string `json:"id"`
	}
	anna.json(http.MethodPost, "/api/subscriptions", strings.NewReader(`{"name":"Sportschool","amount":"39.00","cadence":"monthly"}`),
		"application/json", http.StatusCreated, &sub)
	anna.json(http.MethodPut, "/api/subscriptions/"+sub.ID+"/terms", strings.NewReader(`{"contract_start":"2015-03-01",
		"min_term_months":12,"notice_value":3,"notice_unit":"months","notice_month_end":false,"renewal_months":12,
		"consumer_rules":true}`), "application/json", http.StatusOK, nil)
	var detail struct {
		Subscription struct {
			CancelAnytime bool   `json:"cancel_anytime"`
			TermEnd       string `json:"term_end"`
		} `json:"subscription"`
	}
	anna.json(http.MethodGet, "/api/subscriptions/"+sub.ID, nil, "", http.StatusOK, &detail)
	if !detail.Subscription.CancelAnytime {
		t.Errorf("subscription %+v, want cancellable any time", detail.Subscription)
	}
	end, err := time.Parse("2006-01-02", detail.Subscription.TermEnd)
	if today := time.Now(); err != nil || end.Before(today.AddDate(0, 1, -2)) || end.After(today.AddDate(0, 1, 2)) {
		t.Errorf("term end %s, want a month from today", detail.Subscription.TermEnd)
	}
}
