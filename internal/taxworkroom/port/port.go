// Package port is what other modules may import from taxworkroom (§9.7, ARCH §4.3): the person's
// häusliches Arbeitszimmer setup of a year (ARCHITECTURE.md §9.74; tax_arbeitszimmer, private)
// and the Store the tax core reads and writes it through. The core keeps the comparison of the
// options (actual costs, Jahrespauschale, Tagespauschale) and its effect on the return.
package port

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store reads and writes the caller's own setups inside the caller's transaction (RLS keeps the
// rows to their owner).
type Store interface {
	// Setup reads the caller's setup of a year (nil: none).
	Setup(ctx context.Context, tx pgx.Tx, year int) (*Setup, error)
	// Put creates or replaces the caller's setup of s.Year.
	Put(ctx context.Context, tx pgx.Tx, sc scope.Scope, s Setup) error
	// Delete removes the caller's setup of a year; it reports whether there was one.
	Delete(ctx context.Context, tx pgx.Tx, year int) (bool, error)
}

// Mittelpunkt answers.
const (
	MittelpunktYes = "yes"
	MittelpunktNo  = "no"
)

// Cost kinds of a line.
const (
	KindRent        = "rent"        // Miete (Kaltmiete + Vorauszahlungen)
	KindNebenkosten = "nebenkosten" // Betriebskosten: Nachzahlung, Erstattung, other payments
	KindEnergy      = "energy"      // Strom, Gas, Heizung, Wasser
	KindHausrat     = "hausrat"     // Hausratversicherung
	KindCleaning    = "cleaning"    // Reinigung
	KindRenovation  = "renovation"  // Renovierung der ganzen Wohnung
	KindFurnishing  = "furnishing"  // Ausstattung des Zimmers (Lampen, Vorhänge, Boden): in full
	KindOther       = "other"
)

// Kinds are the cost kinds a typed cost may have.
var Kinds = []string{KindRent, KindNebenkosten, KindEnergy, KindHausrat, KindCleaning, KindRenovation,
	KindFurnishing, KindOther}

// Line sources.
const (
	SourceTransaction = "transaction"
	SourceStatement   = "statement"
	SourceInsurance   = "insurance"
	SourceManual      = "manual"
)

const (
	maxPeriods   = 4
	maxCosts     = 100
	maxOverrides = 500
	// DefaultSharedPct is SharedPctFor(2): half of a household account's booking is the person's in a
	// home of two adults (both usually rent jointly and pay from the joint account; BMF Rn. 19). The
	// person sets their own.
	DefaultSharedPct = 50
)

// SharedPctFor is the default share of a household account's bookings for one of adults living in the
// home (ADR 0008 §6): 100 / adults in whole percent, rounded down (one adult 100, two 50, three 33); no
// adult known counts as one.
func SharedPctFor(adults int) int {
	return 100 / max(adults, 1)
}

// Period is one stretch of months with one room in one flat (a move within the year is two).
type Period struct {
	FromMonth int             `json:"from_month"` // 1..12
	ToMonth   int             `json:"to_month"`   // FromMonth..12
	RoomM2    decimal.Decimal `json:"room_m2"`
	FlatM2    decimal.Decimal `json:"flat_m2"` // the whole living area including the room (Rn. 9)
	// LeaseID is the rent module's tenancy of the flat (optional). Once a period names one, only
	// the named tenancies' landlord bookings and statements count by default, each with its own
	// period's area share (a statement of the old flat paid after the move: the old ratio).
	LeaseID *uuid.UUID `json:"lease_id,omitempty"`
	Label   string     `json:"label,omitempty"`
}

// Ratio is the room's share of the flat.
func (p Period) Ratio() decimal.Decimal {
	if !p.FlatM2.IsPositive() {
		return decimal.Zero
	}
	return decimal.Min(decimal.NewFromInt(1), p.RoomM2.Div(p.FlatM2))
}

// Covers reports whether month m (1..12) lies in the period.
func (p Period) Covers(m int) bool { return m >= p.FromMonth && m <= p.ToMonth }

// Cost is a cost the person typed: Room costs are the room's alone (Ausstattung, its own
// renovation: in full, Rn. 7–8), the others are the flat's and count by the area share.
type Cost struct {
	ID          string          `json:"id"` // short key, unique in the setup
	Kind        string          `json:"kind"`
	Description string          `json:"description"`
	Amount      decimal.Decimal `json:"amount"` // negative: a refund
	PaidOn      *time.Time      `json:"paid_on,omitempty"`
	// ForMonth is the month (1..12) the payment is for, when it differs from the month it was paid
	// (March's rent paid in February): the line counts in that month's period. 0: the paid month.
	ForMonth int  `json:"for_month,omitempty"`
	Room     bool `json:"room"`
}

// Override is the person's decision on a found line (key "transaction:<id>", …).
type Override struct {
	Key     string `json:"key"`
	Include bool   `json:"include"`
}

// Setup is one person's Arbeitszimmer setup of a year (tax_arbeitszimmer, private).
type Setup struct {
	Year    int      `json:"year"`
	Periods []Period `json:"periods"`
	// The questionnaire: nil = not answered.
	ExclusiveUse *bool  `json:"exclusive_use"` // used (almost) only for work, private use < 10 % (Rn. 3)
	NotPassage   *bool  `json:"not_passage"`   // a room of its own, not a Durchgangszimmer or an Arbeitsecke (Rn. 4)
	SameWork     *bool  `json:"same_work"`     // the same kind of work at home and at the office (Rn. 14)
	Mittelpunkt  string `json:"mittelpunkt"`   // yes | no | "" (unsure)
	// SharedPct is the person's part of household-account bookings in percent (Rn. 19).
	SharedPct int        `json:"shared_pct"`
	Costs     []Cost     `json:"costs"`
	Overrides []Override `json:"overrides"`
}

// NewSetupFor is an empty setup of a year with the defaults for a home of adults (the household's adult
// persons, identity's port.People.Adults).
func NewSetupFor(year, adults int) Setup {
	return Setup{Year: year, SharedPct: SharedPctFor(adults), Periods: []Period{}, Costs: []Cost{},
		Overrides: []Override{}}
}

// NewSetup is an empty setup of a year with the defaults of a home of two adults (DefaultSharedPct).
// Deprecated: NewSetupFor with the household's adults; the tax core's callers move with the tax units
// (T8), which read the household's persons.
func NewSetup(year int) Setup { return NewSetupFor(year, 2) }

// Validate normalises and checks a setup.
func (s *Setup) Validate() error {
	if len(s.Periods) > maxPeriods || len(s.Costs) > maxCosts || len(s.Overrides) > maxOverrides {
		return fmt.Errorf("%w: too many periods, costs or overrides", taxport.ErrInvalid)
	}
	if s.Mittelpunkt != "" && s.Mittelpunkt != MittelpunktYes && s.Mittelpunkt != MittelpunktNo {
		return fmt.Errorf("%w: mittelpunkt", taxport.ErrInvalid)
	}
	if s.SharedPct < 0 || s.SharedPct > 100 {
		return fmt.Errorf("%w: shared_pct", taxport.ErrInvalid)
	}
	slices.SortFunc(s.Periods, func(a, b Period) int { return a.FromMonth - b.FromMonth })
	thousand := decimal.NewFromInt(1000)
	for i, p := range s.Periods {
		switch {
		case p.FromMonth < 1 || p.ToMonth > 12 || p.ToMonth < p.FromMonth:
			return fmt.Errorf("%w: period months", taxport.ErrInvalid)
		case i > 0 && p.FromMonth <= s.Periods[i-1].ToMonth:
			return fmt.Errorf("%w: periods overlap", taxport.ErrInvalid)
		case !p.RoomM2.IsPositive() || !p.FlatM2.IsPositive() || p.FlatM2.GreaterThan(thousand) ||
			p.RoomM2.GreaterThan(p.FlatM2):
			return fmt.Errorf("%w: room and flat m² (room ≤ flat ≤ 1000)", taxport.ErrInvalid)
		case len(p.Label) > 100:
			return fmt.Errorf("%w: period label", taxport.ErrInvalid)
		}
		s.Periods[i].RoomM2, s.Periods[i].FlatM2 = p.RoomM2.Round(2), p.FlatM2.Round(2)
	}
	ids := map[string]bool{}
	limit := decimal.NewFromInt(100000)
	for i, c := range s.Costs {
		switch {
		case c.ID == "" || len(c.ID) > 40 || ids[c.ID]:
			return fmt.Errorf("%w: cost id", taxport.ErrInvalid)
		case !slices.Contains(Kinds, c.Kind):
			return fmt.Errorf("%w: cost kind", taxport.ErrInvalid)
		case strings.TrimSpace(c.Description) == "" || len(c.Description) > 200:
			return fmt.Errorf("%w: cost description", taxport.ErrInvalid)
		case c.Amount.IsZero() || c.Amount.Abs().GreaterThan(limit):
			return fmt.Errorf("%w: cost amount", taxport.ErrInvalid)
		case c.PaidOn != nil && c.PaidOn.Year() != s.Year:
			return fmt.Errorf("%w: a cost counts in the year it was paid (Abflussprinzip)", taxport.ErrInvalid)
		case c.ForMonth < 0 || c.ForMonth > 12 || (c.ForMonth > 0 && c.PaidOn == nil):
			return fmt.Errorf("%w: for_month (1..12, with paid_on)", taxport.ErrInvalid)
		}
		ids[c.ID] = true
		s.Costs[i].Amount = c.Amount.Round(2)
		if c.Kind == KindFurnishing {
			s.Costs[i].Room = true
		}
	}
	seen := map[string]bool{}
	out := s.Overrides[:0]
	for _, o := range s.Overrides {
		if !keyPattern(o.Key) {
			return fmt.Errorf("%w: override key", taxport.ErrInvalid)
		}
		if !seen[o.Key] {
			seen[o.Key] = true
			out = append(out, o)
		}
	}
	s.Overrides = out
	return nil
}

func keyPattern(k string) bool {
	src, id, ok := strings.Cut(k, ":")
	if !ok {
		return false
	}
	switch src {
	case SourceTransaction, SourceStatement, SourceInsurance:
		_, err := uuid.Parse(id)
		return err == nil
	}
	return false
}

// Normalise gives empty lists instead of nil (stable JSON for plans and their digests).
func (s *Setup) Normalise() {
	if s.Periods == nil {
		s.Periods = []Period{}
	}
	if s.Costs == nil {
		s.Costs = []Cost{}
	}
	if s.Overrides == nil {
		s.Overrides = []Override{}
	}
}

// LinkedLeases are the tenancies the setup's periods name.
func (s *Setup) LinkedLeases() map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, p := range s.Periods {
		if p.LeaseID != nil {
			out[*p.LeaseID] = true
		}
	}
	return out
}

// ActionSet is the action kind of plan_arbeitszimmer: store (or delete) the proposal owner's setup.
const ActionSet = "tax.arbeitszimmer_set"

// SetParams are the action's parameters: the whole new setup (nil: delete) and the digest of the
// row it was planned on (Base): applying refuses when the row changed since (another plan applied,
// an edit in the app), so a plan never overwrites what it did not see.
type SetParams struct {
	Year  int    `json:"year"`
	Setup *Setup `json:"setup"`
	Base  string `json:"base"`
}

// SetResult is what the action did; Revert reads it.
type SetResult struct {
	Changes []SetChange `json:"changes"`
}

// SetChange is the one row's change.
type SetChange struct {
	Year    int    `json:"year"`
	Before  *Setup `json:"before"`
	After   *Setup `json:"after"`
	Outcome string `json:"outcome"` // changed, unchanged
}

// JSON is a setup's normalised form ("null" for none).
func JSON(s *Setup) []byte {
	if s == nil {
		return []byte("null")
	}
	c := *s
	c.Normalise()
	b, _ := json.Marshal(c)
	return b
}

// Digest is the digest of a setup's normalised form (JSON).
func Digest(s *Setup) string {
	sum := sha256.Sum256(JSON(s))
	return hex.EncodeToString(sum[:])
}
