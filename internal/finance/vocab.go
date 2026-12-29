package finance

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// The open value sets of finance (ADR 0002 §3): a bank link's provider, where an account and a
// booking come from, and a booking's tax tag (also a rule's and a split part's). The values below
// are the module's; a bank or statement plugin registers its own provider and sources, a pack its
// tax tags ("nl:zorgkosten"). An unprefixed tax tag is a legacy German one, never rewritten. The
// database checks only the shapes.
const (
	SetBankProvider = "bank_connections.provider"
	SetAccountSrc   = "accounts.source"
	SetTxSource     = "transactions.source"
	SetTaxTag       = "transactions.tax_tag"
)

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{
		{Name: SetBankProvider, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: "bank_connections", Column: "provider"},
			{Table: "bank_link_attempts", Column: "provider"}},
			Doc: "the account-information provider of a bank link: a bank plugin's unit id"},
		{Name: SetAccountSrc, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: "accounts", Column: "source"}},
			Doc: "where an account's bookings come from: a bank link, statement files, or the cash wallet"},
		{Name: SetTxSource, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: "transactions", Column: "source"}},
			Doc: "where a booking came from: a bank link, a statement format, or a cash entry"},
		{Name: SetTaxTag, Shape: vocab.ShapeTaxTag, Namespaced: true, Columns: []vocab.Column{{Table: "transactions", Column: "tax_tag"},
			{Table: "finance_rules", Column: "tax_tag"}, {Table: "finance_tx_split_parts", Column: "tax_tag"}},
			Doc: "which part of the tax return a booking may feed; unprefixed = the legacy German tags, a pack's are namespaced"},
	}
}

func vocabulary() []vocab.Entry {
	out := vocab.Values(SetBankProvider, string(AccountEnableBanking))
	out = append(out, vocab.Values(SetAccountSrc, string(AccountEnableBanking), string(AccountFile), string(AccountCash))...)
	out = append(out, vocab.Values(SetTxSource, string(TxEnableBanking), string(TxCAMT053), string(TxMT940), string(TxCSV),
		string(TxCash))...)
	tags := make([]string, len(AllTaxTags))
	for i, t := range AllTaxTags {
		tags[i] = string(t)
	}
	return append(out, vocab.Values(SetTaxTag, tags...)...)
}

func newVocab() *vocab.Holder { return vocab.NewHolder("finance", vocabularySets(), vocabulary()) }

// financeVocab is the module's handle on the vocabulary. The tax tag is checked by validators that
// run without the service (rules, category changes, bulk edits, saved views, split parts), so the
// handle is the package's: one finance module per process, and Module.UseVocabulary hands it the
// composition's registry before anything serves. Until then it knows the module's own values.
var financeVocab = newVocab()

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: today's providers, sources and tax tags.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer.
func (*Module) UseVocabulary(r *vocab.Registry) { financeVocab.UseVocabulary(r) }

// knownTaxTag reports whether a booking, rule or split part may carry t: one of the module's tags
// (TaxTag.Valid) or one a pack registers.
func knownTaxTag(t TaxTag) bool { return financeVocab.Known(SetTaxTag, string(t)) }

// checkSource refuses an account or booking source no unit registers.
func checkSource(set, src string) error {
	if err := financeVocab.Check(set, src); err != nil {
		return fmt.Errorf("%w: source: %w", ErrInvalid, err)
	}
	return nil
}
