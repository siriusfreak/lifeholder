package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/calendar"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// calendarVacation is calendar.VacationCounters over payroll's wage summaries: the caller's own
// employments only (a wage summary of the spouse's shared payslips is left out, §9.80).
type calendarVacation struct{ wages payport.Wages }

var _ calendar.VacationCounters = calendarVacation{}

func (a calendarVacation) VacationCounters(ctx context.Context, s scope.Scope, year int) ([]calendar.VacationCounter, error) {
	ws, err := a.wages.AnnualWageSummary(ctx, s, year)
	if err != nil {
		return nil, err
	}
	var out []calendar.VacationCounter
	for _, w := range ws {
		if w.PersonID != s.UserID {
			continue
		}
		for m, t := range w.VacationCounters {
			out = append(out, calendar.VacationCounter{Employer: w.Employer, Month: m, Taken: t})
		}
	}
	slices.SortFunc(out, func(a, b calendar.VacationCounter) int {
		if a.Month != b.Month {
			return a.Month - b.Month
		}
		return strings.Compare(a.Employer, b.Employer)
	})
	return out, nil
}

// wireCalendar builds the calendar module. google is the mail module's Google connection (used with
// CapCalendar: calendar.events.readonly + calendar.app.created). proposals is the same
// agenttools.ProposalCreator the agent's other proposing tools use; nil leaves the
// propose_calendar_event tool out. The tax module gets Module.Service() as calendar/port.Workdays.
//
// Workday evidence (§9.73): mail's WorkdayMail (the owner's own coworking, travel and HR mails), the
// sealer for a time-off feed URL (a credential, sealed like the Google tokens), an outbound client
// for the feed that dials public addresses only, and the files of the generic upload endpoint. The
// time-off sources (calendar.TimeOffSource: the hibob and timeoff plugins, with the hosts a feed may
// be on) and a time-off session adapter (calendar.TimeOffSession) come from plugins, handed over in
// the component's Bind (bindCalendarSources), and so does the Calendar API (calendar.EventsLink,
// plugin gcalendar, bound to the module's Clients in Bind).
func wireCalendar(d wireDeps, google mailport.GoogleTokens, workdays mailport.WorkdayMail, proposals agenttools.ProposalCreator) (*calendar.Module, error) {
	cfg, err := calendar.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	ev := calendar.EvidenceDeps{Mail: workdays, HTTP: d.PublicHTTPClient(time.Minute)}
	if d.Sealer != nil {
		ev.Sealer = d.Sealer
	}
	if d.Uploads != nil {
		ev.Uploads = calendarUploads{u: d.Uploads}
	}
	return calendar.New(cfg, calendar.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Tokens: calendar.MailTokens(google),
		Clients: calendar.NewClients(), Proposals: proposals, Planner: d.Planner, Evidence: ev,
		Clock: clockFunc(d.Now), Logger: d.Logger})
}

// calendarUploads is calendar.Uploads over the generic upload endpoint's store (POST /api/uploads).
type calendarUploads struct{ u *plugin.UploadStore }

func (a calendarUploads) Take(ctx context.Context, sc scope.Scope, token string) (string, []byte, error) {
	up, err := a.u.Take(ctx, sc, token)
	if err != nil {
		return "", nil, err
	}
	return up.Name, up.Data, nil
}

// bindCalendarSources hands the calendar what plugins contributed (the component's Bind, ADR 0001
// §4): the time-off sources (calendar.TimeOffSource, each name once) and the time-off session
// adapter (calendar.TimeOffSession, one at most).
func bindCalendarSources(h *hostImpl) error {
	svc := need[*calendar.Module](h).Service()
	if err := svc.UseTimeOffSources(host.All[calendar.TimeOffSource](h)...); err != nil {
		return err
	}
	switch ss := host.Contributions[calendar.TimeOffSession](h); len(ss) {
	case 0:
	case 1:
		svc.UseTimeOffSession(ss[0].Value)
	default:
		return fmt.Errorf("calendar: units %s and %s both contribute a time-off session; one at most", ss[0].Unit, ss[1].Unit)
	}
	return nil
}
