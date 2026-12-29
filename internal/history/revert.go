package history

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// target is one record a run touched, with the net effect of the run on it: for each column the
// value before the run's first change and after its last one.
type target struct {
	table   string
	row     uuid.UUID
	created bool // the run inserted or deleted it
	old     map[string]json.RawMessage
	new     map[string]json.RawMessage
}

// collect folds a run's changes (in id order) into one target per record.
func collect(changes []Change) []*target {
	type key struct {
		t string
		r uuid.UUID
	}
	byKey := map[key]*target{}
	var order []*target
	for _, c := range changes {
		k := key{c.Table, c.RowID}
		t := byKey[k]
		if t == nil {
			t = &target{table: c.Table, row: c.RowID, old: map[string]json.RawMessage{}, new: map[string]json.RawMessage{}}
			byKey[k] = t
			order = append(order, t)
		}
		if c.Op != OpUpdate {
			t.created = true
			continue
		}
		for _, f := range c.Fields {
			if _, seen := t.old[f.Column]; !seen {
				t.old[f.Column] = canonical(c.Table, f.Column, f.Old)
			}
			t.new[f.Column] = canonical(c.Table, f.Column, f.New)
		}
	}
	// Lock order: by table, then row, so two reverts never deadlock each other.
	sort.Slice(order, func(i, j int) bool {
		if order[i].table != order[j].table {
			return order[i].table < order[j].table
		}
		return strings.Compare(order[i].row.String(), order[j].row.String()) < 0
	})
	return order
}

// canonicalForms are columns whose stored form changed after history recorded them: tax rule ids and
// item origins are qualified since the rule-id rewrite and only so since the contract release
// (ADR 0006 §3, T10). A run recorded before the rewrite (origin "rule:R036") is compared with the
// row and restored in the stored form ("rule:de:R036"), so it neither reads as changed since nor
// writes a value the CHECK refuses.
var canonicalForms = map[string]map[string]func(string) string{
	"tax_findings": {"rule_id": taxsys.CanonicalRuleID},
	"tax_items":    {"origin": taxsys.CanonicalOrigin},
}

// canonical is a recorded value of table.column in its stored form (canonicalForms); any other value,
// and one that is not a JSON string, as recorded.
func canonical(table, column string, v json.RawMessage) json.RawMessage {
	fn := canonicalForms[table][column]
	if fn == nil || v == nil {
		return v
	}
	var str string
	if err := json.Unmarshal(v, &str); err != nil {
		return v
	}
	out, err := json.Marshal(fn(str))
	if err != nil {
		return v
	}
	return out
}

// tableColumns are a table's writable columns (generated ones cannot be restored: they follow).
type tableColumns struct {
	writable map[string]bool
}

func loadColumns(ctx context.Context, tx pgx.Tx, table string) (tableColumns, error) {
	rows, err := tx.Query(ctx, `SELECT attname FROM pg_attribute
		WHERE attrelid = to_regclass('public.' || $1) AND attnum > 0 AND NOT attisdropped AND attgenerated = ''`, table)
	if err != nil {
		return tableColumns{}, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return tableColumns{}, err
	}
	tc := tableColumns{writable: map[string]bool{}}
	for _, n := range names {
		// Identity of the record and its timestamps are never restored.
		if n == "id" || n == "owner_id" || n == "household_id" || n == "created_at" || n == "updated_at" {
			continue
		}
		tc.writable[n] = true
	}
	return tc, nil
}

// families are tables whose rows describe one record together: a booking and its split (the split
// head and its parts). A run that created or deleted a row of a family and updated another (saving a
// split inserts the head and parts and marks the booking 'split') cannot be reverted record by record:
// restoring the booking alone would leave parts behind a booking that is no longer split. Such a run's
// updates in that family are listed as not revertable; the module's own undo (deleting the split) is
// the way back.
var families = map[string]string{
	"transactions":           "booking",
	"finance_tx_splits":      "booking",
	"finance_tx_split_parts": "booking",
}

// fileColumns name a record's stored file. A run that changed one (a rotation, deleted pages, an
// unlocked PDF, «restore the original») replaced the blob and dropped the one it replaced: restoring
// the old key would point the document at a file that is gone, so such a record is not revertable
// here; the document's own «restore the original» is the way back.
var fileColumns = map[string][]string{
	"documents": {"blob_key", "original_blob_key", "original_sha256", "original_size", "size_bytes", "mime_type",
		"pdf_unlocked"},
}

func touchesFile(t *target) bool {
	for _, c := range fileColumns[t.table] {
		if _, ok := t.new[c]; ok {
			return true
		}
	}
	return false
}

// derived are columns a module's pipeline sets from data history does not keep (the extraction JSON,
// the file's pages): a revert leaves them as they are. Restoring a document's status would leave it
// «extracting» with no job behind it, or bring the source of a split or merge back beside its parts.
var derived = map[string]map[string]bool{
	"documents": {"status": true, "page_count": true, "pages_proposal": true, "epc": true,
		"epc_checked_at": true, "extraction_provider": true, "extraction_model": true, "extracted_at": true},
}

// updatedCount is how many records the run updated (inserted or deleted ones are only counted as
// skipped, so they never make a run too large to revert).
func updatedCount(targets []*target) int {
	n := 0
	for _, t := range targets {
		if !t.created {
			n++
		}
	}
	return n
}

// revertRun restores a run's old values in tx (the caller's scope). Each record is its own savepoint:
// a record RLS or a guard refuses is listed, never fails the rest.
func revertRun(ctx context.Context, tx pgx.Tx, changes []Change) (RevertResult, error) {
	res := RevertResult{Conflicts: []Conflict{}}
	targets := collect(changes)
	if updatedCount(targets) > MaxRevertRows {
		return res, ErrTooLarge
	}
	structural := map[string]bool{}
	for _, t := range targets {
		if fam, ok := families[t.table]; ok && t.created {
			structural[fam] = true
		}
	}
	cols := map[string]tableColumns{}
	for _, t := range targets {
		if t.created {
			res.Skipped++
			continue
		}
		if !IsTable(t.table) || structural[families[t.table]] {
			res.Conflicts = append(res.Conflicts, Conflict{Table: t.table, RowID: t.row, Reason: NotRevertable, Columns: []string{}})
			continue
		}
		tc, ok := cols[t.table]
		if !ok {
			var err error
			if tc, err = loadColumns(ctx, tx, t.table); err != nil {
				return res, err
			}
			cols[t.table] = tc
		}
		if touchesFile(t) {
			res.Conflicts = append(res.Conflicts, Conflict{Table: t.table, RowID: t.row, Reason: NotRevertable, Columns: []string{}})
			continue
		}
		names := make([]string, 0, len(t.new))
		for c := range t.new {
			if tc.writable[c] && !derived[t.table][c] {
				names = append(names, c)
			}
		}
		slices.Sort(names)
		if len(names) == 0 {
			res.Conflicts = append(res.Conflicts, Conflict{Table: t.table, RowID: t.row, Reason: NotRevertable, Columns: []string{}})
			continue
		}
		c, err := revertOne(ctx, tx, t, names)
		if err != nil {
			return res, err
		}
		if c != nil {
			res.Conflicts = append(res.Conflicts, *c)
			continue
		}
		res.Reverted++
	}
	return res, nil
}

func subset(m map[string]json.RawMessage, names []string) ([]byte, error) {
	out := make(map[string]json.RawMessage, len(names))
	for _, n := range names {
		v := m[n]
		if v == nil {
			v = json.RawMessage("null")
		}
		out[n] = v
	}
	return json.Marshal(out)
}

func revertOne(ctx context.Context, tx pgx.Tx, t *target, names []string) (*Conflict, error) {
	conflict := func(r ConflictReason, cols []string) *Conflict {
		if cols == nil {
			cols = []string{}
		}
		return &Conflict{Table: t.table, RowID: t.row, Reason: r, Columns: cols}
	}
	newVals, err := subset(t.new, names)
	if err != nil {
		return nil, err
	}
	oldVals, err := subset(t.old, names)
	if err != nil {
		return nil, err
	}
	tbl := pgx.Identifier{"public", t.table}.Sanitize()
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.Rollback(ctx) }()

	// Lock the record (FOR UPDATE also applies the UPDATE policy) and list the columns whose value is
	// no longer the run's new value.
	var moved []string
	err = sp.QueryRow(ctx, `SELECT ARRAY(SELECT e.key FROM jsonb_each($2::jsonb) e
		WHERE to_jsonb(t) -> e.key IS DISTINCT FROM e.value ORDER BY e.key)
		FROM `+tbl+` t WHERE t.id = $1 FOR UPDATE`, t.row, newVals).Scan(&moved)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = sp.Rollback(ctx)
		var visible bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+tbl+` WHERE id = $1)`, t.row).Scan(&visible); err != nil {
			return nil, err
		}
		if visible {
			return conflict(NotAllowed, nil), nil
		}
		return conflict(Gone, nil), nil
	}
	if err != nil {
		if refused(err) {
			return conflict(NotAllowed, nil), nil
		}
		return nil, err
	}
	if len(moved) > 0 {
		return conflict(ChangedSince, moved), nil
	}
	if g, ok := revertGuards[t.table]; ok {
		var locked bool
		if err := sp.QueryRow(ctx, `SELECT COALESCE(`+g+`, false) FROM `+tbl+` t WHERE t.id = $1`, t.row).Scan(&locked); err != nil {
			return nil, err
		}
		if locked {
			return conflict(NotAllowed, nil), nil
		}
	}
	sets := make([]string, len(names))
	for i, n := range names {
		id := pgx.Identifier{n}.Sanitize()
		sets[i] = id + " = r." + id
	}
	tag, err := sp.Exec(ctx, `UPDATE `+tbl+` AS t SET `+strings.Join(sets, ", ")+`
		FROM jsonb_populate_record(NULL::`+tbl+`, $2::jsonb) AS r WHERE t.id = $1`, t.row, oldVals)
	if err != nil {
		if refused(err) {
			return conflict(NotAllowed, nil), nil
		}
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return conflict(NotAllowed, nil), nil
	}
	if err := sp.Commit(ctx); err != nil {
		if refused(err) {
			return conflict(NotAllowed, nil), nil
		}
		return nil, err
	}
	return nil, nil
}

// revertGuards are the locks a module enforces in its service, not in the database, that a revert must
// honour like the module's own edits: a booking a reconciliation checkpoint locks (§9.56) keeps its
// categorisation, tax tag and split; its guard trigger covers only amount, day and account.
var revertGuards = map[string]string{
	"transactions":           `finance_tx_locked(t.id, t.account_id, t.booking_date)`,
	"finance_tx_splits":      `(SELECT finance_tx_locked(x.id, x.account_id, x.booking_date) FROM transactions x WHERE x.id = t.tx_id)`,
	"finance_tx_split_parts": `(SELECT finance_tx_locked(x.id, x.account_id, x.booking_date) FROM transactions x WHERE x.id = t.tx_id)`,
}

// refused reports a database refusal of this record (RLS, a guard trigger, a constraint the old value
// no longer meets): the record is listed, the revert goes on.
func refused(err error) bool {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return false
	}
	switch pg.Code[:2] {
	case "LH": // a module's guard trigger (LH409: a locked booking, §9.56)
		return true
	case "23", "42", "22", "P0":
		// integrity (FK, check, unique), privileges/RLS (42501), data (bad value), raise_exception
		return pg.Code != "42P01" && pg.Code != "42703" // a missing table/column is a bug, not a refusal
	}
	return false
}
