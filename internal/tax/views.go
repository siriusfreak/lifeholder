package tax

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// views are the tax operations as the RPCs run them (ARCH-V2 §7.2): each takes the REST request
// object (path values, query and body as api/tax.yaml types, the views' internal schema since the
// REST twin is retired) and returns the view or an error, which the RPCs (rpc*.go) convert to
// their messages. The request parsing and the view logic live here once.
type views struct{ uc UseCases }

// deadlineLaw is implemented by the Service (region.go): the deadline rules of the caller's
// household. A use-case set without it lists the dates of the installation default.
type deadlineLaw interface {
	DeadlineRules(ctx context.Context, sc scope.Scope) region.DeadlineRules
}

// problemErr is a problem an operation answers with that no sentinel error maps to (a use case set
// without the operation, a code only one operation has); errProblem passes it through.
type problemErr problem

func (e problemErr) Error() string { return "tax: " + e.body.Title }

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	ListYears(ctx context.Context, sc scope.Scope) ([]Year, error)
	UpdateYear(ctx context.Context, sc scope.Scope, year int, p YearPatch) (Year, error)
	UpdatePerson(ctx context.Context, sc scope.Scope, year int, user uuid.UUID, p PersonPatch) (Person, error)
	Overview(ctx context.Context, sc scope.Scope, year int) (Overview, error)
	Evaluate(ctx context.Context, sc scope.Scope, year int, origin string) (EvalResult, error)
	Findings(ctx context.Context, sc scope.Scope, year int, all bool) ([]Finding, Locale, error)
	SetFindingStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, st FindingStatus) (Finding, Locale, error)
	Items(ctx context.Context, sc scope.Scope, year int) ([]Item, error)
	CreateItem(ctx context.Context, sc scope.Scope, year int, in NewItem) (Item, error)
	UpdateItem(ctx context.Context, sc scope.Scope, id uuid.UUID, p ItemPatch) (Item, error)
	Sheet(ctx context.Context, sc scope.Scope, year int) (Sheet, []Person, error)
	PurchaseBackfillEstimate(ctx context.Context, sc scope.Scope, year int) (BackfillEstimate, error)
	StartPurchaseBackfill(ctx context.Context, sc scope.Scope, year int, confirm bool) error
	PurchasesOverview(ctx context.Context, sc scope.Scope, year int, f PurchaseFilter) (PurchaseOverview, error)
	UpdatePurchaseLine(ctx context.Context, sc scope.Scope, id uuid.UUID, p LinePatch) (PurchaseLineView, error)
	ReclassifyLine(ctx context.Context, sc scope.Scope, id uuid.UUID) (PurchaseLineView, error)
	BulkPurchases(ctx context.Context, sc scope.Scope, year int, b BulkInput) (BulkResult, error)
	PurchasePrefs(ctx context.Context, sc scope.Scope) ([]PurchasePref, error)
	DeletePurchasePref(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	InsurancesOverview(ctx context.Context, sc scope.Scope, year int) (InsuranceOverview, error)
	CreateInsurance(ctx context.Context, sc scope.Scope, n NewInsurance) (InsuranceRow, error)
	UpdateInsurance(ctx context.Context, sc scope.Scope, id uuid.UUID, year int, p InsurancePatch) (InsuranceRow, error)
	SetInsuranceYear(ctx context.Context, sc scope.Scope, id uuid.UUID, year int, in InsuranceYearInput) (InsuranceRow, error)
	DeleteInsurance(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

type problem struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems with stable codes the UI translates (error.<code>);
// ok is false for unexpected errors (500, logged).
func errProblem(err error) (problem, bool) {
	p := func(status int, code, detail string) (problem, bool) {
		return problem{status, apicommon.NewProblem(status, code, detail)}, true
	}
	if pe, ok := errors.AsType[problemErr](err); ok {
		return problem(pe), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrUnsupported):
		return p(http.StatusNotFound, "tax_year_unsupported", "no parameters for this year")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change who sees this item")
	case errors.Is(err, ErrNotAMember):
		return p(http.StatusUnprocessableEntity, "not_a_member", "not a household member")
	case errors.Is(err, ErrAlreadyInReturn):
		detail := ""
		var dup *DuplicateError
		if errors.As(err, &dup) && dup.ItemID != uuid.Nil {
			detail = dup.ItemID.String()
		}
		return p(http.StatusConflict, "already_in_return", detail)
	case errors.Is(err, ErrDetectedInsurance):
		return p(http.StatusConflict, "detected_insurance", "dismiss a detected insurance instead")
	case errors.Is(err, ErrLineNotDeductible):
		return p(http.StatusUnprocessableEntity, "line_not_deductible", err.Error())
	case errors.Is(err, ErrLineNeedsEUR):
		return p(http.StatusUnprocessableEntity, "line_needs_eur", err.Error())
	case errors.Is(err, ErrLineUnpaid):
		return p(http.StatusUnprocessableEntity, "line_unpaid", err.Error())
	case errors.Is(err, ErrLineRefunded):
		return p(http.StatusUnprocessableEntity, "line_refunded", err.Error())
	case errors.Is(err, ErrLineConfirmWorkUse):
		return p(http.StatusUnprocessableEntity, "line_confirm_work_use", err.Error())
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problem{}, false
}

func parseDecimal(s *string, field string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, field)
	}
	return &d, nil
}

// ListTaxYears serves the RPC TaxService.ListTaxYears (lifeholder.tax.v1).
func (o views) ListTaxYears(ctx context.Context, _ api.ListTaxYearsRequestObject) ([]api.TaxYear, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, err
	}
	years, err := o.uc.ListYears(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := make([]api.TaxYear, len(years))
	for i, y := range years {
		out[i] = yearToAPI(y)
	}
	return out, nil
}

// UpdateTaxYear serves the RPC TaxService.UpdateTaxYear (lifeholder.tax.v1).
func (o views) UpdateTaxYear(ctx context.Context, req api.UpdateTaxYearRequestObject) (api.TaxYear, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxYear{}, err
	}
	var p YearPatch
	if b := req.Body; b != nil {
		if b.Status != nil {
			p.Status = ptr(YearStatus(*b.Status))
		}
		if b.Assessment != nil {
			p.Assessment = ptr(AssessmentChoice(*b.Assessment))
		}
		p.WithAdvisor = b.WithAdvisor
	}
	y, err := o.uc.UpdateYear(ctx, sc, int(req.Year), p)
	if err != nil {
		return api.TaxYear{}, err
	}
	return yearToAPI(y), nil
}

// UpdateTaxPerson serves the RPC TaxService.UpdateTaxPerson (lifeholder.tax.v1).
func (o views) UpdateTaxPerson(ctx context.Context, req api.UpdateTaxPersonRequestObject) (api.TaxPerson, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxPerson{}, err
	}
	var p PersonPatch
	if b := req.Body; b != nil {
		if b.TaxClass != nil {
			p.TaxClass = ptr(string(*b.TaxClass))
		}
		if b.Church != nil {
			p.Church = ptr(Church(*b.Church))
		}
		if b.State != nil {
			p.State = ptr(string(*b.State))
		}
		if b.CommuteKm != nil {
			p.CommuteKm = ptr(decimal.NewFromInt32(*b.CommuteKm))
		}
		if b.CommuteMode != nil {
			p.CommuteMode = ptr(CommuteMode(*b.CommuteMode))
		}
		p.Employed = b.Employed
	}
	person, err := o.uc.UpdatePerson(ctx, sc, int(req.Year), req.UserId, p)
	if err != nil {
		return api.TaxPerson{}, err
	}
	return personToAPI(person, sc), nil
}

// GetTaxOverview serves the RPC TaxService.GetTaxOverview (lifeholder.tax.v1).
func (o views) GetTaxOverview(ctx context.Context, req api.GetTaxOverviewRequestObject) (api.TaxOverview, error) {
	out, _, err := o.overview(ctx, req.Year)
	return out, err
}

// overview is GetTaxOverview with the overview it shows: the RPC carries the variants' keys and
// lines beyond the REST view (rpc_catalogue.go).
func (o views) overview(ctx context.Context, year int32) (api.TaxOverview, Overview, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxOverview{}, Overview{}, err
	}
	ov, err := o.uc.Overview(ctx, sc, int(year))
	if err != nil {
		return api.TaxOverview{}, Overview{}, err
	}
	return overviewToAPI(ov, sc), ov, nil
}

// EvaluateTaxYear serves the RPC TaxService.EvaluateTaxYear (lifeholder.tax.v1).
func (o views) EvaluateTaxYear(ctx context.Context, req api.EvaluateTaxYearRequestObject) (api.Evaluation, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.Evaluation{}, err
	}
	r, err := o.uc.Evaluate(ctx, sc, int(req.Year), "user")
	if err != nil {
		return api.Evaluation{}, err
	}
	return api.Evaluation{Created: int32(r.Created), Updated: int32(r.Updated),
		Resolved: int32(r.Resolved), Suggested: int32(r.Suggested)}, nil
}

// ListTaxFindings serves the RPC TaxService.ListTaxFindings (lifeholder.tax.v1).
func (o views) ListTaxFindings(ctx context.Context, req api.ListTaxFindingsRequestObject) ([]api.TaxFinding, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, err
	}
	fs, loc, err := o.uc.Findings(ctx, sc, int(req.Year), req.Params.All != nil && *req.Params.All)
	if err != nil {
		return nil, err
	}
	out := make([]api.TaxFinding, len(fs))
	for i, f := range fs {
		out[i] = findingToAPI(f, sc, loc)
	}
	return out, nil
}

// UpdateTaxFinding serves the RPC TaxService.UpdateTaxFinding (lifeholder.tax.v1).
func (o views) UpdateTaxFinding(ctx context.Context, req api.UpdateTaxFindingRequestObject) (api.TaxFinding, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxFinding{}, err
	}
	if req.Body == nil || !req.Body.Status.Valid() {
		return api.TaxFinding{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	f, loc, err := o.uc.SetFindingStatus(ctx, sc, req.Id, FindingStatus(req.Body.Status))
	if err != nil {
		return api.TaxFinding{}, err
	}
	return findingToAPI(f, sc, loc), nil
}

// ListTaxItems serves the RPC TaxService.ListTaxItems (lifeholder.tax.v1).
func (o views) ListTaxItems(ctx context.Context, req api.ListTaxItemsRequestObject) ([]api.TaxItem, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, err
	}
	items, err := o.uc.Items(ctx, sc, int(req.Year))
	if err != nil {
		return nil, err
	}
	out := make([]api.TaxItem, len(items))
	for i, it := range items {
		out[i] = itemToAPI(it, sc)
	}
	return out, nil
}

// CreateTaxItem serves the RPC TaxService.CreateTaxItem (lifeholder.tax.v1).
func (o views) CreateTaxItem(ctx context.Context, req api.CreateTaxItemRequestObject) (api.TaxItem, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxItem{}, err
	}
	b := req.Body
	if b == nil {
		return api.TaxItem{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	amount, err := parseDecimal(&b.Amount, "amount")
	if err != nil {
		return api.TaxItem{}, err
	}
	share, err := parseDecimal(b.DeductibleShare, "deductible_share")
	if err != nil {
		return api.TaxItem{}, err
	}
	labour, err := parseDecimal(b.LabourAmount, "labour_amount")
	if err != nil {
		return api.TaxItem{}, err
	}
	in := NewItem{PersonUserID: b.PersonUserId, Category: Category(b.Category), Description: b.Description, Amount: *amount,
		DeductibleShare: share, LabourAmount: labour}
	if b.PaidOn != nil {
		in.PaidOn = ptr(b.PaidOn.Time)
	}
	if b.Visibility != nil {
		in.Visibility = scope.Visibility(*b.Visibility)
	}
	it, err := o.uc.CreateItem(ctx, sc, int(req.Year), in)
	if err != nil {
		return api.TaxItem{}, err
	}
	return itemToAPI(it, sc), nil
}

// UpdateTaxItem serves the RPC TaxService.UpdateTaxItem (lifeholder.tax.v1).
func (o views) UpdateTaxItem(ctx context.Context, req api.UpdateTaxItemRequestObject) (api.TaxItem, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxItem{}, err
	}
	var p ItemPatch
	if b := req.Body; b != nil {
		if b.Status != nil {
			p.Status = ptr(ItemStatus(*b.Status))
		}
		p.Description = b.Description
		if p.Amount, err = parseDecimal(b.Amount, "amount"); err != nil {
			return api.TaxItem{}, err
		}
		if p.DeductibleShare, err = parseDecimal(b.DeductibleShare, "deductible_share"); err != nil {
			return api.TaxItem{}, err
		}
		if p.LabourAmount, err = parseDecimal(b.LabourAmount, "labour_amount"); err != nil {
			return api.TaxItem{}, err
		}
		if b.Visibility != nil {
			p.Visibility = ptr(scope.Visibility(*b.Visibility))
		}
	}
	it, err := o.uc.UpdateItem(ctx, sc, req.Id, p)
	if err != nil {
		return api.TaxItem{}, err
	}
	return itemToAPI(it, sc), nil
}

// GetTaxSheet serves the RPC TaxService.GetTaxSheet (lifeholder.tax.v1).
func (o views) GetTaxSheet(ctx context.Context, req api.GetTaxSheetRequestObject) (api.TaxSheet, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxSheet{}, err
	}
	sh, _, err := o.uc.Sheet(ctx, sc, int(req.Year))
	if err != nil {
		return api.TaxSheet{}, err
	}
	return sheetToAPI(sh), nil
}

// ListTaxParams serves the RPC TaxService.ListTaxParams (lifeholder.tax.v1).
func (o views) ListTaxParams(ctx context.Context, req api.ListTaxParamsRequestObject) (api.TaxParams, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxParams{}, err
	}
	p, ok := ParamsFor(int(req.Year))
	if !ok {
		return api.TaxParams{}, ErrUnsupported
	}
	var rules region.DeadlineRules // nil: the installation default
	if dl, ok := o.uc.(deadlineLaw); ok {
		rules = dl.DeadlineRules(ctx, sc)
	}
	out := api.TaxParams{Year: req.Year, Version: ParamsVersion, Deadlines: deadlinesToAPI(DeadlinesWith(p.Year, rules))}
	for _, np := range yearParams(p) {
		out.Params = append(out.Params, api.TaxParam{Key: np.Key, Value: np.Value.String(), Unit: np.Unit, Source: sourceToAPI(np.Source)})
	}
	return out, nil
}

// yearParams are the parameters ListTaxParams shows for p's year, in its order: the core's, then
// those of the extra, Unterhalt, medical and Werbungskosten classification tracks the year has.
// The catalogue labels each (catalogue.go).
func yearParams(p Params) []NamedParam {
	out := p.List()
	if x, ok := ExtraParamsFor(p.Year); ok {
		out = append(out, x.List()...)
	}
	if u, ok := UnterhaltParamsFor(p.Year); ok {
		out = append(out, u.List()...)
	}
	if m, ok := MedicalParamsFor(p.Year); ok {
		out = append(out, m.List()...)
	}
	if w, ok := WKClassParamsFor(p.Year); ok {
		out = append(out, w.List()...)
	}
	return out
}

// --- mapping ---

func yearToAPI(y Year) api.TaxYear {
	return api.TaxYear{Year: int32(y.Year), Status: api.YearStatus(y.Status), Assessment: api.AssessmentChoice(y.Assessment),
		WithAdvisor: y.WithAdvisor, Stored: y.ID != uuid.Nil, EvaluatedAt: y.EvaluatedAt}
}

func personToAPI(p Person, sc scope.Scope) api.TaxPerson {
	out := api.TaxPerson{UserId: p.UserID, Role: api.TaxPersonRole(p.Role), DisplayName: p.DisplayName,
		IsMe: p.UserID == sc.UserID, Church: api.Church(p.Church), Employed: p.Employed,
		CommuteMode: api.CommuteMode(p.CommuteMode)}
	if out.CommuteMode == "" {
		out.CommuteMode = api.CommuteMode(CommuteAuto)
	}
	if p.TaxClass != "" {
		out.TaxClass = ptr(api.TaxClass(p.TaxClass))
	}
	if p.State != "" {
		out.State = ptr(api.State(p.State))
	}
	if p.CommuteKm.IsPositive() {
		out.CommuteKm = ptr(int32(p.CommuteKm.IntPart()))
	}
	return out
}

func sourceToAPI(s Source) api.Source {
	return api.Source{Label: s.Label, Url: s.URL, Verified: s.Verified}
}

func deadlinesToAPI(ds []Deadline) []api.Deadline {
	out := make([]api.Deadline, len(ds))
	for i, d := range ds {
		out[i] = api.Deadline{Kind: api.DeadlineKind(d.Kind), Due: openapi_types.Date{Time: d.Due}, Source: sourceToAPI(d.Source)}
	}
	return out
}

func variantToAPI(v Variant) api.Variant {
	out := api.Variant{Kind: api.Assessment(v.Kind), Zve: money(v.ZvE), Est: money(v.ESt), Credit35a: money(v.Credit35a),
		Soli: money(v.Soli), Kist: money(v.KiSt), CapitalTax: money(v.CapitalTax), Total: money(v.Total),
		Withheld: money(v.Withheld), Refund: money(v.Refund), MarginalRate: v.MarginalRate.StringFixed(4),
		PerPerson: make([]api.PersonTax, len(v.PerPerson))}
	for i, p := range v.PerPerson {
		out.PerPerson[i] = api.PersonTax{UserId: p.UserID, Zve: money(p.ZvE), Est: money(p.ESt), Soli: money(p.Soli),
			Kist: money(p.KiSt), MarginalRate: p.MarginalRate.StringFixed(4)}
	}
	return out
}

func overviewToAPI(ov Overview, sc scope.Scope) api.TaxOverview {
	out := api.TaxOverview{Year: yearToAPI(ov.Year), ParamsVersion: ParamsVersion, RulesVersion: RulesVersion,
		Today: openapi_types.Date{Time: ov.Today}, Shared: ov.Shared(), Separate: variantToAPI(ov.Result.Separate),
		Chosen: api.Assessment(ov.Chosen.Kind), Recommended: api.Assessment(ov.Result.Best().Kind),
		Deadlines: deadlinesToAPI(ov.Deadlines), Persons: make([]api.TaxPerson, len(ov.Persons)),
		Incomes: make([]api.PersonIncome, len(ov.Result.Persons)), Sources: make([]api.SourceStatus, len(ov.Facts.Status)),
		Forms: formsToAPI(ov.Sheet.Forms)}
	if ov.Result.Joint != nil {
		out.Joint = ptr(variantToAPI(*ov.Result.Joint))
	}
	for i, p := range ov.Persons {
		out.Persons[i] = personToAPI(p, sc)
	}
	in := ov.Input()
	gaps := PauschbetragGaps(ov.Params, in, ov.Result)
	for i, r := range ov.Result.Persons {
		g := gaps[i]
		out.Incomes[i] = api.PersonIncome{UserId: r.UserID, Gross: money(in.Persons[i].Gross), Entfernung: money(r.Entfernung),
			Homeoffice: money(r.Homeoffice), HomeofficeDays: int32(r.HomeofficeDays), Werbungskosten: money(r.WK),
			LumpSum: r.LumpSum, EinkuenfteN: money(r.EinkuenfteN), Vorsorge: money(r.Altersvorsorge.Add(r.SonstigeVors)),
			WkActual: money(g.Actual), LumpSumAmount: money(g.Lump), LumpSumLeft: money(g.Left),
			EmployerCommute: money(g.Employer), UnionOnTop: money(g.UnionTop)}
	}
	for i, st := range ov.Facts.Status {
		out.Sources[i] = api.SourceStatus{Name: api.SourceStatusName(st.Name), State: api.SourceStatusState(st.State), Count: int32(st.Count)}
	}
	for _, it := range ov.Items {
		out.Items.Total++
		switch it.Status {
		case ItemConfirmed:
			out.Items.Confirmed++
			if len(it.Evidence) == 0 {
				out.Items.WithoutEvidence++
			}
		case ItemSuggested:
			out.Items.Suggested++
		case ItemRejected:
			out.Items.Rejected++
		}
	}
	var effect decimal.Decimal
	soon := ov.Today.Add(DeadlineWindow)
	for _, f := range ov.Findings {
		out.Findings.Open++
		// Info findings explain values already in the estimate (commute, home office, the
		// refund itself); only hints, warnings and actions are potential on top of it.
		if f.Effect != nil && f.Severity != SevInfo {
			effect = effect.Add(*f.Effect)
		}
		if f.Severity == SevAction || (f.Deadline != nil && f.Deadline.Before(soon) && !f.Deadline.Before(dayOf(ov.Today))) {
			out.Findings.Urgent++
		}
	}
	out.Findings.EffectTotal = money(effect)
	return out
}

func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func formsToAPI(fs []SheetForm) []api.FormProgress {
	out := make([]api.FormProgress, len(fs))
	for i, f := range fs {
		out[i] = api.FormProgress{Form: api.Form(f.Form), PersonUserId: f.Person, Filled: int32(f.Filled),
			Total: int32(f.Total), Pending: int32(f.Pending)}
	}
	return out
}

func citationsToAPI(cs []Citation) []api.Citation {
	out := make([]api.Citation, len(cs))
	for i, c := range cs {
		out[i] = api.Citation{Kind: api.CitationKind(c.Kind), Label: c.Label, Verified: c.Verified}
		if c.URL != "" {
			out[i].Url = ptr(c.URL)
		}
		if c.Ref != "" {
			out[i].Ref = ptr(c.Ref)
		}
	}
	return out
}

func findingToAPI(f Finding, sc scope.Scope, loc Locale) api.TaxFinding {
	title, detail := RenderFinding(f, loc)
	out := api.TaxFinding{Id: f.ID, RuleId: PublicRuleID(f.RuleID), RuleVersion: f.RuleVersion, Severity: api.Severity(f.Severity),
		Form: api.Form(f.Form), PersonUserId: f.PersonUserID, Title: title, Detail: detail, Status: api.TaxFindingStatus(f.Status),
		Citations: citationsToAPI(f.Citations), Visibility: apicommon.Visibility(f.Visibility), IsMine: f.Mine(sc.UserID),
		FirstSeenAt: f.FirstSeenAt}
	if f.Effect != nil {
		out.Effect = ptr(money(*f.Effect))
	}
	if f.Deadline != nil {
		out.Deadline = &openapi_types.Date{Time: *f.Deadline}
	}
	return out
}

func itemToAPI(it Item, sc scope.Scope) api.TaxItem {
	out := api.TaxItem{Id: it.ID, PersonUserId: it.PersonUserID, Category: api.Category(it.Category), Form: api.Form(it.Category.Form()),
		Description: it.Description, Amount: money(it.Amount), DeductibleShare: it.DeductibleShare.StringFixed(4),
		Deductible: money(it.Deductible()), Status: api.ItemStatus(it.Status), Origin: PublicOrigin(it.Origin),
		Visibility: apicommon.Visibility(it.Visibility), IsMine: it.OwnerID == sc.UserID, CreatedAt: it.CreatedAt,
		Evidence: make([]api.Evidence, len(it.Evidence))}
	if it.LabourAmount != nil {
		out.LabourAmount = ptr(money(*it.LabourAmount))
	}
	if it.PaidOn != nil {
		out.PaidOn = &openapi_types.Date{Time: *it.PaidOn}
	}
	for i, e := range it.Evidence {
		out.Evidence[i] = evidenceToAPI(e)
	}
	if it.Kz != "" {
		out.Kz = ptr(it.Kz)
	}
	out.PurchaseLineId, out.AssetId, out.InsuranceId, out.Adjustment = it.PurchaseLineID, it.AssetID, it.InsuranceID, it.Adjustment
	return out
}

// refTitle is a resolved record title split into its parts: the resolvers write a booking as
// "2025-03-01 · <counterparty> · 74.95 EUR" and a receipt as "<merchant> · 699.00 EUR"; the date
// and the amount go to the UI apart, which formats them for the locale (and masks the amount in
// privacy mode). Only an amount as the resolvers print it counts: two decimals (StringFixed(2),
// numeric(…,2)::text) and a currency code, so a name ending in "· 2024 ABC" stays a name.
type refTitle struct {
	Name     string
	Date     *time.Time
	Amount   string
	Currency string
}

var (
	refTitleAmountRe = regexp.MustCompile(`^(?:(.*?)\s*·\s*)?(-?\d+\.\d{2}) ([A-Z]{3})$`)
	refTitleDateRe   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:\s*·\s*(.*))?$`)
)

func splitRefTitle(s string) refTitle {
	out := refTitle{Name: strings.TrimSpace(s)}
	if m := refTitleAmountRe.FindStringSubmatch(out.Name); m != nil {
		if _, err := decimal.NewFromString(m[2]); err == nil {
			out.Name, out.Amount, out.Currency = strings.TrimSpace(m[1]), m[2], m[3]
		}
	}
	if m := refTitleDateRe.FindStringSubmatch(out.Name); m != nil {
		if d, err := time.Parse(time.DateOnly, m[1]); err == nil {
			out.Name, out.Date = strings.TrimSpace(m[2]), &d
		}
	}
	return out
}

// evidenceToAPI never sends the id, title or link of a record the caller may not see (§9.11).
func evidenceToAPI(e EvidenceLink) api.Evidence {
	out := api.Evidence{SubjectKind: e.Kind, Role: e.Role, Hidden: e.Hidden}
	if e.OwnerName != "" {
		out.OwnerName = ptr(e.OwnerName)
	}
	if e.Hidden {
		return out
	}
	if e.ID != uuid.Nil {
		out.Id = ptr(e.ID)
	}
	out.SubjectId = ptr(e.ToID)
	t := splitRefTitle(e.Title)
	if t.Name != "" {
		out.Title = ptr(t.Name)
	}
	if t.Date != nil {
		out.Date = &openapi_types.Date{Time: *t.Date}
	}
	if t.Amount != "" {
		out.Amount, out.Currency = ptr(t.Amount), ptr(t.Currency)
	}
	if e.URL != "" {
		out.Url = ptr(e.URL)
	}
	return out
}

func sheetToAPI(sh Sheet) api.TaxSheet {
	out := api.TaxSheet{Year: int32(sh.Year), Assessment: api.Assessment(sh.Assessment), Forms: formsToAPI(sh.Forms),
		Lines: make([]api.SheetLine, len(sh.Lines))}
	for i, l := range sh.Lines {
		out.Lines[i] = api.SheetLine{Form: api.Form(l.Form), PersonUserId: l.Person, Field: l.Field, Kz: l.Kz,
			KzVerified: l.KzVerified, Label: l.Label, Unit: api.SheetLineUnit(l.Unit), Value: l.Value, Required: l.Required,
			Sources: citationsToAPI(l.Sources)}
	}
	return out
}
