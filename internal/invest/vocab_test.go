package invest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	investv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/invest/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The sets hold exactly the values the closed CHECKs listed before F5: invest's own, and with the
// broker plugins' (their stand-ins here) the rest.
func TestVocabularyIsTodaysBrokersAndSources(t *testing.T) {
	core := map[string][]string{
		SetBroker:       {"other"},
		SetImportSource: {"broker_pdf"},
		SetEventSource:  {"broker_pdf", "manual"},
		SetPriceSource:  {"manual"},
	}
	all := map[string][]string{
		SetBroker:       {"equateplus", "ibkr", "other", "trade_republic"},
		SetImportSource: {"broker_pdf", "equateplus_csv", "ibkr_flex", "tr_csv"},
		SetEventSource:  {"broker_pdf", "equateplus_csv", "ibkr_flex", "manual", "tr_csv"},
		SetPriceSource:  {"ibkr_flex", "manual"},
	}
	for _, tc := range []struct {
		reg  *vocab.Registry
		want map[string][]string
	}{
		{vocabtest.Registry(t, vocabtest.Owner("invest", &Module{})), core},
		{testVocabulary(t), all},
	} {
		for set, want := range tc.want {
			var got []string
			for _, e := range tc.reg.Keys(set) {
				got = append(got, e.Key)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s = %v, want %v", set, got, want)
			}
		}
	}
}

// A broker plugin's broker is stored once registered; before that CreateAccount refuses it with the
// vocabulary's error. Its import, event and price sources fit the columns' shapes.
func TestBrokerAndSourceWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	in := CreateAccountInput{Broker: "scalable", AccountRef: "SC-1", Label: "Scalable"}
	if _, _, err := f.svc.CreateAccount(ctx, A, in); !errors.Is(err, vocab.ErrUnknown) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered broker: %v", err)
	}
	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocabtest.Owner("invest", &Module{}),
		vocab.Declared{Unit: "scalable", Entries: append(vocab.Values(SetBroker, "scalable"),
			append(vocab.Values(SetImportSource, "scalable_csv"), append(vocab.Values(SetEventSource, "scalable_csv"),
				vocab.Values(SetPriceSource, "scalable_csv")...)...)...)}))
	acct, created, err := f.svc.CreateAccount(ctx, A, in)
	if err != nil || !created || acct.Broker != "scalable" {
		t.Fatalf("create: %+v %v %v", acct.Broker, created, err)
	}
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		if _, err := insertImport(ctx, tx, A, scope.Private, &acct.ID, "scalable_csv", ImportRunning, "x.csv", nil); err != nil {
			return err
		}
		inst, err := upsertInstrumentForTest(ctx, tx, A)
		if err != nil {
			return err
		}
		if err := upsertPrice(ctx, tx, A, inst, scope.Private, time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(10),
			"scalable_csv"); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, kind, trade_date,
			currency, amount, amount_eur, source, source_id) VALUES ($1, $2, 'private', $3, 'deposit', '2026-03-02', 'EUR', 100, 100,
			'scalable_csv', 'e1')`, A.UserID, A.HouseholdID, acct.ID)
		return err
	})
	if err != nil {
		t.Fatalf("a plugin's rows: %v", err)
	}
}

// upsertInstrumentForTest adds one instrument the caller owns.
func upsertInstrumentForTest(ctx context.Context, tx pgx.Tx, sc scope.Scope) (id uuid.UUID, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO instruments (owner_id, household_id, visibility, isin, name, kind)
		VALUES ($1, $2, 'private', 'DE000A0F5UF5', 'Test', 'etf') RETURNING id`, sc.UserID, sc.HouseholdID).Scan(&id)
	return id, err
}

func TestBrokerKeysInAnswers(t *testing.T) {
	sc := scope.Scope{}
	core, plugin := accountToProto(Account{Broker: BrokerIBKR}, sc), accountToProto(Account{Broker: "scalable"}, sc)
	if core.GetBroker() != investv1.Broker_BROKER_IBKR || core.GetBrokerKey() != "ibkr" {
		t.Errorf("core account: %v %q", core.GetBroker(), core.GetBrokerKey())
	}
	if plugin.GetBroker() != investv1.Broker_BROKER_UNSPECIFIED || plugin.GetBrokerKey() != "scalable" {
		t.Errorf("plugin account: %v %q", plugin.GetBroker(), plugin.GetBrokerKey())
	}
	ev := eventToProto(Event{Source: "scalable_csv"}, sc)
	if ev.GetSource() != investv1.Source_SOURCE_UNSPECIFIED || ev.GetSourceKey() != "scalable_csv" {
		t.Errorf("event: %v %q", ev.GetSource(), ev.GetSourceKey())
	}
	if im := importToProto(Import{Source: SourceTRCSV}, sc); im.GetSourceKey() != "tr_csv" || im.GetSource() != investv1.Source_SOURCE_TR_CSV {
		t.Errorf("import: %v %q", im.GetSource(), im.GetSourceKey())
	}
	p := previewEventToProto(PreviewEvent{MatchSource: SourceManual})
	if p.GetMatchSourceKey() != "manual" || previewEventToProto(PreviewEvent{}).MatchSourceKey != nil {
		t.Errorf("preview: %q", p.GetMatchSourceKey())
	}
}
