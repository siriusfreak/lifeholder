package taxsys

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Deadline is one dated deadline of a tax year.
type Deadline struct {
	Kind   string    // system vocabulary ("filing", "vz_q1"); the announcement's deadline_kind
	Due    time.Time // a calendar day as UTC midnight
	Source Source
	// Listed deadlines are the year's own list (the overview, the parameters page); the others are
	// only announced when an evaluation wants them (application and payment dates).
	Listed bool
	// Window is how long before Due the engine announces it (0 = the engine's default).
	Window time.Duration
}

// Wanted asks the engine to announce a deadline kind of the evaluated year once it is inside its
// window. The engine dedupes per year and kind (tax_years.announced_deadlines).
type Wanted struct {
	Kind string
	// Private: the deadline follows from data the household may not see. It is announced to the
	// viewer only, once, and remembered on the viewer's private findings of Rule.
	Private bool
	Rule    string
	// Figures are added to the announcement's payload in this order (DE basisrente: room_eur,
	// effect_eur).
	Figures []Figure
}

// Figure is a whole-number figure of an announcement's payload.
type Figure struct {
	Key   string
	Value int64
}

// Notice is a tax office's notice: an assessment or a prepayment notice.
type Notice struct {
	ID         uuid.UUID
	DocumentID uuid.UUID // the scanned or downloaded document (uuid.Nil = none)
	Kind       string    // assessment | prepayment
	TaxYear    int
	IssuedOn   *time.Time // the date on the notice
	// ServedOn is when the notice counts as served (DE Bekanntgabe; nil = IssuedOn).
	ServedOn *time.Time
	// Instalments are the prepayments it sets, as printed (Amount > 0 due).
	Instalments []Instalment
}

// Instalment is one prepayment or refund a notice makes due.
type Instalment struct {
	Notice uuid.UUID // the notice that makes it due (uuid.Nil = as printed on its own notice)
	Year   int       // the tax year it belongs to
	Due    time.Time
	Amount decimal.Decimal // > 0 due, < 0 refunded
}
