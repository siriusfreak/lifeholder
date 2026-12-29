package tax

import (
	"testing"

	socialinsurance "github.com/siriusfreak/lifeholder/packs/de/data/social_insurance"
)

// The average Zusatzbeitrag of the payroll parameters is the German pack's catalogue entry, with
// its source; only the years the base rates hold for have parameters (the catalogue's 2024 and
// 2027 do not make R131/R132 run with 2025's rates).
func TestPayrollParamsReadTheCatalogue(t *testing.T) {
	for _, y := range []int{2025, 2026} {
		p, ok := PayrollParamsFor(y)
		z, exact := socialinsurance.ZusatzAverage(y)
		if !ok || !exact || p.Year != y || !p.KVZusatzAvg.Value.Equal(z.Value) || p.KVZusatzAvg.Unit != "rate" ||
			p.KVZusatzAvg.Source != (Source{Label: z.Source.Label, URL: z.Source.URL, Verified: z.Source.Verified}) {
			t.Errorf("%d: %+v, catalogue %+v", y, p.KVZusatzAvg, z)
		}
	}
	for _, y := range []int{2024, 2027, 2030} {
		if _, ok := PayrollParamsFor(y); ok {
			t.Errorf("%d has payroll parameters", y)
		}
	}
}
