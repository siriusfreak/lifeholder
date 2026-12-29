package investtax

import (
	"context"
	"errors"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

type fakeLedger struct {
	j     string
	facts any
	err   error
}

func (l fakeLedger) Jurisdiction() string { return l.j }

func (l fakeLedger) YearFacts(context.Context, scope.Scope, int) (any, error) { return l.facts, l.err }

func (l fakeLedger) Checks(context.Context, scope.Scope, int) ([]Finding, error) { return nil, nil }

func TestLedgers(t *testing.T) {
	ls, err := NewLedgers(fakeLedger{j: "DE"}, nil, fakeLedger{j: "NL"})
	if err != nil {
		t.Fatal(err)
	}
	if l, ok := ls.For("DE"); !ok || l.Jurisdiction() != "DE" {
		t.Error("DE ledger missing")
	}
	if _, ok := ls.For("AT"); ok {
		t.Error("AT has no ledger")
	}
	if got := ls.Jurisdictions(); len(got) != 2 || got[0] != "DE" || got[1] != "NL" {
		t.Errorf("jurisdictions %v", got)
	}
	if _, err := NewLedgers(fakeLedger{j: "DE"}, fakeLedger{j: "DE"}); !errors.Is(err, ErrLedger) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := NewLedgers(fakeLedger{j: "de"}); !errors.Is(err, ErrLedger) {
		t.Errorf("lower-case jurisdiction: %v", err)
	}
}

func TestFactsGathersYearFacts(t *testing.T) {
	type kap struct{ n int }
	fs, err := taxsys.NewFactSources(Facts(fakeLedger{j: "DE", facts: kap{n: 3}}, "de:capital_kap"),
		Facts(fakeLedger{j: "NL", err: errors.New("down")}, "nl:capital"))
	if err != nil {
		t.Fatal(err)
	}
	set := fs.Gather(context.Background(), scope.Scope{}, 2025,
		[]taxsys.FactRequest{{Kind: "de:capital_kap"}, {Kind: "nl:capital"}}, nil)
	v, st, err := taxsys.FactOf[kap](set, taxsys.FactRequest{Kind: "de:capital_kap"})
	if err != nil || st != taxsys.SourceOK || v.n != 3 {
		t.Errorf("de: %v %s %v", v, st, err)
	}
	if f, _ := set.Get(taxsys.FactRequest{Kind: "nl:capital"}); f.State != taxsys.SourceFailed {
		t.Errorf("nl: %s", f.State)
	}
}

func TestValidCode(t *testing.T) {
	for code, want := range map[string]bool{"de:loss_certificate": true, "de:exemption_over_allowance": true,
		"loss_certificate": false, "DE:x": false, "de:Loss": false} {
		if ValidCode(code) != want {
			t.Errorf("%q", code)
		}
	}
}
