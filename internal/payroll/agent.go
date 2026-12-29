package payroll

import (
	"context"
	"fmt"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	payrollv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1/payrollv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the PayrollAgentService (payroll_agent.proto): payroll_status, «Доходы» as an agent
// reads it, on the in-process Agent server only. Payslips are private to their person and partly come
// from mail: it reads them through the page's own use case in the caller's scope, so another member's
// appear only when shared (RLS), and the gaps (payroll_coverage's) are the caller's own. Totals name
// their person: "me", or the other member by display name.
type AgentServer struct{ svc *Service }

var _ payrollv1connect.PayrollAgentServiceHandler = (*AgentServer)(nil)

// totalPerson is AgentPayrollTotal.person for the caller's own totals; another member's carry their
// display name (ADR 0008 §6), a member without one "member <n>" by member order, someone who is no
// member any more "member".
const totalPerson = "me"

// memberLabels name the household's members for the totals.
type memberLabels struct {
	me     uuid.UUID
	labels map[uuid.UUID]string
}

func (m memberLabels) of(id uuid.UUID) string {
	if id == m.me {
		return totalPerson
	}
	if l, ok := m.labels[id]; ok {
		return l
	}
	return "member"
}

// memberNames reads the members' display names in the caller's scope (users is a foundation table;
// members see each other's names), in member order (users.created_at, then id).
func (a *AgentServer) memberNames(ctx context.Context, sc scope.Scope) (memberLabels, error) {
	m := memberLabels{me: sc.UserID, labels: map[uuid.UUID]string{}}
	err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, btrim(display_name) FROM users WHERE household_id = $1 ORDER BY created_at, id`,
			sc.HouseholdID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for i := 1; rows.Next(); i++ {
			var id uuid.UUID
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				return err
			}
			if name == "" {
				name = fmt.Sprintf("member %d", i)
			}
			m.labels[id] = name
		}
		return rows.Err()
	})
	return m, err
}

// incomeURL opens «Доходы» on year, with a payslip open when id is set.
func incomeURL(year int, id uuid.UUID) string {
	u := fmt.Sprintf("/plan/income?year=%d", year)
	if id != uuid.Nil {
		u += "&open=" + SubjectPayslip + ":" + id.String()
	}
	return u
}

// PayrollStatus implements payrollv1connect.PayrollAgentServiceHandler: payroll_status.
func (a *AgentServer) PayrollStatus(ctx context.Context, req *payrollv1.PayrollAgentServicePayrollStatusRequest) (*payrollv1.PayrollAgentServicePayrollStatusResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.PayrollAgentServicePayrollStatusResponse, error) {
		whose, err := scope.ListScopeFromProto(req.GetWhose())
		if err != nil {
			return nil, apperr.Under("whose", err)
		}
		year := int(req.GetYear())
		if year == 0 {
			year = a.svc.clock.Now().Year()
		}
		if year < 2000 {
			return nil, apperr.Field("year", "int32.gte", "a payroll year from 2000 on")
		}
		slips, err := a.svc.Payslips(ctx, sc, year, listScopeOr(whose))
		if err != nil {
			return nil, err
		}
		out := &payrollv1.PayrollAgentServicePayrollStatusResponse{Year: int32(year), Payslips: []*payrollv1.AgentPayslip{},
			Totals: []*payrollv1.AgentPayrollTotal{}, Gaps: []*payrollv1.AgentPayrollGap{}, Url: incomeURL(year, uuid.Nil)}
		// A total per person, employer and currency: a payslip in another currency is never summed
		// into (or labelled as) euros.
		type key struct {
			owner              uuid.UUID
			employer, currency string
		}
		type sum struct {
			months                         int
			gross, net, payout, lohnsteuer decimal.Decimal
		}
		sums := map[key]*sum{}
		var keys []key
		for _, p := range slips {
			p, _ = shown(p)
			if p.Status != SlipCanonical {
				continue // a copy or a replaced payslip: the canonical one stands for the month
			}
			cur := p.Currency
			out.Payslips = append(out.Payslips, &payrollv1.AgentPayslip{Ref: refs.Key{Kind: SubjectPayslip, ID: p.ID}.String(),
				Month: p.Period.Format("2006-01"), Employer: p.Employer, Gross: moneyOf(p.Gross, cur), Net: moneyOf(p.Net, cur),
				Payout: moneyOpt(p.Payout, cur), Lohnsteuer: moneyOpt(p.Lohnsteuer, cur), NeedsReview: p.Review != "",
				Covered: p.Covered, Mine: p.OwnerID == sc.UserID, Shared: p.Visibility == scope.Household,
				Url: incomeURL(year, p.ID)})
			k := key{p.OwnerID, p.Employer, p.Currency}
			s := sums[k]
			if s == nil {
				s = &sum{}
				sums[k] = s
				keys = append(keys, k)
			}
			s.months++
			s.gross, s.net = s.gross.Add(p.Gross), s.net.Add(p.Net)
			if p.Payout != nil {
				s.payout = s.payout.Add(*p.Payout)
			}
			if p.Lohnsteuer != nil {
				s.lohnsteuer = s.lohnsteuer.Add(*p.Lohnsteuer)
			}
		}
		sort.SliceStable(keys, func(i, j int) bool {
			if mi, mj := keys[i].owner == sc.UserID, keys[j].owner == sc.UserID; mi != mj {
				return mi
			}
			if keys[i].employer != keys[j].employer {
				return keys[i].employer < keys[j].employer
			}
			return keys[i].currency < keys[j].currency
		})
		names, err := a.memberNames(ctx, sc)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			s := sums[k]
			person := names.of(k.owner)
			out.Totals = append(out.Totals, &payrollv1.AgentPayrollTotal{Person: person, Employer: k.employer,
				Months: int32(s.months), Gross: moneyOf(s.gross, k.currency), Net: moneyOf(s.net, k.currency),
				Payout: moneyOf(s.payout, k.currency), Lohnsteuer: moneyOf(s.lohnsteuer, k.currency)})
		}
		// The gaps are the caller's own year (payroll_coverage): never the spouse's, whatever whose says.
		if whose != string(ListHousehold) {
			cov, err := a.svc.Coverage(ctx, sc, year)
			if err != nil {
				return nil, err
			}
			out.NeedsReview = int32(cov.Review)
			for _, e := range cov.Employers {
				g := &payrollv1.AgentPayrollGap{Employer: e.EmployerText, Payslips: int32(e.Payslips),
					MissingMonths: append([]string{}, e.MissingMonths...), DuplicateMonths: []string{},
					HasCertificate: e.Certificate, CertificateDifference: e.CertificateDiff}
				for _, d := range e.Duplicates {
					g.DuplicateMonths = append(g.DuplicateMonths, d.Month)
				}
				out.Gaps = append(out.Gaps, g)
			}
			ns, err := a.svc.Notices(ctx, sc)
			if err != nil {
				return nil, err
			}
			out.OpenNotices = int32(len(ns))
		}
		return out, nil
	})
}
