package finance

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The data catalogues finance reads from a country pack (ADR 0004 §3): the merchant and
// institution catalogue (which prices and subscriptions read too), bank statement profiles, MT940
// dialects, the category labels and tax tags, and the built-in booking rules. The kinds live in the
// port, not in the module, so that a pack's own tests (packs/<id> may import ports) and the other
// modules reading the merchant catalogue link the same declarations. This file checks what a file
// says on its own (shapes, closed lists of the schema); finance checks, when the catalogues are
// installed, what refers to its own data (category keys, account kinds, finish steps).

// Catalogue kinds finance declares.
var (
	MerchantsKind = catalog.Kind[MerchantsFile, *MerchantsFile]{ID: "merchants", Schema: 1, UniqueKeys: true,
		Check: checkMerchants}
	BankCSVKind = catalog.Kind[BankCSVFile, *BankCSVFile]{ID: "bank_csv", Schema: 1, UniqueKeys: true,
		Check: checkBankCSV}
	MT940Kind = catalog.Kind[catalog.File[MT940Dialect, *MT940Dialect], *catalog.File[MT940Dialect, *MT940Dialect]]{
		ID: "mt940_dialects", Schema: 1, UniqueKeys: true, Check: checkMT940}
	CategoriesKind = catalog.Kind[catalog.File[CategoryEntry, *CategoryEntry], *catalog.File[CategoryEntry, *CategoryEntry]]{
		ID: "finance_categories", Schema: 1, UniqueKeys: true, Check: checkCategories}
	BookingRulesKind = catalog.Kind[catalog.File[BookingRule, *BookingRule], *catalog.File[BookingRule, *BookingRule]]{
		ID: "booking_rules", Schema: 1, UniqueKeys: true, Check: checkBookingRules}
)

func init() {
	catalog.Declare(MerchantsKind)
	catalog.Declare(BankCSVKind)
	catalog.Declare(MT940Kind)
	catalog.Declare(CategoriesKind)
	catalog.Declare(BookingRulesKind)
}

// The consumers of the merchant catalogue: each reads the entries that have its section.
const (
	ConsumerFinance       = "finance"       // the bank counterparty directory
	ConsumerReceipts      = "receipts"      // the receipt matcher's alias groups
	ConsumerInstitution   = "institution"   // payment institutions: account kinds, pairing
	ConsumerPrices        = "prices"        // the chains of receipt lines
	ConsumerSubscriptions = "subscriptions" // subscription identity
)

// Consumers lists the merchant catalogue's consumers.
var Consumers = []string{ConsumerFinance, ConsumerReceipts, ConsumerInstitution, ConsumerPrices, ConsumerSubscriptions}

// MerchantsFile is a file of the merchant catalogue: one entry per company, with a section for
// each module that knows it. Each consumer tries its entries in order and the first with a matching
// pattern wins; the order is the file's, or the consumer's Precedence list.
type MerchantsFile struct {
	catalog.Header `yaml:",inline"`
	// Precedence orders a consumer's entries other than the file does (consumer → every key of
	// the file with that consumer's section, in the order it tries them).
	Precedence map[string][]string `json:"precedence,omitempty" yaml:"precedence,omitempty"`
	Entries    []Merchant          `json:"entries" yaml:"entries"`
}

// CatalogEntries lists the entries' common fields.
func (f *MerchantsFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

// Ordered returns the entries with consumer's section, in the order consumer tries them.
func (f *MerchantsFile) Ordered(consumer string) []*Merchant {
	byKey := map[string]*Merchant{}
	var out []*Merchant
	for i := range f.Entries {
		if f.Entries[i].has(consumer) {
			byKey[f.Entries[i].Key] = &f.Entries[i]
			out = append(out, &f.Entries[i])
		}
	}
	if keys, ok := f.Precedence[consumer]; ok {
		out = out[:0]
		for _, k := range keys {
			if m := byKey[k]; m != nil {
				out = append(out, m)
			}
		}
	}
	return out
}

// Merchant is one company of the merchant catalogue.
type Merchant struct {
	catalog.Entry `yaml:",inline"`
	// Name is the company's display name; a section may name it otherwise.
	Name          string                 `json:"name" yaml:"name"`
	Finance       *MerchantFinance       `json:"finance,omitempty" yaml:"finance,omitempty"`
	Receipts      *MerchantReceipts      `json:"receipts,omitempty" yaml:"receipts,omitempty"`
	Institution   *MerchantInstitution   `json:"institution,omitempty" yaml:"institution,omitempty"`
	Prices        *MerchantPrices        `json:"prices,omitempty" yaml:"prices,omitempty"`
	Subscriptions *MerchantSubscriptions `json:"subscriptions,omitempty" yaml:"subscriptions,omitempty"`
}

func (m *Merchant) has(consumer string) bool {
	switch consumer {
	case ConsumerFinance:
		return m.Finance != nil
	case ConsumerReceipts:
		return m.Receipts != nil
	case ConsumerInstitution:
		return m.Institution != nil
	case ConsumerPrices:
		return m.Prices != nil
	case ConsumerSubscriptions:
		return m.Subscriptions != nil
	}
	return false
}

// MerchantFinance is the bank counterparty directory's view: the canonical merchant (whose key is
// derived from its name) and its category.
type MerchantFinance struct {
	// Name is the merchant's name when it is not the entry's.
	Name     string `json:"name,omitempty" yaml:"name,omitempty"`
	Category string `json:"category" yaml:"category"`
	// Match are upper-case tokens: the cleaned counterparty starts with one or contains one as a
	// whole word.
	Match []string `json:"match" yaml:"match"`
}

// MerchantReceipts is the receipt matcher's alias group: one company under the names a receipt, a
// card descriptor and a payment processor give it.
type MerchantReceipts struct {
	// Group is the key learnt aliases are stored under, when it is not the entry's key.
	Group string `json:"group,omitempty" yaml:"group,omitempty"`
	// Spellings are folded word sequences (lower case, umlauts folded, punctuation as spaces).
	Spellings []string `json:"spellings" yaml:"spellings"`
}

// MerchantInstitution is a payment institution whose name shows up in other banks' booking texts.
type MerchantInstitution struct {
	// Key is the institution's stable key, when it is not the entry's.
	Key   string   `json:"key,omitempty" yaml:"key,omitempty"`
	Words []string `json:"words" yaml:"words"`
	// Kind is the kind of an account it holds (finance's account kinds); empty: it depends on
	// the account.
	Kind string `json:"kind,omitempty" yaml:"kind,omitempty"`
	// Card: a card issuer, so a debit naming it is a card settlement.
	Card bool `json:"card,omitempty" yaml:"card,omitempty"`
	// CreditorIDs are the SEPA creditor ids it collects direct debits with.
	CreditorIDs []string `json:"creditor_ids,omitempty" yaml:"creditor_ids,omitempty"`
}

// What a chain sells (MerchantPrices.Sells).
const (
	SellsEveryday = "everyday" // groceries, drugstore, household: the everyday basket
	SellsGoods    = "goods"
	SellsService  = "service" // subscriptions, apps, streaming, telecom: no shelf price
	SellsTravel   = "travel"  // tickets, rides, stays: nothing a shelf repeats
)

// MerchantPrices is the prices module's view: the chain a receipt line comes from.
type MerchantPrices struct {
	// Name is the chain's display name when it is not the entry's.
	Name     string   `json:"name,omitempty" yaml:"name,omitempty"`
	Sells    string   `json:"sells" yaml:"sells"`
	Patterns []string `json:"patterns" yaml:"patterns"`
	// InLine are the service's names that, in a receipt line's text, make the line that service
	// whoever sold it («YouTube Premium» on a Google receipt).
	InLine []string `json:"in_line,omitempty" yaml:"in_line,omitempty"`
}

// MerchantSubscriptions is the subscriptions module's view: a well-known subscription merchant.
type MerchantSubscriptions struct {
	// Brand is the stored identity key ("brand:<brand>"), when it is not the entry's key.
	Brand string `json:"brand,omitempty" yaml:"brand,omitempty"`
	// Name is the display name when it is not the entry's.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`
	// Patterns are folded word sequences of a payee name.
	Patterns []string `json:"patterns" yaml:"patterns"`
	// Exact names mean the brand only as the whole name («Claude» is Anthropic, «Claude Müller» a
	// person).
	Exact []string `json:"exact,omitempty" yaml:"exact,omitempty"`
	// Not are phrases that contain a pattern without meaning the brand (the «O2 World» is an
	// arena), removed before any brand is looked up.
	Not []string `json:"not,omitempty" yaml:"not,omitempty"`
	// Platform is the neutral name of a platform that sells many subscriptions under its own
	// name (an app store, Patreon); empty for one company's own subscription.
	Platform string `json:"platform,omitempty" yaml:"platform,omitempty"`
}

var (
	reCategoryKey = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)?$`)
	reBrand       = regexp.MustCompile(`^[a-z0-9]{1,40}$`)
)

// folded reports whether s is lower case with single spaces and nothing around it.
func folded(s string) bool {
	return s != "" && s == strings.ToLower(s) && s == strings.Join(strings.Fields(s), " ")
}

func checkWords(what string, words []string, ok func(string) bool, rule string) error {
	if len(words) == 0 {
		return fmt.Errorf("%s: none", what)
	}
	for _, w := range words {
		if !ok(w) {
			return fmt.Errorf("%s: %q is not %s", what, w, rule)
		}
	}
	return nil
}

// notDated refuses a validity on an entry of a kind whose entries are not dated: a statement or a
// receipt of any age is read with every entry.
func notDated(e *catalog.Entry) error {
	if e.ValidFrom != "" || e.ValidTo != "" {
		return errors.New("is not dated (no valid_from or valid_to)")
	}
	return nil
}

func checkMerchants(f *MerchantsFile) error {
	var errs []error
	fail := func(key string, err error) { errs = append(errs, fmt.Errorf("entry %q: %w", key, err)) }
	for i := range f.Entries {
		m := &f.Entries[i]
		if err := notDated(&m.Entry); err != nil {
			fail(m.Key, err)
		}
		if strings.TrimSpace(m.Name) == "" {
			fail(m.Key, errors.New("name is empty"))
		}
		if m.Finance == nil && m.Receipts == nil && m.Institution == nil && m.Prices == nil && m.Subscriptions == nil {
			fail(m.Key, fmt.Errorf("has no section (%s)", strings.Join(Consumers, ", ")))
		}
		if s := m.Finance; s != nil {
			if !reCategoryKey.MatchString(s.Category) {
				fail(m.Key, fmt.Errorf("finance: category %q is not a category key", s.Category))
			}
			if err := checkWords("finance: match", s.Match, func(w string) bool {
				return w != "" && w == strings.ToUpper(w) && w == strings.TrimSpace(w)
			}, "an upper-case token"); err != nil {
				fail(m.Key, err)
			}
		}
		if s := m.Receipts; s != nil {
			if s.Group != "" && !reBrand.MatchString(s.Group) {
				fail(m.Key, fmt.Errorf("receipts: group %q is not [a-z0-9]", s.Group))
			}
			if err := checkWords("receipts: spellings", s.Spellings, folded, "folded (lower case, single spaces)"); err != nil {
				fail(m.Key, err)
			}
		}
		if s := m.Institution; s != nil {
			if s.Key != "" && !folded(s.Key) {
				fail(m.Key, fmt.Errorf("institution: key %q is not folded", s.Key))
			}
			if err := checkWords("institution: words", s.Words, folded, "folded (lower case, single spaces)"); err != nil {
				fail(m.Key, err)
			}
			for _, c := range s.CreditorIDs {
				if c == "" || c != strings.ToUpper(strings.TrimSpace(c)) {
					fail(m.Key, fmt.Errorf("institution: creditor id %q is not upper case", c))
				}
			}
		}
		if s := m.Prices; s != nil {
			switch s.Sells {
			case SellsEveryday, SellsGoods, SellsService, SellsTravel:
			default:
				fail(m.Key, fmt.Errorf("prices: sells %q is not everyday, goods, service or travel", s.Sells))
			}
			if err := checkWords("prices: patterns", s.Patterns, folded, "folded (lower case, single spaces)"); err != nil {
				fail(m.Key, err)
			}
			if len(s.InLine) > 0 {
				if err := checkWords("prices: in_line", s.InLine, folded, "folded (lower case, single spaces)"); err != nil {
					fail(m.Key, err)
				}
			}
		}
		if s := m.Subscriptions; s != nil {
			if s.Brand != "" && !reBrand.MatchString(s.Brand) {
				fail(m.Key, fmt.Errorf("subscriptions: brand %q is not [a-z0-9]", s.Brand))
			}
			if err := checkWords("subscriptions: patterns", s.Patterns, folded, "folded (lower case, single spaces)"); err != nil {
				fail(m.Key, err)
			}
			for _, list := range [][]string{s.Exact, s.Not} {
				for _, w := range list {
					if !folded(w) {
						fail(m.Key, fmt.Errorf("subscriptions: %q is not folded", w))
					}
				}
			}
		}
	}
	for consumer, keys := range f.Precedence {
		if !slices.Contains(Consumers, consumer) {
			errs = append(errs, fmt.Errorf("precedence: %q is not a consumer (%s)", consumer, strings.Join(Consumers, ", ")))
			continue
		}
		want := map[string]bool{}
		for i := range f.Entries {
			if f.Entries[i].has(consumer) {
				want[f.Entries[i].Key] = true
			}
		}
		seen := map[string]bool{}
		for _, k := range keys {
			switch {
			case seen[k]:
				errs = append(errs, fmt.Errorf("precedence %s: %q listed twice", consumer, k))
			case !want[k]:
				errs = append(errs, fmt.Errorf("precedence %s: %q has no %s section", consumer, k, consumer))
			}
			seen[k] = true
		}
		for k := range want {
			if !seen[k] {
				errs = append(errs, fmt.Errorf("precedence %s: %q is missing", consumer, k))
			}
		}
	}
	return errors.Join(errs...)
}

// BankCSVFile is a file of bank statement profiles: CSV exports (and their XLSX twins) of banks
// and card issuers, each found by its header row.
type BankCSVFile struct {
	catalog.Header `yaml:",inline"`
	// Preamble says how to read the lines above the header row, for every profile of the file.
	Preamble *CSVPreamble     `json:"preamble,omitempty" yaml:"preamble,omitempty"`
	Entries  []BankCSVProfile `json:"entries" yaml:"entries"`
}

// CatalogEntries lists the entries' common fields.
func (f *BankCSVFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

// CSVPreamble is what the lines above a header row may state.
type CSVPreamble struct {
	Balance *CSVBalance `json:"balance,omitempty" yaml:"balance,omitempty"`
}

// CSVBalance finds the account's balance above the header: a line whose first cell starts with one
// of StartsWith or is one of Equals, the amount in its second cell, the day (a Date layout)
// anywhere in the first.
type CSVBalance struct {
	StartsWith []string `json:"starts_with,omitempty" yaml:"starts_with,omitempty"`
	Equals     []string `json:"equals,omitempty" yaml:"equals,omitempty"`
	Decimal    string   `json:"decimal" yaml:"decimal"`
	Date       string   `json:"date" yaml:"date"`
}

// Decimal notations of amounts.
const (
	DecimalComma = "comma" // «1.234,56»
	DecimalDot   = "dot"   // «1,234.56»
	DecimalAuto  = "auto"  // whichever each amount is
)

// CSVColumns are the logical columns a profile maps headers to.
var CSVColumns = []string{"booking", "value", "counterparty", "payer", "payee", "iban", "purpose", "booking_text",
	"amount", "currency", "creditor_id", "mandate", "end_to_end", "status", "own_iban", "card_account", "details",
	"descriptor", "reference", "related", "impact", "email_from", "email_to", "sign"}

// BankCSVProfile is one bank's export layout.
type BankCSVProfile struct {
	catalog.Entry `yaml:",inline"`
	// Bank is the bank's display name, on the statement and the account it creates.
	Bank string `json:"bank" yaml:"bank"`
	// Separators are the field separators, one character each; a profile with two reads both.
	Separators []string `json:"separators" yaml:"separators"`
	// XLSX: the bank's spreadsheet download has the same layout (read with the first separator's
	// profile).
	XLSX    bool   `json:"xlsx,omitempty" yaml:"xlsx,omitempty"`
	Decimal string `json:"decimal" yaml:"decimal"`
	// Invert flips the sign: card issuers list purchases as positive amounts.
	Invert bool `json:"invert,omitempty" yaml:"invert,omitempty"`
	// Kind is the kind of the account the file creates (finance's account kinds); empty: guessed.
	Kind string `json:"kind,omitempty" yaml:"kind,omitempty"`
	// AccountPrefix and the card_account column identify the account («amex:» + the card's
	// last digits).
	AccountPrefix string `json:"account_prefix,omitempty" yaml:"account_prefix,omitempty"`
	// Dates are day layouts (DayLayout), tried in order.
	Dates []string `json:"dates" yaml:"dates"`
	// DayFirstHeaders: a header row with one of these writes slash dates DD/MM unless a part
	// above 12 proves MM/DD (else MM/DD unless one proves DD/MM).
	DayFirstHeaders []string   `json:"day_first_headers,omitempty" yaml:"day_first_headers,omitempty"`
	Signatures      [][]string `json:"signatures" yaml:"signatures"`
	// WeakSignatures match only when the file name contains one of FilenameHints.
	WeakSignatures [][]string `json:"weak_signatures,omitempty" yaml:"weak_signatures,omitempty"`
	FilenameHints  []string   `json:"filename_hints,omitempty" yaml:"filename_hints,omitempty"`
	// Columns maps each logical column (CSVColumns) to the headers it goes by.
	Columns map[string][]string `json:"columns" yaml:"columns"`
	// Booked: a row whose status column is set and is none of these (any case) is not booked yet
	// (DKB's «Gebucht»). Pending: a row whose status contains one of these (any case) is not
	// booked yet (Sparkasse's «vorgemerkt»).
	Booked   []string     `json:"booked,omitempty" yaml:"booked,omitempty"`
	Pending  []string     `json:"pending,omitempty" yaml:"pending,omitempty"`
	SkipRows *CSVSkipRows `json:"skip_rows,omitempty" yaml:"skip_rows,omitempty"`
	// Finish names a step in finance's code that completes the statement from all its rows.
	Finish string `json:"finish,omitempty" yaml:"finish,omitempty"`
	// Sign: the amounts are unsigned and the sign column says which way each went (ING's «Af Bij»).
	Sign *CSVSign `json:"sign,omitempty" yaml:"sign,omitempty"`
	// Positions: a file without a header row (ABN AMRO's TAB download) has each logical column
	// (CSVColumns) at its zero-based position, and every booking row has Fields cells; such a profile
	// has no signatures and no columns, and is found by the shape of its rows.
	Positions map[string]int `json:"positions,omitempty" yaml:"positions,omitempty"`
	Fields    int            `json:"fields,omitempty" yaml:"fields,omitempty"`
	// Details reads booking fields out of the purpose column's structured text (TextDetails).
	Details *TextDetails `json:"details,omitempty" yaml:"details,omitempty"`
	// Account turns a bare account number in the own_iban column into the account's IBAN.
	Account *CSVAccount `json:"account,omitempty" yaml:"account,omitempty"`
}

// CSVSign reads the sign of an unsigned amount: the sign column's value (trimmed, any case) is one
// of Debit (the amount left the account) or Credit. A row with any other value is an error.
type CSVSign struct {
	Debit  []string `json:"debit" yaml:"debit"`
	Credit []string `json:"credit" yaml:"credit"`
}

// CSVAccount is the IBAN of a bare account number: Country's IBAN whose BBAN is Bank and the
// number left-padded with zeros to Digits digits (ABN AMRO: NL, ABNA, 10).
type CSVAccount struct {
	Country string `json:"country" yaml:"country"`
	Bank    string `json:"bank" yaml:"bank"`
	Digits  int    `json:"digits" yaml:"digits"`
}

// TextDetails reads booking fields out of a structured free text, in one of two forms: Slash, keys
// between slashes («/TRTP/SEPA OVERBOEKING/IBAN/NL…/NAME/…/REMI/…/EREF/…», the Dutch banks'
// SEPA description, in MT940 :86: and ABN AMRO's TAB file), or Labels, words before their values
// («SEPA iDEAL IBAN: NL… Naam: … Omschrijving: …»). A text in neither form stays the purpose.
type TextDetails struct {
	Slash  *TextForm `json:"slash,omitempty" yaml:"slash,omitempty"`
	Labels *TextForm `json:"labels,omitempty" yaml:"labels,omitempty"`
	// NoValue are placeholders a bank puts into an empty field («NOTPROVIDED»).
	NoValue []string `json:"no_value,omitempty" yaml:"no_value,omitempty"`
}

// TextForm is one form of a structured text: its Keys (slash keys of capitals, or labels such as
// «Naam:») and the key each booking field is read from (TextFields).
type TextForm struct {
	Keys   []string          `json:"keys" yaml:"keys"`
	Fields map[string]string `json:"fields" yaml:"fields"`
}

// TextFields are the booking fields a structured text may fill.
var TextFields = []string{"purpose", "counterparty", "iban", "creditor_id", "mandate", "end_to_end", "booking_text"}

var (
	reSlashKey = regexp.MustCompile(`^[A-Z]{2,5}$`)
	reLabelKey = regexp.MustCompile(`^\pL[\pL /.-]{0,30}:$`)
)

// checkTextDetails checks a structured-text reader: at least one form, keys of the form's shape,
// fields that are booking fields reading one of the form's keys.
func checkTextDetails(d *TextDetails) error {
	var errs []error
	if d.Slash == nil && d.Labels == nil {
		return errors.New("neither slash nor labels")
	}
	for _, f := range []struct {
		name  string
		form  *TextForm
		shape *regexp.Regexp
	}{{"slash", d.Slash, reSlashKey}, {"labels", d.Labels, reLabelKey}} {
		if f.form == nil {
			continue
		}
		if len(f.form.Keys) == 0 {
			errs = append(errs, fmt.Errorf("%s: no keys", f.name))
		}
		for _, k := range f.form.Keys {
			if !f.shape.MatchString(k) {
				errs = append(errs, fmt.Errorf("%s: key %q is not of the form's shape (%s)", f.name, k, f.shape))
			}
		}
		for field, k := range f.form.Fields {
			if !slices.Contains(TextFields, field) {
				errs = append(errs, fmt.Errorf("%s: fields: %q is not one of %s", f.name, field, strings.Join(TextFields, ", ")))
			}
			if !slices.Contains(f.form.Keys, k) {
				errs = append(errs, fmt.Errorf("%s: fields: %s reads %q, which is not among the keys", f.name, field, k))
			}
		}
	}
	return errors.Join(errs...)
}

// CSVSkipRows leaves out rows that are no booking of the account: Column's value (trimmed, any
// case) is one of Values.
type CSVSkipRows struct {
	Column string   `json:"column" yaml:"column"`
	Values []string `json:"values" yaml:"values"`
}

var reDayLayout = regexp.MustCompile(`^(DD|MM|YYYY|YY)([./-]?)(DD|MM|YYYY|YY)([./-]?)(DD|MM|YYYY|YY)$`)

// DayLayout turns a day layout of the catalogues (DD.MM.YYYY, YYYY-MM-DD, MM/DD/YY, YYYYMMDD: each
// of DD, MM and YY or YYYY once, with two separators or none) into a Go time layout.
func DayLayout(s string) (string, bool) {
	m := reDayLayout.FindStringSubmatch(s)
	if m == nil || (m[2] == "") != (m[4] == "") {
		return "", false
	}
	parts := []string{m[1], m[3], m[5]}
	var b strings.Builder
	seen := map[byte]bool{}
	for i, p := range parts {
		if seen[p[0]] {
			return "", false
		}
		seen[p[0]] = true
		switch p {
		case "DD":
			b.WriteString("02")
		case "MM":
			b.WriteString("01")
		case "YYYY":
			b.WriteString("2006")
		case "YY":
			b.WriteString("06")
		}
		if i < 2 {
			b.WriteString(m[2+2*i])
		}
	}
	return b.String(), true
}

func checkDecimal(d string) error {
	switch d {
	case DecimalComma, DecimalDot, DecimalAuto:
		return nil
	}
	return fmt.Errorf("decimal %q is not comma, dot or auto", d)
}

func checkBankCSV(f *BankCSVFile) error {
	var errs []error
	if p := f.Preamble; p != nil && p.Balance != nil {
		b := p.Balance
		if len(b.StartsWith) == 0 && len(b.Equals) == 0 {
			errs = append(errs, errors.New("preamble: balance: neither starts_with nor equals"))
		}
		if b.Decimal == DecimalAuto {
			errs = append(errs, errors.New("preamble: balance: decimal is comma or dot"))
		} else if err := checkDecimal(b.Decimal); err != nil {
			errs = append(errs, fmt.Errorf("preamble: balance: %w", err))
		}
		if _, ok := DayLayout(b.Date); !ok {
			errs = append(errs, fmt.Errorf("preamble: balance: date %q is not a day layout", b.Date))
		}
	}
	for i := range f.Entries {
		p := &f.Entries[i]
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("entry %q: %s", p.Key, fmt.Sprintf(format, args...)))
		}
		if err := notDated(&p.Entry); err != nil {
			fail("%v", err)
		}
		if strings.TrimSpace(p.Bank) == "" {
			fail("bank is empty")
		}
		if len(p.Separators) == 0 {
			fail("no separators")
		}
		for _, s := range p.Separators {
			if utf8.RuneCountInString(s) != 1 || s == "\"" || s == "\n" || s == "\r" {
				fail("separator %q is not one character", s)
			}
		}
		if err := checkDecimal(p.Decimal); err != nil {
			fail("%v", err)
		}
		if len(p.Dates) == 0 {
			fail("no dates")
		}
		for _, d := range p.Dates {
			if _, ok := DayLayout(d); !ok {
				fail("date %q is not a day layout (DD.MM.YYYY, YYYY-MM-DD, MM/DD/YY, YYYYMMDD)", d)
			}
		}
		positional := len(p.Positions) > 0
		switch {
		case positional && (len(p.Signatures) > 0 || len(p.WeakSignatures) > 0 || len(p.Columns) > 0):
			fail("positions: a file without a header has no signatures and no columns")
		case !positional && len(p.Signatures) == 0:
			fail("no signatures")
		}
		if positional {
			if _, ok := p.Positions["amount"]; !ok {
				fail("positions: amount and booking are required")
			} else if _, ok := p.Positions["booking"]; !ok {
				fail("positions: amount and booking are required")
			}
			seen := map[int]string{}
			for col, at := range p.Positions {
				if !slices.Contains(CSVColumns, col) {
					fail("positions: %q is not a column (%s)", col, strings.Join(CSVColumns, ", "))
				}
				if at < 0 || at >= p.Fields {
					fail("positions: %s at %d is not within the %d fields", col, at, p.Fields)
				}
				if other, dup := seen[at]; dup {
					fail("positions: %s and %s are both at %d", other, col, at)
				}
				seen[at] = col
			}
		} else if p.Fields != 0 {
			fail("fields: only a file without a header (positions) has a fixed number of fields")
		}
		cols := func(col string) bool {
			if positional {
				_, ok := p.Positions[col]
				return ok
			}
			return len(p.Columns[col]) > 0
		}
		if sg := p.Sign; sg != nil {
			if !cols("sign") {
				fail("sign needs a sign column")
			}
			if len(sg.Debit) == 0 || len(sg.Credit) == 0 || slices.Contains(sg.Debit, "") || slices.Contains(sg.Credit, "") {
				fail("sign: debit and credit need a value each")
			}
			for _, v := range sg.Debit {
				if slices.ContainsFunc(sg.Credit, func(c string) bool { return strings.EqualFold(c, v) }) {
					fail("sign: %q is both debit and credit", v)
				}
			}
			if p.Invert {
				fail("sign and invert exclude each other")
			}
		} else if cols("sign") {
			fail("a sign column needs sign: debit and credit")
		}
		if a := p.Account; a != nil {
			if !reCountry.MatchString(a.Country) {
				fail("account: country %q is not ISO 3166-1 alpha-2", a.Country)
			}
			if !reAccountBank.MatchString(a.Bank) || a.Digits < 1 || len(a.Bank)+a.Digits > 30 {
				fail("account: bank %q and digits %d are not a BBAN", a.Bank, a.Digits)
			}
			if !cols("own_iban") {
				fail("account needs an own_iban column")
			}
		}
		if d := p.Details; d != nil {
			if !cols("purpose") {
				fail("details need a purpose column")
			}
			if err := checkTextDetails(d); err != nil {
				fail("details: %v", err)
			}
		}
		if len(p.WeakSignatures) > 0 && len(p.FilenameHints) == 0 {
			fail("weak_signatures need filename_hints")
		}
		for _, sig := range slices.Concat(p.Signatures, p.WeakSignatures) {
			if len(sig) == 0 || slices.Contains(sig, "") {
				fail("a signature is empty or has an empty header")
			}
		}
		for _, h := range p.FilenameHints {
			if !folded(h) {
				fail("filename hint %q is not lower case", h)
			}
		}
		if !positional && (len(p.Columns["amount"]) == 0 || len(p.Columns["booking"]) == 0) {
			fail("columns: amount and booking are required")
		}
		for col, names := range p.Columns {
			if !slices.Contains(CSVColumns, col) {
				fail("columns: %q is not a column (%s)", col, strings.Join(CSVColumns, ", "))
			}
			if len(names) == 0 || slices.Contains(names, "") {
				fail("columns: %s has an empty header", col)
			}
		}
		if (len(p.Booked) > 0 || len(p.Pending) > 0) && !cols("status") {
			fail("booked and pending need a status column")
		}
		for _, w := range p.Pending {
			if w == "" || w != strings.ToLower(w) {
				fail("pending: %q is not lower case", w)
			}
		}
		if s := p.SkipRows; s != nil {
			if !slices.Contains(CSVColumns, s.Column) || !cols(s.Column) {
				fail("skip_rows: column %q is not one of the profile's columns", s.Column)
			}
			if len(s.Values) == 0 {
				fail("skip_rows: no values")
			}
		}
		if p.AccountPrefix != "" && !strings.HasSuffix(p.AccountPrefix, ":") {
			fail("account_prefix %q does not end in a colon", p.AccountPrefix)
		}
	}
	return errors.Join(errs...)
}

// MT940Dialect is how a country's banks fill the free fields of SWIFT MT940: the structure of
// :86: and the account form of :25:.
type MT940Dialect struct {
	catalog.Entry `yaml:",inline"`
	Name          string       `json:"name" yaml:"name"`
	Details       MT940Details `json:"details" yaml:"details"`
	// Keywords are the SEPA keywords («EREF+») inside the purpose text.
	Keywords []string `json:"keywords,omitempty" yaml:"keywords,omitempty"`
	// Fields names the keyword each booking field is read from (MT940Fields).
	Fields map[string]string `json:"fields,omitempty" yaml:"fields,omitempty"`
	// NoValue are placeholders a bank puts into an empty keyword field.
	NoValue []string      `json:"no_value,omitempty" yaml:"no_value,omitempty"`
	Account *MT940Account `json:"account,omitempty" yaml:"account,omitempty"`
	// Text reads :86: as a structured text without subfields (TextDetails: the Dutch banks'
	// «/TRTP/…/NAME/…/REMI/…»); a dialect has details, text or both, and details win where :86:
	// has their subfields.
	Text *TextDetails `json:"text,omitempty" yaml:"text,omitempty"`
}

// MT940Fields are the booking fields a dialect's keywords may fill.
var MT940Fields = []string{"purpose", "creditor_id", "mandate", "end_to_end"}

// MT940Details is the structure of field :86:: a leading business transaction code of CodeDigits
// digits, then subfields of Subfield and two digits; the lists name the subfields of each booking
// field, in the order they are joined.
type MT940Details struct {
	CodeDigits  int      `json:"code_digits" yaml:"code_digits"`
	Subfield    string   `json:"subfield" yaml:"subfield"`
	Purpose     []string `json:"purpose" yaml:"purpose"`
	Name        []string `json:"name" yaml:"name"`
	IBAN        []string `json:"iban" yaml:"iban"`
	BookingText []string `json:"booking_text" yaml:"booking_text"`
}

// MT940Account reads :25: as «bank code/account number»: the IBAN of Country whose BBAN is the
// bank code (BankCode digits) and the account number left-padded with zeros to Account digits.
type MT940Account struct {
	Country  string `json:"country" yaml:"country"`
	BankCode int    `json:"bank_code" yaml:"bank_code"`
	Account  int    `json:"account" yaml:"account"`
}

var (
	reSubfieldCode = regexp.MustCompile(`^\d{2}$`)
	reKeyword      = regexp.MustCompile(`^[A-Z]{3,4}$`)
	reCountry      = regexp.MustCompile(`^[A-Z]{2}$`)
	reAccountBank  = regexp.MustCompile(`^[A-Z0-9]{0,11}$`)
)

func checkMT940(f *catalog.File[MT940Dialect, *MT940Dialect]) error {
	var errs []error
	for i := range f.Entries {
		d := &f.Entries[i]
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("entry %q: %s", d.Key, fmt.Sprintf(format, args...)))
		}
		if err := notDated(&d.Entry); err != nil {
			fail("%v", err)
		}
		if strings.TrimSpace(d.Name) == "" {
			fail("name is empty")
		}
		if d.Text != nil {
			if err := checkTextDetails(d.Text); err != nil {
				fail("text: %v", err)
			}
		}
		if d.Details.CodeDigits < 0 || d.Details.CodeDigits > 5 {
			fail("details: code_digits %d is not 0-5", d.Details.CodeDigits)
		}
		hasDetails := d.Text == nil || d.Details.Subfield != "" || len(d.Details.Purpose) > 0
		if hasDetails && utf8.RuneCountInString(d.Details.Subfield) != 1 {
			fail("details: subfield %q is not one character", d.Details.Subfield)
		}
		if hasDetails && len(d.Details.Purpose) == 0 {
			fail("details: no purpose subfields")
		}
		for _, codes := range [][]string{d.Details.Purpose, d.Details.Name, d.Details.IBAN, d.Details.BookingText} {
			for _, c := range codes {
				if !reSubfieldCode.MatchString(c) {
					fail("details: subfield %q is not two digits", c)
				}
			}
		}
		for _, k := range d.Keywords {
			if !reKeyword.MatchString(k) {
				fail("keyword %q is not three or four capitals", k)
			}
		}
		for field, k := range d.Fields {
			if !slices.Contains(MT940Fields, field) {
				fail("fields: %q is not one of %s", field, strings.Join(MT940Fields, ", "))
			}
			if !slices.Contains(d.Keywords, k) {
				fail("fields: %s reads %q, which is not among the keywords", field, k)
			}
		}
		if a := d.Account; a != nil {
			if !reCountry.MatchString(a.Country) {
				fail("account: country %q is not ISO 3166-1 alpha-2", a.Country)
			}
			if a.BankCode < 1 || a.Account < 1 || a.BankCode+a.Account > 30 {
				fail("account: bank_code %d and account %d are not a BBAN's digits", a.BankCode, a.Account)
			}
		}
	}
	return errors.Join(errs...)
}

// CategoryEntry names a category of the household tree in the pack's legal language and gives it
// a default tax tag. A key the core tree does not have adds a category: it needs Kind and the
// English and Russian names.
type CategoryEntry struct {
	catalog.Entry `yaml:",inline"`
	// Label is the category's name in the pack's legal language (the German name today).
	Label string `json:"label" yaml:"label"`
	// TaxTag is the tag a booking of the category feeds by default; a child without one takes its
	// parent's. Unprefixed: a legacy German tag; a pack's own are namespaced ("nl:zorgkosten").
	TaxTag string `json:"tax_tag,omitempty" yaml:"tax_tag,omitempty"`
	// Kind (expense, income, transfer) and Names (en, ru) of a category the pack adds.
	Kind  string            `json:"kind,omitempty" yaml:"kind,omitempty"`
	Names map[string]string `json:"names,omitempty" yaml:"names,omitempty"`
}

var reTaxTag = regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_]{1,40}$`)

func checkCategories(f *catalog.File[CategoryEntry, *CategoryEntry]) error {
	var errs []error
	for i := range f.Entries {
		c := &f.Entries[i]
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("entry %q: %s", c.Key, fmt.Sprintf(format, args...)))
		}
		if err := notDated(&c.Entry); err != nil {
			fail("%v", err)
		}
		if !reCategoryKey.MatchString(c.Key) {
			fail("is not a category key (top or top.child)")
		}
		if strings.TrimSpace(c.Label) == "" {
			fail("label is empty")
		}
		if c.TaxTag != "" && !reTaxTag.MatchString(c.TaxTag) {
			fail("tax_tag %q is not a tax tag", c.TaxTag)
		}
		switch c.Kind {
		case "", "expense", "income", "transfer":
		default:
			fail("kind %q is not expense, income or transfer", c.Kind)
		}
		for lang, name := range c.Names {
			if lang != "en" && lang != "ru" {
				fail("names: %q: the category API carries English and Russian names only", lang)
			}
			if strings.TrimSpace(name) == "" {
				fail("names: %s is empty", lang)
			}
		}
	}
	return errors.Join(errs...)
}

// BookingRule is a built-in rule of the categorisation pipeline: by bank transaction code, by
// wording, or the union-fee rule. Exactly one of Codes, Words and Union is set.
type BookingRule struct {
	catalog.Entry `yaml:",inline"`
	// Codes are bank transaction codes (three digits, as «NMSC+153+9310» or MT940 :86: carry them).
	Codes []string `json:"codes,omitempty" yaml:"codes,omitempty"`
	// Words: the booking's counterparty and purpose (lower case, a space at both ends) contain one.
	Words []string       `json:"words,omitempty" yaml:"words,omitempty"`
	Union *UnionPatterns `json:"union,omitempty" yaml:"union,omitempty"`
	// Direction is debit (money out), credit (money in) or any.
	Direction  string  `json:"direction" yaml:"direction"`
	Category   string  `json:"category" yaml:"category"`
	Confidence float64 `json:"confidence" yaml:"confidence"`
	// Reason of a code rule, as the «why this category» drawer names it (CodeReasons).
	Reason string `json:"reason,omitempty" yaml:"reason,omitempty"`
}

// UnionPatterns recognise a union's membership fee: Names alone, Ambiguous names with Membership
// next to them. Regular expressions (RE2), matched case-insensitively.
type UnionPatterns struct {
	Names      string `json:"names" yaml:"names"`
	Ambiguous  string `json:"ambiguous,omitempty" yaml:"ambiguous,omitempty"`
	Membership string `json:"membership,omitempty" yaml:"membership,omitempty"`
}

// CodeReasons are the reasons a code rule may give (finance's Hard* reasons).
var CodeReasons = []string{"salary_code", "cash_code", "fee_code"}

var reCode = regexp.MustCompile(`^\d{3}$`)

func checkBookingRules(f *catalog.File[BookingRule, *BookingRule]) error {
	var errs []error
	for i := range f.Entries {
		r := &f.Entries[i]
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("entry %q: %s", r.Key, fmt.Sprintf(format, args...)))
		}
		if err := notDated(&r.Entry); err != nil {
			fail("%v", err)
		}
		n := 0
		if len(r.Codes) > 0 {
			n++
		}
		if len(r.Words) > 0 {
			n++
		}
		if r.Union != nil {
			n++
		}
		if n != 1 {
			fail("needs exactly one of codes, words and union")
		}
		switch r.Direction {
		case "debit", "credit", "any":
		default:
			fail("direction %q is not debit, credit or any", r.Direction)
		}
		if !reCategoryKey.MatchString(r.Category) {
			fail("category %q is not a category key", r.Category)
		}
		if r.Confidence <= 0 || r.Confidence > 1 {
			fail("confidence %v is not in (0, 1]", r.Confidence)
		}
		for _, c := range r.Codes {
			if !reCode.MatchString(c) {
				fail("code %q is not three digits", c)
			}
		}
		if len(r.Codes) > 0 && !slices.Contains(CodeReasons, r.Reason) {
			fail("reason %q is not one of %s", r.Reason, strings.Join(CodeReasons, ", "))
		}
		if len(r.Codes) == 0 && r.Reason != "" {
			fail("only a code rule gives a reason")
		}
		for _, w := range r.Words {
			if w == "" || w != strings.ToLower(w) || strings.TrimSpace(w) == "" {
				fail("word %q is not lower case", w)
			}
		}
		if u := r.Union; u != nil {
			if u.Names == "" {
				fail("union: names is empty")
			}
			if (u.Ambiguous == "") != (u.Membership == "") {
				fail("union: ambiguous and membership come together")
			}
			for _, p := range []string{u.Names, u.Ambiguous, u.Membership} {
				if _, err := regexp.Compile("(?i)" + p); err != nil {
					fail("union: %v", err)
				}
			}
		}
	}
	return errors.Join(errs...)
}
