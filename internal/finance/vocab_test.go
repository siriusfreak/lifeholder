package finance

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The sets hold exactly the values the closed CHECKs listed before F5.
func TestVocabularyIsTodaysValues(t *testing.T) {
	reg := vocabtest.Registry(t, vocabtest.Owner("finance", &Module{}))
	for set, want := range map[string][]string{
		SetBankProvider: {"enablebanking"},
		SetAccountSrc:   {"cash", "enablebanking", "file"},
		SetTxSource:     {"camt053", "cash", "csv", "enablebanking", "mt940"},
		SetTaxTag: {"handwerker_35a", "haushaltsnah_35a", "kapital", "kinderbetreuung", "kirchensteuer", "krankheitskosten",
			"spende", "vorsorge", "werbungskosten"},
	} {
		var got []string
		for _, e := range reg.Keys(set) {
			got = append(got, e.Key)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", set, got, want)
		}
	}
}

// useVocabulary hands the package's handle reg for one test and puts the module's own back after
// (an atomic store either way: nothing reads a half-set handle).
func useVocabulary(t *testing.T, reg *vocab.Registry) {
	t.Helper()
	own := vocabtest.Registry(t, vocabtest.Owner("finance", &Module{}))
	(&Module{}).UseVocabulary(reg)
	t.Cleanup(func() { financeVocab.UseVocabulary(own) })
}

// A pack's tax tag is stored on a booking, a rule and a split part once the pack registers it;
// before that the write paths refuse it. A plugin's account and booking sources likewise. The
// database checks the shapes only.
func TestTaxTagAndSourceWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	tag := TaxTag("nl:zorgkosten")
	acct := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, acct, raw("2026-11-01", "-80.00", "Apotheek", "recept"))
	tx, _ := byCounterparty(f.txs(t, A, TxFilter{}), "Apotheek")
	rule := Rule{Field: FieldMerchant, Op: OpContains, Value: "apotheek", CategoryKey: "groceries", TaxTag: tag}
	split := SplitInput{Parts: []SplitPart{{Category: "groceries", Amount: decimal.RequireFromString("-50"), TaxTag: tag},
		{Category: "groceries", Amount: decimal.RequireFromString("-30")}}}
	newAcct := func(src AccountSource) error {
		return f.db.InScope(ctx, A, func(tx pgx.Tx) error {
			_, err := insertAccount(ctx, tx, A, newAccount{source: src, visibility: scope.Private, name: "GoCardless",
				currency: "EUR", providerUID: uuid.NewString()})
			return err
		})
	}

	if _, _, err := f.svc.Categorize(ctx, A, tx.ID, CategoryChange{Category: "groceries", TaxTag: &tag}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered tag on a booking: %v", err)
	}
	if _, err := f.svc.CreateRule(ctx, A, rule); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered tag on a rule: %v", err)
	}
	if _, err := normalizeSplit(split, decimal.RequireFromString("-80")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered tag on a split part: %v", err)
	}
	if _, err := f.svc.ListTransactions(ctx, A, TxFilter{TaxTag: tag}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("filter by an unregistered tag: %v", err)
	}
	if err := newAcct("gocardless"); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered account source: %v", err)
	}

	useVocabulary(t, vocabtest.Registry(t, vocabtest.Owner("finance", &Module{}),
		vocab.Declared{Unit: "nl", Entries: vocab.Values(SetTaxTag, string(tag))},
		vocab.Declared{Unit: "gocardless", Entries: append(vocab.Values(SetAccountSrc, "gocardless"),
			vocab.Values(SetTxSource, "gocardless")...)}))
	got, _, err := f.svc.Categorize(ctx, A, tx.ID, CategoryChange{Category: "groceries", TaxTag: &tag})
	if err != nil || got.TaxTag != tag {
		t.Fatalf("booking: %q %v", got.TaxTag, err)
	}
	r, err := f.svc.CreateRule(ctx, A, rule)
	if err != nil || r.TaxTag != tag {
		t.Fatalf("rule: %q %v", r.TaxTag, err)
	}
	if _, err := normalizeSplit(split, decimal.RequireFromString("-80")); err != nil {
		t.Fatalf("split part: %v", err)
	}
	page, err := f.svc.ListTransactions(ctx, A, TxFilter{TaxTag: tag})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("filter: %d %v", len(page.Items), err)
	}
	if err := newAcct("gocardless"); err != nil {
		t.Fatalf("plugin account source: %v", err)
	}
	f.ingestFrom(t, A, acct, "gocardless", raw("2026-11-02", "-5.00", "Bakker", "brood"))
}

func TestKeysInAnswers(t *testing.T) {
	sc := scope.Scope{}
	core := txToProto(Transaction{TaxTag: TagVorsorge, Source: TxCSV}, sc)
	pack := txToProto(Transaction{TaxTag: "nl:zorgkosten", Source: "gocardless"}, sc)
	if core.GetTaxTag() != financev1.TaxTag_TAX_TAG_VORSORGE || core.GetTaxTagKey() != "vorsorge" ||
		core.GetSource() != financev1.TransactionSource_TRANSACTION_SOURCE_CSV || core.GetSourceKey() != "csv" {
		t.Errorf("core: %v", core)
	}
	if pack.GetTaxTag() != financev1.TaxTag_TAX_TAG_UNSPECIFIED || pack.GetTaxTagKey() != "nl:zorgkosten" ||
		pack.GetSource() != financev1.TransactionSource_TRANSACTION_SOURCE_UNSPECIFIED || pack.GetSourceKey() != "gocardless" {
		t.Errorf("pack: %v", pack)
	}
	if untagged := txToProto(Transaction{Source: TxCSV}, sc); untagged.TaxTagKey != nil {
		t.Errorf("untagged: %q", untagged.GetTaxTagKey())
	}
	if a := accountToProto(Account{Source: AccountFile}, sc); a.GetSourceKey() != "file" {
		t.Errorf("account: %q", a.GetSourceKey())
	}
	if p := splitPartToProto(SplitPart{TaxTag: "nl:zorgkosten"}, "EUR"); p.GetTaxTagKey() != "nl:zorgkosten" || p.TaxTag == nil {
		t.Errorf("split part: %v", p)
	}
}
