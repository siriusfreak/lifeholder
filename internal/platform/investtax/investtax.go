// Package investtax is the seam between the invest module and a jurisdiction's capital-income tax
// (ADR 0006 §5): a country pack contributes a Ledger (DE: the KAP figures, the cross-account checks
// and the broker tax-certificate reader), registered through the pack's Registrar.CapitalTax (ADR
// 0004 §1), and the tax engine reads a household's capital facts through it.
//
// What stays in invest is country-neutral: accounts, events, FIFO lots, prices, valuations and the
// cost bases a future actual-return regime needs. The German ledger is today's code in internal/invest
// (ledger.go, kapchecks.go, fundtype.go, params.go, wht.go, pdf.go and the German-only tables
// broker_tax_statements and exemption_orders) behind this interface; it moves into packs/de with the
// German pack modules. NL needs no ledger for 2025-2028: box 3 reads balances on a date
// (taxsys.FactBalancesAt) instead.
package investtax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Ledger is one jurisdiction's capital-income tax over the invest module's records.
type Ledger interface {
	// Jurisdiction is the ISO 3166-1 alpha-2 code of the tax system the ledger feeds ("DE").
	Jurisdiction() string
	// YearFacts are the year's capital facts in the ledger's own shape, as the caller's scope sees
	// them (DE: invest/port.CapitalIncome, the KAP and KAP-INV figures per account).
	YearFacts(ctx context.Context, sc scope.Scope, year int) (any, error)
	// Checks are the ledger's cross-account checks of the year (DE: the Verlustbescheinigung hints
	// and the Freistellungsauftrag split, kapchecks.go).
	Checks(ctx context.Context, sc scope.Scope, year int) ([]Finding, error)
}

// Finding is one check result. Code is namespaced like a rule id ("de:loss_certificate"); Key
// tells the findings of one code apart within a year (an account id).
type Finding struct {
	Code     string
	Key      string
	Severity taxsys.Severity
	// Person is whose accounts the finding is about (nil: the household's).
	Person   *uuid.UUID
	Effect   *decimal.Decimal // tax effect in EUR
	Deadline *time.Time
	Params   map[string]string
	// Private keeps the finding to the viewer: an account behind it is private.
	Private bool
}

// Extraction is the LLM task a ledger reads an institution's tax documents with (DE: broker_pdf.v1,
// the trade confirmations, income statements and the Jahressteuerbescheinigung).
type Extraction struct {
	Task   string
	Schema json.RawMessage
	// Instructions are the task's instructions for one institution's documents.
	Instructions func(institution string) string
}

// Extractor is a ledger that reads documents (optional, by type assertion).
type Extractor interface {
	Extraction() Extraction
}

var codeShape = regexp.MustCompile(`^[a-z]{2,8}:[a-z0-9_]{1,60}$`)

// ValidCode reports whether code has the shape of a finding code ("de:loss_certificate").
func ValidCode(code string) bool { return codeShape.MatchString(code) }

// Ledgers are the ledgers of the enabled packs, at most one per jurisdiction.
type Ledgers struct{ by map[string]Ledger }

// ErrLedger reports a ledger without a valid jurisdiction or a second ledger of one.
var ErrLedger = errors.New("investtax: invalid ledger")

// NewLedgers indexes ls by jurisdiction; nil entries are skipped.
func NewLedgers(ls ...Ledger) (Ledgers, error) {
	out := Ledgers{by: map[string]Ledger{}}
	for _, l := range ls {
		if l == nil {
			continue
		}
		j := l.Jurisdiction()
		if !taxsys.ValidJurisdiction(j) {
			return Ledgers{}, fmt.Errorf("%w: jurisdiction %q", ErrLedger, j)
		}
		if _, dup := out.by[j]; dup {
			return Ledgers{}, fmt.Errorf("%w: two ledgers of %s", ErrLedger, j)
		}
		out.by[j] = l
	}
	return out, nil
}

// For is the ledger of jurisdiction j.
func (s Ledgers) For(j string) (Ledger, bool) {
	l, ok := s.by[j]
	return l, ok
}

// Jurisdictions are the jurisdictions with a ledger, sorted.
func (s Ledgers) Jurisdictions() []string {
	out := make([]string, 0, len(s.by))
	for j := range s.by {
		out = append(out, j)
	}
	slices.Sort(out)
	return out
}

// Facts is l's YearFacts as the fact source of kind (DE: de:capital_kap). The value is the
// ledger's own shape; the tax system of l's jurisdiction reads it.
func Facts(l Ledger, kind taxsys.FactKind) taxsys.FactSource { return facts{l: l, kind: kind} }

type facts struct {
	l    Ledger
	kind taxsys.FactKind
}

func (f facts) Kind() taxsys.FactKind { return f.kind }

func (f facts) Gather(ctx context.Context, sc scope.Scope, year int, _ taxsys.FactRequest) (any, taxsys.SourceState, error) {
	v, err := f.l.YearFacts(ctx, sc, year)
	if err != nil {
		return nil, taxsys.SourceFailed, err
	}
	return v, "", nil
}
