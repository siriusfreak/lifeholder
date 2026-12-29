package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The German income tax as a taxsys.System (ADR 0006 §2, phase A): deSystem delegates to the
// rules, the calculation, the sheet and the deadlines of this package and changes none of them.
// The engine around it (service.go) still lives in this package; it reaches the German law only
// through deSystem where the seam is cut: evaluation, deadlines and their announcement, supported
// years and their parameter version.

// deJurisdiction is the jurisdiction of the German system (tax_years.jurisdiction).
const deJurisdiction = "DE"

// deParamsVersion is the parameter version an evaluation records on the year
// (tax_years.params_version): ParamsVersion in the German namespace.
const deParamsVersion = "de-" + ParamsVersion

type deSystem struct{}

var _ taxsys.System = deSystem{}

func (deSystem) Jurisdiction() string { return deJurisdiction }

// deYears is the parameter list of every supported year, built once (the parameters are Go data).
var deYears = sync.OnceValue(func() []taxsys.YearParams {
	var out []taxsys.YearParams
	for _, y := range SupportedYears() {
		p, _ := ParamsFor(y)
		yp := taxsys.YearParams{Year: y, Version: deParamsVersion, State: taxsys.ParamsFinal}
		for _, np := range p.List() {
			yp.List = append(yp.List, taxsys.NamedParam{Key: np.Key, Value: np.Value, Unit: np.Unit, Source: sysSource(np.Source)})
		}
		out = append(out, yp)
	}
	return out
})

// Years are the years with parameters: every German value of a year is enacted law, so each set
// is final (values still to verify carry Source.Verified = false).
func (deSystem) Years() []taxsys.YearParams { return slices.Clone(deYears()) }

// Evaluate is NewRuleContext + Rules (the late rules last) + BuildSheet over the German snapshot
// in s.Native, and the deadlines the drafts call for (deWanted).
func (deSystem) Evaluate(_ context.Context, s taxsys.Snapshot) (taxsys.Evaluation, error) {
	snap, err := deNative(s)
	if err != nil {
		return taxsys.Evaluation{}, err
	}
	rc := NewRuleContext(snap)
	// The unit's confirmation comes after the catalogue (units.go): it is about the household's
	// persons, not the year's figures, and a snapshot without persons never raises it.
	drafts := append(Evaluate(rc), unitDrafts(rc)...)
	return taxsys.Evaluation{Result: deResult{rc.Result}, Drafts: sysDrafts(drafts),
		Worksheet: sysWorksheet(BuildSheet(rc, nil)), Wanted: deWanted(snap, drafts)}, nil
}

// Estimate is estimate_tax's calculation: sc.Changes are its arguments (ScenarioInput; the year and
// base_on_current come from s and sc).
func (deSystem) Estimate(_ context.Context, s taxsys.Snapshot, sc taxsys.Scenario) (taxsys.Result, error) {
	var in ScenarioInput
	if len(sc.Changes) > 0 {
		if err := json.Unmarshal(sc.Changes, &in); err != nil {
			return nil, fmt.Errorf("%w: scenario: %v", ErrInvalid, err)
		}
	}
	in.Year, in.BaseOnCurrent = s.Year.Year, sc.Base
	p, ok := ParamsFor(in.Year)
	if !ok {
		return nil, fmt.Errorf("%w: %d", ErrUnsupported, in.Year)
	}
	snap := Snapshot{Params: p, Year: Year{Year: in.Year}}
	if sc.Base {
		var err error
		if snap, err = deNative(s); err != nil {
			return nil, err
		}
	}
	base, err := scenarioInput(snap, in)
	if err != nil {
		return nil, err
	}
	return deResult{Compute(p, base)}, nil
}

// Deadlines are DeadlinesWith (listed) and MoreDeadlinesWith (announced only, the prepayment dates
// and the Basisrente payment date with their own windows) under the household's deadline rules.
// Neither depends on the settings: which of the filing deadlines applies (advisor or not) is the
// evaluation's Wanted.
func (deSystem) Deadlines(year int, _ json.RawMessage, rules region.DeadlineRules) []taxsys.Deadline {
	var out []taxsys.Deadline
	for _, d := range DeadlinesWith(year, rules) {
		out = append(out, taxsys.Deadline{Kind: string(d.Kind), Due: d.Due, Source: sysSource(d.Source), Listed: true})
	}
	for _, d := range MoreDeadlinesWith(year, rules) {
		sd := taxsys.Deadline{Kind: string(d.Kind), Due: d.Due, Source: sysSource(d.Source)}
		switch {
		case isPrepayment(d.Kind):
			sd.Window = prepayWindow
		case d.Kind == DeadlineBasisrente:
			sd.Window = basisrenteWindow(year)
		}
		out = append(out, sd)
	}
	return out
}

// Prepayments are the Vorauszahlungen of year that the notices make due (PrepaymentPlan: every
// quarter at the amount of the newest notice made known by its day, an increase made known later
// as an Erhöhungsbetrag a month after the Bekanntgabe), in due order.
func (deSystem) Prepayments(year int, notices []taxsys.Notice, rules region.DeadlineRules) []taxsys.Instalment {
	tn := make([]TaxNotice, len(notices))
	for i, n := range notices {
		// The plan groups by document; the notice's id keeps notices without one apart.
		t := TaxNotice{ID: n.ID, DocumentID: n.ID, Kind: NoticeKind(n.Kind), TaxYear: n.TaxYear, IssuedOn: n.IssuedOn,
			Bekanntgabe: n.ServedOn}
		for _, in := range n.Instalments {
			t.Prepayments = append(t.Prepayments, Prepayment{Due: in.Due, Amount: in.Amount})
		}
		tn[i] = t
	}
	plan := PrepaymentPlan(tn, rules)
	var out []taxsys.Instalment
	for _, n := range tn {
		for _, p := range plan[n.ID] {
			if y := prepaymentYear(n, p); y == year {
				out = append(out, taxsys.Instalment{Notice: n.ID, Year: y, Due: p.Due, Amount: p.Expected.Neg()})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b taxsys.Instalment) int { return a.Due.Compare(b.Due) })
	return out
}

// deNative is the German snapshot inside s.
func deNative(s taxsys.Snapshot) (Snapshot, error) {
	switch n := s.Native.(type) {
	case Snapshot:
		return n, nil
	case *Snapshot:
		if n != nil {
			return *n, nil
		}
	}
	return Snapshot{}, fmt.Errorf("%w: the German tax system reads a tax.Snapshot, not %T", ErrInvalid, s.Native)
}

// deWanted lifts the choice of announced deadlines out of announceDeadlines: the filing deadline
// (with or without an advisor), the Verlustbescheinigung request when R021 asks for it (privately
// when only a private finding does), the voluntary return when R001 says so, the §39a date of the
// running year, the prepayment dates while a shared Vorauszahlungsbescheid covers the year, and the
// Basisrente payment date of the running year while a finding shows room (the household's room, or
// the viewer's private room when the household shows none).
func deWanted(snap Snapshot, drafts []Draft) []taxsys.Wanted {
	var out []taxsys.Wanted
	want := func(k DeadlineKind) { out = append(out, taxsys.Wanted{Kind: string(k)}) }
	running := snap.Year.Year == snap.Today.Year()
	if snap.Year.WithAdvisor {
		want(DeadlineAdvisor)
	} else {
		want(DeadlineFiling)
	}
	lossCertif := func(private bool) func(Draft) bool {
		return func(d Draft) bool { return d.RuleID == "R021" && d.Variant == "" && d.Private == private }
	}
	switch {
	case slices.ContainsFunc(drafts, lossCertif(false)):
		want(DeadlineLossCertif)
	case slices.ContainsFunc(drafts, lossCertif(true)):
		out = append(out, taxsys.Wanted{Kind: string(DeadlineLossCertif), Private: true, Rule: "R021"})
	}
	if slices.ContainsFunc(drafts, func(d Draft) bool { return d.Key == "filing" && d.Variant == "voluntary" }) {
		want(DeadlineVoluntary)
	}
	if running {
		want(DeadlineLStErm)
	}
	if snap.Facts.SharedPrepayment {
		for _, k := range []DeadlineKind{DeadlinePrepayQ1, DeadlinePrepayQ2, DeadlinePrepayQ3, DeadlinePrepayQ4} {
			want(k)
		}
	}
	shared, private := basisrenteRooms(drafts)
	switch {
	case shared.Room.IsPositive():
		if running {
			out = append(out, taxsys.Wanted{Kind: string(DeadlineBasisrente), Figures: shared.figures()})
		}
	case private.Room.IsPositive() && running:
		out = append(out, taxsys.Wanted{Kind: string(DeadlineBasisrente), Private: true, Rule: private.Rule,
			Figures: private.figures()})
	}
	return out
}

// figures are the room and the tax the whole room would save, as the announcement carries them.
func (r basisrenteRoom) figures() []taxsys.Figure {
	return []taxsys.Figure{{Key: "room_eur", Value: r.Room.Round(0).IntPart()}, {Key: "effect_eur", Value: r.Effect.Round(0).IntPart()}}
}

// --- results ---

// deResult is a German calculation as a taxsys.Result: the variants de:joint (a couple only) and
// de:separate.
type deResult struct{ r Result }

var _ taxsys.Result = deResult{}

const (
	deVariantJoint    = "de:joint"
	deVariantSeparate = "de:separate"
)

func (d deResult) Variants() []taxsys.Variant {
	var out []taxsys.Variant
	if d.r.Joint != nil {
		out = append(out, sysVariant(*d.r.Joint))
	}
	return append(out, sysVariant(d.r.Separate))
}

// Chosen is the variant of the settings' assessment; "auto" (or none) is the cheaper one.
func (d deResult) Chosen(settings json.RawMessage) taxsys.Variant {
	return sysVariant(d.r.Chosen(deAssessment(settings)))
}

// deAssessment is the assessment a settings object chooses ("" = the cheaper).
func deAssessment(settings json.RawMessage) Assessment {
	obj, err := taxsys.SettingsObject(settings)
	if err != nil {
		return ""
	}
	var a AssessmentChoice
	if raw, ok := obj[deSettingAssessment]; !ok || json.Unmarshal(raw, &a) != nil {
		return ""
	}
	return a.assessment()
}

// sysVariant maps a German variant onto the generic one. The lines are its fields; the German API
// fields stay as they are (the views read Result directly).
func sysVariant(v Variant) taxsys.Variant {
	key := deVariantSeparate
	if v.Kind == AssessJoint {
		key = deVariantJoint
	}
	choice, _ := json.Marshal(map[string]string{deSettingAssessment: string(v.Kind)})
	out := taxsys.Variant{Key: key, Total: v.Total, Withheld: v.Withheld, Refund: v.Refund, MarginalRate: v.MarginalRate,
		Choice: choice, Lines: []taxsys.Line{
			{Key: "de:zve", Amount: v.ZvE}, {Key: "de:est", Amount: v.ESt}, {Key: "de:credit_35a", Amount: v.Credit35a},
			{Key: "de:soli", Amount: v.Soli}, {Key: "de:kist", Amount: v.KiSt}, {Key: "de:capital_tax", Amount: v.CapitalTax},
		}}
	for _, pt := range v.PerPerson {
		u := pt.UserID
		po := taxsys.PersonOutcome{Person: u, MarginalRate: pt.MarginalRate}
		if v.Kind != AssessJoint { // a couple's zvE is joint; only the separate one is a person's
			po.Lines = append(po.Lines, taxsys.Line{Key: "de:zve", Amount: pt.ZvE, Person: &u})
		}
		for _, l := range []struct {
			key    string
			amount decimal.Decimal
		}{{"de:est", pt.ESt}, {"de:soli", pt.Soli}, {"de:kist", pt.KiSt}, {"de:capital_tax", pt.CapitalTax},
			{"de:capital_withheld", pt.CapitalWithheld}} {
			po.Lines = append(po.Lines, taxsys.Line{Key: l.key, Amount: l.amount, Person: &u})
		}
		out.PerPerson = append(out.PerPerson, po)
	}
	return out
}

// --- settings codec ---

// The German settings keys. Both live in columns of tax_years (assessment, with_advisor), which the
// previous release reads; any other key lives in tax_years.settings.
const (
	deSettingAssessment  = "assessment"
	deSettingWithAdvisor = "with_advisor"
)

// deSettings is the German settings codec's read: tax_years.settings with the two column keys.
func deSettings(y Year) json.RawMessage {
	obj, err := taxsys.SettingsObject(y.Settings)
	if err != nil {
		obj = map[string]json.RawMessage{}
	}
	a := y.Assessment
	if a == "" {
		a = ChoiceAuto
	}
	obj[deSettingAssessment], _ = json.Marshal(string(a))
	obj[deSettingWithAdvisor], _ = json.Marshal(y.WithAdvisor)
	b, _ := json.Marshal(obj)
	return b
}

// applyDESettings is the codec's write: it merges choice (a variant's Choice, or any settings
// keys) into y's settings and puts the column keys into their columns.
func applyDESettings(y *Year, choice json.RawMessage) error {
	merged, err := taxsys.MergeSettings(deSettings(*y), choice)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	obj, _ := taxsys.SettingsObject(merged)
	var a AssessmentChoice
	if err := json.Unmarshal(obj[deSettingAssessment], &a); err != nil || !a.Valid() {
		return fmt.Errorf("%w: assessment %s", ErrInvalid, obj[deSettingAssessment])
	}
	var adv bool
	if err := json.Unmarshal(obj[deSettingWithAdvisor], &adv); err != nil {
		return fmt.Errorf("%w: with_advisor %s", ErrInvalid, obj[deSettingWithAdvisor])
	}
	delete(obj, deSettingAssessment)
	delete(obj, deSettingWithAdvisor)
	rest, _ := json.Marshal(obj)
	y.Assessment, y.WithAdvisor, y.Settings = a, adv, rest
	return nil
}

// --- the engine's side of the seam ---

// sysYear is a stored year as a system sees it.
func sysYear(y Year) taxsys.Year {
	j := y.Jurisdiction
	if j == "" {
		j = deJurisdiction // a year not stored yet
	}
	return taxsys.Year{ID: y.ID, Year: y.Year, Jurisdiction: j, Status: string(y.Status), Settings: deSettings(y),
		ParamsVersion: y.ParamsVersion, ParamsState: taxsys.ParamState(y.ParamsState)}
}

// sysSnapshot wraps a German snapshot for a system.
func sysSnapshot(snap Snapshot) taxsys.Snapshot {
	return taxsys.Snapshot{Year: sysYear(snap.Year), Viewer: snap.Viewer, Shared: snap.Shared(), Today: snap.Today, Native: snap}
}

func sysSource(s Source) taxsys.Source {
	return taxsys.Source{Label: s.Label, URL: s.URL, Verified: s.Verified}
}

// deadlineFromSys is a system's deadline in the German engine's type.
func deadlineFromSys(d taxsys.Deadline) Deadline {
	return Deadline{Kind: DeadlineKind(d.Kind), Due: d.Due, Source: Source{Label: d.Source.Label, URL: d.Source.URL,
		Verified: d.Source.Verified}}
}

// listedDeadlines are the deadlines a year lists (the overview).
func listedDeadlines(ds []taxsys.Deadline) []Deadline {
	var out []Deadline
	for _, d := range ds {
		if d.Listed {
			out = append(out, deadlineFromSys(d))
		}
	}
	return out
}

// sysDrafts maps the rules' drafts onto the generic ones; draftsFromSys maps them back for the
// store. The round trip is the identity (system_de_test.go).
func sysDrafts(ds []Draft) []taxsys.Draft {
	if ds == nil {
		return nil
	}
	out := make([]taxsys.Draft, len(ds))
	for i, d := range ds {
		sd := taxsys.Draft{RuleID: d.RuleID, Key: d.Key, Variant: d.Variant, Severity: taxsys.Severity(d.Severity),
			Form: string(d.Form), Person: d.Person, Effect: d.Effect, Deadline: d.Deadline, Params: d.Params, Private: d.Private}
		if d.Cites != nil {
			sd.Cites = make([]taxsys.Citation, len(d.Cites))
			for j, c := range d.Cites {
				sd.Cites[j] = taxsys.Citation(c)
			}
		}
		if d.Suggest != nil {
			sd.Suggest = make([]taxsys.ItemDraft, len(d.Suggest))
			for j, it := range d.Suggest {
				si := taxsys.ItemDraft{Person: it.Person, Category: string(it.Category), Description: it.Description,
					Amount: it.Amount, Qualifying: it.Labour, PaidOn: it.PaidOn, OriginKey: it.OriginKey, Private: it.Private,
					PurchaseLineID: it.PurchaseLineID, AssetID: it.AssetID, InsuranceID: it.InsuranceID, FormRef: it.Kz,
					DedupeKey: it.DedupeKey, Adjustment: it.Adjustment, Status: string(it.Status), Sync: it.Sync}
				if it.Evidence != nil {
					si.Evidence = make([]taxsys.EvidenceRef, len(it.Evidence))
					for k, e := range it.Evidence {
						si.Evidence[k] = taxsys.EvidenceRef(e)
					}
				}
				sd.Suggest[j] = si
			}
		}
		out[i] = sd
	}
	return out
}

func draftsFromSys(ds []taxsys.Draft) []Draft {
	if ds == nil {
		return nil
	}
	out := make([]Draft, len(ds))
	for i, sd := range ds {
		d := Draft{RuleID: sd.RuleID, Key: sd.Key, Variant: sd.Variant, Severity: Severity(sd.Severity), Form: Form(sd.Form),
			Person: sd.Person, Effect: sd.Effect, Deadline: sd.Deadline, Params: sd.Params, Private: sd.Private}
		if sd.Cites != nil {
			d.Cites = make([]Citation, len(sd.Cites))
			for j, c := range sd.Cites {
				d.Cites[j] = Citation(c)
			}
		}
		if sd.Suggest != nil {
			d.Suggest = make([]ItemDraft, len(sd.Suggest))
			for j, si := range sd.Suggest {
				it := ItemDraft{Person: si.Person, Category: Category(si.Category), Description: si.Description,
					Amount: si.Amount, Labour: si.Qualifying, PaidOn: si.PaidOn, OriginKey: si.OriginKey, Private: si.Private,
					PurchaseLineID: si.PurchaseLineID, AssetID: si.AssetID, InsuranceID: si.InsuranceID, Kz: si.FormRef,
					DedupeKey: si.DedupeKey, Adjustment: si.Adjustment, Status: ItemStatus(si.Status), Sync: si.Sync}
				if si.Evidence != nil {
					it.Evidence = make([]EvidenceRef, len(si.Evidence))
					for k, e := range si.Evidence {
						it.Evidence[k] = EvidenceRef(e)
					}
				}
				d.Suggest[j] = it
			}
		}
		out[i] = d
	}
	return out
}

// sysWorksheet is the filling sheet as worksheet sections: one per Anlage and person (the
// Hauptvordruck is one for the household), in the sheet's order; progress stays the engine's.
func sysWorksheet(sh Sheet) taxsys.Worksheet {
	var ws taxsys.Worksheet
	section := func(l SheetLine) int {
		person := l.Person
		if l.Form == FormMain {
			person = nil
		}
		for i, s := range ws.Sections {
			if s.Ref == string(l.Form) && samePerson(s.Person, person) {
				return i
			}
		}
		ws.Sections = append(ws.Sections, taxsys.WorksheetSection{Ref: string(l.Form), Person: person})
		return len(ws.Sections) - 1
	}
	for _, l := range sh.Lines {
		i := section(l)
		wl := taxsys.WorksheetLine{Key: l.Field, Ref: l.Kz, RefVerified: l.KzVerified, Label: l.Label, Value: l.Value,
			Unit: l.Unit, Person: l.Person, Required: l.Required}
		if l.Sources != nil {
			wl.Sources = make([]taxsys.Citation, len(l.Sources))
			for j, c := range l.Sources {
				wl.Sources[j] = taxsys.Citation(c)
			}
		}
		ws.Sections[i].Lines = append(ws.Sections[i].Lines, wl)
	}
	return ws
}

// newYearJurisdiction is the jurisdiction a year gets when it is created: the German system's, as
// long as it is the only one (a second system brings the household's country, ADR 0004 §4).
const newYearJurisdiction = deJurisdiction

// unsupportedJurisdiction reports a stored year of a jurisdiction this binary has no system for (a
// newer release's year after a rollback): it is neither computed nor evaluated with German law.
func unsupportedJurisdiction(y Year) error {
	if y.Jurisdiction == "" || y.Jurisdiction == deJurisdiction {
		return nil
	}
	return fmt.Errorf("%w: %d is a tax year of %s", ErrUnsupported, y.Year, y.Jurisdiction)
}
