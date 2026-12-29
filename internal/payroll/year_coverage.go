package payroll

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// payroll_coverage (§9.67): how complete and clean the person's own payroll year is — payslips per
// employer against the months they cover, duplicate months with their documents, the parser
// versions that read them, the year's sums against the wage certificates, rows flagged for review,
// and the employee social insurance the payslips print (months without KV, PV, RV or AV: an
// incomplete reading, R131). Employer names are data (*_text).

// ToolPayrollCoverage is the tool's name.
const ToolPayrollCoverage = "payroll_coverage"

// CoverageIn is the tool's input.
type CoverageIn struct {
	Year int `json:"year" jsonschema:"payroll year, e.g. 2026"`
}

// CoverageDuplicate is a month read more than once.
type CoverageDuplicate struct {
	Month       string   `json:"month"`
	Payslips    int      `json:"payslips"`
	DocumentIDs []string `json:"document_ids"`
}

// CoverageEmployer is one employer's year.
type CoverageEmployer struct {
	EmployerText    string              `json:"employer_text"`
	Payslips        int                 `json:"payslips"`
	Months          int                 `json:"months"`
	MissingMonths   []string            `json:"missing_months,omitempty"`
	Duplicates      []CoverageDuplicate `json:"duplicate_months,omitempty"`
	GrossFromSlips  string              `json:"gross_from_payslips" jsonschema:"gross summed over the payslips, EUR"`
	GrossCertified  string              `json:"gross_certified,omitempty" jsonschema:"gross on the Lohnsteuerbescheinigung, EUR"`
	CertificateDiff string              `json:"certificate_difference,omitempty" jsonschema:"payslips minus certificate, EUR"`
	Certificate     bool                `json:"has_certificate"`
	// SVFromSlips are the employee contributions summed over the months' regular payslips (kv, pv,
	// rv, av); SVUnprinted the months whose payslip prints a contribution as nothing or zero.
	SVFromSlips map[string]string   `json:"sv_from_payslips"`
	SVUnprinted map[string][]string `json:"sv_unprinted_months,omitempty"`
}

// CoverageOut is the tool's result.
type CoverageOut struct {
	Year           int                `json:"year"`
	Employers      []CoverageEmployer `json:"employers"`
	ParserVersions map[string]int     `json:"parser_versions"`
	Stale          int                `json:"rows_by_older_parser"`
	Review         int                `json:"rows_flagged_for_review"`
	Fix            []map[string]any   `json:"fix,omitempty"`
}

// Coverage is payroll_coverage for the caller's own payslips and certificates of year.
func (s *Service) Coverage(ctx context.Context, sc scope.Scope, year int) (CoverageOut, error) {
	if year < 2000 || year > 2100 {
		return CoverageOut{}, fmt.Errorf("%w: year", ErrInvalid)
	}
	out := CoverageOut{Year: year, Employers: []CoverageEmployer{}, ParserVersions: map[string]int{}}
	type slip struct {
		employer string
		month    string
		kind     string
		doc      uuid.UUID
		gross    decimal.Decimal
		sv       [4]*decimal.Decimal // kv, pv, rv, av
	}
	var slips []slip
	certs := map[string]decimal.Decimal{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT employer, to_char(period, 'YYYY-MM'), kind, document_id, gross::text, parser_version,
				COALESCE(review, '') <> '', kv::text, pv::text, rv::text, av::text
			FROM payslips WHERE owner_id = lh_user_id() AND extract(year FROM period)::int = $1
			ORDER BY employer, period, created_at`, year)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sl slip
			var g string
			var pv int
			var review bool
			var sv [4]*string
			if err := rows.Scan(&sl.employer, &sl.month, &sl.kind, &sl.doc, &g, &pv, &review, &sv[0], &sv[1], &sv[2], &sv[3]); err != nil {
				rows.Close()
				return err
			}
			sl.gross, _ = decimal.NewFromString(g)
			for i, v := range sv {
				sl.sv[i] = dec(v)
			}
			out.ParserVersions[fmt.Sprint(pv)]++
			if pv < ParserVersion {
				out.Stale++
			}
			if review {
				out.Review++
			}
			slips = append(slips, sl)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT employer, gross::text, parser_version, COALESCE(review, '') <> ''
			FROM wage_certificates WHERE owner_id = lh_user_id() AND year = $1`, year)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var emp, g string
			var pv int
			var review bool
			if err := rows.Scan(&emp, &g, &pv, &review); err != nil {
				return err
			}
			d, _ := decimal.NewFromString(g)
			certs[normEmployer(emp)] = certs[normEmployer(emp)].Add(d)
			out.ParserVersions[fmt.Sprint(pv)]++
			if pv < ParserVersion {
				out.Stale++
			}
			if review {
				out.Review++
			}
		}
		return rows.Err()
	})
	if err != nil {
		return CoverageOut{}, err
	}
	type acc struct {
		name   string
		months map[string][]uuid.UUID
		gross  map[string]decimal.Decimal
		sv     map[string][4]*decimal.Decimal // the month's latest regular reading
		count  int
	}
	byEmp := map[string]*acc{}
	var order []string
	for _, sl := range slips {
		k := normEmployer(sl.employer)
		a := byEmp[k]
		if a == nil {
			a = &acc{name: sl.employer, months: map[string][]uuid.UUID{}, gross: map[string]decimal.Decimal{},
				sv: map[string][4]*decimal.Decimal{}}
			byEmp[k] = a
			order = append(order, k)
		}
		a.count++
		if sl.kind == "regular" {
			a.sv[sl.month] = sl.sv
		}
		if sl.kind == "regular" {
			// Corrections and supplements are extra payslips of a month, not copies.
			a.months[sl.month] = append(a.months[sl.month], sl.doc)
		} else if a.months[sl.month] == nil {
			a.months[sl.month] = []uuid.UUID{}
		}
		a.gross[sl.month+"|"+sl.kind] = sl.gross // the latest reading of a month's payslip counts
	}
	for k := range certs {
		if byEmp[k] == nil {
			byEmp[k] = &acc{name: k, months: map[string][]uuid.UUID{}, gross: map[string]decimal.Decimal{},
				sv: map[string][4]*decimal.Decimal{}}
			order = append(order, k)
		}
	}
	sort.Strings(order)
	for _, k := range order {
		a := byEmp[k]
		e := CoverageEmployer{EmployerText: a.name, Payslips: a.count, Months: len(a.months)}
		total := decimal.Zero
		months := make([]string, 0, len(a.months))
		for m := range a.months {
			months = append(months, m)
		}
		sort.Strings(months)
		for _, g := range a.gross {
			total = total.Add(g)
		}
		for _, m := range months {
			if docs := a.months[m]; len(docs) > 1 {
				d := CoverageDuplicate{Month: m, Payslips: len(docs)}
				for _, id := range docs {
					d.DocumentIDs = append(d.DocumentIDs, id.String())
				}
				e.Duplicates = append(e.Duplicates, d)
			}
		}
		if len(months) > 0 {
			first, last := months[0], months[len(months)-1]
			for mo := 1; mo <= 12; mo++ {
				m := fmt.Sprintf("%04d-%02d", year, mo)
				if m > first && m < last && a.months[m] == nil {
					e.MissingMonths = append(e.MissingMonths, m)
				}
			}
		}
		e.GrossFromSlips = total.StringFixed(2)
		e.SVFromSlips = map[string]string{}
		var sums [4]decimal.Decimal
		for _, m := range months {
			sv, ok := a.sv[m]
			if !ok {
				continue
			}
			for i, v := range sv {
				if v == nil || v.IsZero() {
					if e.SVUnprinted == nil {
						e.SVUnprinted = map[string][]string{}
					}
					e.SVUnprinted[svKeys[i]] = append(e.SVUnprinted[svKeys[i]], m)
					continue
				}
				sums[i] = sums[i].Add(v.Abs())
			}
		}
		for i, k := range svKeys {
			e.SVFromSlips[k] = sums[i].StringFixed(2)
		}
		if c, ok := certs[k]; ok {
			e.Certificate, e.GrossCertified, e.CertificateDiff = true, c.StringFixed(2), total.Sub(c).StringFixed(2)
		}
		out.Employers = append(out.Employers, e)
	}
	if out.Stale > 0 {
		out.Fix = append(out.Fix, map[string]any{"tool": "run_job", "args": map[string]any{"job": "payroll.reparse", "year": year},
			"note": "reads the rows an older parser wrote again"})
	}
	for _, e := range out.Employers {
		if len(e.SVUnprinted) > 0 {
			out.Fix = append(out.Fix, map[string]any{"tool": "run_job", "args": map[string]any{"job": "payroll.reparse", "year": year},
				"note": "payslips without KV, PV, RV or AV: read them again, else fix the contributions in the app (unless PKV or self-paid Kasse); list_tax_findings shows R131"})
			break
		}
	}
	for _, e := range out.Employers {
		if len(e.Duplicates) > 0 {
			out.Fix = append(out.Fix, map[string]any{"note": "a month read from several documents: delete the extra document in the app"})
			break
		}
	}
	return out, nil
}

var svKeys = [4]string{"kv", "pv", "rv", "av"}

func normEmployer(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// NewCoverageTool builds payroll_coverage.
func NewCoverageTool(s *Service) (agenttools.Tool, error) {
	return agenttools.NewFunc(ToolPayrollCoverage,
		"How complete the person's own payroll year is: payslips per employer against the months covered (missing and "+
			"duplicate months with their documents), the parser versions that read them, the year's gross from payslips "+
			"against the wage certificate, rows flagged for review, and the employee social insurance (KV, PV, RV, AV) the payslips "+
			"sum to with the months that print none, with fix hints (run_job payroll.reparse).",
		func(ctx context.Context, sc scope.Scope, in CoverageIn) (CoverageOut, error) {
			return s.Coverage(ctx, sc, in.Year)
		})
}
