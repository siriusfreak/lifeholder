package calendar

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/calendar/port"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// WorkdayStatsInput is the workday_stats tool's argument.
type WorkdayStatsInput struct {
	Year int `json:"year" jsonschema:"calendar year, e.g. 2025"`
}

// WorkdayStatsOutput is what the agent sees.
type WorkdayStatsOutput struct {
	Year             int    `json:"year"`
	Through          string `json:"through" jsonschema:"last counted day, YYYY-MM-DD"`
	Configured       bool   `json:"configured" jsonschema:"false: the person never set office days, counts follow defaults"`
	OfficeDays       int    `json:"office_days"`
	HomeOfficeDays   int    `json:"home_office_days" jsonschema:"days earning the Homeoffice-Tagespauschale, before the 210-day cap"`
	BusinessTripDays int    `json:"business_trip_days"`
	VacationDays     int    `json:"vacation_days"`
	SickDays         int    `json:"sick_days"`
	HolidayDays      int    `json:"holiday_days"`
	DistanceKm       string `json:"distance_km" jsonschema:"one-way distance to the first workplace"`
	CommuteKm        string `json:"commute_km" jsonschema:"office days times distance"`
	ConflictDays     int    `json:"conflict_days" jsonschema:"days with both a trip (office or business trip) and home office in the calendar"`
	Trips            int    `json:"trips" jsonschema:"number of business trips (runs of consecutive trip days)"`
}

// NewWorkdayStatsTool builds the read-only workday_stats tool: the caller's own counts only.
func NewWorkdayStatsTool(w port.Workdays) (agenttools.Tool, error) {
	return agenttools.NewFunc("workday_stats",
		"Counts the user's office, home-office, business-trip, vacation and sick days of a year from their Google "+
			"Calendar, Berlin public holidays and their corrections (for Entfernungspauschale and Homeoffice-Pauschale).",
		func(ctx context.Context, s scope.Scope, in WorkdayStatsInput) (WorkdayStatsOutput, error) {
			st, err := w.WorkdayStats(ctx, s, in.Year)
			if err != nil {
				return WorkdayStatsOutput{}, err
			}
			return WorkdayStatsOutput{Year: st.Year, Through: st.Through.Format("2006-01-02"), Configured: st.Configured,
				OfficeDays: st.OfficeDays, HomeOfficeDays: st.HomeOfficeDays, BusinessTripDays: st.BusinessTripDays,
				VacationDays: st.VacationDays, SickDays: st.SickDays, HolidayDays: st.HolidayDays,
				DistanceKm: st.DistanceKm.String(), CommuteKm: st.CommuteKm.String(), ConflictDays: st.ConflictDays,
				Trips: len(st.Trips)}, nil
		})
}

// NewProposeEventTool builds the mutating propose_calendar_event tool: it only creates a
// calendar.create_event proposal the user approves in the app.
func NewProposeEventTool(db DB, creator agenttools.ProposalCreator) (agenttools.Tool, error) {
	return agenttools.NewProposing("propose_calendar_event",
		"Proposes an all-day entry (a deadline or a task) in the user's own \"Lifeholder\" Google calendar. "+
			"Nothing is written until the user approves the proposal in the app.",
		ActionCreateEvent, creator,
		func(ctx context.Context, s scope.Scope, in CreateEventParams) (string, error) {
			ev, err := in.parse()
			if err != nil {
				return "", err
			}
			locale := "en"
			if err := db.InScope(ctx, s, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale)
			}); err != nil {
				return "", err
			}
			return describeEvent(locale, ev), nil
		})
}

func describeEvent(locale string, ev NewEvent) string {
	last := ev.End.AddDate(0, 0, -1)
	when := ev.Start.Format("02.01.2006")
	if !last.Equal(ev.Start) {
		when += "–" + last.Format("02.01.2006")
	}
	if locale != "ru" {
		return fmt.Sprintf("Add “%s” on %s to the Lifeholder calendar", ev.Summary, when)
	}
	return fmt.Sprintf("Добавить «%s» на %s в календарь Lifeholder", ev.Summary, when)
}
