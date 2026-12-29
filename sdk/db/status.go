package db

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5"
)

// Version states in a LedgerStatus.
const (
	// StateApplied: the file is in this binary and the ledger records it.
	StateApplied = "applied"
	// StatePending: the file is in this binary and the ledger does not record it; the next start
	// applies it.
	StatePending = "pending"
	// StateUnknown: the ledger records a version this binary has no file for. A newer release
	// applied it (an older image started on a migrated database, ADR 0011) or, in the core
	// ledger, the file moved to another source (MovedTo).
	StateUnknown = "unknown"
)

// LedgerVersion is one version of a ledger.
type LedgerVersion struct {
	Version   int64
	File      string    // the file in this binary; empty for StateUnknown
	State     string    // StateApplied, StatePending or StateUnknown
	AppliedAt time.Time // goose's tstamp; zero unless recorded
	MovedTo   string    // for an unknown core version: the source that adopted it
}

// LedgerStatus is what one source's ledger records against the files of this binary.
type LedgerStatus struct {
	Source   string
	Table    string
	Exists   bool            // false: the ledger table is not there yet (nothing applied)
	Versions []LedgerVersion // ascending by version
}

// Count returns how many versions are in state.
func (l LedgerStatus) Count(state string) int {
	n := 0
	for _, v := range l.Versions {
		if v.State == state {
			n++
		}
	}
	return n
}

// Newest returns the highest applied version, 0 for none.
func (l LedgerStatus) Newest() int64 {
	var n int64
	for _, v := range l.Versions {
		if v.State != StatePending {
			n = max(n, v.Version)
		}
	}
	return n
}

// Status reads every source's ledger and compares it with the source's files, in run order. It
// only reads, in a read-only transaction, and creates nothing: a ledger table that does not exist
// yet is reported with Exists false and every file pending. Any role that may SELECT the ledger
// tables can run it; the bookkeeping grants give that to lifeholder_app and lifeholder_system.
func Status(ctx context.Context, dsn string, sources []Source) ([]LedgerStatus, error) {
	ordered, err := OrderSources(sources)
	if err != nil {
		return nil, err
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("migrate status: connect: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	movedTo := map[int64]string{}
	for _, s := range ordered {
		for _, v := range s.Adopt {
			movedTo[v] = s.Name
		}
	}
	out := make([]LedgerStatus, 0, len(ordered))
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		for _, s := range ordered {
			st, err := ledgerStatus(ctx, tx, s)
			if err != nil {
				return fmt.Errorf("%s: %w", s.Name, err)
			}
			if s.Name == CoreSourceName {
				for i := range st.Versions {
					if v := &st.Versions[i]; v.State == StateUnknown {
						v.MovedTo = movedTo[v.Version]
					}
				}
			}
			out = append(out, st)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("migrate status: %w", err)
	}
	return out, nil
}

func ledgerStatus(ctx context.Context, tx pgx.Tx, s Source) (LedgerStatus, error) {
	st := LedgerStatus{Source: s.Name, Table: s.Table}
	files, err := Versions(s.FS)
	if err != nil {
		return st, err
	}
	type row struct {
		applied bool
		at      time.Time
	}
	recorded := map[int64]row{}
	var reg *string
	if err := tx.QueryRow(ctx, `SELECT to_regclass($1)::text`, "public."+s.Table).Scan(&reg); err != nil {
		return st, err
	}
	st.Exists = reg != nil
	if st.Exists {
		rows, err := tx.Query(ctx, `SELECT version_id, is_applied, tstamp FROM `+pgx.Identifier{s.Table}.Sanitize()+
			` WHERE version_id > 0 ORDER BY id`)
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var v int64
			var r row
			if err := rows.Scan(&v, &r.applied, &r.at); err != nil {
				rows.Close()
				return st, err
			}
			recorded[v] = r // the latest row of a version decides, as in goose
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return st, err
		}
	}
	all := maps.Clone(files)
	for v, r := range recorded {
		if r.applied {
			if _, ok := all[v]; !ok {
				all[v] = ""
			}
		}
	}
	for _, v := range slices.Sorted(maps.Keys(all)) {
		lv := LedgerVersion{Version: v, File: files[v]}
		r, ok := recorded[v]
		switch {
		case ok && r.applied && lv.File != "":
			lv.State, lv.AppliedAt = StateApplied, r.at
		case ok && r.applied:
			lv.State, lv.AppliedAt = StateUnknown, r.at
		default:
			lv.State = StatePending
		}
		st.Versions = append(st.Versions, lv)
	}
	return st, nil
}

// WriteStatus prints a status as `lifeholder migrate status` does: one line per ledger, then every
// pending and unknown version. verbose also lists the applied ones.
func WriteStatus(w io.Writer, status []LedgerStatus, verbose bool) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "LEDGER\tTABLE\tAPPLIED\tPENDING\tUNKNOWN\tNEWEST")
	for _, l := range status {
		newest := "-"
		if n := l.Newest(); n > 0 {
			newest = strconv.FormatInt(n, 10)
		}
		table := l.Table
		if !l.Exists {
			table += " (not created yet)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%s\n", l.Source, table, l.Count(StateApplied), l.Count(StatePending), l.Count(StateUnknown), newest)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, l := range status {
		for _, v := range l.Versions {
			var line string
			switch v.State {
			case StatePending:
				line = fmt.Sprintf("%s: pending %d %s", l.Source, v.Version, v.File)
			case StateUnknown:
				if v.MovedTo != "" {
					line = fmt.Sprintf("%s: moved   %d (adopted by %s)", l.Source, v.Version, v.MovedTo)
				} else {
					line = fmt.Sprintf("%s: unknown %d (in the ledger, no file in this binary: applied by a newer release)", l.Source, v.Version)
				}
			case StateApplied:
				if !verbose {
					continue
				}
				line = fmt.Sprintf("%s: applied %d %s %s", l.Source, v.Version, v.File, v.AppliedAt.UTC().Format(time.RFC3339))
			}
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
	}
	return nil
}

// RunStatus is `lifeholder migrate status`: Status of sources on dsn, written by WriteStatus.
func RunStatus(ctx context.Context, dsn string, sources []Source, w io.Writer, verbose bool) error {
	st, err := Status(ctx, dsn, sources)
	if err != nil {
		return err
	}
	return WriteStatus(w, st, verbose)
}
