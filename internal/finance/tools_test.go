package finance

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type hiddenQuerier struct{ fakeQuerier }

func (q *hiddenQuerier) ListTransactions(_ context.Context, _ scope.Scope, f TxFilter) (TxPage, error) {
	q.filter = f
	hidden, open := sampleTx(), sampleTx()
	hidden.HiddenBy = HiddenByUser
	return TxPage{Items: []Transaction{hidden, open}}, nil
}

// query_transactions marks a booking its owner hid from the others under both names for one
// release (ADR 0008 §7): hidden_from_others and the previous releases' hidden_from_spouse.
func TestQueryToolHiddenUnderBothNames(t *testing.T) {
	out, err := queryForAgent(context.Background(), &hiddenQuerier{}, me, QueryTransactionsInput{})
	if err != nil || len(out.Transactions) != 2 {
		t.Fatalf("query = %+v %v", out, err)
	}
	var rows []map[string]any
	b, _ := json.Marshal(out.Transactions)
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0]["hidden_from_others"] != true || rows[0]["hidden_from_spouse"] != true {
		t.Errorf("hidden booking = %s", b)
	}
	for _, k := range []string{"hidden_from_others", "hidden_from_spouse"} {
		if _, ok := rows[1][k]; ok {
			t.Errorf("a booking nobody hid has %s: %s", k, b)
		}
	}
}
