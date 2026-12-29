package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"

	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// TestProfiles is the profile matrix (ADR 0001 §6, §8): every build profile builds, starts and
// serves with exactly its units, and its composition is the official golden minus the units it
// leaves out. official, de (LIFEHOLDER_PACKS=de: every unit, the German pack modules included) and
// core (no pack: the country-neutral region, Me.packs empty, and none of the modules a pack owns:
// pension, health, taxunterhalt, taxworkroom and taxextras are German, ADR 0004 §6), and core+nl
// (NL-0: the core with the Dutch pack for a Dutch household, no German pack module, every tax
// register tax.not_applicable).
// The enabled countries are process-wide (region.Enable): the test is not parallel, and it enables
// every registered country again after.
func TestProfiles(t *testing.T) {
	t.Cleanup(region.EnableAll)
	// The core profile installs the neutral catalogues process-wide, as it changes the enabled
	// regions: put the German pack's back for the tests after this one.
	t.Cleanup(func() {
		set, err := pack.Enable([]string{"de"}, pack.Options{})
		if err == nil {
			err = errors.Join(installCatalogs(set), bindCatalogs(set))
		}
		if err != nil {
			t.Error(err)
		}
	})
	golden := compReadGolden(t)
	// The owners of the golden's entries come from the full composition, whichever profiles run
	// (-run TestProfiles/core alone too).
	full := newE2E(t)
	owners := compOwnersOf(t, full)
	packMods := packModules(full.app.modules)
	if want := []string{"health", "pension", "taxextras", "taxunterhalt", "taxworkroom"}; !slices.Equal(compSorted(slices.Collect(maps.Keys(packMods))), want) {
		t.Fatalf("pack modules %v, want %v", packMods, want)
	}
	for m, id := range packMods {
		if id != "de" {
			t.Errorf("module %s: pack %q, want de", m, id)
		}
	}
	// The components name the pack their module declares (component.pack), which the plan reads
	// before anything is built: the core profile and an installation without the pack leave them out.
	for _, c := range components() {
		if c.pack != packMods[c.name] {
			t.Errorf("component %s: pack %q, its module declares %q", c.name, c.pack, packMods[c.name])
		}
	}
	// The core profile is the core without the packs' modules: the build lhbuild makes without
	// packs (F9), composed here from the test binary.
	for _, p := range []buildProfile{profileOfficial, profileDE, profileCore, profileNL} {
		t.Run(p.name, func(t *testing.T) {
			// A build without packs defaults to UTC: a core installation names its zone, as this
			// one does Berlin's, so its composition (the periodic jobs' next runs) is the golden's.
			var env []string
			if p.packs == "none" {
				env = []string{"HOUSEHOLD_TZ", "Europe/Berlin"}
			}
			// The Dutch household of core+nl: Amsterdam's offset is Berlin's, so the periodic jobs'
			// next runs are the golden's.
			nl := p.packs == "nl"
			if nl {
				env = []string{"HOUSEHOLD_COUNTRY", "NL", "HOUSEHOLD_TZ", "Europe/Amsterdam"}
			}
			if p.name == "core" || nl {
				for _, c := range components() {
					if packMods[c.name] != "" && p.has(c) {
						t.Errorf("core holds the pack module %s", c.name)
					}
				}
			}
			e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), withProfile(p)}, env...)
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
			// The profile's units the process built: a plugin left out as not configured is not.
			absent := map[string]bool{}
			for _, a := range e.app.graph.Absent() {
				absent[a.Unit] = true
			}
			var want []string
			for _, c := range allComponents(plugin.Registered()) {
				if p.has(c) && !absent[c.name] {
					want = append(want, c.name)
				}
			}
			want = withoutOverlay(want) // a distribution's plugins are its own tests' (ADR 0010 §1)
			if got := withoutOverlay(e.app.modules.Names()); !slices.Equal(got, want) {
				t.Errorf("modules\n got %v\nwant %v", got, want)
			}
			if e.app.plan.profile != p.name || len(e.app.plan.off) != 0 {
				t.Errorf("plan %+v", e.app.plan)
			}
			exp, err := compEncode(compWithout(golden, owners, e.app.plan.absentUnits()))
			if err != nil {
				t.Fatal(err)
			}
			if got := compositionDump(t, e); !bytes.Equal(exp, got) {
				t.Errorf("profile %s is not the golden minus the units it leaves out:\n%s", p.name, firstDiff(string(exp), string(got)))
			}
			anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
			var me struct {
				Modules []string `json:"enabled_modules"`
				Packs   []string `json:"packs"`
			}
			anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
			if sorted := compSorted(want); !slices.Equal(withoutOverlay(me.Modules), sorted) {
				t.Errorf("enabled_modules = %v, want %v", me.Modules, sorted)
			}
			wantPacks, wantRegion := []string{"de"}, "DE-BE"
			switch p.packs {
			case "none":
				wantPacks, wantRegion = []string{}, region.Neutral().Code
			case "nl":
				wantPacks, wantRegion = []string{"nl"}, "NL"
			}
			if !slices.Equal(me.Packs, wantPacks) {
				t.Errorf("packs = %v, want %v", me.Packs, wantPacks)
			}
			if got := region.Default().Code; got != wantRegion {
				t.Errorf("region.Default() = %s, want %s", got, wantRegion)
			}
			// The tax registers serve only a household whose tax system lists them (ADR 0004 §6):
			// without a pack the household's region is the neutral one, which has no tax system,
			// so each register answers tax.not_applicable; a German household is served. The Dutch
			// pack brings no tax system yet (NL-1), so the same holds for core+nl.
			year := tax.SupportedYears()[len(tax.SupportedYears())-1]
			notApplicable := p.packs == "none" || nl
			for _, proc := range registerProcedures {
				status, reason := registerCall(t, anna, proc, fmt.Sprintf(`{"year":%d}`, year))
				switch {
				case notApplicable && (status != http.StatusBadRequest || reason != "tax.not_applicable"):
					t.Errorf("%s: %d %q, want 400 tax.not_applicable", proc, status, reason)
				case !notApplicable && status != http.StatusOK:
					t.Errorf("%s: %d %q, want 200", proc, status, reason)
				}
			}
			if p.packs == "none" || nl {
				region.EnableAll()
			}
		})
	}
	// HOUSEHOLD_TZ's default is the enabled pack's zone (ADR 0005 §3 R-4a): Berlin's for de, UTC
	// without a pack.
	t.Run("zone default", func(t *testing.T) {
		for _, c := range []struct {
			p    buildProfile
			want string
		}{{profileOfficial, "Europe/Berlin"}, {profileCore, "UTC"}} {
			e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), withProfile(c.p)})
			if got := e.app.loc.String(); got != c.want {
				t.Errorf("%s: zone %s, want %s", c.p.name, got, c.want)
			}
		}
		region.EnableAll()
	})
}

// packModules are the modules of set a pack owns (ADR 0004 §6: they declare it with Pack), by
// their pack id.
func packModules(set *module.Set) map[string]string {
	out := map[string]string{}
	for _, m := range set.Modules() {
		if p, ok := m.(interface{ Pack() string }); ok && p.Pack() != "" {
			out[m.Name()] = p.Pack()
		}
	}
	return out
}

// registerProcedures are a read of each tax register (ADR 0004 §6), each taking a year.
var registerProcedures = []string{
	"/lifeholder.taxpurchases.v1.PurchaseService/ListTaxPurchases",
	"/lifeholder.taxinsurance.v1.InsuranceService/ListTaxInsurances",
	"/lifeholder.taxtrips.v1.TripService/ListTaxTrips",
	"/lifeholder.taxbescheid.v1.NoticeService/ListTaxNotices",
	"/lifeholder.tax.v1.DonationService/ListTaxDonations",
}

// registerCall calls a Connect procedure with a JSON body as c: the HTTP status and, for an error,
// the reason of its ErrorDetail ("" = none).
func registerCall(t *testing.T, c client, procedure, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+procedure, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Origin", e2eOrigin)
	req.Header.Set(httpx.CSRFHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK {
		return resp.StatusCode, ""
	}
	var e struct {
		Details []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("%s: %v: %s", procedure, err, raw)
	}
	for _, d := range e.Details {
		if d.Type != "lifeholder.common.v1.ErrorDetail" {
			continue
		}
		b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(d.Value, "="))
		if err != nil {
			t.Fatalf("%s: detail: %v", procedure, err)
		}
		var ed commonv1.ErrorDetail
		if err := proto.Unmarshal(b, &ed); err != nil {
			t.Fatalf("%s: detail: %v", procedure, err)
		}
		return resp.StatusCode, ed.GetReason()
	}
	return resp.StatusCode, ""
}
