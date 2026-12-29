package history

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// A run recorded before the rule-id rewrite names bare tax rule ids and origins; the revert compares
// and restores them in the stored form since the contract release (T10), so the row does not read as
// changed since and the old value passes the CHECK. Other tables and columns stay as recorded.
func TestRevertComparesTheStoredRuleForm(t *testing.T) {
	item, finding, task := uuid.New(), uuid.New(), uuid.New()
	ts := collect([]Change{
		{Table: "tax_items", RowID: item, Op: OpUpdate, Fields: []Field{
			{Column: "origin", Old: json.RawMessage(`"rule:R014"`), New: json.RawMessage(`"rule:R036"`)},
			{Column: "amount", Old: json.RawMessage(`1`), New: json.RawMessage(`2`)}}},
		{Table: "tax_findings", RowID: finding, Op: OpUpdate, Fields: []Field{
			{Column: "rule_id", Old: json.RawMessage(`"R010"`), New: json.RawMessage(`"de:R010"`)}}},
		{Table: "tasks", RowID: task, Op: OpUpdate, Fields: []Field{
			{Column: "origin", Old: json.RawMessage(`"rule:R014"`), New: json.RawMessage(`null`)}}},
	})
	got := map[uuid.UUID]*target{}
	for _, x := range ts {
		got[x.row] = x
	}
	for _, c := range []struct {
		row      uuid.UUID
		col, old string
		new      string
	}{
		{item, "origin", `"rule:de:R014"`, `"rule:de:R036"`},
		{item, "amount", `1`, `2`},
		{finding, "rule_id", `"de:R010"`, `"de:R010"`},
		{task, "origin", `"rule:R014"`, `null`},
	} {
		x := got[c.row]
		if string(x.old[c.col]) != c.old || string(x.new[c.col]) != c.new {
			t.Errorf("%s.%s: old %s new %s, want %s %s", x.table, c.col, x.old[c.col], x.new[c.col], c.old, c.new)
		}
	}
}
