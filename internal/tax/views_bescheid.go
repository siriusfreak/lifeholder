package tax

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The views of the Steuerbescheid check and the simulator (§9.37). The use cases are
// reached through an optional interface so the shared UseCases stays as it is; a server built on
// something else answers 501.

type bescheidUseCases interface {
	NoticesOfYear(ctx context.Context, sc scope.Scope, year int) ([]NoticeView, Snapshot, error)
	QueueNoticeRefresh(ctx context.Context, sc scope.Scope) error
	EinspruchText(ctx context.Context, sc scope.Scope, id uuid.UUID) (string, *time.Time, error)
	SimulateYear(ctx context.Context, sc scope.Scope, year int, gross map[uuid.UUID]decimal.Decimal) (Simulation, Snapshot, error)
}

var _ bescheidUseCases = (*Service)(nil)

func (o views) bescheid() (bescheidUseCases, *problem) {
	if uc, ok := o.uc.(bescheidUseCases); ok {
		return uc, nil
	}
	return nil, &problem{http.StatusNotImplemented, apicommon.NewProblem(http.StatusNotImplemented, "not_implemented", "")}
}

func decPtr(d *decimal.Decimal) *api.Decimal {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

// figureOrder is the display order of a notice's figures.
var figureOrder = []string{FigBrutto, FigWerbungskosten, FigEinkuenfteN, FigKapital, FigSummeEinkuenfte, FigGdE,
	FigAltersvorsorge, FigSonstigeVors, FigVorsorge, FigSonderausgaben, FigZvE, FigCredit35a, FigFestgesetzt,
	FigSteuerabzugLohn, FigSteuerabzugKap, FigVorauszahlungen, FigVerbleibend}

var figureLabelAll = map[string]string{
	FigEinkuenfteN: "Einkünfte aus nichtselbständiger Arbeit", FigKapital: "Einkünfte aus Kapitalvermögen",
	FigSummeEinkuenfte: "Summe der Einkünfte", FigGdE: "Gesamtbetrag der Einkünfte", FigAltersvorsorge: "Altersvorsorgebeiträge",
	FigSonstigeVors: "Sonstige Vorsorgeaufwendungen", FigSonderausgaben: "Sonderausgaben",
	FigFestgesetzt: "Festgesetzt (ESt / SolZ / KiSt)", FigSteuerabzugLohn: "Steuerabzug vom Lohn",
	FigSteuerabzugKap: "Steuerabzug vom Kapitalertrag", FigVorauszahlungen: "Geleistete Vorauszahlungen",
	FigVerbleibend: "Verbleibende Beträge",
}

func noticeFigureLabel(k string) string {
	if l, ok := figureLabelAll[k]; ok {
		return l
	}
	return FigureLabel(k)
}

func noticeToAPI(v NoticeView, today time.Time) api.TaxNotice {
	n := v.Notice
	out := api.TaxNotice{Id: n.ID, DocumentId: n.DocumentID, Kind: api.TaxNoticeKind(n.Kind), Title: n.Title,
		IssuedOn: apiDate(n.IssuedOn), Bekanntgabe: apiDate(n.Bekanntgabe), AppealUntil: apiDate(n.AppealUntil),
		Amended: n.Amended, Joint: n.Joint, Refund: decPtr(n.Refund), Provisional: n.Provisional, Provisions: n.Provisions,
		ReviewReserve: n.ReviewReserve, Deviation: n.Deviation, DeviationText: n.DeviationText, Finanzamt: n.Finanzamt,
		Visibility: apicommon.Visibility(n.Visibility), IsMine: v.Mine,
		Figures: []api.TaxNoticeFigure{}, Prepayments: []api.TaxNoticePrepayment{}, Payments: []api.TaxNoticePayment{}}
	if n.TaxYear > 0 {
		out.TaxYear = ptr(int32(n.TaxYear))
	}
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	out.AppealOpen = n.AppealUntil != nil && !day.After(*n.AppealUntil)
	keys := slices.Clone(figureOrder)
	for k := range n.Figures {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		vals, ok := n.Figures[k]
		if !ok {
			continue
		}
		f := api.TaxNoticeFigure{Key: k, Label: noticeFigureLabel(k), Values: make([]api.Decimal, len(vals))}
		for i, x := range vals {
			f.Values[i] = x.StringFixed(2)
		}
		out.Figures = append(out.Figures, f)
	}
	for _, p := range n.Prepayments {
		out.Prepayments = append(out.Prepayments, api.TaxNoticePrepayment{Due: openapi_types.Date{Time: p.Due}, Amount: p.Amount.StringFixed(2)})
	}
	for _, p := range n.Payments {
		out.Payments = append(out.Payments, api.TaxNoticePayment{Kind: api.TaxNoticePaymentKind(p.Kind),
			Due: openapi_types.Date{Time: p.Due}, Expected: p.Expected.StringFixed(2), Status: api.TaxNoticePaymentStatus(p.Status),
			TransactionId: p.TransactionID, Paid: decPtr(p.Paid), PaidOn: apiDate(p.PaidOn), Visibility: apicommon.Visibility(p.Visibility)})
	}
	if c := v.Comparison; c != nil {
		cmp := api.TaxNoticeComparison{Assessment: api.Assessment(c.Assess), HasTax: c.HasTax, OursTax: c.OursTax.StringFixed(2),
			TheirsTax: c.TheirsTax.StringFixed(2), TaxDiff: c.TaxDiff().StringFixed(2), Rows: []api.TaxNoticeRow{}}
		if cmp.Assessment == "" {
			cmp.Assessment = api.Assessment(AssessJoint)
		}
		for _, r := range c.Rows {
			cmp.Rows = append(cmp.Rows, api.TaxNoticeRow{Key: r.Key, Label: FigureLabel(r.Key), PersonUserId: r.Person,
				Ours: r.Ours.StringFixed(2), Theirs: r.Theirs.StringFixed(2), Diff: r.Diff().StringFixed(2),
				Unfavourable: r.Unfavourable, Effect: r.Effect.StringFixed(2)})
		}
		out.Comparison = &cmp
	}
	return out
}

// ListTaxNotices serves the RPC NoticeService.ListTaxNotices (lifeholder.taxbescheid.v1).
func (o views) ListTaxNotices(ctx context.Context, req api.ListTaxNoticesRequestObject) (api.TaxNoticeList, error) {
	uc, pr := o.bescheid()
	if pr != nil {
		return api.TaxNoticeList{}, problemErr(*pr)
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxNoticeList{}, err
	}
	views, snap, err := uc.NoticesOfYear(ctx, sc, int(req.Year))
	if err != nil {
		return api.TaxNoticeList{}, err
	}
	out := api.TaxNoticeList{Year: req.Year, Notices: []api.TaxNotice{}}
	for _, v := range views {
		out.Notices = append(out.Notices, noticeToAPI(v, snap.Today))
	}
	return out, nil
}

// RefreshTaxNotices serves the RPC NoticeService.RefreshTaxNotices (lifeholder.taxbescheid.v1).
func (o views) RefreshTaxNotices(ctx context.Context, _ api.RefreshTaxNoticesRequestObject) (api.TaxNoticeRefresh, error) {
	uc, pr := o.bescheid()
	if pr != nil {
		return api.TaxNoticeRefresh{}, problemErr(*pr)
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxNoticeRefresh{}, err
	}
	if err := uc.QueueNoticeRefresh(ctx, sc); err != nil {
		return api.TaxNoticeRefresh{}, err
	}
	return api.TaxNoticeRefresh{Queued: true}, nil
}

// GetTaxEinspruchDraft serves the RPC NoticeService.GetTaxEinspruchDraft
// (lifeholder.taxbescheid.v1).
func (o views) GetTaxEinspruchDraft(ctx context.Context, req api.GetTaxEinspruchDraftRequestObject) (api.TaxEinspruchDraft, error) {
	uc, pr := o.bescheid()
	if pr != nil {
		return api.TaxEinspruchDraft{}, problemErr(*pr)
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxEinspruchDraft{}, err
	}
	text, due, err := uc.EinspruchText(ctx, sc, req.Id)
	if err != nil {
		return api.TaxEinspruchDraft{}, err
	}
	return api.TaxEinspruchDraft{Text: text, Deadline: apiDate(due)}, nil
}

// SimulateTaxYear serves the RPC TaxService.SimulateTaxYear (lifeholder.tax.v1).
func (o views) SimulateTaxYear(ctx context.Context, req api.SimulateTaxYearRequestObject) (api.TaxSimulation, error) {
	uc, pr := o.bescheid()
	if pr != nil {
		return api.TaxSimulation{}, problemErr(*pr)
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxSimulation{}, err
	}
	gross := map[uuid.UUID]decimal.Decimal{}
	if req.Body != nil && req.Body.Gross != nil {
		for _, g := range *req.Body.Gross {
			v, err := parseDecimal(&g.Gross, "gross")
			if err != nil {
				return api.TaxSimulation{}, err
			}
			gross[g.UserId] = *v
		}
	}
	sim, snap, err := uc.SimulateYear(ctx, sc, int(req.Year), gross)
	if err != nil {
		return api.TaxSimulation{}, err
	}
	out := api.TaxSimulation{Year: req.Year, Best: api.Assessment(sim.Best),
		SeparateTotal: sim.Separate.Total.StringFixed(2), CapitalTaxable: sim.CapitalTaxable.StringFixed(2),
		AbgeltungTotal: sim.AbgeltungTotal.StringFixed(2), TariffTotal: sim.TariffTotal.StringFixed(2),
		TariffBetter: sim.TariffBetter, Current: string(sim.Current), Obliged: sim.Obliged,
		Reasons: []api.TaxSimulationReasons{}, Classes: []api.TaxClassScenario{}, Persons: []api.TaxSimulationPerson{},
		Params: []api.TaxParam{}}
	if sim.Joint != nil {
		out.JointTotal = ptr(sim.Joint.Total.StringFixed(2))
	}
	for _, r := range sim.Reasons {
		out.Reasons = append(out.Reasons, api.TaxSimulationReasons(r))
	}
	for _, p := range snap.Persons {
		out.Persons = append(out.Persons, api.TaxSimulationPerson{UserId: p.UserID, Name: p.DisplayName, Gross: sim.Gross[p.UserID].StringFixed(2)})
	}
	for _, c := range sim.Classes {
		sc := api.TaxClassScenario{Class: api.TaxClassScenarioClass(c.Class), Label: SimLabel(c.Class),
			Withheld: c.Withheld.StringFixed(2), Final: c.Final.StringFixed(2), Settlement: c.Settlement.StringFixed(2),
			MonthlyNet: c.MonthlyNet.StringFixed(2), Mandatory: c.Mandatory, Persons: []api.TaxWageTax{}}
		if c.Faktor != nil {
			sc.Faktor = ptr(c.Faktor.StringFixed(3))
		}
		for _, w := range c.Persons {
			sc.Persons = append(sc.Persons, api.TaxWageTax{UserId: w.UserID, Class: w.Class, Zve: w.ZvE.StringFixed(2),
				Lohnsteuer: w.Lohnsteuer.StringFixed(2), Soli: w.Soli.StringFixed(2), Kist: w.KiSt.StringFixed(2)})
		}
		out.Classes = append(out.Classes, sc)
	}
	if bp, ok := BescheidParamsFor(int(req.Year)); ok {
		for _, np := range bp.List() {
			out.Params = append(out.Params, api.TaxParam{Key: np.Key, Value: np.Value.String(), Unit: np.Unit, Source: sourceToAPI(np.Source)})
		}
	}
	return out, nil
}
