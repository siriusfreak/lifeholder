package finance

// DefaultImporters returns every format the installation reads: CAMT.053, MT940 (in the installed
// dialect), the installed statement profiles (UseCatalogs) and the plugins' statement formats
// (UseStatementFormats), as they are when it is called: the CSV layouts first (the pack's, then the
// plugins'), then the spreadsheet ones in the same order.
func DefaultImporters() Importers {
	cat := installedCatalog()
	formats := statementFormats()
	out := Importers{CAMT053{}, cat.mt940}
	out = append(out, cat.profiles...)
	for _, f := range formats {
		out = append(out, f.Layouts().CSV()...)
	}
	out = append(out, cat.xlsx...)
	for _, f := range formats {
		out = append(out, f.Layouts().XLSX()...)
	}
	return out
}

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
