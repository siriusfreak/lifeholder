package tax

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestRPCCatalogue: GetTaxCatalogue answers the German catalogue in the caller's language, and the
// overview and the parameters carry what only the RPC has: the variants' keys, lines and choices,
// the persons' lines and the string keys of deadlines and sources, each in step with the German
// fields it stands for.
func TestRPCCatalogue(t *testing.T) {
	f := newContractFixture(t)
	a, b := f.a, f.b
	f.wages.wages = []WageSummary{employee(a.UserID, "62000", scope.Household), employee(b.UserID, "41500", scope.Household)}
	if err := f.db.AsSystem(context.Background(), "boris reads russian", func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE users SET locale = 'ru' WHERE id = $1`, b.UserID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	catalogue := func(year int32) (*taxv1.TaxCatalogue, int, string) {
		t.Helper()
		var resp taxv1.GetTaxCatalogueResponse
		code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceGetTaxCatalogueProcedure,
			&taxv1.GetTaxCatalogueRequest{Year: year}, &resp)
		return resp.GetCatalogue(), code, reason
	}
	f.as(a)
	en, code, reason := catalogue(2025)
	if code != http.StatusOK {
		t.Fatalf("GetTaxCatalogue: %d %s", code, reason)
	}
	if en.GetJurisdiction() != "DE" || en.GetYear() != 2025 || en.GetParamsVersion() != deParamsVersion {
		t.Errorf("catalogue %s %d %s", en.GetJurisdiction(), en.GetYear(), en.GetParamsVersion())
	}
	if len(en.GetCategories()) != len(storedCategories) || len(en.GetRegisters()) != 5 || len(en.GetSections()) != 13 {
		t.Errorf("%d categories, %d registers, %d sections", len(en.GetCategories()), len(en.GetRegisters()), len(en.GetSections()))
	}
	find := func(es []*taxv1.CatalogueEntry, key string) *taxv1.CatalogueEntry {
		i := slices.IndexFunc(es, func(e *taxv1.CatalogueEntry) bool { return e.GetKey() == key })
		if i < 0 {
			t.Fatalf("no entry %s", key)
		}
		return es[i]
	}
	if e := find(en.GetCategories(), "35a.handwerker"); e.GetLabel() != "Handwerkerleistung" || e.GetLabelLang() != "de" ||
		e.GetParent() != "Haushaltsnahe" || !slices.Equal(e.GetFlags(), []string{"qualifying_part"}) {
		t.Errorf("35a.handwerker: %v", e)
	}
	if e := find(en.GetLineCategories(), "wk.gewerkschaft"); len(e.GetChildren()) != 1 || e.GetChildren()[0].GetKey() != "union" {
		t.Errorf("wk.gewerkschaft subcategories: %v", e.GetChildren())
	}
	if props := en.GetYearSettings().GetFields()["properties"].GetStructValue().GetFields(); props["assessment"] == nil ||
		props["with_advisor"] == nil {
		t.Errorf("year settings schema: %v", en.GetYearSettings())
	}
	if en.GetPersonAttributes().GetFields()["type"].GetStringValue() != "object" {
		t.Errorf("person attributes schema: %v", en.GetPersonAttributes())
	}
	i := slices.IndexFunc(en.GetChoices(), func(c *taxv1.CatalogueChoice) bool { return c.GetKey() == "assessment" })
	if i < 0 || en.GetChoices()[i].GetScope() != "year" || en.GetChoices()[i].GetDefaultKey() != "auto" {
		t.Errorf("choices: %v", en.GetChoices())
	}
	f.as(b)
	ru, _, _ := catalogue(2025)
	if e := find(ru.GetLineCategories(), "none"); e.GetLabel() != "Не вычитается" || e.GetLabelLang() != "" {
		t.Errorf("Boris's none: %q %q", e.GetLabel(), e.GetLabelLang())
	}
	if _, code, reason := catalogue(2020); code == http.StatusOK || reason != "tax_year_unsupported" {
		t.Errorf("GetTaxCatalogue 2020: %d %q", code, reason)
	}

	f.as(a)
	var ovr taxv1.GetTaxOverviewResponse
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceGetTaxOverviewProcedure,
		&taxv1.GetTaxOverviewRequest{Year: 2025}, &ovr); code != http.StatusOK {
		t.Fatalf("GetTaxOverview: %d %s", code, reason)
	}
	ov := ovr.GetOverview()
	lineKeys := func(ls []*taxv1.EstimateLine) []string {
		out := make([]string, len(ls))
		for i, l := range ls {
			out[i] = l.GetKey()
		}
		return out
	}
	amount := func(ls []*taxv1.EstimateLine, key string) string {
		for _, l := range ls {
			if l.GetKey() == key {
				return l.GetAmount().GetAmount()
			}
		}
		return "missing"
	}
	for _, v := range []*taxv1.Variant{ov.GetJoint(), ov.GetSeparate()} {
		want := map[taxv1.Assessment]string{taxv1.Assessment_ASSESSMENT_JOINT: "de:joint",
			taxv1.Assessment_ASSESSMENT_SEPARATE: "de:separate"}[v.GetKind()]
		if v.GetKey() != want {
			t.Errorf("variant %v: key %q, want %q", v.GetKind(), v.GetKey(), want)
		}
		if got := lineKeys(v.GetLines()); !slices.Equal(got, []string{"de:zve", "de:est", "de:credit_35a", "de:soli", "de:kist",
			"de:capital_tax"}) {
			t.Errorf("%s lines %v", v.GetKey(), got)
		}
		if amount(v.GetLines(), "de:est") != v.GetEst().GetAmount() || amount(v.GetLines(), "de:zve") != v.GetZve().GetAmount() ||
			v.GetLines()[1].GetLabelKey() != "line.est" || v.GetLines()[1].GetAmount().GetCurrency() != "EUR" {
			t.Errorf("%s: est %s / %s, zve %s / %s, label %q", v.GetKey(), amount(v.GetLines(), "de:est"), v.GetEst().GetAmount(),
				amount(v.GetLines(), "de:zve"), v.GetZve().GetAmount(), v.GetLines()[1].GetLabelKey())
		}
		if got := v.GetChoice().GetFields()["assessment"].GetStringValue(); "de:"+got != v.GetKey() {
			t.Errorf("%s: choice %v", v.GetKey(), v.GetChoice())
		}
		for _, p := range v.GetPerPerson() {
			if amount(p.GetLines(), "de:est") != p.GetEst().GetAmount() || p.GetLines()[0].GetPersonUserId() != p.GetUserId() {
				t.Errorf("%s %s: person lines %v", v.GetKey(), p.GetUserId(), p.GetLines())
			}
			if has := slices.Contains(lineKeys(p.GetLines()), "de:zve"); has == (v.GetKey() == "de:joint") {
				t.Errorf("%s: a person's zvE %v", v.GetKey(), has)
			}
		}
	}
	if len(ov.GetDeadlines()) == 0 || len(ov.GetSources()) == 0 {
		t.Fatalf("overview: %d deadlines, %d sources", len(ov.GetDeadlines()), len(ov.GetSources()))
	}
	for _, d := range ov.GetDeadlines() {
		if d.GetKindKey() == "" || d.GetKindKey() != protoconv.Short(d.GetKind()) {
			t.Errorf("deadline %v: kind_key %q", d.GetKind(), d.GetKindKey())
		}
		if _, ok := taxsysFind(en.GetDeadlineKinds(), d.GetKindKey()); !ok {
			t.Errorf("deadline kind %s is not in the catalogue", d.GetKindKey())
		}
	}
	for _, s := range ov.GetSources() {
		if s.GetSourceKey() == "" || s.GetSourceKey() != protoconv.Short(s.GetName()) {
			t.Errorf("source %v: source_key %q", s.GetName(), s.GetSourceKey())
		}
	}
	var pr taxv1.ListTaxParamsResponse
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceListTaxParamsProcedure,
		&taxv1.ListTaxParamsRequest{Year: 2025}, &pr); code != http.StatusOK {
		t.Fatalf("ListTaxParams: %d %s", code, reason)
	}
	for _, d := range pr.GetParams().GetDeadlines() {
		if d.GetKindKey() != protoconv.Short(d.GetKind()) {
			t.Errorf("params deadline %v: kind_key %q", d.GetKind(), d.GetKindKey())
		}
	}
}

func taxsysFind(es []*taxv1.CatalogueEntry, key string) (*taxv1.CatalogueEntry, bool) {
	i := slices.IndexFunc(es, func(e *taxv1.CatalogueEntry) bool { return e.GetKey() == key })
	if i < 0 {
		return nil, false
	}
	return es[i], true
}

// TestRPCKeysBeyondTheEnums: a deadline kind or a source the enums do not name reaches the RPC as
// its key alone (the enum stays unset), so a tax system's own kinds need no proto change.
func TestRPCKeysBeyondTheEnums(t *testing.T) {
	view := api.TaxOverview{Deadlines: []api.Deadline{{Kind: "filing"}, {Kind: "vz_q1"}},
		Sources: []api.SourceStatus{{Name: "wages", State: "ok"}, {Name: "nl_box3_balances", State: "ok"}}}
	var resp taxv1.GetTaxOverviewResponse
	if _, err := answer(overviewForEnum(view), nil, "overview", &resp); err != nil {
		t.Fatal(err)
	}
	pb := resp.GetOverview()
	if err := fillOverview(pb, view, Overview{}); err != nil {
		t.Fatal(err)
	}
	ds, ss := pb.GetDeadlines(), pb.GetSources()
	if ds[0].GetKind() != taxv1.DeadlineKind_DEADLINE_KIND_FILING || ds[0].GetKindKey() != "filing" ||
		ds[1].GetKind() != taxv1.DeadlineKind_DEADLINE_KIND_UNSPECIFIED || ds[1].GetKindKey() != "vz_q1" {
		t.Errorf("deadlines %v", ds)
	}
	if ss[0].GetName() != taxv1.SourceStatusName_SOURCE_STATUS_NAME_WAGES || ss[0].GetSourceKey() != "wages" ||
		ss[1].GetName() != taxv1.SourceStatusName_SOURCE_STATUS_NAME_UNSPECIFIED || ss[1].GetSourceKey() != "nl_box3_balances" {
		t.Errorf("sources %v", ss)
	}
	if view.Deadlines[1].Kind != "vz_q1" || view.Sources[1].Name != "nl_box3_balances" {
		t.Error("overviewForEnum changed the view it was given")
	}
}

// TestRPCChoices: the year and its persons carry their choices by the catalogue's key, in step
// with the German fields, and a choice set by key is the field of that name: the form of a year
// or a person is the catalogue's choices, read and written by key.
func TestRPCChoices(t *testing.T) {
	f := newContractFixture(t)
	a, b := f.a, f.b
	f.as(a)
	var yr taxv1.UpdateTaxYearResponse
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxYearProcedure,
		&taxv1.UpdateTaxYearRequest{Year: 2025, Choices: map[string]string{"assessment": "separate"}}, &yr); code != http.StatusOK {
		t.Fatalf("UpdateTaxYear: %d %s", code, reason)
	}
	if y := yr.GetTaxYear(); y.GetAssessment() != taxv1.AssessmentChoice_ASSESSMENT_CHOICE_SEPARATE ||
		y.GetChoices()["assessment"] != "separate" || len(y.GetChoices()) != 1 {
		t.Errorf("year after the choice: %v", y)
	}
	var pr taxv1.UpdateTaxPersonResponse
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxPersonProcedure,
		&taxv1.UpdateTaxPersonRequest{Year: 2025, UserId: b.UserID.String(), Choices: map[string]string{"tax_class": "IV_F",
			"church": "rk", "state": "HH", "commute_mode": "pauschale"}}, &pr); code != http.StatusOK {
		t.Fatalf("UpdateTaxPerson: %d %s", code, reason)
	}
	p := pr.GetPerson()
	if p.GetTaxClass() != "IV_F" || p.GetChurch() != taxv1.Church_CHURCH_RK || p.GetState() != "HH" ||
		p.GetCommuteMode() != taxv1.CommuteMode_COMMUTE_MODE_PAUSCHALE {
		t.Errorf("person after the choices: %v", p)
	}
	if want := map[string]string{"tax_class": "IV_F", "church": "rk", "state": "HH", "commute_mode": "pauschale"}; !maps.Equal(p.GetChoices(), want) {
		t.Errorf("person choices %v, want %v", p.GetChoices(), want)
	}
	// "" clears a choice without a default.
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxPersonProcedure,
		&taxv1.UpdateTaxPersonRequest{Year: 2025, UserId: b.UserID.String(), Choices: map[string]string{"state": ""}}, &pr); code != http.StatusOK {
		t.Fatalf("clearing the Land: %d %s", code, reason)
	}
	if _, ok := pr.GetPerson().GetChoices()["state"]; ok || pr.GetPerson().State != nil {
		t.Errorf("the Land after clearing: %v", pr.GetPerson())
	}

	var ovr taxv1.GetTaxOverviewResponse
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceGetTaxOverviewProcedure,
		&taxv1.GetTaxOverviewRequest{Year: 2025}, &ovr); code != http.StatusOK {
		t.Fatalf("GetTaxOverview: %d %s", code, reason)
	}
	ov := ovr.GetOverview()
	if ov.GetYear().GetChoices()["assessment"] != "separate" {
		t.Errorf("overview year choices %v", ov.GetYear().GetChoices())
	}
	for _, p := range ov.GetPersons() {
		if c := p.GetChoices(); c["church"] != protoconv.Short(p.GetChurch()) || c["commute_mode"] != protoconv.Short(p.GetCommuteMode()) ||
			c["tax_class"] != p.GetTaxClass() || c["state"] != p.GetState() {
			t.Errorf("person %s: choices %v, fields %v", p.GetDisplayName(), c, p)
		}
	}
	var lr taxv1.ListTaxYearsResponse
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceListTaxYearsProcedure, &taxv1.ListTaxYearsRequest{}, &lr); code != http.StatusOK {
		t.Fatalf("ListTaxYears: %d %s", code, reason)
	}
	for _, y := range lr.GetYears() {
		if y.GetChoices()["assessment"] != protoconv.Short(y.GetAssessment()) {
			t.Errorf("%d: choices %v, assessment %v", y.GetYear(), y.GetChoices(), y.GetAssessment())
		}
	}

	// Refusals: an unknown choice, a choice of the other scope, a value the choice does not list,
	// clearing a choice with a default, and a choice the request's own field contradicts.
	joint := taxv1.AssessmentChoice_ASSESSMENT_CHOICE_JOINT
	for name, req := range map[string]any{
		"unknown":       &taxv1.UpdateTaxPersonRequest{Year: 2025, UserId: a.UserID.String(), Choices: map[string]string{"ruling": "yes"}},
		"other scope":   &taxv1.UpdateTaxPersonRequest{Year: 2025, UserId: a.UserID.String(), Choices: map[string]string{"assessment": "joint"}},
		"not an option": &taxv1.UpdateTaxPersonRequest{Year: 2025, UserId: a.UserID.String(), Choices: map[string]string{"tax_class": "VII"}},
		"has a default": &taxv1.UpdateTaxPersonRequest{Year: 2025, UserId: a.UserID.String(), Choices: map[string]string{"church": ""}},
		"contradicts":   &taxv1.UpdateTaxYearRequest{Year: 2025, Assessment: &joint, Choices: map[string]string{"assessment": "separate"}},
	} {
		var code int
		var reason string
		switch r := req.(type) {
		case *taxv1.UpdateTaxPersonRequest:
			code, reason = rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxPersonProcedure, r, &taxv1.UpdateTaxPersonResponse{})
		case *taxv1.UpdateTaxYearRequest:
			code, reason = rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxYearProcedure, r, &taxv1.UpdateTaxYearResponse{})
		}
		if code != http.StatusBadRequest {
			t.Errorf("%s: %d %q, want invalid_argument", name, code, reason)
		}
	}
	// The same choice by its field and by key is no contradiction.
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxYearProcedure,
		&taxv1.UpdateTaxYearRequest{Year: 2025, Assessment: &joint, Choices: map[string]string{"assessment": "joint"}},
		&yr); code != http.StatusOK || yr.GetTaxYear().GetChoices()["assessment"] != "joint" {
		t.Errorf("agreeing field and choice: %d %q %v", code, reason, yr.GetTaxYear())
	}
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxYearProcedure,
		&taxv1.UpdateTaxYearRequest{Year: 2020, Choices: map[string]string{"assessment": "joint"}}, &yr); code == http.StatusOK ||
		reason != "tax_year_unsupported" {
		t.Errorf("a choice in a year without parameters: %d %q", code, reason)
	}
}

// TestRPCCatalogueParamsAndHints: the catalogue's parameters are the ones ListTaxParams shows, each
// with its label, and the commute claim's options carry their hints.
func TestRPCCatalogueParamsAndHints(t *testing.T) {
	c, ok := deSystem{}.Catalogue(2025, "en")
	if !ok {
		t.Fatal("no catalogue")
	}
	pb, err := catalogueToProto(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(pb.GetParams()) != len(c.Params) || pb.GetParams()[0].GetKey() != "grundfreibetrag" ||
		pb.GetParams()[0].GetLabel() != "Grundfreibetrag" || pb.GetParams()[0].GetLabelLang() != "de" {
		t.Errorf("params %v", pb.GetParams())
	}
	i := slices.IndexFunc(pb.GetChoices(), func(c *taxv1.CatalogueChoice) bool { return c.GetKey() == "commute_mode" })
	if i < 0 || pb.GetChoices()[i].GetOptions()[0].GetHint() == "" {
		t.Errorf("commute_mode hints: %v", pb.GetChoices())
	}
}

// TestApplyChoicesNeedsAField: a choice whose value the request body has no field for is refused,
// not dropped (here a person's choice set on a year's body).
func TestApplyChoicesNeedsAField(t *testing.T) {
	body := new(api.UpdateTaxYearJSONRequestBody)
	err := applyChoices(2025, "person", map[string]string{"tax_class": "III"}, body)
	if fe, ok := errors.AsType[*apperr.FieldError](err); !ok || fe.Field != "choices.tax_class" {
		t.Fatalf("a choice without a field: %v", err)
	}
	person := new(api.UpdateTaxPersonJSONRequestBody)
	if err := applyChoices(2025, "person", map[string]string{"tax_class": "III", "church": "ev"}, person); err != nil ||
		person.TaxClass == nil || *person.TaxClass != "III" || person.Church == nil || *person.Church != "ev" {
		t.Errorf("person body %+v: %v", person, err)
	}
}
