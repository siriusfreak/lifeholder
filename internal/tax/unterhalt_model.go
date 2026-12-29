package tax

import (
	"context"

	"github.com/jackc/pgx/v5"

	unterhaltport "github.com/siriusfreak/lifeholder/internal/taxunterhalt/port"
)

// Unterhalt register (roadmap #6 / T14, ARCHITECTURE.md §9.35): persons the owner supports, the
// transfers detected on the owner's own accounts, the per-year facts the owner states, and the
// result of the §33a Abs. 1 calculation. Every row is private to its owner (a CHECK in the
// migration): the spouse never sees, counts or infers them. Only the owner moves the deductible
// amount into the joint return (AcceptUnterhalt), as one household tax item without the
// recipient's name or the transfers.

// CatUnterhalt is the item category of an accepted §33a Abs. 1 amount (Anlage Unterhalt). Its family
// "ag" (außergewöhnliche Belastungen) keeps it out of the other families' payment dedupe.
const CatUnterhalt Category = "ag.unterhalt"

// FormUnterhalt is Anlage Unterhalt.
const FormUnterhalt Form = "Unterhalt"

func init() {
	Categories = append(Categories, CatUnterhalt)
	Forms = append(Forms, FormUnterhalt)
}

// The register's records are taxunterhalt's (taxunterhalt/port): the core reads and writes them
// through port.Store and keeps the calculation, the rules and the accepted items.
type (
	Relation           = unterhaltport.Relation
	Exemption          = unterhaltport.Exemption
	IncomeKind         = unterhaltport.IncomeKind
	UnterhaltRecipient = unterhaltport.UnterhaltRecipient
	UnterhaltYear      = unterhaltport.UnterhaltYear
	UnterhaltPayment   = unterhaltport.UnterhaltPayment
	UnterhaltSettings  = unterhaltport.UnterhaltSettings
	Donation           = unterhaltport.Donation
	UnterhaltFacts     = unterhaltport.UnterhaltFacts
)

const (
	RelUnknown          = unterhaltport.RelUnknown
	RelParent           = unterhaltport.RelParent
	RelGrandparent      = unterhaltport.RelGrandparent
	RelChild            = unterhaltport.RelChild
	RelGrandchild       = unterhaltport.RelGrandchild
	RelParentInLaw      = unterhaltport.RelParentInLaw
	RelGrandparentInLaw = unterhaltport.RelGrandparentInLaw
	RelSibling          = unterhaltport.RelSibling
	RelOther            = unterhaltport.RelOther
	ExemptNone          = unterhaltport.ExemptNone
	ExemptDisability    = unterhaltport.ExemptDisability
	ExemptIllness       = unterhaltport.ExemptIllness
	ExemptChildcare     = unterhaltport.ExemptChildcare
	ExemptStudy         = unterhaltport.ExemptStudy
	ExemptCare          = unterhaltport.ExemptCare
	IncomeNone          = unterhaltport.IncomeNone
	IncomePension       = unterhaltport.IncomePension
	IncomeWages         = unterhaltport.IncomeWages
	IncomeBusiness      = unterhaltport.IncomeBusiness
	IncomeOther         = unterhaltport.IncomeOther
	ChannelBank         = unterhaltport.ChannelBank
	ChannelRemittance   = unterhaltport.ChannelRemittance
	ChannelCash         = unterhaltport.ChannelCash
	ChannelEWallet      = unterhaltport.ChannelEWallet
	RecipientCandidate  = unterhaltport.RecipientCandidate
	RecipientConfirmed  = unterhaltport.RecipientConfirmed
	RecipientDismissed  = unterhaltport.RecipientDismissed
	DonationDetected    = unterhaltport.DonationDetected
	DonationDismissed   = unterhaltport.DonationDismissed
)

var (
	Relations = unterhaltport.Relations
)

var (
	yearBounds   = unterhaltport.YearBounds
	validChannel = unterhaltport.ValidChannel
)

// WithUnterhalt wires taxunterhalt's store of the register; u is required (main wires it).
func (s *Service) WithUnterhalt(u unterhaltport.Store) *Service {
	if u == nil {
		panic("tax: WithUnterhalt(nil)")
	}
	s.unterhalt = u
	return s
}

// unterhaltFacts reads the caller's register for a snapshot (empty when taxunterhalt is not wired).
func (s *Service) unterhaltFacts(ctx context.Context, tx pgx.Tx, year int) (UnterhaltFacts, error) {
	if s.unterhalt == nil {
		return UnterhaltFacts{Settings: UnterhaltSettings{Year: year}}, nil
	}
	return s.unterhalt.Facts(ctx, tx, year)
}
