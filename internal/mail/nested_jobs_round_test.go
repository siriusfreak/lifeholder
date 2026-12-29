package mail

import (
	"encoding/json"
	"testing"
)

// A full batch queues the next run while the current one is still running. ReparseNestedArgs is
// unique by args with «running» in ByState, so the follow-up must differ in its args or River drops
// it and the pass stops after the first batch.
func TestReparseFollowUpArgsDiffer(t *testing.T) {
	if !(ReparseNestedArgs{}).InsertOpts().UniqueOpts.ByArgs {
		t.Skip("not unique by args any more; the round is then not needed")
	}
	a, _ := json.Marshal(ReparseNestedArgs{Round: 0})
	b, _ := json.Marshal(ReparseNestedArgs{Round: 1})
	if string(a) == string(b) {
		t.Fatalf("follow-up args equal the running job's args: %s", a)
	}
}
