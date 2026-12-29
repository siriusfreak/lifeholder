package finance

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
)

// Statement formats of plugins (ADR 0002 list 21, roadmap X7): a statement file format that is no
// country's data (a card issuer's or a wallet's download, American Express or PayPal) comes from a
// plugin, which contributes a StatementFormat to finance's extension point. Its layouts are written
// in the schema of a pack's statement profiles (the catalogue kind finance.bank_csv) and read by the
// same CSV and spreadsheet readers; a step in Go that completes the statement from all its rows
// (Finish) is the plugin's own. finance's Bind installs the contributions (UseStatementFormats); the
// importers try them after the installed pack's profiles, in the contributing units' order.

// installedFormats are the formats UseStatementFormats installed.
var installedFormats atomic.Pointer[[]StatementFormat]

// UseStatementFormats installs the statement formats the plugins contribute, for the installation
// (as UseCatalogs installs the pack's profiles): the importers try them after the pack's profiles,
// in this order. A profile key that a pack's profile or another format has already is refused. It
// replaces what an earlier call installed; none installs none. finance's Bind calls it after New,
// whose service took the default importers as they were then: they are taken again here, or the
// uploads would never see the plugins' formats (a module built with Deps.Importers keeps its own).
func (m *Module) UseStatementFormats(formats ...StatementFormat) error {
	if err := UseStatementFormats(formats...); err != nil {
		return err
	}
	if m.deps.Importers == nil {
		m.svc.importers = DefaultImporters()
	}
	return nil
}

// UseStatementFormats is Module.UseStatementFormats, for the installation.
func UseStatementFormats(formats ...StatementFormat) error {
	seen := map[string]string{}
	for _, k := range installedCatalog().profileKeys {
		seen[k] = "the installed pack's statement profiles"
	}
	var errs []error
	for _, f := range formats {
		if len(f.Layouts().CSV()) == 0 {
			errs = append(errs, errors.New("finance: a statement format without layouts (build it with NewStatementFormat)"))
			continue
		}
		for _, k := range f.Keys() {
			if other, dup := seen[k]; dup {
				errs = append(errs, fmt.Errorf("finance: statement format %s: profile %q is in %s too", f.Name(), k, other))
			}
			seen[k] = f.Name()
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	fs := slices.Clone(formats)
	installedFormats.Store(&fs)
	return nil
}

// statementFormats are the installed formats.
func statementFormats() []StatementFormat {
	if p := installedFormats.Load(); p != nil {
		return *p
	}
	return nil
}

// StatementFormatNames lists the installed formats' names and keys ("amex/statement.yaml: amex"), for
// the startup report and tests.
func StatementFormatNames() []string {
	var out []string
	for _, f := range statementFormats() {
		out = append(out, f.Name()+": "+strings.Join(f.Keys(), ", "))
	}
	return out
}
