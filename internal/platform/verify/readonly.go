package verify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// readOnlyParam is the Postgres setting that makes every transaction of a session read-only. Sent
// in the startup packet, it is the session's default, so RESET ALL (db's AfterRelease) keeps it.
const readOnlyParam = "default_transaction_read_only"

// ReadOnlyDSN returns dsn (a URL or key=value connection string) with every transaction of its
// sessions read-only: the server then refuses INSERT, UPDATE, DELETE, DDL, nextval and SELECT ...
// FOR UPDATE with SQLSTATE 25006, whatever the code above it tries.
func ReadOnlyDSN(dsn string) (string, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", fmt.Errorf("verify: database URL: %w", err)
		}
		q := u.Query()
		q.Set(readOnlyParam, "on")
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	if strings.TrimSpace(dsn) == "" {
		return "", errors.New("verify: empty database URL")
	}
	// key=value: a later setting of the same key wins in pgconn's parser.
	return dsn + " " + readOnlyParam + "=on", nil
}

// Open connects the app and system pools read-only (ReadOnlyDSN) and checks that the server
// really runs their transactions read-only before anything reads. onSystem (nil: none) is called
// with the reason of every system transaction, the snapshot's fan-out and anything else.
func Open(ctx context.Context, appDSN, systemDSN string, logger *slog.Logger, onSystem func(reason string)) (*db.Pools, error) {
	app, err := ReadOnlyDSN(appDSN)
	if err != nil {
		return nil, err
	}
	system, err := ReadOnlyDSN(systemDSN)
	if err != nil {
		return nil, err
	}
	// The server's pool sizes: a tax overview reads its sources in parallel, some of them nesting
	// transactions, and a smaller pool could leave them all waiting for each other.
	pools, err := db.Open(ctx, app, system, logger, db.Options{OnSystem: onSystem})
	if err != nil {
		return nil, err
	}
	if err := checkPools(ctx, pools); err != nil {
		pools.Close()
		return nil, err
	}
	return pools, nil
}

func checkPools(ctx context.Context, pools *db.Pools) error {
	if err := CheckReadOnly(ctx, pools.App()); err != nil {
		return fmt.Errorf("verify: app pool: %w", err)
	}
	if err := CheckReadOnly(ctx, pools.System()); err != nil {
		return fmt.Errorf("verify: system pool: %w", err)
	}
	return nil
}

// ErrNotReadOnly is returned by CheckReadOnly for a transaction that could write.
var ErrNotReadOnly = errors.New("verify: transactions are not read-only")

// CheckReadOnly fails unless a transaction begun on b is read-only.
func CheckReadOnly(ctx context.Context, b db.TxBeginner) error {
	return pgx.BeginFunc(ctx, b, func(tx pgx.Tx) error {
		var ro string
		if err := tx.QueryRow(ctx, "SHOW transaction_read_only").Scan(&ro); err != nil {
			return err
		}
		if ro != "on" {
			return ErrNotReadOnly
		}
		return nil
	})
}

// IsReadOnlyViolation reports whether err is the server refusing a write in a read-only
// transaction (SQLSTATE 25006): a read path that writes.
func IsReadOnlyViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "25006"
}
