package subscriptions

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The cancellation letter is the household's consumer-contract law's (contractlaw.Law, ADR 0004 §5):
// in the law's legal language (the company reads it; the German Kündigung is
// packs/de/regimes/contracts), built from the subscription's terms, numbers and the company's
// address; the UI around it is in the reader's locale. Nothing is stored or sent: the person prints
// it (or saves it as PDF), sends it and records that with MarkCancellationSent. Without a law there
// is no letter.

// Reasons for a cancellation.
const (
	ReasonOrdinary      = contractlaw.ReasonOrdinary      // to the next possible end
	ReasonPriceIncrease = contractlaw.ReasonPriceIncrease // after a price increase
	ReasonMove          = contractlaw.ReasonMove          // moving house
)

// LetterInput is what the person adds to the letter.
type LetterInput = contractlaw.LetterInput

// Letter is a cancellation letter ready to print.
type Letter = contractlaw.Letter

// CancellationLetter builds the letter for a subscription the caller sees, under the household's
// consumer-contract law (none: invalid input, there is no letter to write).
func (s *Service) CancellationLetter(ctx context.Context, sc scope.Scope, id uuid.UUID, in LetterInput) (Letter, error) {
	if in.Reason == "" {
		in.Reason = ReasonOrdinary
	}
	if in.Reason != ReasonOrdinary && in.Reason != ReasonPriceIncrease && in.Reason != ReasonMove ||
		len([]rune(in.SenderName)) > 120 || len([]rune(in.SenderAddress)) > 400 || len([]rune(in.Place)) > 80 {
		return Letter{}, fmt.Errorf("%w: letter", ErrInvalid)
	}
	law := s.contractLaw(ctx, sc)
	if law == nil {
		return Letter{}, fmt.Errorf("%w: no cancellation letter without a contract law for the household's country", ErrInvalid)
	}
	var x Subscription
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		x, err = getSub(ctx, tx, id, false)
		return err
	}); err != nil {
		return Letter{}, err
	}
	return law.CancellationLetter(letterContract(x), in, s.today()), nil
}

// letterContract is what the letter reads of x.
func letterContract(x Subscription) contractlaw.LetterContract {
	return contractlaw.LetterContract{Name: x.Name, Merchant: x.Merchant, NameManual: x.NameManual, ProviderAddress: x.ProviderAddress,
		Category: string(x.Category), ContractNumber: x.ContractNumber, CustomerNumber: x.CustomerNumber, MandateRef: x.MandateRef,
		CreditorID: x.CreditorID, Contract: contractOf(x.Terms, x.Category), Energy: isEnergy(x), TermEnd: x.TermEnd,
		CancelBy: x.CancelBy, AnyTime: x.AnyTime}
}

// contractOf is what the law reads of a contract's terms.
func contractOf(t Terms, c Category) contractlaw.Contract {
	return contractlaw.Contract{Start: t.Start, Consumer: t.Consumer, Telecom: c == "telecom", Category: string(c)}
}

// contractLaw is the consumer-contract law of the caller's household (nil: none).
func (s *Service) contractLaw(ctx context.Context, sc scope.Scope) contractlaw.Law {
	law, _ := regimes.Of(ctx, s.law, sc)
	return law
}

// deadline is the Kündigung deadline of terms under the caller's household's law.
func (s *Service) deadline(ctx context.Context, sc scope.Scope, t Terms, c Category) (Deadline, bool) {
	return ComputeDeadline(withCategory(t, c), s.today(), s.contractLaw(ctx, sc))
}

// energyWords name an energy supply (a utilities subscription may be water or waste too).
var energyWords = []string{"strom", "gas", "energie", "energy", "power", "waerme", "fernwaerme", "vattenfall", "eon",
	"enbw", "stromio", "lichtblick", "tibber", "octopus", "yello", "naturstrom", "gasag", "eprimo", "rwe", "polarstern",
	"stadtwerke", "ewe", "entega", "mainova", "swm"}

func isEnergy(x Subscription) bool {
	f := foldName(x.Name + " " + x.Merchant)
	for _, w := range energyWords {
		if strings.Contains(f, " "+w) {
			return true
		}
	}
	return false
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
