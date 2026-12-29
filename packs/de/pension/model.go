package pension

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Statement kinds.
const (
	KindInfo     = "renteninformation"
	KindAuskunft = "rentenauskunft"
	KindVerlauf  = "versicherungsverlauf"
)

// Statement statuses.
const (
	StatusParsed    = "parsed"
	StatusReview    = "review"
	StatusManual    = "manual"
	StatusDismissed = "dismissed"
)

// Period kinds of the Versicherungsverlauf.
const (
	PeriodContribution = "contribution"
	PeriodCredit       = "credit"
	PeriodChild        = "child"
	PeriodUnemployment = "unemployment"
	PeriodSchool       = "school"
	PeriodIllness      = "illness"
	PeriodForeign      = "foreign"
	PeriodGap          = "gap"
	PeriodOther        = "other"
)

// Product kinds and sources.
const (
	ProductBAV     = "bav"
	ProductRiester = "riester"
	ProductRuerup  = "ruerup"
	ProductPrivate = "private"
	ProductOther   = "other"

	SourceRegister = "register"
	SourcePayroll  = "payroll"
	SourceManual   = "manual"
)

// Profile is the person's settings.
type Profile struct {
	BirthDate        *time.Time
	RetirementOn     *time.Time
	TargetMode       string // share | amount
	TargetShare      decimal.Decimal
	TargetAmount     *decimal.Decimal
	FutureMode       string // auto | statement | payroll | manual | none
	FutureEP         *decimal.Decimal
	ForeignCountries []string
	ForeignReported  bool
	InfoReminder     bool
	Saved            bool

	kontenSeq int
	kontenSig string
}

// DefaultProfile is the profile before the person saves one.
func DefaultProfile() Profile {
	return Profile{TargetMode: "share", TargetShare: d("0.8"), FutureMode: "auto", ForeignCountries: []string{},
		InfoReminder: true}
}

// Contribution is one year of the statement's «Beitragszahlungen» table.
type Contribution struct {
	Year     int             `json:"year"`
	Employee decimal.Decimal `json:"employee"`
	Employer decimal.Decimal `json:"employer"`
}

// Period is one Versicherungsverlauf row.
type Period struct {
	From, To time.Time
	Kind     string
	Label    string
	Earnings *decimal.Decimal
	Country  string
}

// Statement is one DRV statement.
type Statement struct {
	ID            uuid.UUID
	DocumentID    *uuid.UUID
	Kind          string
	IssuedOn      time.Time
	Entitlement   *decimal.Decimal
	Projected     *decimal.Decimal
	Disability    *decimal.Decimal
	Entgeltpunkte *decimal.Decimal
	RetirementOn  *time.Time
	BirthHint     *time.Time
	Contributions []Contribution
	Status        string
	Edited        bool
	ParserVersion int
	Periods       []Period
	CreatedAt     time.Time

	// otherPerson is set on read (markOtherPerson): the Versicherungsnummer's birth date differs from
	// the person's, so the letter is most likely the spouse's, uploaded by this person.
	otherPerson bool
}

// counts says whether the statement takes part in the track and the projection.
func (s Statement) counts() bool { return s.Status != StatusDismissed && !s.otherPerson }

// markOtherPerson flags the statements whose birth date (read from the Versicherungsnummer) differs
// from the person's: the profile's birth date, else the one most statements carry (ties: the oldest
// letter's). A flagged statement shows as «review» and stays out of the track, the gap check and the
// projection until the person dismisses it or confirms it by saving its values (Edited).
func markOtherPerson(birth *time.Time, sts []Statement) {
	ref := birth
	if ref == nil {
		votes := map[time.Time]int{}
		first := map[time.Time]time.Time{}
		for _, s := range sts {
			if s.Status == StatusDismissed || s.BirthHint == nil {
				continue
			}
			b := civil(*s.BirthHint)
			votes[b]++
			if f, ok := first[b]; !ok || s.IssuedOn.Before(f) {
				first[b] = s.IssuedOn
			}
		}
		var best *time.Time
		for b, n := range votes {
			if best == nil || n > votes[*best] || (n == votes[*best] && first[b].Before(first[*best])) {
				bb := b
				best = &bb
			}
		}
		ref = best
	}
	if ref == nil {
		return
	}
	for i := range sts {
		s := &sts[i]
		if s.Edited || s.Status == StatusManual || s.Status == StatusDismissed || s.BirthHint == nil {
			continue
		}
		if !civil(*s.BirthHint).Equal(civil(*ref)) {
			s.otherPerson, s.Status = true, StatusReview
		}
	}
}

// Product is a bAV / Riester / Rürup / private pension product.
type Product struct {
	ID                  uuid.UUID
	Kind                string
	Name                string
	Provider            string
	Source              string
	SourceRef           string
	MonthlyContribution *decimal.Decimal
	ExpectedMonthly     *decimal.Decimal
	Capital             *decimal.Decimal
	AsOf                *time.Time
	Status              string
}

// userOwned says whether the person put something of their own into a detected product (the
// provider's Standmitteilung values, or a dismissal); such a row is never deleted by a sync.
func (p Product) userOwned() bool {
	return p.ExpectedMonthly != nil || p.Capital != nil || p.AsOf != nil || p.Status == StatusDismissed
}

func validProductKind(k string) bool {
	switch k {
	case ProductBAV, ProductRiester, ProductRuerup, ProductPrivate, ProductOther:
		return true
	}
	return false
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}

func monthOf(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }
