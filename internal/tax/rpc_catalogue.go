package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// What only lifeholder.tax.v1 carries (ADR 0006 §6): GetTaxCatalogue, the variants' keys, lines and
// choices, and the string keys of deadlines and sources. Every RPC answers from its view, whose
// schema (api/tax.yaml) kept the REST twin's shape when the twin was retired, and these fill in
// what the view has no field for. The enums the keys replace stay filled while the key names one
// of their values.

// catalogueUseCases is the catalogue of a year (Service.Catalogue).
type catalogueUseCases interface {
	Catalogue(ctx context.Context, sc scope.Scope, year int) (taxsys.Catalogue, error)
}

var _ catalogueUseCases = (*Service)(nil)

// GetTaxCatalogue implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) GetTaxCatalogue(ctx context.Context, req *taxv1.GetTaxCatalogueRequest) (*taxv1.GetTaxCatalogueResponse, error) {
	uc, ok := r.v.uc.(catalogueUseCases)
	if !ok {
		return nil, rpcError(problemErr(problem{http.StatusNotImplemented,
			apicommon.NewProblem(http.StatusNotImplemented, "not_implemented", "")}))
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	c, err := uc.Catalogue(ctx, sc, int(req.GetYear()))
	if err != nil {
		return nil, rpcError(err)
	}
	pb, err := catalogueToProto(c)
	if err != nil {
		return nil, err
	}
	return &taxv1.GetTaxCatalogueResponse{Catalogue: pb}, nil
}

func catalogueToProto(c taxsys.Catalogue) (*taxv1.TaxCatalogue, error) {
	attrs, err := schemaStruct(c.PersonAttrs)
	if err != nil {
		return nil, fmt.Errorf("tax: catalogue %d: person attributes: %w", c.Year, err)
	}
	settings, err := schemaStruct(c.YearSettings)
	if err != nil {
		return nil, fmt.Errorf("tax: catalogue %d: year settings: %w", c.Year, err)
	}
	out := &taxv1.TaxCatalogue{Year: int32(c.Year), Jurisdiction: c.Jurisdiction, ParamsVersion: c.ParamsVersion,
		Registers: entriesToProto(c.Registers), Categories: entriesToProto(c.Categories), Forms: entriesToProto(c.Forms),
		LineCategories: entriesToProto(c.LineCategories), Depreciations: entriesToProto(c.Depreciations),
		InsuranceTypes: entriesToProto(c.InsuranceTypes), DeadlineKinds: entriesToProto(c.DeadlineKinds),
		SummaryLines: entriesToProto(c.SummaryLines), Sections: entriesToProto(c.Sections), PersonAttributes: attrs,
		YearSettings: settings, Params: entriesToProto(c.Params)}
	for _, ch := range c.Choices {
		out.Choices = append(out.Choices, &taxv1.CatalogueChoice{Key: ch.Key, Scope: ch.Scope, LabelKey: ch.LabelKey,
			Label: ch.Label, LabelLang: ch.Lang, Options: entriesToProto(ch.Options), DefaultKey: ch.Default})
	}
	return out, nil
}

func entriesToProto(es []taxsys.Entry) []*taxv1.CatalogueEntry {
	if len(es) == 0 {
		return nil
	}
	out := make([]*taxv1.CatalogueEntry, len(es))
	for i, e := range es {
		out[i] = &taxv1.CatalogueEntry{Key: e.Key, LabelKey: e.LabelKey, Label: e.Label, LabelLang: e.Lang,
			Parent: e.Parent, Flags: slices.Clone(e.Flags), Children: entriesToProto(e.Children), Hint: e.Hint}
	}
	return out
}

// schemaStruct is a JSON object as a Struct (nil for none).
func schemaStruct(raw json.RawMessage) (*structpb.Struct, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return structpb.NewStruct(m)
}

// --- the overview and the parameters ---

var (
	deadlineKinds = taxv1.DeadlineKind(0).Descriptor()
	sourceNames   = taxv1.SourceStatusName(0).Descriptor()
)

// enumOnly blanks the strings of view that the enum d has no value for, so the REST bridge leaves
// that enum unset (protoconv.FromREST) and the key alone carries the value.
func enumOnly[T ~string](d protoreflect.EnumDescriptor, s T) T {
	if _, ok := protoconv.Parse(d, string(s)); ok {
		return s
	}
	return ""
}

// deadlinesForEnum is ds with the kinds DeadlineKind does not have blanked.
func deadlinesForEnum(ds []api.Deadline) []api.Deadline {
	out := slices.Clone(ds)
	for i := range out {
		out[i].Kind = enumOnly(deadlineKinds, out[i].Kind)
	}
	return out
}

// keyDeadlines sets every deadline's kind_key from the view it was converted from.
func keyDeadlines(pb []*taxv1.Deadline, view []api.Deadline) {
	for i, d := range pb {
		if i < len(view) {
			d.KindKey = string(view[i].Kind)
		}
	}
}

// overviewForEnum is the overview's REST view as the bridge converts it: kinds and source names the
// enums do not have are blanked.
func overviewForEnum(view api.TaxOverview) api.TaxOverview {
	view.Deadlines = deadlinesForEnum(view.Deadlines)
	view.Sources = slices.Clone(view.Sources)
	for i := range view.Sources {
		view.Sources[i].Name = enumOnly(sourceNames, view.Sources[i].Name)
	}
	return view
}

// fillOverview adds to pb (converted from view) the string keys of its deadlines and sources and its
// variants' keys, lines and choices, from the overview ov the view shows.
func fillOverview(pb *taxv1.TaxOverview, view api.TaxOverview, ov Overview) error {
	keyDeadlines(pb.GetDeadlines(), view.Deadlines)
	for i, s := range pb.GetSources() {
		if i < len(view.Sources) {
			s.SourceKey = string(view.Sources[i].Name)
		}
	}
	labels := lineLabels(ov.Year.Year)
	for _, v := range (deResult{ov.Result}).Variants() {
		var dst *taxv1.Variant
		switch v.Key {
		case deVariantJoint:
			dst = pb.GetJoint()
		case deVariantSeparate:
			dst = pb.GetSeparate()
		}
		if dst == nil {
			continue
		}
		if err := fillVariant(dst, v, labels); err != nil {
			return err
		}
	}
	return nil
}

// lineLabels are the label keys of the summary lines of year's catalogue.
func lineLabels(year int) map[string]string {
	c, _ := deSystem{}.Catalogue(year, i18n.Reference)
	out := make(map[string]string, len(c.SummaryLines))
	for _, e := range c.SummaryLines {
		out[e.Key] = e.LabelKey
	}
	return out
}

// fillVariant sets pb's key, lines, allocation, choice and explanation, and its persons' lines.
func fillVariant(pb *taxv1.Variant, v taxsys.Variant, labels map[string]string) error {
	pb.Key, pb.ExplanationKey = v.Key, v.Explanation
	pb.Lines = linesToProto(v.Lines, labels)
	for _, sh := range v.Allocation {
		pb.Allocation = append(pb.Allocation, &taxv1.Share{Item: sh.Item, PersonUserId: sh.Person.String(), Share: sh.Share.String()})
	}
	if len(v.Choice) > 0 {
		choice, err := schemaStruct(v.Choice)
		if err != nil {
			return fmt.Errorf("tax: variant %s: choice: %w", v.Key, err)
		}
		pb.Choice = choice
	}
	for _, pt := range pb.GetPerPerson() {
		for _, po := range v.PerPerson {
			if po.Person.String() == pt.GetUserId() {
				pt.Lines = linesToProto(po.Lines, labels)
			}
		}
	}
	return nil
}

func linesToProto(ls []taxsys.Line, labels map[string]string) []*taxv1.EstimateLine {
	out := make([]*taxv1.EstimateLine, 0, len(ls))
	for _, l := range ls {
		label := l.LabelKey
		if label == "" {
			label = labels[l.Key]
		}
		el := &taxv1.EstimateLine{Key: l.Key, LabelKey: label, Amount: &commonv1.Money{Amount: money(l.Amount), Currency: currency},
			Ref: l.Ref}
		if l.Person != nil {
			el.PersonUserId = ptr(l.Person.String())
		}
		out = append(out, el)
	}
	return out
}

// --- the choices of years and persons by key ---

// The choices of a year and its persons by the catalogue's key (ADR 0006 §6), so a client builds
// the year and person forms from the catalogue instead of the German enums. The German system
// keeps each of its choices in a column of the choice's name, which the views carry under the same
// JSON name: "assessment" on the year, "tax_class", "church", "state" and "commute_mode" on a
// person. So a choice's value is the view's field of that name, and setting a choice sets the
// request body's field of that name, which the view checks as before (Validate). A system whose
// choices live elsewhere (person attributes, year settings) maps them when it is registered.

// choicesOf are the choices of scope in year's catalogue (none: a year without one).
func choicesOf(year int, scope string) ([]taxsys.Choice, bool) {
	c, ok := deSystem{}.Catalogue(year, i18n.Reference)
	if !ok {
		return nil, false
	}
	var out []taxsys.Choice
	for _, ch := range c.Choices {
		if ch.Scope == scope {
			out = append(out, ch)
		}
	}
	return out, true
}

// jsonFields is v as a JSON object.
func jsonFields(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// choiceValues are the values view (a year's or a person's view) holds for year's choices of
// scope; a choice without a value is left out.
func choiceValues(year int, scope string, view any) (map[string]string, error) {
	cs, _ := choicesOf(year, scope)
	if len(cs) == 0 {
		return nil, nil
	}
	m, err := jsonFields(view)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(cs))
	for _, ch := range cs {
		if v, ok := m[ch.Key].(string); ok && v != "" {
			out[ch.Key] = v
		}
	}
	return out, nil
}

// applyChoices sets the fields of body (the request body of a year's or a person's update) that
// choices name: each key a choice of scope in year's catalogue, each value one of its options or
// "" for a choice without a default. A choice the request also set by its own field must agree.
// Every refusal is invalid_argument on choices.<key>.
func applyChoices(year int, scope string, choices map[string]string, body any) error {
	if len(choices) == 0 {
		return nil
	}
	cs, ok := choicesOf(year, scope)
	if !ok {
		return rpcError(ErrUnsupported)
	}
	set, err := jsonFields(body)
	if err != nil {
		return err
	}
	patch := make(map[string]string, len(choices))
	for _, k := range slices.Sorted(maps.Keys(choices)) {
		v := choices[k]
		i := slices.IndexFunc(cs, func(ch taxsys.Choice) bool { return ch.Key == k })
		if i < 0 {
			return apperr.Field("choices."+k, "choices.key", "the year has no "+scope+" choice "+strconv.Quote(k))
		}
		if v == "" && cs[i].Default != "" {
			return apperr.Field("choices."+k, "choices.value", "the choice has a default and cannot be cleared")
		}
		if _, listed := taxsys.FindEntry(cs[i].Options, v); v != "" && !listed {
			return apperr.Field("choices."+k, "choices.value", strconv.Quote(v)+" is not an option of the choice")
		}
		if old, ok := set[k].(string); ok && old != v {
			return apperr.Field("choices."+k, "choices.conflict", "the request sets the choice to "+strconv.Quote(old)+" as well")
		}
		patch[k] = v
	}
	b, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, body); err != nil {
		return err
	}
	// A choice the body has no field for would be dropped silently.
	after, err := jsonFields(body)
	if err != nil {
		return err
	}
	for k, v := range patch {
		if got, ok := after[k].(string); !ok || got != v {
			return apperr.Field("choices."+k, "choices.key", "the year's tax system keeps no "+scope+" field "+strconv.Quote(k))
		}
	}
	return nil
}

// keyYear sets pb's choices from view.
func keyYear(pb *taxv1.TaxYear, view api.TaxYear) error {
	if pb == nil {
		return nil
	}
	m, err := choiceValues(int(view.Year), taxsys.ScopeYear, view)
	pb.Choices = m
	return err
}

// keyPerson sets pb's choices from view, a person of year.
func keyPerson(pb *taxv1.TaxPerson, year int32, view api.TaxPerson) error {
	if pb == nil {
		return nil
	}
	m, err := choiceValues(int(year), taxsys.ScopePerson, view)
	pb.Choices = m
	return err
}
