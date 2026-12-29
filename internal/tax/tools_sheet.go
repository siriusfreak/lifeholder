package tax

import (
	"context"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// tax_sheet: the ELSTER fill-in sheet of GET /tax/years/{year}/sheet for the agent — the same
// Service.Sheet (BuildSheet over the caller's snapshot), so it shows exactly what the page shows the
// caller: their own and the household's figures, never the spouse's private ones.

// ToolTaxSheet is the read tool's name.
const ToolTaxSheet = "tax_sheet"

// TaxSheetLineOut is one field of an Anlage.
type TaxSheetLineOut struct {
	Field      string     `json:"field" jsonschema:"line key, e.g. arbeitsmittel"`
	Kennzahl   string     `json:"kennzahl,omitempty" jsonschema:"ELSTER Kennzahl of the year (empty: not on file)"`
	KzVerified bool       `json:"kennzahl_verified"`
	Label      string     `json:"label" jsonschema:"the German label as on the form (Zeile of the Lohnsteuerbescheinigung where it applies)"`
	Unit       string     `json:"unit" jsonschema:"EUR, days, km or text"`
	Value      string     `json:"value"`
	Required   bool       `json:"required"`
	Sources    []Citation `json:"sources" jsonschema:"laws, parameters and evidence keys behind the value"`
}

// TaxSheetFormOut is one Anlage of one person (or of the household).
type TaxSheetFormOut struct {
	Form         string            `json:"form" jsonschema:"main, N, Vorsorgeaufwand, KAP, KAP-INV, Sonderausgaben, Haushaltsnahe, AgB, Unterhalt, AV"`
	Person       string            `json:"person" jsonschema:"me, spouse or household"`
	PersonUserID string            `json:"person_user_id,omitempty"`
	Filled       int               `json:"filled" jsonschema:"required lines with a value"`
	Total        int               `json:"total" jsonschema:"required lines"`
	OpenFindings int               `json:"open_findings" jsonschema:"suggested items and open warnings for this Anlage (list_tax_findings)"`
	Lines        []TaxSheetLineOut `json:"lines"`
}

// TaxSheetOutput is tax_sheet's answer.
type TaxSheetOutput struct {
	Year       int               `json:"year"`
	Assessment string            `json:"assessment" jsonschema:"joint or separate"`
	Forms      []TaxSheetFormOut `json:"forms"`
	Disclaimer string            `json:"disclaimer"`
}

// newTaxSheet builds tax_sheet.
func newTaxSheet(s *Service) (agenttools.Tool, error) {
	return agenttools.NewFunc(ToolTaxSheet,
		"Returns the ELSTER fill-in sheet of a tax year as the app shows it: per Anlage (main, N, Vorsorgeaufwand, "+
			"KAP, Sonderausgaben, Haushaltsnahe, AgB, …) and person, each line's key, Kennzahl, German label, value "+
			"(EUR, days, km or text) and sources, with filled/required counts and open findings per Anlage.",
		func(ctx context.Context, sc scope.Scope, in YearInput) (TaxSheetOutput, error) {
			sh, _, err := s.Sheet(ctx, sc, in.Year)
			if err != nil {
				return TaxSheetOutput{}, err
			}
			return sheetForAgent(sh, sc), nil
		})
}

func sheetForAgent(sh Sheet, sc scope.Scope) TaxSheetOutput {
	out := TaxSheetOutput{Year: sh.Year, Assessment: string(sh.Assessment), Forms: []TaxSheetFormOut{}, Disclaimer: disclaimer}
	key := func(f Form, p *uuid.UUID) FormKey {
		k := FormKey{Form: f}
		if p != nil {
			k.Person = *p
		}
		return k
	}
	idx := map[FormKey]int{}
	form := func(f Form, p *uuid.UUID) *TaxSheetFormOut {
		k := key(f, p)
		if i, ok := idx[k]; ok {
			return &out.Forms[i]
		}
		fo := TaxSheetFormOut{Form: string(f), Person: "household", Lines: []TaxSheetLineOut{}}
		if p != nil {
			fo.PersonUserID, fo.Person = p.String(), "spouse"
			if *p == sc.UserID {
				fo.Person = "me"
			}
		}
		idx[k] = len(out.Forms)
		out.Forms = append(out.Forms, fo)
		return &out.Forms[len(out.Forms)-1]
	}
	for _, f := range sh.Forms {
		fo := form(f.Form, f.Person)
		fo.Filled, fo.Total, fo.OpenFindings = f.Filled, f.Total, f.Pending
	}
	for _, l := range sh.Lines {
		fo := form(l.Form, l.Person)
		src := l.Sources
		if src == nil {
			src = []Citation{}
		}
		fo.Lines = append(fo.Lines, TaxSheetLineOut{Field: l.Field, Kennzahl: l.Kz, KzVerified: l.KzVerified, Label: l.Label,
			Unit: l.Unit, Value: l.Value, Required: l.Required, Sources: src})
	}
	return out
}
