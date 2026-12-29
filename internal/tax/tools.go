package tax

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Agent tools (read-only). They see exactly what the user sees: the scope is bound by the agent and
// every query runs under RLS. Numbers come from the deterministic calculation; the model explains
// them, it never produces them.

// ToolUseCases is the part of Service the tools need.
type ToolUseCases interface {
	Overview(ctx context.Context, sc scope.Scope, year int) (Overview, error)
	Findings(ctx context.Context, sc scope.Scope, year int, all bool) ([]Finding, Locale, error)
	FindingsFreshness(ctx context.Context, sc scope.Scope, year int) (Year, Freshness, error)
	Snapshot(ctx context.Context, sc scope.Scope, year int) (Snapshot, error)
}

// YearInput selects a tax year.
type YearInput struct {
	Year int `json:"year" jsonschema:"tax year, e.g. 2025"`
}

// ToolVariant is one assessment's estimate.
type ToolVariant struct {
	Assessment   string `json:"assessment" jsonschema:"joint (Zusammenveranlagung) or separate (Einzelveranlagung)"`
	ZvE          string `json:"zve" jsonschema:"zu versteuerndes Einkommen, EUR"`
	IncomeTax    string `json:"income_tax" jsonschema:"Einkommensteuer after the §35a credit, EUR"`
	Soli         string `json:"soli" jsonschema:"Solidaritätszuschlag, EUR"`
	ChurchTax    string `json:"church_tax" jsonschema:"Kirchensteuer, EUR"`
	CapitalTax   string `json:"capital_tax" jsonschema:"Abgeltungsteuer incl. Soli and church tax, EUR"`
	Total        string `json:"total"`
	Withheld     string `json:"withheld" jsonschema:"already withheld (payroll + capital), EUR"`
	Refund       string `json:"refund" jsonschema:"positive = expected refund, negative = back-payment, EUR"`
	MarginalRate string `json:"marginal_rate" jsonschema:"marginal income tax rate as a fraction"`
	// The §10 Abs. 3 EStG Altersvorsorge pool of the variant (joint: one doubled cap for the couple).
	AltersvorsorgeCap        string `json:"altersvorsorge_cap" jsonschema:"Höchstbetrag Altersvorsorge of the variant (joint: 2 × cap for the couple), EUR"`
	AltersvorsorgeGRV        string `json:"altersvorsorge_grv" jsonschema:"statutory pension contributions counted, employee + employer share, EUR"`
	AltersvorsorgeDeductible string `json:"altersvorsorge_deductible" jsonschema:"Altersvorsorge deducted (after the tax-free employer share), EUR"`
	RuerupRoom               string `json:"ruerup_room" jsonschema:"Basisrente (Rürup) contributions still deductible in this variant on the GRV on file so far (not projected to 31.12.; the top-level ruerup_room is the year-end figure), EUR"`
}

func toolVariant(v Variant) ToolVariant {
	return ToolVariant{Assessment: string(v.Kind), ZvE: money(v.ZvE), IncomeTax: money(v.ESt), Soli: money(v.Soli),
		ChurchTax: money(v.KiSt), CapitalTax: money(v.CapitalTax), Total: money(v.Total), Withheld: money(v.Withheld),
		Refund: money(v.Refund), MarginalRate: v.MarginalRate.StringFixed(4),
		AltersvorsorgeCap: money(v.Altersvorsorge.Cap), AltersvorsorgeGRV: money(v.Altersvorsorge.Statutory),
		AltersvorsorgeDeductible: money(v.Altersvorsorge.Deductible), RuerupRoom: money(v.Altersvorsorge.Room)}
}

// ToolRuerupRoom is the Basisrente room up to 31.12. (R030/R130): the year's GRV with the months
// still to come projected from the payslips, one figure for a jointly assessed couple.
type ToolRuerupRoom struct {
	Assessment string            `json:"assessment" jsonschema:"joint (one shared Höchstbetrag) or separate (per person)"`
	Cap        string            `json:"cap" jsonschema:"Höchstbetrag Altersvorsorge of the pool, EUR"`
	GRV        string            `json:"grv_year_end" jsonschema:"GRV employee + employer share expected for the whole year, EUR"`
	Ruerup     string            `json:"ruerup_counted" jsonschema:"Basisrente contributions counted, including ruerup_scheduled, EUR"`
	Scheduled  string            `json:"ruerup_scheduled" jsonschema:"part of ruerup_counted a standing order still pays by 31.12. (recurring Basisrente bookings projected), EUR"`
	Room       string            `json:"room" jsonschema:"Basisrente contributions still deductible if paid by 31.12., EUR"`
	Persons    []ToolRuerupShare `json:"persons"`
}

// ToolRuerupShare is one person's part of ToolRuerupRoom.
type ToolRuerupShare struct {
	Person          string `json:"person"`
	GRV             string `json:"grv_year_end" jsonschema:"own GRV employee + employer share for the year, EUR"`
	ProjectedMonths int    `json:"projected_months" jsonschema:"months after the last payslip estimated, 0 = all on file"`
	CappedByBBG     bool   `json:"capped_by_bbg" jsonschema:"the annual BBG RV limits the projected contributions"`
	// MissingMonths are months of the employment up to the last payslip without a GRV figure (a
	// payslip read without its contributions, or none): estimated like the months to come.
	MissingMonths []int  `json:"missing_rv_months,omitempty" jsonschema:"months on file without a GRV figure, estimated like the months to come (fix the payslips: R131/R132)"`
	OwnRoom       string `json:"own_room" jsonschema:"own cap minus own GRV and Rürup, EUR"`
	Suggested     string `json:"suggested" jsonschema:"suggested part of the room (joint: the shared room split by own rooms), EUR"`
}

func toolRuerupRoom(c *RuleContext, names []string) *ToolRuerupRoom {
	if len(c.Input.Persons) == 0 {
		return nil
	}
	r := c.RuerupRoom()
	out := &ToolRuerupRoom{Assessment: string(AssessSeparate), Cap: money(r.Cap), GRV: money(r.GRV),
		Ruerup: money(r.Ruerup), Scheduled: money(r.Scheduled), Room: money(r.Room), Persons: []ToolRuerupShare{}}
	if r.Joint {
		out.Assessment = string(AssessJoint)
	}
	for i, p := range r.Persons {
		name := string(RoleOwner)
		if i == 1 {
			name = string(RoleSpouse)
		}
		if i < len(names) && names[i] != "" {
			name = names[i]
		}
		out.Persons = append(out.Persons, ToolRuerupShare{Person: name, GRV: money(p.GRV.Total()),
			ProjectedMonths: p.GRV.Projected, CappedByBBG: p.GRV.Capped, MissingMonths: p.GRV.Missing, OwnRoom: money(p.Own), Suggested: money(p.Split)})
	}
	return out
}

func displayNames(ps []Person) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.DisplayName
	}
	return out
}

// TaxSummaryOutput is the tax_summary answer.
type TaxSummaryOutput struct {
	Year        int             `json:"year"`
	Status      string          `json:"status"`
	Chosen      string          `json:"chosen_assessment"`
	Recommended string          `json:"recommended_assessment"`
	Variants    []ToolVariant   `json:"variants"`
	Persons     []string        `json:"persons" jsonschema:"name (role, Steuerklasse, church, state, commute_mode auto or pauschale — change it with plan_tax_person)"`
	Sources     []string        `json:"sources" jsonschema:"data sources and their state (not_connected sources are missing from the estimate)"`
	Deadlines   []string        `json:"deadlines"`
	OpenFinds   int             `json:"open_findings"`
	RuerupRoom  *ToolRuerupRoom `json:"ruerup_room,omitempty" jsonschema:"Basisrente (Rürup) room until 31.12., GRV projected to year end"`
	WK          []ToolWK        `json:"werbungskosten" jsonschema:"per employed person: the Werbungskosten counted (Anlage N) and the suggestions still waiting for a decision"`
	Disclaimer  string          `json:"disclaimer"`
	ParamsAsOf  string          `json:"params_version"`
	// Extras are the records tax_plan_extra changes (care, Unterhalt transfers, Nebenkosten).
	Extras *ToolExtras `json:"extras,omitempty"`
}

// agentExtraser lists tax_summary's extras (the Service; a use case without it lists none).
type agentExtraser interface {
	AgentExtras(ctx context.Context, sc scope.Scope, year int) (ToolExtras, error)
}

// FindingsInput is list_tax_findings' argument.
type FindingsInput struct {
	Year int `json:"year" jsonschema:"tax year, e.g. 2025"`
	// GroupByRule adds the open findings counted per rule with their ids (to dismiss a rule's
	// findings at once with plan_tax_findings).
	GroupByRule bool `json:"group_by_rule,omitempty" jsonschema:"also count the findings per rule, with their ids"`
	// IDsOnly leaves out titles and details (a long list, to plan with).
	IDsOnly bool `json:"ids_only,omitempty" jsonschema:"only ids and rules, no titles or details"`
	// IncludeDismissed also lists dismissed findings (status dismissed), to re-open one.
	IncludeDismissed bool `json:"include_dismissed,omitempty" jsonschema:"also list dismissed findings (each with its status), e.g. to re-open one with plan_tax_findings"`
}

// FindingsOutput is the list_tax_findings answer.
type FindingsOutput struct {
	Findings []ToolFinding  `json:"findings"`
	Groups   []FindingGroup `json:"groups,omitempty"`
	// EvaluatedAt is when the caller's last evaluation of the year started reading (the year's last
	// evaluation by anyone before the caller's first), RFC 3339; empty: never evaluated.
	EvaluatedAt string `json:"evaluated_at,omitempty" jsonschema:"when the findings were computed (the evaluation started reading), RFC 3339"`
	// InputsChangedAt is the last change to the year's inputs the caller made or a refresh found.
	InputsChangedAt string `json:"inputs_changed_at,omitempty" jsonschema:"last change to the year's data (a decision, a setting, a register refresh), RFC 3339"`
	// Stale: the inputs changed after the evaluation started; the re-evaluation is queued.
	Stale bool   `json:"stale" jsonschema:"true: the data changed after these findings were computed; a re-evaluation is queued, list again in a moment"`
	Note  string `json:"note,omitempty"`
}

// FindingGroup is one rule's open findings.
type FindingGroup struct {
	RuleID string   `json:"rule_id"`
	Count  int      `json:"count"`
	IDs    []string `json:"ids"`
	Fix    *FixHint `json:"fix,omitempty"`
}

// FixHint names the tool (and its arguments) that acts on an item.
type FixHint struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// ToolFinding is one finding for the agent.
type ToolFinding struct {
	ID       string   `json:"id"`
	Ref      string   `json:"ref" jsonschema:"citation key, tax_finding:<id>"`
	Status   string   `json:"status" jsonschema:"open or dismissed"`
	RuleID   string   `json:"rule_id"`
	Severity string   `json:"severity" jsonschema:"info, hint, warn or action"`
	Form     string   `json:"form" jsonschema:"Anlage"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Effect   string   `json:"effect,omitempty" jsonschema:"estimated yearly effect in EUR"`
	Deadline string   `json:"deadline,omitempty"`
	Sources  []string `json:"sources" jsonschema:"laws, parameters and evidence keys backing the finding"`
}

// ScenarioPerson overrides one spouse in estimate_tax.
type ScenarioPerson struct {
	Role                string   `json:"role" jsonschema:"owner or spouse"`
	GrossWage           *float64 `json:"gross_wage,omitempty" jsonschema:"annual gross wage (Bruttoarbeitslohn), EUR"`
	ExtraWerbungskosten float64  `json:"extra_werbungskosten,omitempty" jsonschema:"additional work expenses, EUR"`
	CapitalIncome       *float64 `json:"capital_income,omitempty" jsonschema:"net capital income for the year, EUR"`
	Ruerup              float64  `json:"ruerup,omitempty" jsonschema:"additional Basisrente (Rürup) contributions, EUR"`
	Church              *bool    `json:"church,omitempty" jsonschema:"church member"`
	State               string   `json:"state,omitempty" jsonschema:"Bundesland code, e.g. BY, BE, NW"`
	// MultiYearPay is the part of the wage the Fünftelregelung may tax (§34 EStG).
	MultiYearPay float64 `json:"multi_year_pay,omitempty" jsonschema:"part of the gross wage that is pay for several years' work or an Entschädigung (RSU cliff, Abfindung) — already inside gross_wage or the current wages, EUR; the answer shows the Fünftelregelung (§34 EStG) effect"`
}

// ScenarioInput is the estimate_tax argument.
type ScenarioInput struct {
	Year          int              `json:"year" jsonschema:"tax year with parameters (2025 or 2026)"`
	BaseOnCurrent bool             `json:"base_on_current" jsonschema:"start from the household's current data and apply the changes; false = only the figures given"`
	Persons       []ScenarioPerson `json:"persons,omitempty"`
	Donations     float64          `json:"donations,omitempty" jsonschema:"additional donations, EUR"`
	Handwerker    float64          `json:"handwerker_labour,omitempty" jsonschema:"additional craftsman labour cost (§35a), EUR"`
	Haushaltsnah  float64          `json:"household_services_labour,omitempty" jsonschema:"additional household-service labour cost (§35a), EUR"`
}

// ScenarioOutput is the estimate_tax answer.
type ScenarioOutput struct {
	Year     int           `json:"year"`
	Variants []ToolVariant `json:"variants"`
	Best     string        `json:"best_assessment"`
	// RuerupRoom is the scenario's Basisrente room (joint: one shared figure); with base_on_current
	// the running year's GRV is projected to 31.12. from the payslips.
	RuerupRoom *ToolRuerupRoom `json:"ruerup_room,omitempty" jsonschema:"Basisrente (Rürup) room of the scenario, joint as one shared figure"`
	Note       string          `json:"note"`
	// Fuenftel is the one-fifth method per variant for every person with multi_year_pay.
	Fuenftel []ToolFuenftel `json:"fuenftel,omitempty"`
}

// ToolFuenftel is the Fünftelregelung (§34 Abs. 1 EStG) for one person in one variant.
type ToolFuenftel struct {
	Assessment string `json:"assessment"`
	Role       string `json:"role"`
	Amount     string `json:"multi_year_pay"`
	ZvE        string `json:"zve" jsonschema:"zu versteuerndes Einkommen with the pay, EUR"`
	Remaining  string `json:"remaining_zve" jsonschema:"verbleibendes zvE without the pay, EUR"`
	NormalTax  string `json:"normal_income_tax" jsonschema:"Einkommensteuer on zve, EUR"`
	ReducedTax string `json:"reduced_income_tax" jsonschema:"Einkommensteuer with the one-fifth method, EUR"`
	Saving     string `json:"saving" jsonschema:"tax saved incl. Soli and church tax, EUR"`
	Linear     bool   `json:"linear_zone" jsonschema:"true: the income lies entirely in the linear 42 % (or 45 %) zone, so the effect is about zero"`
	Explain    string `json:"explanation"`
}

const disclaimer = "Self-help estimate for the own household (§6 Nr. 2 StBerG), not tax advice. Children, " +
	"Progressionsvorbehalt and außergewöhnliche Belastungen are not modelled."

// NewTools builds tax_summary, list_tax_findings and estimate_tax.
func NewTools(uc ToolUseCases) ([]agenttools.Tool, error) {
	summary, err := agenttools.NewFunc("tax_summary",
		"Summarises the household's German income tax year: joint vs separate estimate (Splitting), expected refund, "+
			"persons, data sources, deadlines, the number of open findings and each employed person's Werbungskosten "+
			"(Anlage N lines incl. Kz 380, lump sum or itemised, suggested items to accept with plan_tax_items).",
		func(ctx context.Context, s scope.Scope, in YearInput) (TaxSummaryOutput, error) {
			return taxSummary(ctx, uc, s, in)
		})
	if err != nil {
		return nil, err
	}
	findings, err := agenttools.NewFunc("list_tax_findings",
		"Lists the open tax findings of a year (missing evidence, optimisation hints, deadlines) with their estimated "+
			"effect in EUR and the laws, parameters and records they are based on. group_by_rule counts the open ones per "+
			"rule with their ids (fix hint: plan_tax_findings); include_dismissed also lists dismissed ones, to re-open.",
		func(ctx context.Context, s scope.Scope, in FindingsInput) (FindingsOutput, error) {
			return listFindingsForAgent(ctx, uc, s, in)
		})
	if err != nil {
		return nil, err
	}
	estimate, err := agenttools.NewFunc("estimate_tax",
		"Computes income tax, Soli, church tax and the refund for a what-if scenario (e.g. more Werbungskosten, a Rürup "+
			"contribution, different wages), joint and separate, with the deterministic §32a tariff of the year. ruerup_room "+
			"is the Basisrente room: jointly one Höchstbetrag for the couple (2 × cap minus both spouses' GRV), with a "+
			"suggested split per person.",
		func(ctx context.Context, s scope.Scope, in ScenarioInput) (ScenarioOutput, error) {
			return estimate(ctx, uc, s, in)
		})
	if err != nil {
		return nil, err
	}
	return []agenttools.Tool{summary, findings, estimate}, nil
}

func taxSummary(ctx context.Context, uc ToolUseCases, s scope.Scope, in YearInput) (TaxSummaryOutput, error) {
	ov, err := uc.Overview(ctx, s, in.Year)
	if err != nil {
		return TaxSummaryOutput{}, err
	}
	out := TaxSummaryOutput{Year: in.Year, Status: string(ov.Year.Status), Chosen: string(ov.Chosen.Kind),
		Recommended: string(ov.Result.Best().Kind), OpenFinds: len(ov.Findings), Disclaimer: disclaimer, ParamsAsOf: ParamsVersion}
	if ov.Result.Joint != nil {
		out.Variants = append(out.Variants, toolVariant(*ov.Result.Joint))
	}
	out.Variants = append(out.Variants, toolVariant(ov.Result.Separate))
	for _, p := range ov.Persons {
		mode := p.CommuteMode
		if mode == "" {
			mode = CommuteAuto
		}
		out.Persons = append(out.Persons, fmt.Sprintf("%s (%s, Steuerklasse %s, church %s, %s, commute_mode %s)", p.DisplayName,
			p.Role, orDash(p.TaxClass), p.Church, orDash(p.State), mode))
	}
	for _, st := range ov.Facts.Status {
		out.Sources = append(out.Sources, fmt.Sprintf("%s: %s", st.Name, st.State))
	}
	for _, d := range ov.Deadlines {
		out.Deadlines = append(out.Deadlines, fmt.Sprintf("%s: %s", d.Kind, date(d.Due)))
	}
	rc := NewRuleContext(ov.Snapshot)
	out.RuerupRoom = toolRuerupRoom(rc, displayNames(ov.Persons))
	out.WK = toolWK(rc, ov.Sheet)
	if ex, ok := uc.(agentExtraser); ok {
		extras, err := ex.AgentExtras(ctx, s, in.Year)
		if err != nil {
			return TaxSummaryOutput{}, err
		}
		out.Extras = &extras
	}
	return out, nil
}

// ToolWK is one person's Werbungskosten in tax_summary (§9.82): what counts now, by Anlage N line,
// and the suggestions that count once accepted.
type ToolWK struct {
	Person        string `json:"person"`
	Pauschbetrag  string `json:"pauschbetrag" jsonschema:"Arbeitnehmer-Pauschbetrag, EUR"`
	Actual        string `json:"actual" jsonschema:"itemised Werbungskosten now (confirmed items, commute, home office), EUR"`
	Counted       string `json:"counted" jsonschema:"Werbungskosten in the estimate: the higher of actual and the Pauschbetrag (2026 on: plus union fees), EUR"`
	LumpSum       bool   `json:"lump_sum" jsonschema:"the Pauschbetrag counts instead of the actual costs"`
	Entfernung    string `json:"entfernung" jsonschema:"Entfernungspauschale or transit costs after employer benefits, EUR"`
	Homeoffice    string `json:"homeoffice" jsonschema:"Tagespauschale, EUR"`
	Arbeitszimmer string `json:"arbeitszimmer,omitempty" jsonschema:"Kz 325, EUR"`
	Gewerkschaft  string `json:"gewerkschaft" jsonschema:"Kz 310, EUR"`
	Arbeitsmittel string `json:"arbeitsmittel" jsonschema:"Kz 320, EUR"`
	Fortbildung   string `json:"fortbildung" jsonschema:"Kz 330, EUR"`
	WeitereWK     string `json:"weitere_wk" jsonschema:"Kz 380 weitere Werbungskosten (Kontoführung, work share of insurances, telecom, ...), EUR"`
	Pending       string `json:"pending" jsonschema:"what the suggested items and undecided register lines would add, EUR"`
	BeatsLump     string `json:"beats_pauschbetrag" jsonschema:"yes, if_accepted (only with the pending ones) or none"`
	// PendingItems are the person's suggested Werbungskosten items with their ids.
	PendingItems []ToolPendingItem `json:"pending_items,omitempty" jsonschema:"suggested items to accept or decline"`
}

// ToolPendingItem is one suggested Werbungskosten item.
type ToolPendingItem struct {
	ID          string `json:"id"`
	Rule        string `json:"rule" jsonschema:"the rule that suggested it, e.g. de:R036 (insurance work share), de:R062 (Kontoführungspauschale)"`
	Description string `json:"description_text"`
	Kz          string `json:"kz,omitempty" jsonschema:"Anlage N Kennzahl"`
	Amount      string `json:"deductible_eur"`
	DecideWith  string `json:"decide_with" jsonschema:"plan_tax_items, or plan_tax_purchases for a purchase register line"`
}

// maxPendingItems bounds the list per person.
const maxPendingItems = 50

// toolWK builds the Werbungskosten view of every person with wages (sheet values for the Anlage N
// lines, so the summary and the sheet never disagree).
func toolWK(c *RuleContext, sh Sheet) []ToolWK {
	sheetValue := func(u uuid.UUID, key string) string {
		for _, l := range sh.Lines {
			if l.Form == FormN && l.Field == key && l.Person != nil && *l.Person == u {
				return l.Value
			}
		}
		return money(decimal.Zero)
	}
	views := c.Pauschbetrag()
	out := []ToolWK{}
	for i, pi := range c.Input.Persons {
		if !pi.Gross.IsPositive() {
			continue
		}
		r := c.Result.Persons[i]
		w := ToolWK{Person: c.Persons[i].DisplayName, Pauschbetrag: money(c.Params.ArbeitnehmerPauschbetrag.Value),
			Actual: money(r.WKActual), Counted: money(r.WK), LumpSum: r.LumpSum, Entfernung: money(r.Entfernung),
			Homeoffice: money(r.Homeoffice), Gewerkschaft: sheetValue(pi.UserID, "gewerkschaft"),
			Arbeitsmittel: sheetValue(pi.UserID, "arbeitsmittel"), Fortbildung: sheetValue(pi.UserID, "fortbildung"),
			WeitereWK: sheetValue(pi.UserID, "weitere_wk")}
		if r.Arbeitszimmer.IsPositive() {
			w.Arbeitszimmer = money(r.Arbeitszimmer)
		}
		if i < len(views) {
			w.Pending, w.BeatsLump = money(views[i].Suggested.Add(views[i].UnionOnTop)), views[i].Beats
		}
		for _, it := range c.Items {
			if it.Status != ItemSuggested || !it.Category.IsWK() || it.PersonUserID == nil || *it.PersonUserID != pi.UserID {
				continue
			}
			if len(w.PendingItems) == maxPendingItems {
				break
			}
			with := ToolPlanItems
			if it.PurchaseLineID != nil {
				with = ToolPlanPurchases
			}
			w.PendingItems = append(w.PendingItems, ToolPendingItem{ID: it.ID.String(), Rule: itemRule(it),
				Description: truncate(it.Description, 120), Kz: firstNonEmpty(it.Kz, categoryKz[it.Category]),
				Amount: money(it.Deductible()), DecideWith: with})
		}
		out = append(out, w)
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func listFindingsForAgent(ctx context.Context, uc ToolUseCases, s scope.Scope, in FindingsInput) (FindingsOutput, error) {
	fs, loc, err := uc.Findings(ctx, s, in.Year, in.IncludeDismissed)
	if err != nil {
		return FindingsOutput{}, err
	}
	out := FindingsOutput{Findings: make([]ToolFinding, len(fs))}
	y, fr, err := uc.FindingsFreshness(ctx, s, in.Year)
	if err != nil {
		return FindingsOutput{}, err
	}
	at := fr.EvaluatedAt
	if at == nil {
		at = y.EvaluatedAt
	}
	if at != nil {
		out.EvaluatedAt = at.UTC().Format(time.RFC3339)
	}
	if fr.ChangedAt != nil {
		out.InputsChangedAt = fr.ChangedAt.UTC().Format(time.RFC3339)
	}
	if out.Stale = fr.Stale(); out.Stale {
		out.Note = "The year's data changed after these findings were computed (inputs_changed_at > evaluated_at); " +
			"the re-evaluation is queued and usually done within a minute: list again before relying on the figures."
	}
	for i, f := range fs {
		title, detail := RenderFinding(f, loc)
		if in.IDsOnly {
			title, detail = "", ""
		}
		tf := ToolFinding{ID: f.ID.String(), Ref: refs.Key{Kind: SubjectFinding, ID: f.ID}.String(), Status: string(f.Status),
			RuleID: PublicRuleID(f.RuleID), Severity: string(f.Severity),
			Form: string(f.Form), Title: title, Detail: detail, Sources: []string{}}
		if f.Effect != nil {
			tf.Effect = money(*f.Effect)
		}
		if f.Deadline != nil {
			tf.Deadline = date(*f.Deadline)
		}
		for _, c := range f.Citations {
			if c.Ref != "" {
				tf.Sources = append(tf.Sources, c.Ref)
			} else {
				tf.Sources = append(tf.Sources, c.Label)
			}
		}
		out.Findings[i] = tf
	}
	if in.GroupByRule {
		out.Groups = groupFindings(fs)
	}
	return out, nil
}

// groupFindings counts the open findings per rule, largest first, each with a plan_tax_findings
// hint.
func groupFindings(fs []Finding) []FindingGroup {
	by := map[string]*FindingGroup{}
	var order []string
	for _, f := range fs {
		if f.Status == FindingDismissed {
			continue
		}
		g := by[f.RuleID]
		if g == nil {
			g = &FindingGroup{RuleID: PublicRuleID(f.RuleID), IDs: []string{}}
			by[f.RuleID] = g
			order = append(order, f.RuleID)
		}
		g.Count++
		g.IDs = append(g.IDs, f.ID.String())
	}
	out := make([]FindingGroup, 0, len(order))
	for _, r := range order {
		g := *by[r]
		ids := g.IDs
		if len(ids) > maxFindingIDs {
			ids = ids[:maxFindingIDs]
		}
		g.Fix = &FixHint{Tool: ToolPlanFindings, Args: map[string]any{"ids": ids, "status": string(FindingDismissed)}}
		out = append(out, g)
	}
	slices.SortStableFunc(out, func(a, b FindingGroup) int { return b.Count - a.Count })
	return out
}

func estimate(ctx context.Context, uc ToolUseCases, s scope.Scope, in ScenarioInput) (ScenarioOutput, error) {
	p, ok := ParamsFor(in.Year)
	if !ok {
		return ScenarioOutput{}, fmt.Errorf("%w: %d", ErrUnsupported, in.Year)
	}
	snap := Snapshot{Params: p, Year: Year{Year: in.Year}}
	if in.BaseOnCurrent {
		var err error
		if snap, err = uc.Snapshot(ctx, s, in.Year); err != nil {
			return ScenarioOutput{}, err
		}
	}
	base, err := scenarioInput(snap, in)
	if err != nil {
		return ScenarioOutput{}, err
	}
	r := Compute(p, base)
	out := ScenarioOutput{Year: in.Year, Best: string(r.Best().Kind), Note: disclaimer,
		RuerupRoom: toolRuerupRoom(&RuleContext{Snapshot: snap, Input: base, Result: r}, displayNames(snap.Persons))}
	if r.Joint != nil {
		out.Variants = append(out.Variants, toolVariant(*r.Joint))
	}
	out.Variants = append(out.Variants, toolVariant(r.Separate))
	out.Fuenftel = toolFuenftel(p, base, r, in.Persons)
	return out, nil
}

// scenarioInput is the calculation input of an estimate_tax scenario (also deSystem.Estimate's):
// the snapshot's data with base_on_current, otherwise only the persons given, with the changes
// applied.
func scenarioInput(snap Snapshot, in ScenarioInput) (Input, error) {
	var base Input
	if in.BaseOnCurrent {
		base = snap.Input()
	}
	for _, sp := range in.Persons {
		i := 0
		if sp.Role == string(RoleSpouse) {
			i = 1
		}
		for len(base.Persons) <= i {
			base.Persons = append(base.Persons, PersonInput{UserID: uuid.New()})
		}
		pi := &base.Persons[i]
		if sp.GrossWage != nil {
			pi.Gross = decimal.NewFromFloat(*sp.GrossWage).Round(2)
		}
		if sp.CapitalIncome != nil {
			pi.CapitalIncome = decimal.NewFromFloat(*sp.CapitalIncome).Round(2)
		}
		pi.WorkExpenses = pi.WorkExpenses.Add(decimal.NewFromFloat(sp.ExtraWerbungskosten).Round(2))
		pi.Ruerup = pi.Ruerup.Add(decimal.NewFromFloat(sp.Ruerup).Round(2))
		if sp.Church != nil {
			pi.Church = *sp.Church
		}
		if sp.State != "" {
			pi.State = sp.State
		}
	}
	if len(base.Persons) == 0 {
		return Input{}, fmt.Errorf("%w: give at least one person or base_on_current", ErrInvalid)
	}
	base.Donations = base.Donations.Add(decimal.NewFromFloat(in.Donations).Round(2))
	base.Handwerker = base.Handwerker.Add(decimal.NewFromFloat(in.Handwerker).Round(2))
	base.Haushaltsnah = base.Haushaltsnah.Add(decimal.NewFromFloat(in.Haushaltsnah).Round(2))
	return base, nil
}

// toolFuenftel runs the Fünftelregelung for every person given multi_year_pay, in each variant.
// Since 2025 the payroll no longer applies it: the return claims it (Wachstumschancengesetz).
func toolFuenftel(p Params, in Input, r Result, persons []ScenarioPerson) []ToolFuenftel {
	var out []ToolFuenftel
	variants := []Variant{r.Separate}
	if r.Joint != nil {
		variants = []Variant{*r.Joint, r.Separate}
	}
	for _, sp := range persons {
		if sp.MultiYearPay <= 0 {
			continue
		}
		i := 0
		if sp.Role == string(RoleSpouse) {
			i = 1
		}
		if i >= len(in.Persons) {
			continue
		}
		extra := decimal.NewFromFloat(sp.MultiYearPay).Round(2)
		for _, v := range variants {
			fc := fuenftelFor(p, in, v, i, extra)
			tf := ToolFuenftel{Assessment: string(v.Kind), Role: cmp.Or(sp.Role, string(RoleOwner)), Amount: money(fc.Extra),
				ZvE: money(fc.ZvE), Remaining: money(fc.Rest), NormalTax: money(fc.Normal), ReducedTax: money(fc.Reduced),
				Saving: money(fc.Saving), Linear: fc.Linear}
			switch {
			case fc.Rest.IsNegative():
				tf.Explain = fmt.Sprintf("The zvE without the pay is negative: 5 × ESt(%s) = %s instead of %s (§34 Abs. 1 Satz 3 EStG).",
					money(fc.Fifth), money(fc.Reduced), money(fc.Normal))
			case fc.Linear:
				tf.Explain = fmt.Sprintf("≈0, because the zvE without the pay (%s) already lies in the linear zone from %s and "+
					"the whole zvE (%s) stays there: spreading over five years meets the same rate.", money(fc.Rest),
					money(fc.LinearFrom), money(fc.ZvE))
			default:
				tf.Explain = fmt.Sprintf("ESt(%s) + 5 × (ESt(%s) − ESt(%s)) = %s instead of %s. Since 2025 only the tax return "+
					"applies §34 (not the payroll); it needs pay for more than 12 months' work across two calendar years or an "+
					"Entschädigung, bunched in one year.", money(fc.Rest), money(fc.Fifth), money(fc.Rest), money(fc.Reduced),
					money(fc.Normal))
			}
			out = append(out, tf)
		}
	}
	return out
}

// Resolvers turn tax ids into citations for the viewer. Hidden ids are left out by RLS.

// ItemResolver resolves tax_item ids.
type ItemResolver struct{}

var _ refs.Resolver = ItemResolver{}

// SubjectKind implements refs.Resolver.
func (ItemResolver) SubjectKind() string { return SubjectItem }

// Resolve implements refs.Resolver.
func (ItemResolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	return resolveItemRefs(ctx, tx, ids)
}

// FindingResolver resolves tax_finding ids.
type FindingResolver struct{}

var _ refs.Resolver = FindingResolver{}

// SubjectKind implements refs.Resolver.
func (FindingResolver) SubjectKind() string { return SubjectFinding }

// Resolve implements refs.Resolver.
func (FindingResolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	fs, err := findingsByID(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	loc, err := callerLocale(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make([]refs.Ref, 0, len(fs))
	for _, f := range fs {
		y, err := getYearByID(ctx, tx, f.YearID)
		if err != nil {
			return nil, err
		}
		title, _ := RenderFinding(f, loc)
		out = append(out, refs.Ref{Kind: SubjectFinding, ID: f.ID, Visibility: f.Visibility,
			Title: PublicRuleID(f.RuleID) + " · " + title, URL: FindingURL(y.Year, f.ID)})
	}
	return out, nil
}
