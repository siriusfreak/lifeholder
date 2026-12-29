package emergency

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors.
var (
	ErrNotFound = errors.New("emergency: not found")
	ErrInvalid  = errors.New("emergency: invalid input")
	// ErrSecret refuses text that looks like a credential (secret.go).
	ErrSecret = errors.New("emergency: looks like a password or PIN")
	// ErrForbidden: the caller may not mark that source (another member's private row) or change
	// another member's item.
	ErrForbidden = errors.New("emergency: not allowed")
)

// Section groups the binder's items.
type Section string

// Sections in binder order.
const (
	SectionContacts      Section = "contacts"
	SectionAccounts      Section = "accounts"
	SectionBrokers       Section = "brokers"
	SectionInsurance     Section = "insurance"
	SectionHealth        Section = "health"
	SectionPension       Section = "pension"
	SectionIncome        Section = "income"
	SectionHousing       Section = "housing"
	SectionContracts     Section = "contracts"
	SectionSubscriptions Section = "subscriptions"
	SectionClaims        Section = "claims"
	SectionDocuments     Section = "documents"
	SectionOther         Section = "other"
)

// Sections lists every section in binder order.
var Sections = []Section{SectionContacts, SectionAccounts, SectionBrokers, SectionInsurance, SectionHealth,
	SectionPension, SectionIncome, SectionHousing, SectionContracts, SectionSubscriptions, SectionClaims,
	SectionDocuments, SectionOther}

// Valid reports whether s is known.
func (s Section) Valid() bool { return slices.Contains(Sections, s) }

// Source key prefixes (the register a candidate comes from). There is no mail prefix: mail is never
// a source (§9.11).
const (
	PrefixAccount      = "account"
	PrefixBroker       = "broker"
	PrefixSubscription = "subscription"
	PrefixReceivable   = "receivable"
	PrefixEmployer     = "employer"
	PrefixPension      = "pension"
	PrefixHealth       = "health"
	PrefixDocument     = "document"
	PrefixPermit       = "permit" // identity documents and residence titles (permits, §9.40)
	PrefixRent         = "rent"   // tenancies (rent, §9.41)
	PrefixManual       = "manual"
)

var prefixes = []string{PrefixAccount, PrefixBroker, PrefixSubscription, PrefixReceivable, PrefixEmployer,
	PrefixPension, PrefixHealth, PrefixDocument, PrefixPermit, PrefixRent, PrefixManual}

// SourceKey builds "<prefix>:<id>".
func SourceKey(prefix, id string) string { return prefix + ":" + id }

func keyPrefix(key string) string {
	p, _, _ := strings.Cut(key, ":")
	return p
}

var controlChars = regexp.MustCompile(`[[:cntrl:]]`)

// validSourceKey mirrors the table's CHECK.
func validSourceKey(key string) bool {
	p, rest, ok := strings.Cut(key, ":")
	return ok && slices.Contains(prefixes, p) && rest != "" && utf8.RuneCountInString(rest) <= 200 &&
		!controlChars.MatchString(rest)
}

// FieldType says how a field's value is shown.
type FieldType string

const (
	TypeText   FieldType = "text"
	TypeDate   FieldType = "date"   // YYYY-MM-DD
	TypeMoney  FieldType = "money"  // "12.99 EUR"
	TypeEnum   FieldType = "enum"   // a code the binder and the UI translate (cadence, kinds, statuses)
	TypeNotice FieldType = "notice" // "<n> <day|week|month>[ monthend]"
)

// fieldTypes is the allowlist of snapshot fields. Nothing else is stored: in particular no password,
// PIN, online-banking login, token, full IBAN of a register row, register note or mail text.
var fieldTypes = map[string]FieldType{
	"provider":         TypeText, // bank, insurer, company, broker, employer
	"iban_tail":        TypeText, // last four characters
	"account_kind":     TypeEnum,
	"account_ref":      TypeText, // broker account number
	"currency":         TypeText,
	"contract_no":      TypeText,
	"customer_no":      TypeText,
	"member_no":        TypeText, // Krankenversichertennummer
	"address":          TypeText,
	"phone":            TypeText,
	"email":            TypeText,
	"website":          TypeText,
	"reference":        TypeText,
	"counterparty":     TypeText,
	"amount":           TypeMoney,
	"cadence":          TypeEnum,
	"category":         TypeEnum,
	"status":           TypeEnum,
	"receivable_kind":  TypeEnum,
	"doc_type":         TypeEnum,
	"start":            TypeDate,
	"end":              TypeDate,
	"cancel_by":        TypeDate,
	"cancel_effective": TypeDate,
	"notice":           TypeNotice,
	"expected_by":      TypeDate,
	"claim_deadline":   TypeDate,
	"doc_date":         TypeDate,
	"last_payslip":     TypeDate,
	"bav":              TypeEnum, // "yes": a betriebliche Altersversorgung runs through the employer
	"shared":           TypeEnum, // "yes": a joint (household) row
}

// FieldTypeOf returns the type of a known key.
func FieldTypeOf(key string) (FieldType, bool) {
	t, ok := fieldTypes[key]
	return t, ok
}

// ManualFieldKeys are the fields a person may type on a manual item.
var ManualFieldKeys = []string{"provider", "phone", "email", "address", "website", "reference", "contract_no",
	"customer_no", "member_no"}

// Field is one line of a snapshot.
type Field struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

const maxFieldLen = 300

var (
	dateValue   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	moneyValue  = regexp.MustCompile(`^-?\d{1,12}(\.\d{1,2})? [A-Z]{3}$`)
	enumValue   = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	noticeValue = regexp.MustCompile(`^\d{1,3} (day|week|month|year)( monthend)?$`)
)

// cleanFields keeps the allowlisted, well-formed, non-empty fields (first of each key) and drops any
// value that looks like a credential: a register field can never carry one into the binder.
func cleanFields(in []Field) []Field {
	out := make([]Field, 0, len(in))
	seen := map[string]bool{}
	for _, f := range in {
		t, ok := fieldTypes[f.Key]
		v := strings.TrimSpace(controlChars.ReplaceAllString(f.Value, " "))
		if !ok || v == "" || seen[f.Key] || LooksSecret(v) {
			continue
		}
		if utf8.RuneCountInString(v) > maxFieldLen {
			v = string([]rune(v)[:maxFieldLen])
		}
		switch t {
		case TypeDate:
			ok = dateValue.MatchString(v)
		case TypeMoney:
			ok = moneyValue.MatchString(v)
		case TypeEnum:
			ok = enumValue.MatchString(v)
		case TypeNotice:
			ok = noticeValue.MatchString(v)
		}
		if !ok {
			continue
		}
		seen[f.Key] = true
		out = append(out, Field{Key: f.Key, Value: v})
	}
	return out
}

// Candidate is a register row a member may mark, read in the caller's scope (RLS: own rows and the
// household's shared ones, never the spouse's private ones).
type Candidate struct {
	SourceKey string
	Section   Section
	Title     string
	Fields    []Field
	OwnerID   uuid.UUID
	// Shared: a household row (either member may mark it).
	Shared bool
}

// Item is a marked entry of a binder.
type Item struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	SourceKey  string
	Section    Section
	Title      string
	Fields     []Field
	Note       string
	Location   string
	Manual     bool
	// Foreign: the source is the other member's household row; the item is deleted, not kept as a
	// snapshot, once that row is no longer visible to the item's owner.
	Foreign   bool
	Gone      bool
	AsOf      time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// Read side.
	OwnerName string
	Mine      bool
}

// Settings is a member's own binder settings.
type Settings struct {
	// DeadmanDays: nil = the switch is off (marked items are shared at once).
	DeadmanDays *int
	LastSeenAt  *time.Time
	ReleasedAt  *time.Time
	WarnKey     string
	ReviewKey   string
	ReviewedOn  *time.Time
}

// Armed reports whether the switch holds the marked items back right now.
func (s Settings) Armed() bool { return s.DeadmanDays != nil && s.ReleasedAt == nil }

// target is the visibility the member's items must have.
func (s Settings) target() scope.Visibility {
	if s.Armed() {
		return scope.Private
	}
	return scope.Household
}

// ReleaseAt is when the switch fires (nil: off or never seen).
func (s Settings) ReleaseAt() *time.Time {
	if s.DeadmanDays == nil || s.LastSeenAt == nil {
		return nil
	}
	t := s.LastSeenAt.Add(time.Duration(*s.DeadmanDays) * 24 * time.Hour)
	return &t
}

// warnLead is how many days before the release the owner is warned: a week, or half the period
// for short ones.
func warnLead(days int) int { return min(7, days/2) }

// WarnAt is when the owner's warning to-do opens.
func (s Settings) WarnAt() *time.Time {
	r := s.ReleaseAt()
	if r == nil {
		return nil
	}
	t := r.Add(-time.Duration(warnLead(*s.DeadmanDays)) * 24 * time.Hour)
	return &t
}

// Release is a dead-man release visible to the household.
type Release struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	OwnerName  string
	ReleasedAt time.Time
	LastSeenAt time.Time
	Days       int
	EndedAt    *time.Time
}

// ItemInput marks a register row (SourceKey) or adds a manual entry (Manual).
type ItemInput struct {
	SourceKey string
	Manual    *ManualInput
	Note      string
	Location  string
}

// ManualInput is a hand-entered item.
type ManualInput struct {
	Section Section
	Title   string
	Fields  []Field
}

// ItemPatch changes the owner's texts of an item (nil = unchanged). Manual fields replace the
// manual item's fields.
type ItemPatch struct {
	Note     *string
	Location *string
	Title    *string
	Section  *Section
	Fields   *[]Field
}

// DeadmanChoices are the periods the UI offers; any value in [7, 365] is accepted.
var DeadmanChoices = []int{7, 14, 30, 60, 90, 180}

func validDeadman(d *int) bool { return d == nil || *d >= 7 && *d <= 365 }

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
