package invest

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// IBKR Flex connections. A person may have several: one per IBKR login (each with its own token
// and query). One login with linked accounts is one connection whose query returns several
// accounts. Connections are credentials: always private, the spouse never sees one (RLS), nor
// their count.

// ErrTooManyConnections is returned when a person already has MaxIBKRConnections.
var ErrTooManyConnections = errors.New("invest: too many IBKR connections")

func normLabel(l string) (string, error) {
	l = strings.TrimSpace(l)
	if len([]rune(l)) > 80 {
		return "", fmt.Errorf("%w: label", ErrInvalid)
	}
	return l, nil
}

func checkCredentials(token, queryID string) error {
	if !tokenPattern.MatchString(token) || !queryIDPattern.MatchString(queryID) {
		return fmt.Errorf("%w: token or query id", ErrInvalid)
	}
	return nil
}

// IBKRConnections returns the caller's connections, oldest first, each with the IBKR accounts its
// query returned and its newest run (never a token).
func (s *Service) IBKRConnections(ctx context.Context, sc scope.Scope) ([]IBKRConnection, error) {
	var out []IBKRConnection
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = myConnections(ctx, tx); err != nil || len(out) == 0 {
			return err
		}
		accounts, err := ibkrAccountsByRef(ctx, tx)
		if err != nil {
			return err
		}
		for i := range out {
			for _, ref := range out[i].AccountRefs {
				if a, ok := accounts[ref]; ok {
					out[i].Accounts = append(out[i].Accounts, a)
				}
			}
			if out[i].LastRun, err = lastIBKRImport(ctx, tx, out[i].ID); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// IBKR returns the caller's oldest connection (ErrNoIBKR when there is none).
func (s *Service) IBKR(ctx context.Context, sc scope.Scope) (IBKRConnection, error) {
	cs, err := s.IBKRConnections(ctx, sc)
	if err != nil {
		return IBKRConnection{}, err
	}
	if len(cs) == 0 {
		return IBKRConnection{}, ErrNoIBKR
	}
	return cs[0], nil
}

// AddIBKR stores another Flex connection (token sealed, query id) and queues its first sync.
func (s *Service) AddIBKR(ctx context.Context, sc scope.Scope, label, token, queryID string) (IBKRConnection, error) {
	if err := s.requireBroker(BrokerIBKR); err != nil {
		return IBKRConnection{}, err
	}
	token, queryID = strings.TrimSpace(token), strings.TrimSpace(queryID)
	if err := checkCredentials(token, queryID); err != nil {
		return IBKRConnection{}, err
	}
	label, err := normLabel(label)
	if err != nil {
		return IBKRConnection{}, err
	}
	if s.sealer == nil {
		return IBKRConnection{}, ErrNoSealer
	}
	id := uuid.New()
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		n, err := countConnections(ctx, tx)
		if err != nil {
			return err
		}
		if n >= MaxIBKRConnections {
			return ErrTooManyConnections
		}
		sealed, err := s.sealer.Seal([]byte(token), tokenAD(id, sc.UserID))
		if err != nil {
			return err
		}
		if err := insertConnection(ctx, tx, sc, id, label, sealed, queryID); err != nil {
			return err
		}
		if _, err := s.queueSync(ctx, tx, sc, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindConnectionUpdated, SubjectIBKR, id, sc.UserID, sc.HouseholdID, scope.Private, "user", nil)
	})
	if err != nil {
		return IBKRConnection{}, err
	}
	return s.connection(ctx, sc, id)
}

// SetIBKR replaces the token and query id of the caller's oldest connection, or adds the first one.
func (s *Service) SetIBKR(ctx context.Context, sc scope.Scope, token, queryID string) (IBKRConnection, error) {
	c, err := s.IBKR(ctx, sc)
	if errors.Is(err, ErrNoIBKR) {
		return s.AddIBKR(ctx, sc, "", token, queryID)
	}
	if err != nil {
		return IBKRConnection{}, err
	}
	return s.UpdateIBKR(ctx, sc, c.ID, IBKRPatch{Token: &token, QueryID: &queryID})
}

// UpdateIBKR renames a connection or replaces its credentials (then it is active again and syncs).
func (s *Service) UpdateIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID, p IBKRPatch) (IBKRConnection, error) {
	var label, sealed, query *string
	if p.Label != nil {
		l, err := normLabel(*p.Label)
		if err != nil {
			return IBKRConnection{}, err
		}
		label = &l
	}
	var token string
	if p.Token != nil {
		token = strings.TrimSpace(*p.Token)
		if !tokenPattern.MatchString(token) {
			return IBKRConnection{}, fmt.Errorf("%w: token", ErrInvalid)
		}
		if s.sealer == nil {
			return IBKRConnection{}, ErrNoSealer
		}
	}
	if p.QueryID != nil {
		q := strings.TrimSpace(*p.QueryID)
		if !queryIDPattern.MatchString(q) {
			return IBKRConnection{}, fmt.Errorf("%w: query id", ErrInvalid)
		}
		query = &q
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, _, err := connectionByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.Token != nil {
			v, err := s.sealer.Seal([]byte(token), tokenAD(cur.ID, sc.UserID))
			if err != nil {
				return err
			}
			sealed = &v
		}
		if query != nil && *query == cur.QueryID && sealed == nil {
			query = nil
		}
		if err := updateConnection(ctx, tx, id, label, sealed, query); err != nil {
			return err
		}
		if sealed != nil || query != nil {
			if _, err := s.queueSync(ctx, tx, sc, id); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, KindConnectionUpdated, SubjectIBKR, id, sc.UserID, sc.HouseholdID, scope.Private, "user", nil)
	})
	if err != nil {
		return IBKRConnection{}, err
	}
	return s.connection(ctx, sc, id)
}

func (s *Service) connection(ctx context.Context, sc scope.Scope, id uuid.UUID) (IBKRConnection, error) {
	cs, err := s.IBKRConnections(ctx, sc)
	if err != nil {
		return IBKRConnection{}, err
	}
	for _, c := range cs {
		if c.ID == id {
			return c, nil
		}
	}
	return IBKRConnection{}, ErrNoIBKR
}

// DeleteIBKR removes one of the caller's connections; imported accounts and events stay.
func (s *Service) DeleteIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := deleteConnection(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindConnectionUpdated, SubjectIBKR, id, sc.UserID, sc.HouseholdID, scope.Private, "user", nil)
	})
}

// SyncIBKR queues an immediate Flex sync of one connection.
func (s *Service) SyncIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID) (Import, error) {
	return s.queueOne(ctx, sc, id, false)
}

// BackfillIBKR forgets what one connection covered and queues a sync, which then reads everything
// again from the household's history_start (idempotent: nothing is duplicated).
func (s *Service) BackfillIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID) (Import, error) {
	return s.queueOne(ctx, sc, id, true)
}

// SyncAllIBKR queues a sync of every connection of the caller.
func (s *Service) SyncAllIBKR(ctx context.Context, sc scope.Scope) ([]Import, error) {
	return s.queueAll(ctx, sc, false)
}

// BackfillAllIBKR re-reads the whole history of every connection of the caller.
func (s *Service) BackfillAllIBKR(ctx context.Context, sc scope.Scope) ([]Import, error) {
	return s.queueAll(ctx, sc, true)
}

func (s *Service) queueOne(ctx context.Context, sc scope.Scope, id uuid.UUID, backfill bool) (Import, error) {
	var out Import
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, _, err := connectionByID(ctx, tx, id)
		if err != nil {
			return err
		}
		out, err = s.queueConn(ctx, tx, sc, c.ID, backfill)
		return err
	})
	return out, err
}

func (s *Service) queueAll(ctx context.Context, sc scope.Scope, backfill bool) ([]Import, error) {
	var out []Import
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cs, err := myConnections(ctx, tx)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			return ErrNoIBKR
		}
		for _, c := range cs {
			im, err := s.queueConn(ctx, tx, sc, c.ID, backfill)
			if err != nil {
				return err
			}
			out = append(out, im)
		}
		return nil
	})
	return out, err
}

func (s *Service) queueConn(ctx context.Context, tx pgx.Tx, sc scope.Scope, conn uuid.UUID, backfill bool) (Import, error) {
	if err := s.requireBroker(BrokerIBKR); err != nil {
		return Import{}, err
	}
	if backfill {
		if err := resetCoverage(ctx, tx, conn); err != nil {
			return Import{}, err
		}
		if err := s.publish(ctx, tx, KindConnectionUpdated, SubjectIBKR, conn, sc.UserID, sc.HouseholdID, scope.Private, "user", nil); err != nil {
			return Import{}, err
		}
	}
	id, err := s.queueSync(ctx, tx, sc, conn)
	if err != nil {
		return Import{}, err
	}
	return getImport(ctx, tx, id)
}

func (s *Service) queueSync(ctx context.Context, tx pgx.Tx, sc scope.Scope, conn uuid.UUID) (uuid.UUID, error) {
	// No sync without the ibkr plugin (a renamed or re-keyed connection waits for it).
	if err := s.requireBroker(BrokerIBKR); err != nil {
		return uuid.Nil, err
	}
	// One sync per connection at a time: IBKR keeps one statement request per token, so a second
	// SendRequest invalidates the first one's reference code and both runs fail. A second press
	// of «Синхронизировать» returns the run already under way.
	if id, ok, err := activeIBKRImport(ctx, tx, conn); err != nil || ok {
		return id, err
	}
	id, err := insertIBKRImport(ctx, tx, sc, conn, ImportQueued)
	if err != nil {
		return uuid.Nil, err
	}
	_, err = s.jobs.InsertTx(ctx, tx, IBKRSyncArgs{ScopedArgs: jobs.Scoped(sc), ConnectionID: conn, ImportID: id}, nil)
	return id, err
}
