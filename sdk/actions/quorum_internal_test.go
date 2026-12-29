package actions

import (
	"testing"

	"github.com/google/uuid"
)

func members(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}

// The policy's counts, clamped to the other adults there are: today's rule with one other adult,
// nobody to ask in a one-member household.
func TestQuorumCounts(t *testing.T) {
	for _, tc := range []struct {
		pol            ApprovalPolicy
		others         int
		needed, vetoes int
	}{
		{DefaultApprovalPolicy(), 0, 0, 0},
		{DefaultApprovalPolicy(), 1, 1, 1},
		{DefaultApprovalPolicy(), 2, 1, 1},
		{ApprovalPolicy{QuorumAllAdults, VetoAny}, 0, 0, 0},
		{ApprovalPolicy{QuorumAllAdults, VetoAny}, 3, 3, 1},
		{ApprovalPolicy{QuorumMajority, VetoMajority}, 1, 1, 1},
		{ApprovalPolicy{QuorumMajority, VetoMajority}, 2, 2, 2},
		{ApprovalPolicy{QuorumMajority, VetoMajority}, 3, 2, 2},
		{ApprovalPolicy{QuorumMajority, VetoMajority}, 4, 3, 3},
		{ApprovalPolicy{QuorumNone, VetoNone}, 2, 0, 0},
		// Unknown rules fail closed.
		{ApprovalPolicy{"everyone", "nobody"}, 3, 3, 1},
	} {
		q := quorumOf(tc.pol, members(tc.others))
		if q.needed != tc.needed || q.vetoes != tc.vetoes || len(q.approvers) != tc.others {
			t.Errorf("%+v of %d = needed %d vetoes %d, want %d %d", tc.pol, tc.others, q.needed, q.vetoes, tc.needed, tc.vetoes)
		}
	}
}

func TestQuorumTally(t *testing.T) {
	b, c, late := uuid.New(), uuid.New(), uuid.New()
	q := quorum{approvers: []uuid.UUID{b, c}, needed: 2, vetoes: 2}
	t1 := q.count([]reactionRow{{b, ReactionApproval}, {late, ReactionApproval}, {b, ReactionApproval}})
	if len(t1.approvedBy) != 1 || q.met(t1) || q.stopped(t1) {
		t.Fatalf("one approver of two (and a member not asked) = %+v", t1)
	}
	// A veto after an approval withdraws it; with two needed, one veto leaves too few.
	t2 := q.count([]reactionRow{{b, ReactionApproval}, {b, ReactionVeto}, {c, ReactionApproval}})
	if len(t2.approvedBy) != 1 || len(t2.vetoedBy) != 1 || q.met(t2) || !q.stopped(t2) {
		t.Fatalf("approval then veto = %+v", t2)
	}
	any1 := quorum{approvers: []uuid.UUID{b, c}, needed: 1, vetoes: 2}
	if t3 := any1.count([]reactionRow{{b, ReactionVeto}}); any1.stopped(t3) {
		t.Fatal("a minority veto stopped a plan one approval completes")
	}
	if (quorum{}).met(tally{}) != true || (quorum{}).stopped(tally{}) {
		t.Fatal("the empty quorum")
	}
}

// A stored plan's quorum is its columns (the contract release gave the plans of the release before
// the quorum theirs, 20270204230500).
func TestStoredQuorum(t *testing.T) {
	b := uuid.New()
	if q := storedQuorum(0, 1, []uuid.UUID{b}); q.needed != 0 || q.vetoes != 1 || !q.approver(b) {
		t.Fatalf("stored, policy none = %+v", q)
	}
	if q := storedQuorum(1, 1, []uuid.UUID{b}); q.needed != 1 || !q.approver(b) {
		t.Fatalf("stored = %+v", q)
	}
}

func TestParsePolicy(t *testing.T) {
	for raw, want := range map[string]ApprovalPolicy{
		`{"shared_c3": "any_other_adult", "veto": "any"}`: DefaultApprovalPolicy(),
		`{}`:                                 DefaultApprovalPolicy(),
		`{"shared_c3": "majority"}`:          {QuorumMajority, VetoAny},
		`{"shared_c3": "x", "veto": "y"}`:    {QuorumAllAdults, VetoAny},
		`{"veto": "none", "future": [1, 2]}`: {QuorumAnyOtherAdult, VetoNone},
		`not json`:                           {QuorumAllAdults, VetoAny},
	} {
		if got := parsePolicy([]byte(raw)); got != want {
			t.Errorf("parsePolicy(%s) = %+v, want %+v", raw, got, want)
		}
	}
}

// The hint names the autonomy page as the person's UI does; English is the key's fallback.
func TestHintText(t *testing.T) {
	if en := HintText(HintPolicyForbidden, "en"); en != ErrPolicyForbidden.Hint || en != HintText(HintPolicyForbidden, "nl") {
		t.Fatalf("en hint = %q", en)
	}
	if de := HintText(HintPolicyForbidden, "de"); de == ErrPolicyForbidden.Hint { // the German UI's names (locales/de.yaml)
		t.Errorf("de hint = %q", de)
	}
	for _, r := range ErrPolicyForbidden.Hint {
		if r >= 'А' && r <= 'я' {
			t.Fatalf("the English hint has Russian in it: %q", ErrPolicyForbidden.Hint)
		}
	}
	if ru := HintText(HintPolicyForbidden, "ru"); ru == ErrPolicyForbidden.Hint {
		t.Fatal("no Russian hint")
	}
	if HintText("no.such.key", "ru") != "no.such.key" {
		t.Fatal("unknown key")
	}
}
