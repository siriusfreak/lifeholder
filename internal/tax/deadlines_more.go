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

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Deadlines announced besides the per-year list of Deadlines() (roadmap #7). They are kept out of
// Deadlines() so the year overview's deadline kinds (api/tax.yaml) stay as they are.
const (
	// DeadlineLStErm: Antrag auf Lohnsteuer-Ermäßigung (Freibetrag, §39a EStG) for the running year
	// until 30.11. (§39a Abs. 2 Satz 3 EStG); worth it when Werbungskosten above the
	// Arbeitnehmer-Pauschbetrag plus Sonderausgaben and außergewöhnliche Belastungen exceed 600 €
	// (§39a Abs. 2 Satz 4 EStG). Next year's Freibetrag can be asked for from 1 November (§39a Abs. 2 Satz 2 EStG; R111, §9.64).
	DeadlineLStErm DeadlineKind = "lst_ermaessigung"
	// DeadlinePrepayQ1..Q4: Einkommensteuer-Vorauszahlungen on 10.3., 10.6., 10.9., 10.12.
	// (§37 Abs. 1 EStG), announced only while a Vorauszahlungsbescheid for the year is on file.
	DeadlinePrepayQ1 DeadlineKind = "vz_q1"
	DeadlinePrepayQ2 DeadlineKind = "vz_q2"
	DeadlinePrepayQ3 DeadlineKind = "vz_q3"
	DeadlinePrepayQ4 DeadlineKind = "vz_q4"
	// DeadlineBasisrente: a Basisrente (Rürup) contribution counts in the year it is paid
	// (§11 Abs. 2 EStG), so the room R030/R130 show for the running year must be paid by 31.12.
	// It is a payment date, not a Frist: a weekend does not move it (§108 Abs. 3 AO does not apply).
	// Announced from 1 October of the running year while a finding shows room (basisrenteWindow).
	DeadlineBasisrente DeadlineKind = "basisrente"
)

var (
	srcEStG39a = Source{"§39a Abs. 2 EStG (Lohnsteuer-Ermäßigung bis 30.11.)", "https://www.gesetze-im-internet.de/estg/__39a.html", true}
	srcEStG37  = Source{"§37 Abs. 1 EStG (Vorauszahlungen 10.3., 10.6., 10.9., 10.12.)", "https://www.gesetze-im-internet.de/estg/__37.html", true}
)

// basisrenteWindow announces the Basisrente payment date from 1 October (Q4 of the running year).
func basisrenteWindow(year int) time.Duration {
	return time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC).Sub(time.Date(year, time.October, 1, 0, 0, 0, 0, time.UTC))
}

// prepayWindow is how far ahead a quarterly prepayment is announced (it recurs every quarter).
const prepayWindow = 30 * 24 * time.Hour

// MoreDeadlines are MoreDeadlinesWith the installation's default deadline rules.
func MoreDeadlines(year int) []Deadline { return MoreDeadlinesWith(year, nil) }

// MoreDeadlinesWith are the application and payment deadlines of a tax year besides Deadlines():
// the §39a application date and the four prepayment dates, each moved off weekends and the
// holidays of the household's region (§108 Abs. 3 AO; rules nil = the installation default).
func MoreDeadlinesWith(year int, rules region.DeadlineRules) []Deadline {
	rules = rulesOr(rules)
	day := func(m time.Month, d int) time.Time {
		return rollTax(rules, time.Date(year, m, d, 0, 0, 0, 0, time.UTC))
	}
	return []Deadline{
		{DeadlineLStErm, day(time.November, 30), srcEStG39a},
		{DeadlinePrepayQ1, day(time.March, 10), srcEStG37},
		{DeadlinePrepayQ2, day(time.June, 10), srcEStG37},
		{DeadlinePrepayQ3, day(time.September, 10), srcEStG37},
		{DeadlinePrepayQ4, day(time.December, 10), srcEStG37},
		{DeadlineBasisrente, time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC), srcEStG11Abs2},
	}
}

// basisrenteRoom is what the Basisrente drafts (R030 per person, R130 for a couple) of one
// visibility add up to: the room left and the tax the whole room would save (the effect on the
// year-end calculation, rules_vorsorge.go).
type basisrenteRoom struct {
	Rule         string // the first draft's rule, to remember a private announcement on
	Room, Effect decimal.Decimal
}

// basisrenteRooms sums the household and the private Basisrente drafts.
func basisrenteRooms(drafts []Draft) (shared, private basisrenteRoom) {
	for _, d := range drafts {
		if d.RuleID != "R030" && d.RuleID != "R130" {
			continue
		}
		r := &shared
		if d.Private {
			r = &private
		}
		if r.Rule == "" {
			r.Rule = d.RuleID
		}
		room, _ := decimal.NewFromString(d.Params["room_eur"])
		eff, _ := decimal.NewFromString(d.Params["full_effect_eur"])
		r.Room, r.Effect = r.Room.Add(room), r.Effect.Add(eff)
	}
	return shared, private
}

func isPrepayment(k DeadlineKind) bool {
	return k == DeadlinePrepayQ1 || k == DeadlinePrepayQ2 || k == DeadlinePrepayQ3 || k == DeadlinePrepayQ4
}

// PrepaymentNotice is a Vorauszahlungsbescheid on file (an Einkommensteuer notice that sets
// quarterly prepayments), as the documents adapter recognises it.
type PrepaymentNotice struct {
	DocumentID uuid.UUID
	Visibility scope.Visibility
	IssuedOn   *time.Time
	// Years are the calendar years the notice sets prepayments for (the four-digit years it names).
	Years []int
}

// PrepaymentSource is optionally implemented by the DocumentSource: the Vorauszahlungsbescheide
// visible to the caller.
type PrepaymentSource interface {
	PrepaymentNotices(ctx context.Context, s scope.Scope) ([]PrepaymentNotice, error)
}

// pendingDeadline is one deadline announceDeadlines may publish.
type pendingDeadline struct {
	Deadline
	Year   int    // the tax year the deadline belongs to (payload.year)
	Key    string // entry in tax_years.announced_deadlines
	Window time.Duration
	Want   bool // announce to the household (the year's visibility)
	// Private: announce to the caller only, once, remembered on the caller's findings of Rule.
	Private bool
	Rule    string
	Figures []taxsys.Figure // added to the payload
}

// pendingDeadlines lists what announceDeadlines considers for the open year y at today: the
// system's deadlines of the year, each with what the evaluation wants of it, and the
// Antragsveranlagung horizon (31.12. of year+4) of every earlier year not marked filed: the
// voluntary return for VZ 2022 is due by 31.12.2026. A prepayment notice the caller keeps private
// is not announced (that would show it in the household's list); the documents → tasks sync gives
// its owner the to-dos.
func (s *Service) pendingDeadlines(ctx context.Context, tx pgx.Tx, sys taxsys.System, y Year, wanted []taxsys.Wanted,
	today time.Time, rules region.DeadlineRules) ([]pendingDeadline, error) {
	out := yearPending(sys, y, wanted, rules)
	// The voluntary return's horizon of earlier years is German law the engine still applies here.
	for vz := today.Year() - 4; vz < y.Year; vz++ {
		ds := sys.Deadlines(vz, nil, rules)
		i := slices.IndexFunc(ds, func(d taxsys.Deadline) bool { return d.Kind == string(DeadlineVoluntary) })
		if i < 0 {
			continue
		}
		vol := deadlineFromSys(ds[i])
		if vol.Due.Before(today) || vol.Due.Sub(today) > DeadlineWindow {
			continue
		}
		key := fmt.Sprintf("%s:%d", DeadlineVoluntary, vz)
		done, err := voluntaryHandled(ctx, tx, vz, key)
		if err != nil {
			return nil, err
		}
		if !done {
			out = append(out, pendingDeadline{Deadline: vol, Year: vz, Key: key, Window: DeadlineWindow, Want: true})
		}
	}
	return out, nil
}

// yearPending are the system's deadlines of year y, each with what the evaluation wants of it:
// announced to the household, or privately to the caller when only private data calls for it.
func yearPending(sys taxsys.System, y Year, wanted []taxsys.Wanted, rules region.DeadlineRules) []pendingDeadline {
	var out []pendingDeadline
	for _, d := range sys.Deadlines(y.Year, deSettings(y), rules) {
		p := pendingDeadline{Deadline: deadlineFromSys(d), Year: y.Year, Key: d.Kind, Window: cmp.Or(d.Window, DeadlineWindow)}
		if i := slices.IndexFunc(wanted, func(w taxsys.Wanted) bool { return w.Kind == d.Kind && !w.Private }); i >= 0 {
			p.Want, p.Figures = true, wanted[i].Figures
		} else if i := slices.IndexFunc(wanted, func(w taxsys.Wanted) bool { return w.Kind == d.Kind && w.Private }); i >= 0 {
			p.Private, p.Rule, p.Figures = true, wanted[i].Rule, wanted[i].Figures
		}
		out = append(out, p)
	}
	return out
}

// sharedPrepayment reports whether a household-visible Vorauszahlungsbescheid sets prepayments
// for year. A failing documents source only skips the prepayment dates (logged), never the
// evaluation.
func (s *Service) sharedPrepayment(ctx context.Context, sc scope.Scope, year int) bool {
	src, ok := s.sources.Documents.(PrepaymentSource)
	if !ok || src == nil {
		return false
	}
	notices, err := src.PrepaymentNotices(ctx, sc)
	if err != nil {
		s.logger.WarnContext(ctx, "tax: prepayment notices unavailable", "err", err)
		return false
	}
	return slices.ContainsFunc(notices, func(n PrepaymentNotice) bool {
		return n.Visibility == scope.Household && slices.Contains(n.Years, year)
	})
}
