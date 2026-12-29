package tax

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var (
	ownerID  = uuid.MustParse("00000000-0000-0000-0000-0000000000a1")
	spouseID = uuid.MustParse("00000000-0000-0000-0000-0000000000b2")
	// today is inside tax year 2026, after the 2025 filing deadline.
	today = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
)

// snapshot is a household of two employed spouses without data.
func snapshot(year int) Snapshot {
	p, _ := ParamsFor(year)
	return Snapshot{
		Params: p,
		Year:   Year{ID: uuid.New(), Year: year, Status: StatusOpen, Assessment: ChoiceAuto, Visibility: scope.Household},
		Persons: []Person{
			{UserID: ownerID, Role: RoleOwner, DisplayName: "Vera", Church: ChurchNone, Employed: true},
			{UserID: spouseID, Role: RoleSpouse, DisplayName: "Oleg", Church: ChurchNone, Employed: true},
		},
		Today: today,
	}
}

// employee is a typical wage summary: statutory insurance shares of the gross.
func employee(user uuid.UUID, gross string, vis scope.Visibility) WageSummary {
	g := dec(gross)
	pct := func(p string) decimal.Decimal { return g.Mul(dec(p)).Round(2) }
	return WageSummary{UserID: user, Employer: "ACME GmbH", Gross: g, Lohnsteuer: pct("0.15"), Soli: decimal.Zero,
		RVEmployee: pct("0.093"), RVEmployer: pct("0.093"), KVEmployee: pct("0.0815"), PVEmployee: pct("0.018"),
		AVEmployee: pct("0.013"), Certificate: true, Visibility: vis,
		Evidence: []EvidenceKey{{Kind: "payslip", ID: uuid.New()}}}
}

func findDraft(ds []Draft, rule string) (Draft, bool) {
	for _, d := range ds {
		if d.RuleID == rule {
			return d, true
		}
	}
	return Draft{}, false
}

func run(rule func(*RuleContext) []Draft, s Snapshot) []Draft {
	return rule(NewRuleContext(s))
}

// recordingInserter stands in for River.
type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}
