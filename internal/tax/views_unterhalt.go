package tax

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The views of the Unterhalt register (§9.35). The use cases are reached through
// UnterhaltUseCases on the server's UseCases (Service implements both), so fakes of UseCases that
// do not know the register answer 501.

// UnterhaltUseCases is what the Unterhalt handlers need from Service.
type UnterhaltUseCases interface {
	UnterhaltOverview(ctx context.Context, sc scope.Scope, year int) (UnterhaltView, error)
	RefreshUnterhalt(ctx context.Context, sc scope.Scope, year int) (UnterhaltRefreshStats, error)
	SetUnterhaltSettings(ctx context.Context, sc scope.Scope, st UnterhaltSettings) error
	CreateUnterhaltRecipient(ctx context.Context, sc scope.Scope, year int, label string, p RecipientPatch) (uuid.UUID, error)
	UpdateUnterhaltRecipient(ctx context.Context, sc scope.Scope, year int, id uuid.UUID, p RecipientPatch) error
	DeleteUnterhaltRecipient(ctx context.Context, sc scope.Scope, year int, id uuid.UUID) error
	SetUnterhaltYear(ctx context.Context, sc scope.Scope, year int, id uuid.UUID, p UnterhaltYearPatch) error
	AcceptUnterhalt(ctx context.Context, sc scope.Scope, year int, recipient uuid.UUID) (Item, error)
	WithdrawUnterhalt(ctx context.Context, sc scope.Scope, year int, recipient uuid.UUID) error
	AddUnterhaltPayment(ctx context.Context, sc scope.Scope, year int, p UnterhaltPayment) (uuid.UUID, error)
	UpdateUnterhaltPayment(ctx context.Context, sc scope.Scope, year int, id uuid.UUID, p UnterhaltPaymentPatch) error
	DeleteUnterhaltPayment(ctx context.Context, sc scope.Scope, year int, id uuid.UUID) error
	SetDonationStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, status string) (Donation, error)
}

var _ UnterhaltUseCases = (*Service)(nil)

var errUnterhaltUnavailable = errors.New("tax: unterhalt register not wired")

// unterhaltProblem maps the register's own errors before the common mapping.
func unterhaltProblem(err error) (problem, bool) {
	switch {
	case errors.Is(err, errUnterhaltUnavailable):
		return problem{http.StatusNotImplemented, apicommon.NewProblem(http.StatusNotImplemented, "not_implemented", "")}, true
	case errors.Is(err, ErrUnterhaltNotReady):
		return problem{http.StatusUnprocessableEntity, apicommon.NewProblem(http.StatusUnprocessableEntity,
			"unterhalt_not_ready", "facts are missing or nothing is deductible")}, true
	}
	return errProblem(err)
}

// unterhaltCall runs op in the caller's scope and answers with the register of year.
func (o views) unterhaltCall(ctx context.Context, year int, op func(UnterhaltUseCases, scope.Scope) error) (api.UnterhaltOverview, error) {
	uu, ok := o.uc.(UnterhaltUseCases)
	if !ok {
		return api.UnterhaltOverview{}, errUnterhaltUnavailable
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.UnterhaltOverview{}, err
	}
	if op != nil {
		if err := op(uu, sc); err != nil {
			return api.UnterhaltOverview{}, err
		}
	}
	v, err := uu.UnterhaltOverview(ctx, sc, year)
	if err != nil {
		return api.UnterhaltOverview{}, err
	}
	return unterhaltToAPI(v), nil
}

// GetTaxUnterhalt serves the RPC UnterhaltService.GetTaxUnterhalt (lifeholder.taxunterhalt.v1).
func (o views) GetTaxUnterhalt(ctx context.Context, req api.GetTaxUnterhaltRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), nil)
}

// RefreshTaxUnterhalt serves the RPC UnterhaltService.RefreshTaxUnterhalt
// (lifeholder.taxunterhalt.v1).
func (o views) RefreshTaxUnterhalt(ctx context.Context, req api.RefreshTaxUnterhaltRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		_, err := uu.RefreshUnterhalt(ctx, sc, int(req.Year))
		return err
	})
}

// SetTaxUnterhaltSettings serves the RPC UnterhaltService.SetTaxUnterhaltSettings
// (lifeholder.taxunterhalt.v1).
func (o views) SetTaxUnterhaltSettings(ctx context.Context, req api.SetTaxUnterhaltSettingsRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		if req.Body == nil {
			return errBody
		}
		net, err := parseDecimal(req.Body.NetIncome, "net_income")
		if err != nil {
			return err
		}
		return uu.SetUnterhaltSettings(ctx, sc, UnterhaltSettings{Year: int(req.Year), NetIncomeEUR: net, Children: int(req.Body.Children)})
	})
}

var errBody = errors.Join(ErrInvalid, errors.New("body"))

// CreateTaxUnterhaltRecipient serves the RPC UnterhaltService.CreateTaxUnterhaltRecipient
// (lifeholder.taxunterhalt.v1).
func (o views) CreateTaxUnterhaltRecipient(ctx context.Context, req api.CreateTaxUnterhaltRecipientRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		if req.Body == nil {
			return errBody
		}
		var p RecipientPatch
		if req.Body.Relation != nil {
			r := Relation(*req.Body.Relation)
			p.Relation = &r
		}
		p.Country = req.Body.Country
		_, err := uu.CreateUnterhaltRecipient(ctx, sc, int(req.Year), req.Body.Label, p)
		return err
	})
}

func intPtr(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

// UpdateTaxUnterhaltRecipient serves the RPC UnterhaltService.UpdateTaxUnterhaltRecipient
// (lifeholder.taxunterhalt.v1).
func (o views) UpdateTaxUnterhaltRecipient(ctx context.Context, req api.UpdateTaxUnterhaltRecipientRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		b := req.Body
		if b == nil {
			return errBody
		}
		p := RecipientPatch{Label: b.Label, Country: b.Country, Laendergruppe: intPtr(b.Laendergruppe),
			BirthYear: intPtr(b.BirthYear), Kindergeld: b.Kindergeld, HouseholdGroup: b.HouseholdGroup,
			HouseholdSize: intPtr(b.HouseholdSize)}
		if b.Status != nil {
			st := string(*b.Status)
			p.Status = &st
		}
		if b.Relation != nil {
			r := Relation(*b.Relation)
			p.Relation = &r
		}
		if b.Exemption != nil {
			e := Exemption(*b.Exemption)
			p.Exemption = &e
		}
		switch {
		case b.ClearAssets != nil && *b.ClearAssets:
			var none *bool
			p.AssetsOK = &none
		case b.AssetsOk != nil:
			v := *b.AssetsOk
			ok := &v
			p.AssetsOK = &ok
		}
		return uu.UpdateUnterhaltRecipient(ctx, sc, int(req.Year), uuid.UUID(req.Id), p)
	})
}

// DeleteTaxUnterhaltRecipient serves the RPC UnterhaltService.DeleteTaxUnterhaltRecipient
// (lifeholder.taxunterhalt.v1).
func (o views) DeleteTaxUnterhaltRecipient(ctx context.Context, req api.DeleteTaxUnterhaltRecipientRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		return uu.DeleteUnterhaltRecipient(ctx, sc, int(req.Year), uuid.UUID(req.Id))
	})
}

// SetTaxUnterhaltYear serves the RPC UnterhaltService.SetTaxUnterhaltYear
// (lifeholder.taxunterhalt.v1).
func (o views) SetTaxUnterhaltYear(ctx context.Context, req api.SetTaxUnterhaltYearRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		b := req.Body
		if b == nil {
			return errBody
		}
		var p UnterhaltYearPatch
		var err error
		if p.IncomeEUR, err = parseDecimal(b.Income, "income"); err != nil {
			return err
		}
		if p.KVPVEUR, err = parseDecimal(b.KvPv, "kv_pv"); err != nil {
			return err
		}
		if p.CoPayersEUR, err = parseDecimal(b.CoPayers, "co_payers"); err != nil {
			return err
		}
		if b.IncomeKind != nil {
			k := IncomeKind(*b.IncomeKind)
			p.IncomeKind = &k
		}
		p.Erklaerung, p.Proof, p.Beduerftig, p.ErwerbProof = b.Erklaerung, b.Proof, b.Beduerftig, b.ErwerbProof
		switch {
		case b.ClearDocument != nil && *b.ClearDocument:
			var none *uuid.UUID
			p.ErklaerungDoc = &none
		case b.ErklaerungDocumentId != nil:
			id := uuid.UUID(*b.ErklaerungDocumentId)
			doc := &id
			p.ErklaerungDoc = &doc
		}
		return uu.SetUnterhaltYear(ctx, sc, int(req.Year), uuid.UUID(req.Id), p)
	})
}

// AcceptTaxUnterhalt serves the RPC UnterhaltService.AcceptTaxUnterhalt
// (lifeholder.taxunterhalt.v1).
func (o views) AcceptTaxUnterhalt(ctx context.Context, req api.AcceptTaxUnterhaltRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		_, err := uu.AcceptUnterhalt(ctx, sc, int(req.Year), uuid.UUID(req.Id))
		return err
	})
}

// WithdrawTaxUnterhalt serves the RPC UnterhaltService.WithdrawTaxUnterhalt
// (lifeholder.taxunterhalt.v1).
func (o views) WithdrawTaxUnterhalt(ctx context.Context, req api.WithdrawTaxUnterhaltRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		return uu.WithdrawUnterhalt(ctx, sc, int(req.Year), uuid.UUID(req.Id))
	})
}

// CreateTaxUnterhaltPayment serves the RPC UnterhaltService.CreateTaxUnterhaltPayment
// (lifeholder.taxunterhalt.v1).
func (o views) CreateTaxUnterhaltPayment(ctx context.Context, req api.CreateTaxUnterhaltPaymentRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		b := req.Body
		if b == nil {
			return errBody
		}
		amount, err := decimal.NewFromString(b.Amount)
		if err != nil {
			return errors.Join(ErrInvalid, errors.New("amount"))
		}
		_, err = uu.AddUnterhaltPayment(ctx, sc, int(req.Year), UnterhaltPayment{RecipientID: uuid.UUID(b.RecipientId),
			BookingDate: b.BookingDate.Time, AmountEUR: amount, Channel: string(b.Channel)})
		return err
	})
}

// UpdateTaxUnterhaltPayment serves the RPC UnterhaltService.UpdateTaxUnterhaltPayment
// (lifeholder.taxunterhalt.v1).
func (o views) UpdateTaxUnterhaltPayment(ctx context.Context, req api.UpdateTaxUnterhaltPaymentRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		b := req.Body
		if b == nil {
			return errBody
		}
		var p UnterhaltPaymentPatch
		if b.RecipientId != nil {
			id := uuid.UUID(*b.RecipientId)
			p.RecipientID = &id
		}
		if b.Channel != nil {
			c := string(*b.Channel)
			p.Channel = &c
		}
		p.Excluded = b.Excluded
		return uu.UpdateUnterhaltPayment(ctx, sc, int(req.Year), uuid.UUID(req.Id), p)
	})
}

// DeleteTaxUnterhaltPayment serves the RPC UnterhaltService.DeleteTaxUnterhaltPayment
// (lifeholder.taxunterhalt.v1).
func (o views) DeleteTaxUnterhaltPayment(ctx context.Context, req api.DeleteTaxUnterhaltPaymentRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		return uu.DeleteUnterhaltPayment(ctx, sc, int(req.Year), uuid.UUID(req.Id))
	})
}

// UpdateTaxDonation serves the RPC UnterhaltService.UpdateTaxDonation (lifeholder.taxunterhalt.v1).
func (o views) UpdateTaxDonation(ctx context.Context, req api.UpdateTaxDonationRequestObject) (api.UnterhaltOverview, error) {
	return o.unterhaltCall(ctx, int(req.Year), func(uu UnterhaltUseCases, sc scope.Scope) error {
		if req.Body == nil {
			return errBody
		}
		_, err := uu.SetDonationStatus(ctx, sc, uuid.UUID(req.Id), string(req.Body.Status))
		return err
	})
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// unterhaltToAPI converts the register view.
func unterhaltToAPI(v UnterhaltView) api.UnterhaltOverview {
	res := v.Result
	out := api.UnterhaltOverview{Year: int32(v.Year), Recipients: []api.UnterhaltRecipient{},
		Payments: []api.UnterhaltPayment{}, Groups: []api.UnterhaltGroup{}, Donations: []api.Donation{},
		Children: int32(v.Settings.Children), OpferPct: res.OpferPct.String(), OpferCapped: res.OpferCapped,
		Total: money(res.Total), PotentialTotal: money(v.Potential.Total), Hoechstbetrag: v.Params.Hoechstbetrag.Value.String(),
		Anrechnungsfrei: v.Params.Anrechnungsfrei.Value.String(), Vermoegensgrenze: v.Params.Vermoegensgrenze.Value.String(),
		SpendenLimit: "300",
		Citations: citationsToAPI([]Citation{lawCite(srcEStG33aAbs1), lawCite(srcEStG33aAbs1S12), lawCite(srcEStG33aAbs3),
			lawCite(srcBMFUnterhaltAusland), lawCite(srcBMFUnterhaltAllg), lawCite(srcBMFLaendergruppen), lawCite(srcEStR33a1),
			lawCite(srcEStDV50Nr2)})}
	if p, ok := ParamsFor(v.Year); ok {
		out.SpendenLimit = p.SpendenNachweisGrenze.Value.String()
	}
	switch {
	case v.Settings.NetIncomeEUR != nil:
		out.NetIncomeSource = api.UnterhaltOverviewNetIncomeSourceManual
	case v.NetIncome != nil:
		out.NetIncomeSource = api.UnterhaltOverviewNetIncomeSourceWages
	default:
		out.NetIncomeSource = api.UnterhaltOverviewNetIncomeSourceNone
	}
	if v.NetIncome != nil {
		out.NetIncome = ptr(money(*v.NetIncome))
	}
	if res.OpferCap != nil {
		out.OpferCap = ptr(money(*res.OpferCap))
	}
	persons := map[uuid.UUID]UnterhaltPerson{}
	for _, g := range res.Groups {
		ag := api.UnterhaltGroup{Key: g.Key, RecipientIds: []openapi_types.UUID{}, Size: int32(g.Size),
			Laendergruppe: int32(g.Laendergruppe), Paid: money(g.Paid), Excluded: money(g.Excluded),
			PaidEligible: money(g.PaidEligible), Hoechst: money(g.Hoechst), Free: money(g.Free), Reduction: money(g.Reduction),
			Cap: money(g.Cap), Deductible: money(g.Deductible), Final: money(g.Final), Pending: g.Pending, Potential: "0.00"}
		if pg, ok := v.Potential.Group(g.Key); ok {
			ag.Potential = money(pg.Final)
		}
		for _, p := range g.Persons {
			ag.RecipientIds = append(ag.RecipientIds, p.ID)
			persons[p.ID] = p
		}
		if it, ok := v.Accepted[g.Key]; ok {
			ag.AcceptedItemId, ag.AcceptedAmount = ptr(it.ID), ptr(money(it.Amount))
		}
		if eff, ok := v.Effects[g.Key]; ok && eff.IsPositive() {
			ag.Effect = ptr(money(eff))
		}
		out.Groups = append(out.Groups, ag)
	}
	count := map[uuid.UUID]int{}
	paidYear := map[uuid.UUID]decimal.Decimal{}
	for _, p := range v.Payments {
		counted := countedPayment(v.Params, p)
		if !p.Excluded {
			count[p.RecipientID]++
			paidYear[p.RecipientID] = paidYear[p.RecipientID].Add(p.AmountEUR)
		}
		ap := api.UnterhaltPayment{Id: p.ID, RecipientId: p.RecipientID, BookingDate: openapi_types.Date{Time: p.BookingDate},
			Amount: money(p.AmountEUR), Channel: api.PaymentChannel(p.Channel), Excluded: p.Excluded,
			Source: api.UnterhaltPaymentSource(p.Source), Counted: counted}
		if p.TransactionID != nil {
			ap.TransactionId = ptr(*p.TransactionID)
		}
		out.Payments = append(out.Payments, ap)
	}
	for _, r := range v.Recipients {
		y := v.Years[r.ID]
		ar := api.UnterhaltRecipient{Id: r.ID, Label: r.Label, Status: api.UnterhaltRecipientStatus(r.Status),
			Relation: api.Relation(r.Relation), Country: r.Country, Laendergruppe: int32(r.Laendergruppe),
			LaendergruppeAuto: int32(v.Params.Laendergruppe(firstNonEmpty(r.Country, r.IBANCountry))), BirthYear: int32(r.BirthYear),
			Exemption: api.Exemption(r.Exemption), Kindergeld: r.Kindergeld, AssetsOk: r.AssetsOK,
			HouseholdGroup: r.HouseholdGroup, HouseholdSize: int32(r.HouseholdSize), IbanCountry: strPtr(r.IBANCountry),
			IbanTail: strPtr(r.IBANTail), Service: strPtr(r.Service), State: api.UnterhaltRecipientStateNone,
			Paid: "0.00", Hoechst: "0.00", PaymentsCount: int32(count[r.ID]), PaidYear: money(paidYear[r.ID]),
			ChecklistMissing: []api.UnterhaltRecipientChecklistMissing{},
			Year: api.UnterhaltYearData{Income: money(y.IncomeEUR), IncomeKind: api.IncomeKind(y.IncomeKind),
				KvPv: money(y.KVPVEUR), CoPayers: money(y.CoPayersEUR), Erklaerung: y.Erklaerung, Proof: y.Proof,
				Beduerftig: y.Beduerftig, ErwerbProof: y.ErwerbProof}}
		if y.ErklaerungDoc != nil {
			ar.Year.ErklaerungDocumentId = ptr(*y.ErklaerungDoc)
		}
		switch {
		case strings.HasPrefix(r.MatchKey, "iban:"):
			ar.Match = api.UnterhaltRecipientMatchIban
		case strings.HasPrefix(r.MatchKey, "remit:"):
			ar.Match = api.UnterhaltRecipientMatchRemittance
		default:
			ar.Match = api.UnterhaltRecipientMatchManual
		}
		if p, ok := persons[r.ID]; ok {
			ar.State, ar.Reason = api.UnterhaltRecipientState(p.State), p.Reason
			ar.FromMonth, ar.Months = int32(p.FromMonth), int32(p.Months)
			ar.Paid, ar.Hoechst = money(p.Paid), money(p.Hoechst)
			if p.State == RecipEligible && p.Months > 0 {
				for _, m := range missingChecklist(r, y) {
					ar.ChecklistMissing = append(ar.ChecklistMissing, api.UnterhaltRecipientChecklistMissing(m.key))
				}
			}
		}
		out.Recipients = append(out.Recipients, ar)
	}
	limit := dec(out.SpendenLimit)
	for _, d := range v.Donations {
		out.Donations = append(out.Donations, api.Donation{Id: d.ID, TransactionId: d.TransactionID,
			BookingDate: openapi_types.Date{Time: d.BookingDate}, Amount: money(d.AmountEUR), Payee: d.Payee,
			Reason: api.DonationReason(d.Reason), Status: api.DonationStatus(d.Status), Visibility: apicommon.Visibility(d.Visibility),
			Covered: v.Covered[d.TransactionID], NeedsReceipt: d.AmountEUR.GreaterThan(limit), HasReceipt: v.Receipts[d.TransactionID],
			Own: d.OwnerID == v.Viewer})
	}
	return out
}
