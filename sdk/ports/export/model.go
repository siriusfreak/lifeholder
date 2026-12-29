package export

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Presets, statuses and languages (CHECKs in the migration).
const (
	PresetTaxAdvisor = "tax_advisor"
)

// Query is what a source is asked for.
type Query struct {
	Preset string
	// Year is the tax year of the tax_advisor preset (0 for full).
	Year int
	// Mail: the member ticked their own mail (sources of mail tables may skip reading otherwise).
	Mail bool
	// Household: the member ticked household data; a summary source leaves the spouse's records out
	// otherwise (or marks the summary Household so the builder skips it).
	Household bool
	Lang      string
	Now       time.Time
}

// TaxOnly says the preset wants a tax year's records only.
func (q Query) TaxOnly() bool { return q.Preset == PresetTaxAdvisor }

// L is a text in the three archive languages.
type L struct{ RU, EN, DE string }

// Text is l as an i18n.Text (every language present, an empty one too).
func (l L) Text() i18n.Text { return i18n.Text{i18n.RU: l.RU, i18n.EN: l.EN, i18n.DE: l.DE} }

// In returns the text in lang along its chain (lang, its language, German, en): German by default.
func (l L) In(lang string) string { return l.Text().PickChain(langChain(lang)) }

// ColType is how a column's values are written.
type ColType string

// Column types: JSON keeps exact values (money and numbers as decimal strings, dates ISO 8601).
const (
	TypeText     ColType = "text"
	TypeDate     ColType = "date"
	TypeDateTime ColType = "datetime"
	TypeMoney    ColType = "money"
	TypeNumber   ColType = "number"
	TypeInt      ColType = "integer"
	TypeBool     ColType = "boolean"
	TypeID       ColType = "uuid"
	TypeList     ColType = "list"
)

// Column is one column of a table.
type Column struct {
	Key   string
	Type  ColType
	Label L
}

// TableSpec declares a table. Name is its path in the archive without extension ("finance/bookings").
type TableSpec struct {
	Name  string
	Title L
	// Mail marks a mail table (§9.11): written only when the member ticked mail, and only their own rows.
	Mail    bool
	Columns []Column
}

// Row is one record. OwnerID and Shared decide whether it belongs in the archive; the builder adds the
// columns owner (me | partner) and shared in front of Values (one value per declared column).
type Row struct {
	OwnerID uuid.UUID
	Shared  bool
	Values  []any
}

// Rows receives a table's records.
type Rows interface {
	Add(r Row) error
}

// Sink receives a source's tables, one after the other.
type Sink interface {
	Table(spec TableSpec) (Rows, error)
	// Skip records in the manifest and README that records were left out (a table capped, say).
	Skip(s Skipped)
}

// Source exports one module's tables in the member's scope (server adapts each module).
type Source interface {
	Name() string
	Export(ctx context.Context, sc scope.Scope, q Query, out Sink) error
}

// Summary is a generated, self-contained HTML page (the tax filling sheet, the emergency binder).
type Summary struct {
	// Name is the file name under summaries/ ("ausfuellhilfe-est-2025.html").
	Name  string
	Title L
	HTML  []byte
	// Household marks a summary that holds the spouse's records too (the joint tax sheet); it is left
	// out, and listed as skipped, when household data is not ticked.
	Household bool
}

// Summaries renders summaries in the member's scope.
type Summaries interface {
	Summaries(ctx context.Context, sc scope.Scope, q Query) ([]Summary, error)
}
