package taxsys

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Facts (ADR 0006 §5): a tax system says which facts it needs for a year (FactNeeder), providers
// contribute a FactSource per kind, and the engine gathers exactly the needs in the viewer's scope
// (FactSources.Gather). A kind without a provider is "not connected", as a nil source was before;
// a failing provider is "failed" and never stops the evaluation.
//
// As built (T6): the providers take no tax unit yet. The unit arrives with T8 as a field of
// FactRequest, so no provider changes its signature; until then a provider answers for every person
// the scope sees. The gathered FactSet reaches the German system inside its native snapshot
// (Snapshot.Native), which holds the facts by kind already; Snapshot gains a FactSet field when a
// second system reads facts generically.

// FactKind names a kind of fact. A core kind has no namespace ("wages"); a pack's own kind is
// "<namespace>:<name>" ("de:capital_kap"), the namespace being the pack's.
type FactKind string

// The core kinds. Each names what it holds, not who provides it.
const (
	// FactWages: annual wages per person and employment (DE: tax.WageSummary).
	FactWages FactKind = "wages"
	// FactWorkdays: classified working days per person (DE: tax.WorkdaySummary).
	FactWorkdays FactKind = "workdays"
	// FactCapitalIncome: capital income in a country-neutral shape (no provider yet; DE asks for its
	// own kind, de:capital_kap).
	FactCapitalIncome FactKind = "capital_income"
	// FactBalancesAt: every account's value at the end of FactRequest.On ([]Balance).
	FactBalancesAt FactKind = "balances_at"
	// FactPurchases, FactInsurances, FactDonations, FactNotices: the engine's own registers.
	FactPurchases  FactKind = "purchases"
	FactInsurances FactKind = "insurances"
	FactDonations  FactKind = "donations"
	FactNotices    FactKind = "notices"
	// FactDependants: children and other dependants (persons without logins, ADR 0008).
	FactDependants FactKind = "dependants"
	// FactDocuments: documents marked tax-relevant for the year (DE: tax.TaxDocument).
	FactDocuments FactKind = "documents"
	// FactSubscriptions: subscriptions marked for the tax return (DE: tax.SubscriptionTax).
	FactSubscriptions FactKind = "subscriptions"
)

// CoreFactKinds lists the core kinds in declaration order.
var CoreFactKinds = []FactKind{FactWages, FactWorkdays, FactCapitalIncome, FactBalancesAt, FactPurchases, FactInsurances,
	FactDonations, FactNotices, FactDependants, FactDocuments, FactSubscriptions}

// factKindShape is tax_unit_facts.kind's CHECK (ADR 0006 §5).
var factKindShape = regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_.]{1,60}$`)

// Valid reports whether k has the shape of a fact kind.
func (k FactKind) Valid() bool { return factKindShape.MatchString(string(k)) }

// Namespace is the pack namespace of k ("de" for "de:capital_kap"); "" for a core kind.
func (k FactKind) Namespace() string {
	ns, _, ok := strings.Cut(string(k), ":")
	if !ok {
		return ""
	}
	return ns
}

// FactRequest is one fact a system needs for a year.
type FactRequest struct {
	Kind FactKind
	// On is the reference day of a fact on a date (balances_at; NL: 1 January), a calendar day as
	// UTC midnight; nil for a fact of the whole year.
	On *time.Time
}

// ErrFactRequest reports a request the engine cannot gather.
var ErrFactRequest = errors.New("taxsys: invalid fact request")

// Validate reports a request with an invalid kind, a balances_at request without its day, or a
// day that is not a calendar day at UTC midnight.
func (r FactRequest) Validate() error {
	switch {
	case !r.Kind.Valid():
		return fmt.Errorf("%w: kind %q", ErrFactRequest, r.Kind)
	case r.Kind == FactBalancesAt && r.On == nil:
		return fmt.Errorf("%w: %s needs its day", ErrFactRequest, r.Kind)
	case r.On != nil && !r.On.Equal(Day(*r.On)):
		return fmt.Errorf("%w: %s on %s is not a calendar day", ErrFactRequest, r.Kind, r.On.Format(time.RFC3339))
	}
	return nil
}

// Key identifies the request in a FactSet: the kind, and the day for a fact on a date
// ("balances_at@2026-01-01").
func (r FactRequest) Key() string {
	if r.On == nil {
		return string(r.Kind)
	}
	return string(r.Kind) + "@" + r.On.Format(time.DateOnly)
}

// Day is t's calendar day as UTC midnight (the date as written, whatever t's zone).
func Day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

// On is a request for a fact on a day.
func On(kind FactKind, day time.Time) FactRequest {
	d := Day(day)
	return FactRequest{Kind: kind, On: &d}
}

// SourceState says whether a provider answered.
type SourceState string

const (
	SourceOK           SourceState = "ok"
	SourceEmpty        SourceState = "empty"
	SourceNotConnected SourceState = "not_connected"
	SourceFailed       SourceState = "failed"
)

// FactSource provides one kind of fact. Gather runs in the caller's scope, so it returns exactly
// what the caller may see; records carry their visibility, so the engine never turns a private
// fact into a household finding. The state "" lets the engine decide (empty when the value holds
// nothing, ok otherwise); an error is the state failed whatever Gather returned.
type FactSource interface {
	Kind() FactKind
	Gather(ctx context.Context, sc scope.Scope, year int, r FactRequest) (any, SourceState, error)
}

// FactNeeder is a system that says which facts it needs. The engine gathers exactly these; a system
// without the method needs none (it reads only the engine's own registers).
type FactNeeder interface {
	FactNeeds(year int) []FactRequest
}

// Needs are the facts s needs for year, in its order (nil when s says nothing).
func Needs(s System, year int) []FactRequest {
	if n, ok := s.(FactNeeder); ok {
		return n.FactNeeds(year)
	}
	return nil
}

// Fact is one gathered fact.
type Fact struct {
	Request FactRequest
	Value   any // nil when not connected or failed
	State   SourceState
	// Count is how many records Value holds (a slice's or a map's length, 1 for any other value).
	Count int
}

// FactSet is what the engine gathered for one evaluation, in the order of the needs.
type FactSet struct{ facts []Fact }

// Facts are the gathered facts in request order.
func (s FactSet) Facts() []Fact { return slices.Clone(s.facts) }

// Get returns the fact gathered for r.
func (s FactSet) Get(r FactRequest) (Fact, bool) {
	k := r.Key()
	for _, f := range s.facts {
		if f.Request.Key() == k {
			return f, true
		}
	}
	return Fact{}, false
}

// ErrFactType reports a fact whose value is not the type its reader expects.
var ErrFactType = errors.New("taxsys: fact of an unexpected type")

// FactOf is the value of r in s as T, with its state: the zero T and not_connected when s holds no
// such fact, ErrFactType when the value is another type.
func FactOf[T any](s FactSet, r FactRequest) (T, SourceState, error) {
	var zero T
	f, ok := s.Get(r)
	if !ok {
		return zero, SourceNotConnected, nil
	}
	if f.Value == nil {
		return zero, f.State, nil
	}
	v, ok := f.Value.(T)
	if !ok {
		return zero, f.State, fmt.Errorf("%w: %s holds %T, not %T", ErrFactType, r.Key(), f.Value, zero)
	}
	return v, f.State, nil
}

// FactSources are the providers the engine asks: at most one per kind.
type FactSources struct{ byKind map[FactKind]FactSource }

// ErrFactSource reports a provider of an invalid kind or a second provider of a kind.
var ErrFactSource = errors.New("taxsys: invalid fact source")

// NewFactSources indexes the providers by kind; nil entries are skipped.
func NewFactSources(srcs ...FactSource) (FactSources, error) {
	fs := FactSources{byKind: map[FactKind]FactSource{}}
	for _, src := range srcs {
		if isNilSource(src) {
			continue
		}
		k := src.Kind()
		if !k.Valid() {
			return FactSources{}, fmt.Errorf("%w: kind %q", ErrFactSource, k)
		}
		if _, dup := fs.byKind[k]; dup {
			return FactSources{}, fmt.Errorf("%w: two providers of %s", ErrFactSource, k)
		}
		fs.byKind[k] = src
	}
	return fs, nil
}

func isNilSource(src FactSource) bool {
	if src == nil {
		return true
	}
	v := reflect.ValueOf(src)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func:
		return v.IsNil()
	}
	return false
}

// Source returns the provider of kind k.
func (fs FactSources) Source(k FactKind) (FactSource, bool) {
	src, ok := fs.byKind[k]
	return src, ok
}

// Kinds are the kinds with a provider, sorted.
func (fs FactSources) Kinds() []FactKind {
	out := make([]FactKind, 0, len(fs.byKind))
	for k := range fs.byKind {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Gather asks the provider of every need at once (each reads in its own scoped transaction) and
// keeps the needs' order. A need without a provider is not connected; a provider's error makes it
// failed and is handed to failed (nil: dropped), never returned: the tax view shows what it can,
// with the failure in its source list. An invalid request is failed too. failed is called after
// every provider answered, in the needs' order, from the calling goroutine.
func (fs FactSources) Gather(ctx context.Context, sc scope.Scope, year int, needs []FactRequest,
	failed func(FactRequest, error)) FactSet {
	out := make([]Fact, len(needs))
	errs := make([]error, len(needs))
	var wg sync.WaitGroup
	for i, r := range needs {
		out[i] = Fact{Request: r, State: SourceNotConnected}
		if err := r.Validate(); err != nil {
			out[i].State, errs[i] = SourceFailed, err
			continue
		}
		src, ok := fs.byKind[r.Kind]
		if !ok {
			continue
		}
		wg.Go(func() {
			v, st, err := src.Gather(ctx, sc, year, r)
			if err != nil {
				out[i].State, errs[i] = SourceFailed, err
				return
			}
			n := count(v)
			if st == "" {
				st = SourceOK
				if n == 0 {
					st = SourceEmpty
				}
			}
			out[i] = Fact{Request: r, Value: v, State: st, Count: n}
		})
	}
	wg.Wait()
	if failed != nil {
		for i, err := range errs {
			if err != nil {
				failed(needs[i], err)
			}
		}
	}
	return FactSet{facts: out}
}

// count is how many records v holds.
func count(v any) int {
	if v == nil {
		return 0
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len()
	case reflect.Pointer:
		if rv.IsNil() {
			return 0
		}
	}
	return 1
}

// ---- balances on a date ----

// BalanceOrigin is where an account's value on a date comes from (ADR 0006 §5).
type BalanceOrigin string

const (
	// OriginProvider: the institution reported the value for that day (a bank feed, a statement
	// file's balance).
	OriginProvider BalanceOrigin = "provider"
	// OriginComputed: a reported value of another day walked to the day with the bookings in between,
	// or a broker account replayed from its events and valued with its trade prices.
	OriginComputed BalanceOrigin = "computed"
	// OriginBrokerMark: every position valued with a market price of the day or before (a broker's
	// price feed, IBKR Flex).
	OriginBrokerMark BalanceOrigin = "broker_mark"
	// OriginEntered: a person entered the value.
	OriginEntered BalanceOrigin = "entered"
	// OriginStatement: a person took the value from the institution's annual statement (NL: the
	// jaaroverzicht states the 1 January value).
	OriginStatement BalanceOrigin = "statement"
	// OriginUnknown: nothing says what the account held (a file-imported account without a balance,
	// a broker without a price feed). The system raises a finding instead of guessing.
	OriginUnknown BalanceOrigin = "unknown"
)

// Overrides reports whether a value of this origin overrides a computed one: a value a person
// entered or took from a statement always wins.
func (o BalanceOrigin) Overrides() bool { return o == OriginEntered || o == OriginStatement }

// Valid reports whether o is known.
func (o BalanceOrigin) Valid() bool {
	switch o {
	case OriginProvider, OriginComputed, OriginBrokerMark, OriginEntered, OriginStatement, OriginUnknown:
		return true
	}
	return false
}

// Subject kinds of the accounts a Balance is about (the refs kinds of finance and invest).
const (
	SubjectBankAccount   = "account"
	SubjectBrokerAccount = "broker_account"
)

// Balance is one account's value at the end of a day, in the account's currency: what the
// balances_at fact holds per account. Both ports behind it (finance BalanceAt, invest ValuationAt)
// serve net worth and allowance tests as well.
type Balance struct {
	SubjectKind string // SubjectBankAccount, SubjectBrokerAccount
	SubjectID   uuid.UUID
	OwnerID     uuid.UUID
	// Shared: the account is household-visible; a value of a private account makes what it feeds
	// private.
	Shared bool
	// Kind is the account kind (finance: checking, savings, card, wallet, bnpl, other; invest:
	// "broker"), the default of a pack's asset classification (NL box 3).
	Kind     string
	Label    string
	On       time.Time
	Currency string
	// Amount is nil when the value is unknown (Origin unknown).
	Amount *decimal.Decimal
	Origin BalanceOrigin
	// Reason says why the value is unknown or estimated ("no_balance", "price_missing",
	// "cash_unknown", "no_events"); "" when known.
	Reason string
}

// Known reports whether the value is known.
func (b Balance) Known() bool { return b.Amount != nil && b.Origin != OriginUnknown }
