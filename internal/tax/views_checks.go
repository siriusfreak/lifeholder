package tax

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The checks view of the small tax checks (§9.64): the figures behind R110–R113 and the caller's own
// ELSTER notice mails. Reached through an optional interface like the Bescheid views.

// SmallChecks is the view of one year as the caller sees it.
type SmallChecks struct {
	Year       int
	Today      time.Time
	BAV        []BAVCheck
	Freibetrag *FreibetragProjection
	FSA        *FSAProposal
	KiSt       []KiStCheck
	Elster     []ElsterNotice
}

// SmallChecks computes the checks of a year in the caller's scope.
func (s *Service) SmallChecks(ctx context.Context, sc scope.Scope, year int) (SmallChecks, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return SmallChecks{}, err
	}
	rc := NewRuleContext(snap)
	out := SmallChecks{Year: year, Today: snap.Today, BAV: rc.BAVChecks(), KiSt: rc.KiStChecks()}
	if fp, ok := rc.FreibetragProjection(); ok {
		out.Freibetrag = &fp
	}
	if fsa, ok := rc.FSAProposal(); ok {
		out.FSA = &fsa
	}
	if out.Elster, err = s.ElsterNotices(ctx, sc); err != nil {
		// The mail is the caller's own; a failing mail read leaves the tax checks standing.
		if s.logger != nil {
			s.logger.WarnContext(ctx, "tax: elster notices failed", "error", err)
		}
		out.Elster = nil
	}
	return out, nil
}

type smallChecksUseCases interface {
	SmallChecks(ctx context.Context, sc scope.Scope, year int) (SmallChecks, error)
}

var _ smallChecksUseCases = (*Service)(nil)

// GetTaxChecks serves the RPC TaxService.GetTaxChecks (lifeholder.tax.v1).
func (o views) GetTaxChecks(ctx context.Context, req api.GetTaxChecksRequestObject) (api.TaxChecks, error) {
	uc, ok := o.uc.(smallChecksUseCases)
	if !ok {
		return api.TaxChecks{}, problemErr(problem{http.StatusNotImplemented, apicommon.NewProblem(http.StatusNotImplemented, "not_implemented", "")})
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.TaxChecks{}, err
	}
	ch, err := uc.SmallChecks(ctx, sc, int(req.Year))
	if err != nil {
		return api.TaxChecks{}, err
	}
	return smallChecksToAPI(ch), nil
}

func smallChecksToAPI(ch SmallChecks) api.TaxChecks {
	out := api.TaxChecks{Year: int32(ch.Year), Bav: []api.TaxBAVCheck{}, Kist: []api.TaxKiStCheck{}, Elster: []api.TaxElsterNotice{}}
	for _, b := range ch.BAV {
		out.Bav = append(out.Bav, api.TaxBAVCheck{PersonUserId: b.PersonID, Person: b.Person, Employer: b.Employer,
			Months: int32(b.Months), Conversion: eurs(b.Conversion), EmployerPaid: eurs(b.EmployerAt), DueRate: b.DueRate.String(),
			Due: eurs(b.Due), Shortfall: eurs(b.Shortfall), Ratio: b.Ratio.String(), Status: api.TaxBAVCheckStatus(b.Status),
			Visibility: apicommon.Visibility(b.Visibility)})
	}
	if fp := ch.Freibetrag; fp != nil {
		f := api.TaxFreibetrag{Variant: api.TaxFreibetragVariant(fp.Variant), BaseYear: int32(fp.BaseYear),
			TargetYear: int32(fp.TargetYear), OpensOn: apiDay(fp.OpensOn), Deadline: apiDay(fp.Deadline), Months: int32(fp.Months),
			Sa: eurs(fp.SA), Agb: eurs(fp.AGB), Credit35aX4: eurs(fp.Credit35a4), Joint: eurs(fp.Joint), TestSum: eurs(fp.TestSum),
			Limit: eurs(fp.Limit), Eligible: fp.Eligible, Total: eurs(fp.Total), Persons: []api.TaxFreibetragPerson{}}
		for _, p := range fp.Persons {
			f.Persons = append(f.Persons, api.TaxFreibetragPerson{PersonUserId: p.PersonID, Person: p.Person, WkOver: eurs(p.WKOver),
				Share: eurs(p.Share), Total: eurs(p.Total), Monthly: eurs(p.Monthly), NetMonthly: eurs(p.NetMonthly)})
		}
		out.Freibetrag = &f
	}
	if fsa := ch.FSA; fsa != nil {
		f := api.TaxFSAProposal{Limit: eurs(fsa.Limit), Joint: fsa.Joint, Used: eurs(fsa.Used), Foreign: eurs(fsa.Foreign),
			NeedsChange: fsa.NeedsChange, Rows: []api.TaxFSARow{}}
		for _, r := range fsa.Rows {
			ids := append([]uuid.UUID{}, r.Persons...)
			f.Rows = append(f.Rows, api.TaxFSARow{Broker: r.Broker, PersonUserIds: ids, Income: eurs(r.Income), Used: eurs(r.Used),
				Withheld: eurs(r.Withheld), Proposed: eurs(r.Proposed), Visibility: apicommon.Visibility(r.Visibility)})
		}
		out.Fsa = &f
	}
	for _, k := range ch.KiSt {
		out.Kist = append(out.Kist, api.TaxKiStCheck{PersonUserId: k.PersonID, Person: k.Person, Church: api.Church(k.Church),
			ChurchSet: k.ChurchSet, Wage: eurs(k.Wage), Capital: eurs(k.Capital), Status: api.TaxKiStCheckStatus(k.Status),
			Visibility: apicommon.Visibility(k.Visibility)})
	}
	day := time.Date(ch.Today.Year(), ch.Today.Month(), ch.Today.Day(), 0, 0, 0, 0, time.UTC)
	for _, n := range ch.Elster {
		e := api.TaxElsterNotice{EmailId: n.EmailID, ProvidedOn: apiDay(n.ProvidedOn), IssuedOn: apiDate(n.IssuedOn),
			Bekanntgabe: apiDay(n.Bekanntgabe), AppealUntil: apiDay(n.AppealUntil), AppealOpen: !day.After(n.AppealUntil),
			NoticeId: n.NoticeID}
		if n.TaxYear > 0 {
			e.TaxYear = ptr(int32(n.TaxYear))
		}
		out.Elster = append(out.Elster, e)
	}
	return out
}
