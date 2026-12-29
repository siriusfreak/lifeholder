package invest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Broker file preview (§9.66): what a Trade Republic CSV would add before anything is stored. Every
// event is new, already stored (the same CSV row: account, source and the row's id), or new but
// perhaps a duplicate — the same trade already booked from another source of the account (an
// Abrechnung PDF imported earlier: same kind, day, instrument and EUR amount ± 1 ct, which a CSV
// import does not merge) — or skipped (no investment event, an unknown ISIN). Read-only: one
// transaction in the caller's scope, nothing written.

// PreviewEventStatus is what the import will do with an event.
type PreviewEventStatus string

// Preview statuses.
const (
	PreviewNew       PreviewEventStatus = "new"
	PreviewDuplicate PreviewEventStatus = "duplicate"
	PreviewSkipped   PreviewEventStatus = "skipped"
)

// PreviewEvent is one event of the file (Index: its position, the index ImportFile.SkipRows takes).
type PreviewEvent struct {
	Index       int
	Kind        EventKind
	TradeDate   time.Time
	ISIN        string
	Name        string
	Quantity    decimal.Decimal
	AmountEUR   decimal.Decimal
	Status      PreviewEventStatus
	MatchID     *uuid.UUID // duplicate: the stored event; new: the event from another source it may repeat
	MatchSource Source
}

// BrokerPreview is what importing a broker file would do.
type BrokerPreview struct {
	AccountID    *uuid.UUID // nil: the import creates the Trade Republic account
	AccountLabel string
	Events       []PreviewEvent
	New          int
	Duplicate    int
	Possible     int // new, but an event of another source matches
	Skipped      int // rows of the file that are no investment event
}

// maxPreviewEvents bounds the events a preview lists (counts cover all).
const maxPreviewEvents = 2000

// PreviewTRCSV reads a Trade Republic CSV and says what ImportTRCSV would do. Nothing is stored.
func (s *Service) PreviewTRCSV(ctx context.Context, sc scope.Scope, f ImportFile) (BrokerPreview, error) {
	read, err := s.statementReader(BrokerTradeRepublic)
	if err != nil {
		return BrokerPreview{}, err
	}
	b, err := read(f.Data)
	if err != nil {
		return BrokerPreview{}, err
	}
	out := BrokerPreview{Skipped: b.Skipped, AccountLabel: "Trade Republic"}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var acct *Account
		if f.AccountID != nil {
			a, err := getAccount(ctx, tx, *f.AccountID, false)
			if err != nil {
				return err
			}
			if a.OwnerID != sc.UserID {
				return ErrForbidden
			}
			if a.Broker == BrokerIBKR {
				return fmt.Errorf("%w: IBKR accounts are filled by the Flex sync", ErrInvalid)
			}
			acct = &a
		} else {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM broker_accounts WHERE owner_id = $1 AND broker = $2 AND account_ref = ''`,
				sc.UserID, string(BrokerTradeRepublic)).Scan(&id)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
			case err != nil:
				return err
			default:
				a, err := getAccount(ctx, tx, id, false)
				if err != nil {
					return err
				}
				acct = &a
			}
		}
		if acct != nil {
			id := acct.ID
			out.AccountID, out.AccountLabel = &id, acct.Label
		}
		for i, e := range b.Events {
			ev := PreviewEvent{Index: i, Kind: e.Kind, TradeDate: e.TradeDate, ISIN: e.ISIN, Quantity: e.Quantity,
				AmountEUR: e.AmountEUR, Status: PreviewNew}
			info, known := b.Instruments[e.ISIN]
			ev.Name = info.Name
			if e.ISIN != "" && (!ValidISIN(e.ISIN) || !known) {
				ev.Status = PreviewSkipped
				out.Skipped++
				out.Events = appendEvent(out.Events, ev)
				continue
			}
			if acct != nil {
				if err := classifyEvent(ctx, tx, acct.ID, e, &ev); err != nil {
					return err
				}
			}
			switch {
			case ev.Status == PreviewDuplicate:
				out.Duplicate++
			case ev.MatchID != nil:
				out.New++
				out.Possible++
			default:
				out.New++
			}
			out.Events = appendEvent(out.Events, ev)
		}
		return nil
	})
	return out, err
}

func appendEvent(list []PreviewEvent, e PreviewEvent) []PreviewEvent {
	if len(list) >= maxPreviewEvents {
		return list
	}
	return append(list, e)
}

func classifyEvent(ctx context.Context, tx pgx.Tx, account uuid.UUID, e NewEvent, ev *PreviewEvent) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM broker_events WHERE account_id = $1 AND source = $2 AND source_id = $3`,
		account, string(SourceTRCSV), e.SourceID).Scan(&id)
	if err == nil {
		ev.Status, ev.MatchID, ev.MatchSource = PreviewDuplicate, &id, SourceTRCSV
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var src string
	err = tx.QueryRow(ctx, `SELECT e.id, e.source FROM broker_events e LEFT JOIN instruments i ON i.id = e.instrument_id
		WHERE e.account_id = $1 AND e.source <> $2 AND e.kind = $3 AND e.trade_date = $4
		  AND i.isin IS NOT DISTINCT FROM NULLIF($5, '') AND abs(e.amount_eur - $6::numeric) <= 0.01
		ORDER BY e.seq LIMIT 1`, account, string(SourceTRCSV), string(e.Kind), e.TradeDate, e.ISIN,
		e.AmountEUR.Round(2).String()).Scan(&id, &src)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ev.MatchID, ev.MatchSource = &id, Source(src)
	return nil
}

// skipEvents drops the events a person excluded after the preview.
func skipEvents(b Batch, skip []int) (Batch, error) {
	if len(skip) == 0 {
		return b, nil
	}
	drop := map[int]bool{}
	for _, i := range skip {
		if i < 0 || i >= len(b.Events) {
			return b, fmt.Errorf("%w: skip_rows index %d", ErrInvalid, i)
		}
		drop[i] = true
	}
	kept := make([]NewEvent, 0, len(b.Events))
	for i, e := range b.Events {
		if !drop[i] {
			kept = append(kept, e)
		}
	}
	b.Events = kept
	return b, nil
}
