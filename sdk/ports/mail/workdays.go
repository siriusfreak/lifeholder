package mail

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Workday signal kinds (ARCHITECTURE.md §9.73): what one mail of the caller's own mailbox says about
// where they worked on some days.
const (
	// WorkdayOffice: a coworking or office booking or check-in (a desk booking, a check-in, a guest
	// registration, a day pass) for a day.
	WorkdayOffice = "office"
	// WorkdayBusinessTrip: a travel booking (flight, train, hotel) for a business trip, with the
	// destination; forwarded bookings count as business trips unless the mail says otherwise.
	WorkdayBusinessTrip = "business_trip"
	// WorkdayVacation and WorkdaySick: an HR system's approved time off (HiBob notifications).
	WorkdayVacation = "vacation"
	WorkdaySick     = "sick"
	// WorkdayRevoke: an HR system's notice that time off was cancelled or withdrawn. It marks no day;
	// it removes an approval (vacation, sick or trip from an HR notice) of days within its range that
	// an earlier mail (by At) gave.
	WorkdayRevoke = "revoke"
)

// WorkdaySignal is one mail's evidence. Mail is strictly private (§9.11): only the id, the kind,
// the days, the mail's time, a trip's destination city and country and the sender's domain cross the boundary, never
// the subject, the sender address or the text. A forwarded mail is dated and attributed by its
// forwarded header block, not by the forward.
type WorkdaySignal struct {
	EmailID uuid.UUID
	// Part is the inner message (an attached .eml/.msg, §9.85) the signal was read from: "" = the
	// mail itself; one mail with several attached bookings has one signal per message.
	Part string
	Kind string
	// From and To are the first and last day (dates, inclusive).
	From, To time.Time
	// HalfDay: half a day of time off.
	HalfDay bool
	// Place is a city the mail names for the day or the trip's destination ("" when none).
	Place string
	// Country is the trip destination's ISO 3166-1 alpha-2 code ("" when not known).
	Country string
	// Provider is the (original) sender's domain, e.g. "office.example".
	Provider  string
	Forwarded bool
	// Method is "rule" (deterministic) or "llm" (mail_workday_trip.v1).
	Method string
	// At is when the mail was sent (a forwarded one: its header block's day, else the forward's time);
	// it orders an approval and a revoke of the same days.
	At time.Time
}

// WorkdayMail reads the caller's own mail-derived workday evidence overlapping [from, to).
type WorkdayMail interface {
	WorkdaySignals(ctx context.Context, s scope.Scope, from, to time.Time) ([]WorkdaySignal, error)
}

// TripReimbursement is what an employer's travel expense statement in the caller's own mail
// (Reiseübersicht «abgerechnet», Reisekostenabrechnung; often forwarded as an attached message,
// §9.85) says: the trip's days and destination and the amount reimbursed tax-free (§3 Nr. 16 EStG).
// Mail is private (§9.11): only the email id, the days, the place, the amount and its currency
// cross the boundary, never the subject, the sender or the text.
type TripReimbursement struct {
	EmailID uuid.UUID
	// Part is the inner message the statement was read from ("" = the mail itself).
	Part string
	// From and To are the trip's first and last day (dates, inclusive).
	From, To time.Time
	Place    string
	Country  string
	// Amount is the reimbursed amount, a decimal string ("123.45").
	Amount   string
	Currency string // ISO 4217; "" = not stated
}

// TripReimbursementMail reads the caller's own travel expense statements whose trip overlaps
// [from, to).
type TripReimbursementMail interface {
	TripReimbursements(ctx context.Context, s scope.Scope, from, to time.Time) ([]TripReimbursement, error)
}
