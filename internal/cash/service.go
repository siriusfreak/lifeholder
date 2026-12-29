package cash

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service holds the use cases: input checks around finance's cash book.
type Service struct {
	book  finport.CashBook
	docs  Documents
	clock clock.Clock
}

// Overview is the page's first read.
type Overview struct {
	Wallets          []finport.CashWallet
	RecentCategories []string
	Unrecorded       []finport.CashReceipt
}

// recentCategories is how many last used categories the quick form offers.
const recentCategories = 6

// Overview returns the wallets, the last used categories and the receipts paid in cash that no
// entry has yet.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	ws, err := s.book.CashWallets(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	cats, err := s.book.RecentCashCategories(ctx, sc, recentCategories)
	if err != nil {
		return Overview{}, err
	}
	rs, err := s.book.UnrecordedCashReceipts(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	return Overview{Wallets: ws, RecentCategories: cats, Unrecorded: rs}, nil
}

// ParseAmount reads a positive amount typed on a phone: «12,50», «12.5», «12».
func ParseAmount(s string) (decimal.Decimal, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	d, err := decimal.NewFromString(s)
	if err != nil || d.IsNegative() || !d.Equal(d.Round(2)) {
		return decimal.Zero, fmt.Errorf("%w: amount", finport.ErrCashInvalid)
	}
	return d, nil
}

// AddEntry books a cash entry; a receipt photo must be the caller's own document.
func (s *Service) AddEntry(ctx context.Context, sc scope.Scope, in finport.CashEntryInput) (finport.CashEntry, bool, error) {
	if in.Date.IsZero() {
		now := s.clock.Now()
		in.Date = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	}
	if in.ReceiptDocID != nil {
		if s.docs == nil {
			return finport.CashEntry{}, false, fmt.Errorf("%w: receipt_document_id", finport.ErrCashInvalid)
		}
		own, err := s.docs.OwnDocument(ctx, sc, *in.ReceiptDocID)
		if err != nil {
			return finport.CashEntry{}, false, err
		}
		if !own {
			return finport.CashEntry{}, false, fmt.Errorf("%w: receipt_document_id", finport.ErrCashInvalid)
		}
	}
	return s.book.AddCashEntry(ctx, sc, in)
}

// Withdrawals lists the visible ATM withdrawals since the day (default 90 days back).
func (s *Service) Withdrawals(ctx context.Context, sc scope.Scope, since *time.Time) ([]finport.CashWithdrawal, error) {
	from := s.clock.Now().AddDate(0, 0, -90)
	if since != nil {
		from = *since
	}
	return s.book.CashWithdrawals(ctx, sc, from)
}

// Book exposes the cash book for the plain pass-through use cases.
func (s *Service) Book() finport.CashBook { return s.book }
