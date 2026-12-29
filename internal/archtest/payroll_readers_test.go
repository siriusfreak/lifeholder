package archtest

import (
	"go/types"
	"slices"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// Payroll's readers (ADR 0007 §2, §4): the port's German fields under their old names go at the
// contract step, and the port is published only once nobody reads them. A module moved off them
// stays off:
//
//   - genericPayrollReaders know no country: they read the port's generic amounts only and never
//     import the German accessors (payroll/port/de);
//   - germanPayrollReaders are German pack code (pension and health in packs/de since K12,
//     permits still in internal/): they read the German values through payroll/port/de
//     (de.RV(w), de.KV(c)), never by field.
//
// Neither may select a German field of the port's types. The tax module and the composition root
// still read the fields (server/adapters_tax.go) and are not on the lists yet.
var (
	payrollPortPath = internalPrefix + "payroll/port"
	payrollDEPath   = payrollPortPath + "/de"

	genericPayrollReaders = []string{"reports", "forecast", "budget", "invest"}
	germanPayrollReaders  = []string{modulePrefix + "packs/de/health", modulePrefix + "packs/de/pension",
		internalPrefix + "permits"}

	// germanPayrollFields are the port's German fields, by type (SlipMonth and WageBasis included:
	// no reader on the lists uses them, and none starts to before they get their generic shape).
	germanPayrollFields = map[string][]string{
		"SlipMonth": {"KV", "PV", "RV", "AV", "Lohnsteuer", "Unprinted"},
		"WageBasis": {"Lohnsteuer"},
		"WageSummary": {"Gross", "Lohnsteuer", "Soli", "Kirchensteuer", "KirchensteuerOneOff", "RVEmployer",
			"RVEmployee", "KVEmployee", "PVEmployee", "AVEmployee", "BAV", "RVEmployerEstimate", "RVByMonth",
			"BAVEmployer", "BAVChecked", "BAVMonths", "BAVInGross", "TaxFreeCommute", "FlatTaxedCommute",
			"RVEmployerProf", "RVEmployeeProf", "KVEmployerFree", "PKVEmployerFree", "PVEmployerFree", "PKVReported",
			"TaxClass", "Faktor"},
		"KVContribution": {"KV", "TaxGross", "BAV", "RV", "AV"},
	}
)

func TestPayrollReadersOffTheGermanFields(t *testing.T) {
	var paths []string
	for _, m := range genericPayrollReaders {
		paths = append(paths, internalPrefix+m+"/...")
	}
	for _, p := range germanPayrollReaders {
		paths = append(paths, p+"/...")
	}
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedImports | packages.NeedTypes | packages.NeedTypesInfo |
		packages.NeedSyntax}
	pkgs, err := packages.Load(cfg, paths...)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) < len(paths) {
		t.Fatalf("loaded %d packages for %d readers", len(pkgs), len(paths))
	}
	// A reader that moved (K12 took pension and health into packs/de) must not drop out unseen.
	for _, path := range paths {
		root := strings.TrimSuffix(path, "/...")
		if !slices.ContainsFunc(pkgs, func(p *packages.Package) bool { return p.PkgPath == root }) {
			t.Errorf("reader %s: no package loaded (moved? update the lists)", root)
		}
	}
	for _, p := range pkgs {
		for _, e := range p.Errors {
			t.Errorf("%s: %v", p.PkgPath, e)
		}
		m, _ := top(p.PkgPath)
		if _, ok := p.Imports[payrollDEPath]; ok && slices.Contains(genericPayrollReaders, m) {
			t.Errorf("%s imports %s: a generic reader reads the port's generic amounts (ADR 0007 §4)", p.PkgPath, payrollDEPath)
		}
		if p.TypesInfo == nil {
			continue
		}
		var found []string
		for sel, s := range p.TypesInfo.Selections {
			if s.Kind() != types.FieldVal || s.Obj().Pkg() == nil || s.Obj().Pkg().Path() != payrollPortPath {
				continue
			}
			recv := s.Recv()
			if ptr, ok := recv.(*types.Pointer); ok {
				recv = ptr.Elem()
			}
			named, ok := recv.(*types.Named)
			if !ok || !slices.Contains(germanPayrollFields[named.Obj().Name()], s.Obj().Name()) {
				continue
			}
			found = append(found, p.Fset.Position(sel.Sel.Pos()).String()+": "+named.Obj().Name()+"."+s.Obj().Name())
		}
		sort.Strings(found)
		for _, f := range found {
			t.Errorf("%s reads a German field of payroll's port (use the generic amounts or payroll/port/de): %s", p.PkgPath, f)
		}
	}
}
