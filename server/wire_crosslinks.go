package server

import (
	"context"

	"github.com/siriusfreak/lifeholder/internal/networth"
	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Adapters between modules that were built in parallel (wave b): each one maps a published port to
// the consumer's own interface, so neither module imports the other.

// networthClaims is networth.ClaimSource over receivables/port.Reader: every open or claimed EUR
// receivable with a known outstanding amount counts as an asset of class receivables, from the day
// the money went out (or the row was recorded) on. Paid and written-off ones are no longer open, so
// they leave the current months (the money is in the bank balance by then).
type networthClaims struct{ r recvport.Reader }

func (a networthClaims) Claims(ctx context.Context, s scope.Scope) ([]networth.Claim, error) {
	rs, err := a.r.OpenReceivables(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]networth.Claim, 0, len(rs))
	for _, r := range rs {
		if r.Outstanding == nil || !r.Outstanding.IsPositive() || (r.Currency != "" && r.Currency != "EUR") {
			continue
		}
		out = append(out, networth.Claim{ID: r.ID, OwnerID: r.OwnerID, Shared: r.Shared, Kind: r.Kind, Name: r.Title,
			Amount: *r.Outstanding, Since: r.OriginOn})
	}
	return out, nil
}

// promoBonusReceivables is subscriptions.BonusReceivables over receivables/port.Proposer: a
// Neukundenbonus becomes a proposed receivable of kind bonus (deduped per promo), expected on its
// day; the owner confirms it in «Нам должны».
type promoBonusReceivables struct{ p recvport.Proposer }

// bonusSourceKey dedupes the proposal per promo row.
func bonusSourceKey(b subscriptions.BonusClaim) string {
	return "subscriptions.promo_bonus:" + b.PromoID.String()
}

func (a promoBonusReceivables) ProposeBonus(ctx context.Context, s scope.Scope, b subscriptions.BonusClaim) error {
	amount, expected := b.Amount, b.ExpectedOn
	title := "Neukundenbonus " + b.Company
	_, _, err := a.p.ProposeReceivable(ctx, s, recvport.NewReceivable{Kind: recvport.KindBonus, Title: title,
		Counterparty: b.Company, Amount: &amount, ExpectedBy: &expected, SourceKind: "subscription",
		SourceID: b.SubscriptionID, SourceKey: bonusSourceKey(b), Visibility: b.Visibility})
	return err
}

var (
	_ networth.ClaimSource           = networthClaims{}
	_ subscriptions.BonusReceivables = promoBonusReceivables{}
)
