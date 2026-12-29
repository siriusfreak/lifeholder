package taxsys

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestFactKindShape(t *testing.T) {
	for _, k := range CoreFactKinds {
		if !k.Valid() || k.Namespace() != "" {
			t.Errorf("core kind %q: valid %v namespace %q", k, k.Valid(), k.Namespace())
		}
	}
	for k, want := range map[FactKind]bool{"de:capital_kap": true, "nl:box3.assets": true, "": false, "Wages": false,
		"deu:capital": false, "de:": false, "de:capital kap": false} {
		if k.Valid() != want {
			t.Errorf("%q valid = %v, want %v", k, !want, want)
		}
	}
	if ns := FactKind("de:capital_kap").Namespace(); ns != "de" {
		t.Errorf("namespace %q", ns)
	}
}

func TestFactRequestValidateAndKey(t *testing.T) {
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := (FactRequest{Kind: FactBalancesAt}).Validate(); !errors.Is(err, ErrFactRequest) {
		t.Errorf("balances_at without a day: %v", err)
	}
	noon := jan.Add(12 * time.Hour)
	if err := (FactRequest{Kind: FactBalancesAt, On: &noon}).Validate(); !errors.Is(err, ErrFactRequest) {
		t.Errorf("a day at noon: %v", err)
	}
	r := On(FactBalancesAt, time.Date(2026, 1, 1, 23, 0, 0, 0, time.FixedZone("x", 3600)))
	if err := r.Validate(); err != nil || r.Key() != "balances_at@2026-01-01" {
		t.Errorf("On: %v %q", err, r.Key())
	}
	if k := (FactRequest{Kind: FactWages}).Key(); k != "wages" {
		t.Errorf("key %q", k)
	}
}

type fakeFacts struct {
	kind  FactKind
	value any
	state SourceState
	err   error
	calls *atomic.Int32
}

func (f fakeFacts) Kind() FactKind { return f.kind }

func (f fakeFacts) Gather(_ context.Context, _ scope.Scope, _ int, _ FactRequest) (any, SourceState, error) {
	if f.calls != nil {
		f.calls.Add(1)
	}
	return f.value, f.state, f.err
}

func TestFactSourcesGather(t *testing.T) {
	var calls atomic.Int32
	fs, err := NewFactSources(
		fakeFacts{kind: FactWages, value: []string{"a", "b"}, calls: &calls},
		fakeFacts{kind: FactWorkdays, value: []string{}, calls: &calls},
		fakeFacts{kind: FactDocuments, err: errors.New("down"), value: []string{"x"}, calls: &calls},
		fakeFacts{kind: "de:capital_kap", value: map[string]int{"k": 1}, state: SourceOK, calls: &calls},
		fakeFacts{kind: FactNotices, calls: &calls}, // not asked for
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	needs := []FactRequest{{Kind: FactWages}, {Kind: FactWorkdays}, {Kind: "de:capital_kap"}, {Kind: FactDocuments},
		{Kind: FactSubscriptions}, {Kind: FactBalancesAt}}
	var failed []string
	set := fs.Gather(context.Background(), scope.Scope{}, 2026, needs, func(r FactRequest, err error) {
		failed = append(failed, r.Key())
	})
	want := []struct {
		state SourceState
		count int
	}{{SourceOK, 2}, {SourceEmpty, 0}, {SourceOK, 1}, {SourceFailed, 0}, {SourceNotConnected, 0}, {SourceFailed, 0}}
	got := set.Facts()
	if len(got) != len(want) {
		t.Fatalf("%d facts", len(got))
	}
	for i, w := range want {
		if got[i].Request.Key() != needs[i].Key() || got[i].State != w.state || got[i].Count != w.count {
			t.Errorf("fact %d = %s %s %d, want %s %d", i, got[i].Request.Key(), got[i].State, got[i].Count, w.state, w.count)
		}
	}
	if got[3].Value != nil {
		t.Error("a failed fact keeps no value")
	}
	if n := calls.Load(); n != 4 {
		t.Errorf("%d providers asked, want exactly the 4 needed", n)
	}
	if len(failed) != 2 { // documents' error and the balances_at request without a day
		t.Errorf("failed %v", failed)
	}
	v, st, err := FactOf[[]string](set, FactRequest{Kind: FactWages})
	if err != nil || st != SourceOK || len(v) != 2 {
		t.Errorf("FactOf: %v %s %v", v, st, err)
	}
	if _, _, err := FactOf[[]int](set, FactRequest{Kind: FactWages}); !errors.Is(err, ErrFactType) {
		t.Errorf("wrong type: %v", err)
	}
	if _, st, err := FactOf[[]string](set, FactRequest{Kind: FactDependants}); err != nil || st != SourceNotConnected {
		t.Errorf("not asked: %s %v", st, err)
	}
}

func TestNewFactSourcesRefusesDuplicatesAndBadKinds(t *testing.T) {
	if _, err := NewFactSources(fakeFacts{kind: FactWages}, fakeFacts{kind: FactWages}); !errors.Is(err, ErrFactSource) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := NewFactSources(fakeFacts{kind: "Wages"}); !errors.Is(err, ErrFactSource) {
		t.Errorf("bad kind: %v", err)
	}
	var typedNil *fakeFacts
	fs, err := NewFactSources(typedNil)
	if err != nil || len(fs.Kinds()) != 0 {
		t.Errorf("a typed nil provider is no provider: %v %v", fs.Kinds(), err)
	}
}

// fakeSystem is a System that needs no facts.
type fakeSystem struct{}

func (fakeSystem) Jurisdiction() string { return "XX" }
func (fakeSystem) Years() []YearParams  { return nil }
func (fakeSystem) Evaluate(context.Context, Snapshot) (Evaluation, error) {
	return Evaluation{}, nil
}
func (fakeSystem) Estimate(context.Context, Snapshot, Scenario) (Result, error) { return nil, nil }
func (fakeSystem) Deadlines(int, json.RawMessage, region.DeadlineRules) []Deadline {
	return nil
}
func (fakeSystem) Prepayments(int, []Notice, region.DeadlineRules) []Instalment { return nil }
func (fakeSystem) Validate(Field, string) error                                 { return nil }

type needer struct{ fakeSystem }

func (needer) FactNeeds(int) []FactRequest { return []FactRequest{{Kind: FactWages}} }

func TestNeeds(t *testing.T) {
	if n := Needs(needer{}, 2026); len(n) != 1 || n[0].Kind != FactWages {
		t.Errorf("needs %v", n)
	}
	if n := Needs(fakeSystem{}, 2026); n != nil {
		t.Errorf("a system without FactNeeds needs nothing, got %v", n)
	}
}

func TestBalanceOrigins(t *testing.T) {
	for _, o := range []BalanceOrigin{OriginEntered, OriginStatement} {
		if !o.Overrides() || !o.Valid() {
			t.Errorf("%s", o)
		}
	}
	for _, o := range []BalanceOrigin{OriginProvider, OriginComputed, OriginBrokerMark, OriginUnknown} {
		if o.Overrides() || !o.Valid() {
			t.Errorf("%s", o)
		}
	}
	if BalanceOrigin("guess").Valid() {
		t.Error("unknown origin valid")
	}
	if (Balance{SubjectID: uuid.New(), Origin: OriginUnknown}).Known() {
		t.Error("unknown balance known")
	}
}
