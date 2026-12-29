package server

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/settle"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireSettle builds the settle-up between the spouses «Кто кому должен» (§9.54):
//   - accounts: finance.Service.ListAccounts (the caller's visible accounts with their IBANs, which
//     the run only hashes);
//   - bookings: finance/port.TaxPurchases.Outflows (categories, splits, story netting, transfers);
//   - income: payroll/port.Salary (the caller's own payslips' Auszahlungsbetrag, sealed);
//   - tasks: the debtor's monthly to-do (tasks/port Creator + Closer).
//
// Its component registers Module.EventHandler() with the dispatcher.
func wireSettle(d wireDeps, fin *finance.Service, bookings finport.TaxPurchases, salary payport.Salary,
	tasks settle.Tasks) (*settle.Module, error) {
	deps := settle.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings, Tasks: tasks,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger}
	if fin != nil {
		deps.Accounts = settleAccounts{fin: fin}
	}
	if salary != nil {
		deps.Income = settleIncome{salary: salary, now: d.Now}
	}
	if d.Sealer != nil {
		deps.Sealer = d.Sealer
	}
	return settle.New(deps)
}

// settleAccounts lists the accounts the caller sees (own and shared) with their IBANs.
type settleAccounts struct{ fin *finance.Service }

func (a settleAccounts) SettleAccounts(ctx context.Context, s scope.Scope) ([]settle.Account, error) {
	as, err := a.fin.ListAccounts(ctx, s, finance.ListAll)
	if err != nil {
		return nil, err
	}
	out := make([]settle.Account, 0, len(as))
	for _, x := range as {
		out = append(out, settle.Account{ID: x.ID, OwnerID: x.OwnerID, Name: x.Name, IBAN: x.IBAN,
			Shared: x.Visibility == scope.Household})
	}
	return out, nil
}

var _ settle.Accounts = settleAccounts{}

// settleIncome is the caller's average net pay over their last three payslip months of the past
// year (several employers in one month add up); bonus months are left out, so a Weihnachtsgeld
// does not move the split.
type settleIncome struct {
	salary payport.Salary
	now    func() time.Time
}

func (a settleIncome) NetIncome(ctx context.Context, s scope.Scope) (decimal.Decimal, int, error) {
	now := a.now()
	byMonth := map[time.Time]decimal.Decimal{}
	for _, y := range []int{now.Year(), now.Year() - 1} {
		ms, err := a.salary.SalaryMatches(ctx, s, y)
		if err != nil {
			return decimal.Zero, 0, err
		}
		for _, m := range ms {
			if m.PersonID != s.UserID || m.PayslipID == uuid.Nil || m.Expected == nil || m.Bonus ||
				m.Status == payport.SalarySuperseded || m.Status == payport.SalaryExtra || m.Expected.Sign() <= 0 ||
				m.Period.Before(now.AddDate(-1, 0, 0)) {
				continue
			}
			p := time.Date(m.Period.Year(), m.Period.Month(), 1, 0, 0, 0, 0, time.UTC)
			byMonth[p] = byMonth[p].Add(*m.Expected)
		}
	}
	months := make([]time.Time, 0, len(byMonth))
	for p := range byMonth {
		months = append(months, p)
	}
	sort.Slice(months, func(i, j int) bool { return months[i].After(months[j]) })
	if len(months) > 3 {
		months = months[:3]
	}
	if len(months) == 0 {
		return decimal.Zero, 0, nil
	}
	var sum decimal.Decimal
	for _, p := range months {
		sum = sum.Add(byMonth[p])
	}
	return sum.Div(decimal.NewFromInt(int64(len(months)))).Round(2), len(months), nil
}

var _ settle.Income = settleIncome{}

// captureSharePath is the manifest's share_target action (§9.59). The service worker answers it
// on the phone; this server route only runs when no worker is installed yet (or it was cleared):
// it drops the upload and sends the person to /capture, which explains to share again.
const captureSharePath = "/capture/share"

// captureShareFallback is mounted outside /api (no session needed: it reads nothing and stores
// nothing); the body is never read.
func captureShareFallback(mux *http.ServeMux) {
	mux.Handle("POST "+captureSharePath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/capture?shared=lost", http.StatusSeeOther)
	}))
}

// idempotentPaths are the POSTs the phone's offline outbox replays with an Idempotency-Key (§9.59).
var idempotentPaths = []string{"/api/cash/entries", "/api/documents"}

// idempotencyMiddleware replays those POSTs for a retried key (platform/httpx, keys under RLS).
func idempotencyMiddleware(d wireDeps) httpx.Middleware {
	return httpx.Idempotency(&httpx.PGIdempotencyStore{DB: d.Pools.ScopedOnly(), Now: d.Now}, idempotentPaths...)
}
