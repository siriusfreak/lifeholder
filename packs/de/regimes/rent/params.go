package rent

import (
	"time"

	"github.com/shopspring/decimal"
)

// Legal and statistical parameters (checked 2026-11-21). Dated periods, so a request or a statement
// is judged by the rules in force on its day; a new Verordnung or a new Betriebskostenspiegel adds a
// row here.

// period is a closed range of calendar days.
type period struct{ from, to time.Time }

func (p period) contains(d time.Time) bool { return !d.Before(p.from) && !d.After(p.to) }

func ymd(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// Kappungsgrenze (§558 Abs. 3 BGB): 20 % in three years; 15 % where a Landesverordnung names the
// area (at most five years each). Berlin (the whole city): Kappungsgrenzen-Verordnung of 07.05.2013,
// 10.04.2018 and 14.03.2023 (GVBl. 2023 S. 90; in force 11.05.2023 until the end of 10.05.2028). The
// day that counts is the request's Zugang.
var (
	capDefault       = decimal.RequireFromString("0.20")
	capReduced       = decimal.RequireFromString("0.15")
	berlinCapPeriods = []period{{ymd(2013, time.May, 19), ymd(2028, time.May, 10)}}
)

// capFor is the Kappungsgrenze for a request received on day in city, and whether a Verordnung set it.
func capFor(city string, day time.Time) (decimal.Decimal, bool) {
	if city == CityBerlin {
		for _, p := range berlinCapPeriods {
			if p.contains(day) {
				return capReduced, true
			}
		}
	}
	return capDefault, false
}

// Mietpreisbremse (§556d BGB): at the start of a tenancy at most 10 % above the local comparative
// rent where a Landesverordnung names the area; §556d Abs. 2 lets such a Verordnung run until
// 31.12.2029 at the latest. Berlin (the whole city): Mietenbegrenzungsverordnung of 28.04.2015 (from
// 01.06.2015), 19.05.2020, 15.04.2025 and the one in ABl. 2025 Nr. 48 (01.01.2026–31.12.2029). The
// day that counts is the start of the tenancy (the contract's date would be stricter; the start is
// what the person enters). Not for a flat first used and let after 01.10.2014 or the first letting
// after a comprehensive modernisation (§556f); the previous tenant's rent stays allowed (§556e).
var (
	mpbMargin        = decimal.RequireFromString("0.10")
	berlinMPBPeriods = []period{{ymd(2015, time.June, 1), ymd(2029, time.December, 31)}}
	newBuildCutoff   = ymd(2014, time.October, 1)
)

func mpbApplies(city string, start time.Time) bool {
	if city != CityBerlin {
		return false
	}
	for _, p := range berlinMPBPeriods {
		if p.contains(start) {
			return true
		}
	}
	return false
}

// ruegeMonths: a Rüge (§556g Abs. 2 BGB) made more than 30 months after the start only recovers the
// rent due after it reached the landlord.
const ruegeMonths = 30

// Heizkosten (§12 Abs. 1 HeizkostenV): 15 % off the tenant's heating and hot-water share when it is
// not billed by consumption; 3 % when the landlord installed no remotely readable meters against §5
// Abs. 2/3 or did not send the §6a information. §5 Abs. 2: meters installed from 01.12.2021 must be
// remotely readable; all others by the end of 2026.
var (
	heatCutFlat       = decimal.RequireFromString("0.15")
	heatCutRemote     = decimal.RequireFromString("0.03")
	remoteAllFrom     = ymd(2027, time.January, 1)
	cableUmlageEndsOn = ymd(2024, time.June, 30) // §2 Nr. 15 a/b BetrKV: user fees of cable TV only until 30.06.2024
)

// Cost categories of a Betriebskostenabrechnung (§2 BetrKV), plus the two kinds of costs that are
// never Betriebskosten (§1 Abs. 2 BetrKV: administration, maintenance and repair).
// heatingCats are the costs §12 HeizkostenV cuts.
var heatingCats = map[string]bool{CatHeizung: true, CatWarmwasser: true, CatHeizSonstige: true}

// notAllowedCats are never Betriebskosten (§1 Abs. 2 BetrKV).
var notAllowedCats = map[string]bool{CatVerwaltung: true, CatInstandhaltung: true}

// Benchmark is one category's comparison value in € per m² and month.
type Benchmark struct {
	Mean decimal.Decimal
	// Upper is the upper end of the range (Berlin: four fifths of the statements lie in it); zero
	// when the source gives none.
	Upper decimal.Decimal
}

// Benchmarks is one Betriebskostenspiegel.
type Benchmarks struct {
	Source   string
	DataYear int
	ByCat    map[string]Benchmark
	// ColdMean and WarmMean are the totals the source names (zero when it names none).
	ColdMean, WarmMean decimal.Decimal
}

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func bm(mean, upper string) Benchmark {
	b := Benchmark{Mean: d(mean)}
	if upper != "" {
		b.Upper = d(upper)
	}
	return b
}

// berlinBenchmarks: Berliner Betriebskostenübersicht 2026 (Senatsverwaltung für Stadtentwicklung,
// Bauen und Wohnen, statements of 2024, ALP Institut; mean and the upper value of the 4/5 range).
// Entwässerung includes Niederschlagswasser (0.21 + 0.05 / 0.30 + 0.07). Not legally binding.
var berlinBenchmarks = Benchmarks{
	Source: "Berliner Betriebskostenübersicht 2026 (Abrechnungsjahr 2024)", DataYear: 2024,
	ByCat: map[string]Benchmark{
		CatGrundsteuer: bm("0.27", "0.46"), CatWasser: bm("0.24", "0.39"), CatEntwaesserung: bm("0.26", "0.37"),
		CatAufzug: bm("0.16", "0.28"), CatStrasse: bm("0.03", "0.06"), CatMuell: bm("0.22", "0.30"),
		CatHauswart: bm("0.16", "0.27"), CatReinigung: bm("0.19", "0.29"), CatWinterdienst: bm("0.03", "0.06"),
		CatGarten: bm("0.11", "0.21"), CatBeleuchtung: bm("0.06", "0.11"), CatSchornstein: bm("0.06", "0.13"),
		CatVersicherung: bm("0.30", "0.49"), CatAntenne: bm("0.05", "0.09"), CatSonstige: bm("0.05", "0.11"),
		CatHeizung: bm("1.13", "1.82"), CatWarmwasser: bm("0.46", "0.75"), CatHeizSonstige: bm("0.20", "0.35"),
	},
	ColdMean: d("1.93"), WarmMean: d("1.50"),
}

// germanyBenchmarks: Deutscher Mieterbund, Betriebskostenspiegel (press release 18.12.2025,
// statements of 2024; means only; Hauswart with cleaning and garden billed separately).
var germanyBenchmarks = Benchmarks{
	Source: "Betriebskostenspiegel des Deutschen Mieterbundes (Abrechnungsjahr 2024)", DataYear: 2024,
	ByCat: map[string]Benchmark{
		CatGrundsteuer: bm("0.18", ""), CatWasser: bm("0.29", ""), CatAufzug: bm("0.20", ""), CatStrasse: bm("0.04", ""),
		CatMuell: bm("0.16", ""), CatHauswart: bm("0.21", ""), CatReinigung: bm("0.21", ""), CatGarten: bm("0.15", ""),
		CatBeleuchtung: bm("0.06", ""), CatSchornstein: bm("0.04", ""), CatVersicherung: bm("0.31", ""),
		CatAntenne: bm("0.07", ""), CatSonstige: bm("0.07", ""),
		// Heizung und Warmwasser together: 1.32 (range 0.46–2.18); Wasser/Abwasser together.
		CatHeizung: bm("1.32", "2.18"),
	},
	ColdMean: d("1.35"), WarmMean: d("1.32"),
}

// germanyCombined: categories the DMB names together (compared as one).
var germanyCombined = map[string]string{CatEntwaesserung: CatWasser, CatWarmwasser: CatHeizung, CatHeizSonstige: CatHeizung}

// benchmarksFor picks the Betriebskostenspiegel for the city.
func benchmarksFor(city string) Benchmarks {
	if city == CityBerlin {
		return berlinBenchmarks
	}
	return germanyBenchmarks
}

// highFactor: without an upper value a category counts as high above this multiple of the mean.
var highFactor = d("1.5")
