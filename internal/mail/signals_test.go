package mail

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The readers' tests run neutral fixture signals over the example mails: the real German patterns
// are the pack's and are tested there (packs/de/mail).
var (
	testTaxNotice = port.Signal{Purpose: port.SignalTaxNotice, Key: "test.notice", Sender: `(^|[@.])elster\.de$`,
		VerifiedSender: true, Subject: `bereitgestellter\s+bescheid`, Body: `bescheid\s+liegt\s.{0,40}postfach`}
	testDunning = port.Signal{Purpose: port.SignalDunning, Key: "test.dunning", Subject: `mahnung`, Body: `hauptforderung`}
)

func TestFixtureSignalsAreValid(t *testing.T) {
	if err := port.CheckSignals([]port.Signal{testTaxNotice, testDunning}); err != nil {
		t.Fatal(err)
	}
}

// Without a pack, or with a pack that contributes no signal of the purpose, the readers answer
// nothing and never query (the country-neutral default).
func TestSignalsNeutralDefault(t *testing.T) {
	ctx := context.Background()
	s := scope.Scope{}
	for name, src := range map[string]signalSource{"no resolver": packSignals(nil), "no pack": packSignals(pack.Fixed(nil)),
		"other purpose": fixedSignals(testDunning)} {
		if got, err := (ElsterReader{db: nil, signals: src}).ElsterNotices(ctx, s, time.Time{}); err != nil || got != nil {
			t.Errorf("%s: notices %v %v", name, got, err)
		}
	}
	if got, err := (DunningReader{signals: fixedSignals(testTaxNotice)}).DunningMails(ctx, s, time.Time{}); err != nil || got != nil {
		t.Errorf("dunning without its signals: %v %v", got, err)
	}
	// A tax-notice signal without a verified sender, or with a broken pattern, is dropped before
	// any query (the start checks the enabled packs' signals; a resolver it did not check is read
	// with the same care).
	for name, sig := range map[string]port.Signal{
		"unverified": {Purpose: port.SignalTaxNotice, Key: "k", Subject: "bescheid"},
		"bad regex":  {Purpose: port.SignalDunning, Key: "k", Subject: "(x"},
	} {
		if got := signalsOf([]port.Signal{sig}, sig.Purpose); got != nil {
			t.Errorf("%s: kept %v", name, got)
		}
	}
}

func TestCheckSignals(t *testing.T) {
	for name, tc := range map[string]struct {
		ss   []port.Signal
		want string
	}{
		"no key":         {[]port.Signal{{Purpose: port.SignalDunning, Subject: "x"}}, "without a key"},
		"duplicate":      {[]port.Signal{testDunning, testDunning}, "duplicate"},
		"purpose":        {[]port.Signal{{Purpose: "other", Key: "k", Subject: "x"}}, "unknown purpose"},
		"no pattern":     {[]port.Signal{{Purpose: port.SignalDunning, Key: "k"}}, "neither"},
		"unverified tax": {[]port.Signal{{Purpose: port.SignalTaxNotice, Key: "k", Sender: "x", Subject: "x"}}, "verified sender"},
		"bad regex":      {[]port.Signal{{Purpose: port.SignalDunning, Key: "k", Subject: "(x"}}, "subject pattern"},
	} {
		if err := port.CheckSignals(tc.ss); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// PostgreSQL's word-boundary escape passes the syntax check.
	if err := port.CheckSignals([]port.Signal{{Purpose: port.SignalDunning, Key: "k", Body: `\m[1-3]\.\s*mahnung`}}); err != nil {
		t.Error(err)
	}
}

// TestCheckPackSignals: a pack's broken signals stop the start naming the pack and the signal;
// valid ones and a pack without signals pass (CheckPackSignals over the enabled packs).
func TestCheckPackSignals(t *testing.T) {
	if err := checkPackSignals("xa", port.SignalList{testTaxNotice, testDunning}); err != nil {
		t.Fatal(err)
	}
	if err := checkPackSignals("xa", port.SignalList{}); err != nil {
		t.Fatal(err)
	}
	err := checkPackSignals("xa", port.SignalList{testDunning,
		{Purpose: port.SignalTaxNotice, Key: "xa.notice", Sender: `(^|[@.])example\.org$`, Subject: "bescheid"}})
	if err == nil || !strings.Contains(err.Error(), "pack xa: mail signals: mail signal xa.notice: a tax notice needs a verified sender") {
		t.Fatalf("unverified tax notice: %v", err)
	}
	if err := CheckPackSignals(nil); err != nil {
		t.Fatalf("no packs: %v", err)
	}
}
