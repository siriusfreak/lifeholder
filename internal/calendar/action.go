package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ActionCreateEvent is the only way lifeholder writes to Google Calendar (§9.10): a proposal of
// this kind, approved by the person, puts an all-day entry into their app-created "Lifeholder"
// calendar.
const ActionCreateEvent = "calendar.create_event"

// CreateEventParams are the action's params (also the agent tool's arguments).
type CreateEventParams struct {
	Title       string `json:"title" jsonschema:"what the entry says, e.g. a deadline"`
	Date        string `json:"date" jsonschema:"day of the entry, YYYY-MM-DD"`
	EndDate     string `json:"end_date,omitempty" jsonschema:"last day for an entry spanning several days, YYYY-MM-DD"`
	Description string `json:"description,omitempty" jsonschema:"optional details"`
}

const createEventSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title", "date"],
  "properties": {
    "title": {"type": "string", "minLength": 1, "maxLength": 200},
    "date": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
    "end_date": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
    "description": {"type": "string", "maxLength": 2000}
  }
}`

// parse validates the params beyond the schema: real dates, end not before start, at most a year.
func (p CreateEventParams) parse() (NewEvent, error) {
	title := strings.TrimSpace(p.Title)
	if title == "" || len([]rune(title)) > 200 || len([]rune(p.Description)) > 2000 {
		return NewEvent{}, fmt.Errorf("%w: title or description", ErrInvalid)
	}
	start, err := time.Parse(time.DateOnly, p.Date)
	if err != nil {
		return NewEvent{}, fmt.Errorf("%w: date", ErrInvalid)
	}
	last := start
	if p.EndDate != "" {
		if last, err = time.Parse(time.DateOnly, p.EndDate); err != nil || last.Before(start) || last.Sub(start) > 366*24*time.Hour {
			return NewEvent{}, fmt.Errorf("%w: end date", ErrInvalid)
		}
	}
	return NewEvent{Summary: title, Description: p.Description, Start: start, End: last.AddDate(0, 0, 1)}, nil
}

// CreateEventResult is stored on the proposal and used by Revert.
type CreateEventResult struct {
	CalendarID string `json:"calendar_id"`
	EventID    string `json:"event_id"`
}

// CreateEventAction implements actions.Action.
type CreateEventAction struct {
	db      DB
	tokens  TokenProvider
	clients ClientFactory
}

var _ actions.Action = (*CreateEventAction)(nil)

// NewCreateEventAction builds the action.
func NewCreateEventAction(db DB, tokens TokenProvider, clients ClientFactory) *CreateEventAction {
	return &CreateEventAction{db: db, tokens: tokens, clients: clients}
}

// Kind implements actions.Action.
func (a *CreateEventAction) Kind() string { return ActionCreateEvent }

// BaseRisk implements actions.RiskClasser: the event lands in Google Calendar (an effect outside
// lifeholder; invitations a revert cannot recall).
func (*CreateEventAction) BaseRisk() actions.Risk { return actions.RiskX }

// NotUndone implements actions.NotUndoer.
func (*CreateEventAction) NotUndone() []string { return []string{"calendar_notifications"} }

// DiffSpec implements actions.DiffSpecer.
func (*CreateEventAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "calendar_event"}
}

// ParamsSchema implements actions.Action.
func (a *CreateEventAction) ParamsSchema() json.RawMessage { return json.RawMessage(createEventSchema) }

// Execute implements actions.Action. It is idempotent by the proposal id, stored on the event as a
// private extended property: a retry finds the event instead of adding a second one.
func (a *CreateEventAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	out, err := a.execute(ctx, run)
	return out, failureClass(err)
}

// failureClass names why an entry could not be made in words the decision card translates
// (calendar_not_connected, calendar_needs_reauth, calendar_not_configured); the stored class of a
// failed decision is otherwise only an error type.
func failureClass(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNeedsReauth):
		return jobs.Safe("calendar_needs_reauth", err)
	case errors.Is(err, ErrNotConnected):
		return jobs.Safe("calendar_not_connected", err)
	case errors.Is(err, ErrNotConfigured):
		return jobs.Safe("calendar_not_configured", err)
	}
	return err
}

func (a *CreateEventAction) execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p CreateEventParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	ev, err := p.parse()
	if err != nil {
		return nil, err
	}
	ev.LHID = run.ProposalID.String()
	client, err := a.client(ctx, run.Scope)
	if err != nil {
		return nil, err
	}
	calID, err := a.lifeholderCalendar(ctx, run.Scope, client)
	if err != nil {
		return nil, err
	}
	eventID, found, err := client.FindEvent(ctx, calID, ev.LHID)
	if err != nil {
		return nil, err
	}
	if !found {
		if eventID, err = client.InsertEvent(ctx, calID, ev); err != nil {
			return nil, err
		}
	}
	return json.Marshal(CreateEventResult{CalendarID: calID, EventID: eventID})
}

// Revert implements actions.Action: the entry is deleted (already gone is fine).
func (a *CreateEventAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r CreateEventResult
	if err := json.Unmarshal(result, &r); err != nil || r.CalendarID == "" || r.EventID == "" {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	client, err := a.client(ctx, run.Scope)
	if err != nil {
		return err
	}
	return client.DeleteEvent(ctx, r.CalendarID, r.EventID)
}

func (a *CreateEventAction) client(ctx context.Context, sc scope.Scope) (Client, error) {
	ts, err := a.tokens.TokenSource(ctx, sc)
	if err != nil {
		return nil, err
	}
	return a.clients.Client(ctx, ts)
}

// lifeholderCalendar returns the person's Lifeholder calendar, creating it on first use. Its id is
// committed in its own transaction right away, so a failure later in the action does not lose it
// and a retry does not create a second calendar.
func (a *CreateEventAction) lifeholderCalendar(ctx context.Context, sc scope.Scope, c Client) (string, error) {
	var id string
	err := a.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := ensureSettings(ctx, tx, sc)
		if err != nil {
			return err
		}
		if r.LifeholderCalendar != nil {
			id = *r.LifeholderCalendar
			return nil
		}
		if id, err = c.CreateCalendar(ctx, LifeholderCalendarName, Berlin.String()); err != nil {
			return err
		}
		return setLifeholderCalendar(ctx, tx, r.ID, id)
	})
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("calendar: no Lifeholder calendar id")
	}
	return id, nil
}
