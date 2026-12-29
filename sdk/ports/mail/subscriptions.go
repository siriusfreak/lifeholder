package mail

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Signal kinds: what a mail says about a subscription.
const (
	SignalConfirmation = "confirmation" // «Ihr Abo ist aktiv», «Vertragsbestätigung», «Welcome to Premium»
	SignalTrialEnd     = "trial_end"    // «Ihr Probemonat endet am …», «your free trial ends»
	SignalPriceChange  = "price_change" // «Preisanpassung», «neuer Preis ab …»
	SignalCancellation = "cancellation" // «Kündigungsbestätigung», «subscription cancelled»
	SignalRenewal      = "renewal"      // «verlängert sich automatisch am …», «renews on»
)

// SubscriptionSignal is one email of the caller's mailbox that reads like news about a
// subscription. Mail is strictly private (§9.11): signals are only ever the caller's own and the
// subscriptions module keeps them private.
type SubscriptionSignal struct {
	EmailID uuid.UUID
	Kind    string
	// Sender is the From display name (else the address domain); Merchant is the mail
	// extraction's merchant when the classifier found one.
	Sender       string
	SenderDomain string
	Merchant     string
	Subject      string
	ReceivedAt   time.Time
	// Amount is a price the text states next to the signal words (the new price of a price
	// change); nil when none.
	Amount *decimal.Decimal
	// EffectiveOn is the date the text gives (trial end, price change, renewal, the promo's last
	// day); nil when none.
	EffectiveOn *time.Time
	// Promo is what a promo_end signal read (ReadPromo); nil for other kinds. Amount is then the
	// promo price.
	Promo *Promo
}

// SignalFilter narrows the scan.
type SignalFilter struct {
	// Since is the first day of mail to scan; zero = all.
	Since time.Time
}

// EmailText is the text of one of the caller's emails (for the contract-terms extraction).
type EmailText struct {
	Subject string
	Text    string
}

// ErrEmailNotFound: no such email in the caller's own mailbox.
var ErrEmailNotFound = errors.New("mail: email not found")

// SubscriptionMail is what mail offers the subscriptions module: subscription news found in the
// caller's own mailbox, and the text of one email for the contract-terms extraction.
type SubscriptionMail interface {
	SubscriptionSignals(ctx context.Context, s scope.Scope, f SignalFilter) ([]SubscriptionSignal, error)
	EmailText(ctx context.Context, s scope.Scope, emailID uuid.UUID) (EmailText, error)
}
