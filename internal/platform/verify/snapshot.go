package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Format is the layout version of a snapshot ("format" in it). A change of the layout that is not
// only new sections or fields bumps it; snapshots of different formats are not compared.
const Format = 1

// Section is one part of a member's snapshot, computed in the member's own scope: what the
// application shows that member (their private data, the household's shared data). Collect's
// result goes through Value; an error is recorded in its place and the run goes on. A collector
// may return a partial value together with an error (a year that failed among those that did not):
// the value is kept, with the failed parts marked {"error": ...} by the collector, and the section
// counts as failed.
type Section struct {
	Name    string
	Collect func(ctx context.Context, sc scope.Scope) (any, error)
}

// HouseholdSection is one part of a household's snapshot that is the same for every member (the
// enabled units). It reads no member's data.
type HouseholdSection struct {
	Name    string
	Collect func(ctx context.Context, h Household) (any, error)
}

// Household is a household and its members as the fan-out finds them: ids only.
type Household struct {
	ID      uuid.UUID
	Members []uuid.UUID
}

// Options configure Run.
type Options struct {
	// DB is the read-only pools (Open): the system role lists the households and members and
	// reads the migration ledgers, nothing else; every section runs in a member's scope.
	DB db.DB
	// At is the snapshot's "now", which the collectors' clocks return too (ParseAt).
	At         time.Time
	Members    []Section
	Households []HouseholdSection
	// Only names the sections to compute ("ledgers" is one); empty: all.
	Only []string
	// Household restricts the run to one household; uuid.Nil: all.
	Household uuid.UUID
	// Omit are field names left out of every section (Value's Omit), such as e-mail addresses.
	Omit   []string
	Logger *slog.Logger
	// Refusals (nil: none) is the handler of the modules' logger: a read-only refusal logged while
	// a section ran fails that section, one logged outside every section fails the run (Failure
	// with Path "").
	Refusals *Refusals
}

// SystemReasonPrefix starts the reason of every system transaction of the snapshot itself (the
// fan-out and the ledgers); a system transaction with another reason during a run is a module
// reading past the member's scope.
const SystemReasonPrefix = "verify: "

// LedgersSection is the name of the installation's migration ledgers in a snapshot and in Only.
const LedgersSection = "ledgers"

// reserved are the keys of the snapshot's own layout.
var reserved = []string{"format", "as_of", "households", "members", LedgersSection}

// Snapshot is one run's result: the canonical tree and the sections that failed.
type Snapshot struct {
	Tree   map[string]any
	Failed []Failure
}

// Failure is a section that could not be computed; the tree holds {"error": Err} at Path (or
// the parts that worked, for a partial section). Path "" is the run as a whole: read-only
// refusals logged outside every section, which the tree does not show.
type Failure struct {
	Path string
	Err  string
}

// Write writes the snapshot as canonical JSON (Encode).
func (s *Snapshot) Write(w io.Writer) error { return Encode(w, s.Tree) }

// Run computes a snapshot (ADR 0011 §3): per household its household sections and per member
// every member section, and the installation's migration ledgers. Everything is keyed by id and
// sorted, so two runs on the same data with the same At write the same bytes.
func Run(ctx context.Context, o Options) (*Snapshot, error) {
	if o.DB == nil {
		return nil, errors.New("verify: no database")
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	want, err := o.selection()
	if err != nil {
		return nil, err
	}
	lctx := context.WithValue(ctx, ownKey{}, true) // Run's own records are no refusal passed over
	snap := &Snapshot{}
	tree := map[string]any{"format": json.Number(strconv.Itoa(Format)), "as_of": o.At}
	hs, err := Households(ctx, o.DB)
	if err != nil {
		return nil, err
	}
	if o.Household != uuid.Nil {
		hs = slices.DeleteFunc(hs, func(h Household) bool { return h.ID != o.Household })
		if len(hs) == 0 {
			return nil, fmt.Errorf("verify: no household %s", o.Household)
		}
	}
	record := func(obj map[string]any, path, name string, v any, err error, took time.Duration) {
		if msgs := o.Refusals.take(path); len(msgs) > 0 {
			err = errors.Join(err, errRefused(msgs))
		}
		if err != nil {
			if v != nil {
				obj[name] = Value(v, Omit(o.Omit...)) // the parts that worked; the collector marked the others
			} else {
				obj[name] = map[string]any{"error": err.Error()}
			}
			snap.Failed = append(snap.Failed, Failure{Path: path, Err: err.Error()})
			logger.WarnContext(lctx, "verify: section failed", "path", path, "error", err)
			return
		}
		obj[name] = Value(v, Omit(o.Omit...))
		logger.DebugContext(lctx, "verify: section", "path", path, "took", took.Round(time.Millisecond).String())
	}
	if want(LedgersSection) {
		path := "/" + LedgersSection
		start := time.Now()
		l, err := collect(func() (any, error) { return Ledgers(context.WithValue(ctx, sectionKey{}, path), o.DB) })
		if err != nil {
			l = nil // a partial ledger would read as complete
		}
		record(tree, path, LedgersSection, l, err, time.Since(start))
	}
	households := map[string]any{}
	for _, h := range hs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hobj := map[string]any{}
		hpath := Pointer([]string{"households", h.ID.String()})
		for _, s := range o.Households {
			if want(s.Name) {
				path := hpath + "/" + s.Name
				start := time.Now()
				v, err := collect(func() (any, error) { return s.Collect(context.WithValue(ctx, sectionKey{}, path), h) })
				record(hobj, path, s.Name, v, err, time.Since(start))
			}
		}
		members := map[string]any{}
		for _, m := range h.Members {
			sc := scope.Scope{UserID: m, HouseholdID: h.ID}
			mctx := scope.With(ctx, sc)
			mobj := map[string]any{}
			mpath := hpath + "/members/" + m.String()
			for _, s := range o.Members {
				if !want(s.Name) {
					continue
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				path := mpath + "/" + s.Name
				start := time.Now()
				v, err := collect(func() (any, error) { return s.Collect(context.WithValue(mctx, sectionKey{}, path), sc) })
				record(mobj, path, s.Name, v, err, time.Since(start))
			}
			members[m.String()] = mobj
			logger.InfoContext(lctx, "verify: member done", "household", h.ID, "member", m)
		}
		hobj["members"] = members
		households[h.ID.String()] = hobj
	}
	tree["households"] = households
	if rest := o.Refusals.rest(); len(rest) > 0 {
		err := errRefused(rest)
		snap.Failed = append(snap.Failed, Failure{Path: "", Err: err.Error()})
		logger.WarnContext(lctx, "verify: read-only refusals outside the sections", "error", err)
	}
	snap.Tree = Value(tree).(map[string]any)
	return snap, nil
}

// collect runs a section's collector; a panic fails the section instead of the snapshot.
func collect(f func() (any, error)) (v any, err error) {
	defer func() {
		if p := recover(); p != nil {
			v, err = nil, fmt.Errorf("verify: the collector panicked: %v", p)
		}
	}()
	return f()
}

// selection checks the section names and returns the filter of Only.
func (o Options) selection() (func(string) bool, error) {
	names := []string{LedgersSection}
	for _, s := range o.Members {
		names = append(names, s.Name)
	}
	for _, s := range o.Households {
		names = append(names, s.Name)
	}
	seen := map[string]bool{}
	for i, n := range names {
		if n == "" || seen[n] || (i > 0 && slices.Contains(reserved, n)) {
			return nil, fmt.Errorf("verify: section name %q is empty, taken or reserved", n)
		}
		seen[n] = true
	}
	if len(o.Only) == 0 {
		return func(string) bool { return true }, nil
	}
	for _, n := range o.Only {
		if !seen[n] {
			slices.Sort(names)
			return nil, fmt.Errorf("verify: no section %q (sections: %s)", n, strings.Join(names, ", "))
		}
	}
	return func(n string) bool { return slices.Contains(o.Only, n) }, nil
}

// Households lists every household and its members, sorted by id. It is the fan-out, on the
// system role, and reads ids only.
func Households(ctx context.Context, d db.DB) ([]Household, error) {
	var out []Household
	err := d.AsSystem(ctx, "verify: list the households and their members (ids only)", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT h.id, u.id FROM households h LEFT JOIN users u ON u.household_id = h.id
			ORDER BY h.id, u.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h uuid.UUID
			var u *uuid.UUID
			if err := rows.Scan(&h, &u); err != nil {
				return err
			}
			if len(out) == 0 || out[len(out)-1].ID != h {
				out = append(out, Household{ID: h})
			}
			if u != nil {
				last := &out[len(out)-1]
				last.Members = append(last.Members, *u)
			}
		}
		return rows.Err()
	})
	return out, err
}

// Ledgers reads the migration ledgers on the system role (bookkeeping, no household data): every
// goose ledger table (goose_db_version for the core, goose_<source>_version for packs and plugins,
// ADR 0003) with its applied versions, and River's migration lines.
//
//	{"goose_db_version": {"latest": "20270105040000", "versions": {"20261120000000": "applied", ...}},
//	 "river_migration": {"main": {"latest": "6", "versions": {"1": "applied", ...}}}}
func Ledgers(ctx context.Context, d db.DB) (map[string]any, error) {
	out := map[string]any{}
	err := d.AsSystem(ctx, "verify: read the migration ledgers", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c
			WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p')
			  AND (c.relname LIKE 'goose\_%version' OR c.relname = 'river_migration')
			ORDER BY c.relname`)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, t := range tables {
			if t == "river_migration" {
				lines, err := riverLedger(ctx, tx)
				if err != nil {
					return err
				}
				out[t] = lines
				continue
			}
			l, err := gooseLedger(ctx, tx, t)
			if err != nil {
				return err
			}
			out[t] = l
		}
		return nil
	})
	return out, err
}

// gooseLedger is a goose version table's applied versions: the newest row of each version says
// whether it is applied (goose appends a row per up and per down); goose's own version 0 is left
// out.
func gooseLedger(ctx context.Context, tx pgx.Tx, table string) (map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (version_id) version_id, is_applied FROM `+pgx.Identifier{table}.Sanitize()+`
		ORDER BY version_id, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("verify: ledger %s: %w", table, err)
	}
	defer rows.Close()
	versions := map[string]any{}
	var latest int64
	for rows.Next() {
		var v int64
		var applied bool
		if err := rows.Scan(&v, &applied); err != nil {
			return nil, err
		}
		if v == 0 || !applied {
			continue
		}
		versions[strconv.FormatInt(v, 10)] = "applied"
		latest = max(latest, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"latest": strconv.FormatInt(latest, 10), "versions": versions}, nil
}

// riverLedger is River's applied migration versions per line.
func riverLedger(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT line, version FROM river_migration ORDER BY line, version`)
	if err != nil {
		return nil, fmt.Errorf("verify: ledger river_migration: %w", err)
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var line string
		var v int64
		if err := rows.Scan(&line, &v); err != nil {
			return nil, err
		}
		l, ok := out[line].(map[string]any)
		if !ok {
			l = map[string]any{"versions": map[string]any{}}
			out[line] = l
		}
		l["versions"].(map[string]any)[strconv.FormatInt(v, 10)] = "applied"
		l["latest"] = strconv.FormatInt(v, 10)
	}
	return out, rows.Err()
}

// ParseAt reads --at: "" is today in loc, a date (2026-12-25) is that day, both at 12:00 in loc
// (noon is the same calendar day in UTC for every zone within ±12 h, so a module that takes the
// date in UTC sees the same day); an RFC 3339 time is that instant.
func ParseAt(s string, loc *time.Location, now time.Time) (time.Time, error) {
	noon := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 12, 0, 0, 0, loc)
	}
	switch {
	case s == "":
		return noon(now.In(loc)), nil
	case len(s) == len(time.DateOnly):
		t, err := time.ParseInLocation(time.DateOnly, s, loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("verify: --at %q: %w", s, err)
		}
		return noon(t), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("verify: --at %q: a date (2006-01-02) or an RFC 3339 time", s)
	}
	return t.In(loc), nil
}
