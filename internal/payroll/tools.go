package payroll

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Lister is the part of Service the agent tool needs.
type Lister interface {
	Payslips(ctx context.Context, sc scope.Scope, year int, ls ListScope) ([]Payslip, error)
}

// ListPayslipsInput is the list_payslips tool's argument.
type ListPayslipsInput struct {
	Year int `json:"year" jsonschema:"calendar year of the payslips, e.g. 2026"`
}

// ToolPayslip is one payslip as the agent sees it.
type ToolPayslip struct {
	Ref        string `json:"ref" jsonschema:"citation key, payslip:<id>"`
	Month      string `json:"month" jsonschema:"YYYY-MM"`
	Employer   string `json:"employer"`
	Gross      string `json:"gross" jsonschema:"Gesamt-Brutto, EUR"`
	Net        string `json:"net" jsonschema:"Netto-Verdienst, EUR"`
	Payout     string `json:"payout,omitempty" jsonschema:"Auszahlungsbetrag, EUR"`
	Lohnsteuer string `json:"lohnsteuer,omitempty" jsonschema:"Lohnsteuer withheld, EUR"`
	TaxClass   int    `json:"tax_class,omitempty"`
	// VacationTaken is the printed vacation counter (days taken so far in the year).
	VacationTaken string `json:"vacation_taken,omitempty" jsonschema:"vacation days taken so far in the year as printed (Url.Tg.gen.)"`
	// NeedsReview: the values look misread; the payslip feeds no tax until the owner fixes it.
	NeedsReview bool `json:"needs_review,omitempty"`
	Mine        bool `json:"mine"`
	Shared      bool `json:"shared"`
}

// ListPayslipsOutput is the tool's answer.
type ListPayslipsOutput struct {
	Payslips []ToolPayslip `json:"payslips"`
}

// NewListTool builds the read-only list_payslips tool; it sees what the user sees.
func NewListTool(l Lister) (agenttools.Tool, error) {
	return agenttools.NewFunc("list_payslips",
		"Lists the user's monthly payslips (DATEV Brutto/Netto-Abrechnung) of a year, and the spouse's shared ones, "+
			"with gross, net, payout and Lohnsteuer; one per person, employer and month (duplicate uploads are left out).",
		func(ctx context.Context, s scope.Scope, in ListPayslipsInput) (ListPayslipsOutput, error) {
			slips, err := l.Payslips(ctx, s, in.Year, ListAll)
			if err != nil {
				return ListPayslipsOutput{}, err
			}
			out := ListPayslipsOutput{Payslips: make([]ToolPayslip, 0, len(slips))}
			for _, p := range slips {
				if p.Status != SlipCanonical {
					continue // a copy or a replaced payslip: the canonical one stands for the month
				}
				tp := ToolPayslip{Ref: refs.Key{Kind: SubjectPayslip, ID: p.ID}.String(), Month: p.Period.Format("2006-01"),
					Employer: p.Employer, Gross: p.Gross.StringFixed(2), Net: p.Net.StringFixed(2), TaxClass: p.TaxClass,
					Mine: p.OwnerID == s.UserID, Shared: p.Visibility == scope.Household}
				if p.Payout != nil {
					tp.Payout = p.Payout.StringFixed(2)
				}
				if p.Lohnsteuer != nil {
					tp.Lohnsteuer = p.Lohnsteuer.StringFixed(2)
				}
				if p.VacationTaken != nil {
					tp.VacationTaken = p.VacationTaken.String()
				}
				tp.NeedsReview = p.Review != ""
				out.Payslips = append(out.Payslips, tp)
			}
			return out, nil
		})
}

// Resolver turns payslip ids into citations (title and a link to the document); hidden ids are
// left out by RLS.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectPayslip }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, employer, to_char(period, 'MM/YYYY'), extract(year FROM period)::int, visibility
		FROM payslips WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var employer, month, vis string
		var year int
		if err := rows.Scan(&r.ID, &employer, &month, &year, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectPayslip, scope.Visibility(vis)
		r.Title = "Brutto/Netto " + month
		if employer != "" {
			r.Title += " · " + employer
		}
		// «Доходы» on the payslip's year with its drawer open.
		r.URL = incomeURL(year, r.ID)
		out = append(out, r)
	}
	return out, rows.Err()
}
