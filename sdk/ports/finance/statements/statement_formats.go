package statements

import (
	"fmt"

	finport "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// StatementFormat is a statement file format a plugin contributes to finance (ADR 0001 §4): layouts
// in the schema of the packs' statement profiles and an optional finish step in Go. Build it with
// NewStatementFormat (plugins/amex, plugins/paypal); finance's Bind installs the contributions.
type StatementFormat struct {
	name    string
	layouts Layouts
}

// Name is the format's file name, as NewStatementFormat was given it ("amex/statement.yaml").
func (f StatementFormat) Name() string { return f.name }

// Keys are the format's profile keys, in the file's order ("amex").
func (f StatementFormat) Keys() []string { return f.layouts.Keys() }

// Layouts are the format's layouts (finance reads them after the installed pack's).
func (f StatementFormat) Layouts() Layouts { return f.layouts }

// NewStatementFormat reads a format's layouts: data is a file of the catalogue kind
// finance.bank_csv (the schema of the packs' statement profiles, checked the same way), name its
// file name for errors. finish, when not nil, completes every statement one of its layouts reads
// (the account key, rows that are no booking of the account, data minimisation); a layout naming a
// finish step of its own is refused: a plugin's step is its Go code, not a name.
func NewStatementFormat(name string, data []byte, finish func(st *Statement)) (StatementFormat, error) {
	file, err := finport.BankCSVKind.Parse(name, data)
	if err != nil {
		return StatementFormat{}, err
	}
	for _, e := range file.Entries {
		if e.Finish != "" {
			return StatementFormat{}, fmt.Errorf("%s: entry %q: finish %q: a plugin's format brings its finish step in Go", name,
				e.Key, e.Finish)
		}
	}
	profiles, xlsx, err := profilesFrom(name, file)
	if err != nil {
		return StatementFormat{}, err
	}
	if len(profiles) == 0 {
		return StatementFormat{}, fmt.Errorf("%s: no layout", name)
	}
	for i := range profiles {
		profiles[i].finish = finish
	}
	for i := range xlsx {
		xlsx[i].finish = finish
	}
	return StatementFormat{name: name, layouts: Layouts{csv: profiles, xlsx: xlsx}}, nil
}

// ReadStatement reads a statement file as the importers would with only formats besides CAMT.053
// and plain MT940 (no pack's profiles, nothing installed): the format that read it ("csv:amex") and
// the statement. A plugin's tests read their fixtures with it.
func ReadStatement(formats []StatementFormat, filename string, data []byte) (string, Statement, error) {
	is := appendFormats(Importers{CAMT053{}, MT940{}}, formats)
	imp, err := is.Pick(filename, data)
	if err != nil {
		return "", Statement{}, err
	}
	st, err := imp.Parse(data)
	return imp.Format(), st, err
}

// appendFormats adds the formats' CSV importers, then their spreadsheet ones.
func appendFormats(is Importers, formats []StatementFormat) Importers {
	for _, f := range formats {
		is = append(is, f.layouts.CSV()...)
	}
	for _, f := range formats {
		is = append(is, f.layouts.XLSX()...)
	}
	return is
}
