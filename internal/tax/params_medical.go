package tax

// Parameters of the medical track (roadmap #11, T15/T16, ARCHITECTURE.md §9.36): the zumutbare
// Belastung of §33 Abs. 3 EStG and the §10 Abs. 2b bonus allowance. Kept apart from params.go so
// the tracks change independently; same rules: versioned Go data per year, each value with its
// source and a verified flag. The Pflege-Pauschbetrag amounts live in params_extra.go (PflegePG2,
// PflegePG3, PflegePG4_5) and are reused here.
//
// Checked 2026-11-21 against the primary sources:
//   - §33 Abs. 3 EStG (gesetze-im-internet.de, current version, unchanged for VZ 2025 and 2026):
//     bands up to 15,340 €, 15,340–51,130 €, above 51,130 €; without children 5/6/7 % under the
//     Grundtarif (§32a Abs. 1) and 4/5/6 % under the Splitting (§32a Abs. 5, 6).
//   - BFH 19.01.2017, VI R 75/14 (BStBl. II 2017 S. 684): the percentages apply stepwise, each only
//     to the part of the Gesamtbetrag der Einkünfte inside its band; the Finanzverwaltung applies it
//     in all open cases since 1.6.2017. Tenor: GdE 51,835 € with children → 15,340 × 2 % + 35,790 ×
//     3 % + 705 × 4 % = 1,408.70 € (1,409 €), the worked example of medical_test.go.
//   - §2 Abs. 5b EStG: capital income under the Abgeltungsteuer (§32d Abs. 1) is not part of the
//     Gesamtbetrag der Einkünfte that §33 uses; with the Günstigerprüfung it is.
//   - §26a Abs. 2 EStG: under Einzelveranlagung of spouses außergewöhnliche Belastungen belong to the
//     spouse who bore them (on a joint application half each); the Grundtarif column applies.
//   - §10 Abs. 2b Sätze 2, 3 EStG (Jahressteuergesetz 2024, from VZ 2025): bonus payments of a
//     Krankenkasse under §65a SGB V up to 150 € per insured person and Beitragsjahr are no
//     Beitragserstattung; the excess always is unless the taxpayer proves otherwise. Before 2025 the
//     same 150 € rule came from the BMF letters of 16.12.2021 and 28.12.2023.
//   - H 33.1–33.4 EStH «Ersatz von dritter Seite» (BFH 21.8.1974, VI R 236/71; 15.11.1991, III R
//     30/88): reimbursements by a health insurer reduce the costs, also when they arrive later.
//   - §64 Abs. 1 EStDV: medicine and aids need a doctor's prescription; cures, psychotherapy and
//     unrecognised methods an amtsärztliches Gutachten issued before the treatment.

// MedicalParams are one year's values for §33 and the bonus allowance.
type MedicalParams struct {
	Year int
	// Band1End and Band2End are the upper ends of the first two bands of §33 Abs. 3.
	Band1End Param
	Band2End Param
	// RatesGrund are the three band rates without children under the Grundtarif (separate
	// assessment, a single person); RatesSplit under the Splitting (joint assessment).
	RatesGrund [3]Param
	RatesSplit [3]Param
	// BonusFree is the §65a SGB V bonus per insured person and Beitragsjahr that is no
	// Beitragserstattung (§10 Abs. 2b S. 2).
	BonusFree Param
}

var (
	srcEStG33Abs3  = Source{"§33 Abs. 3 EStG (zumutbare Belastung)", "https://www.gesetze-im-internet.de/estg/__33.html", true}
	srcBFHVIR7514  = Source{"BFH 19.01.2017 VI R 75/14 (stufenweise Berechnung)", "https://rewis.io/urteile/urteil/ynq-19-01-2017-vi-r-7514/", true}
	srcEStG33      = Source{"§33 Abs. 1, 2 EStG (außergewöhnliche Belastungen)", "https://www.gesetze-im-internet.de/estg/__33.html", true}
	srcEStG2Abs5b  = Source{"§2 Abs. 5b EStG (Kapitalerträge nach §32d Abs. 1 nicht im GdE)", "https://www.gesetze-im-internet.de/estg/__2.html", true}
	srcEStG26aAbs2 = Source{"§26a Abs. 2 EStG (Zurechnung bei Einzelveranlagung)", "https://www.gesetze-im-internet.de/estg/__26a.html", true}
	srcEStG10Abs2b = Source{"§10 Abs. 2b Sätze 2, 3 EStG (Bonusleistungen bis 150 €)", "https://www.gesetze-im-internet.de/estg/__10.html", true}
	srcEStHErsatz  = Source{"H 33.1–33.4 EStH «Ersatz von dritter Seite»", "https://ao.bundesfinanzministerium.de/esth/2024/A-Einkommensteuergesetz/IV-Tarif-31-34b/Paragraf-33/h-33-1-33-4.html", true}
	srcEStDV64     = Source{"§64 Abs. 1 EStDV (Nachweis von Krankheitskosten)", "https://www.gesetze-im-internet.de/estdv_1955/__64.html", true}
)

func rate(v string, src Source) Param { return Param{Value: dec(v), Unit: "rate", Source: src} }

// medicalBase holds the values that did not change between 2025 and 2026.
func medicalBase(year int) MedicalParams {
	stepped := Source{srcEStG33Abs3.Label + "; " + srcBFHVIR7514.Label, srcEStG33Abs3.URL, true}
	return MedicalParams{
		Year:       year,
		Band1End:   eur("15340", srcEStG33Abs3),
		Band2End:   eur("51130", srcEStG33Abs3),
		RatesGrund: [3]Param{rate("0.05", stepped), rate("0.06", stepped), rate("0.07", stepped)},
		RatesSplit: [3]Param{rate("0.04", stepped), rate("0.05", stepped), rate("0.06", stepped)},
		BonusFree:  eur("150", srcEStG10Abs2b),
	}
}

var medicalParamsByYear = map[int]MedicalParams{
	2025: medicalBase(2025),
	2026: medicalBase(2026),
}

// MedicalParamsFor returns the medical parameters of year.
func MedicalParamsFor(year int) (MedicalParams, bool) {
	p, ok := medicalParamsByYear[year]
	return p, ok
}

// List returns the medical parameters in display order (keys continue Params.List).
func (p MedicalParams) List() []NamedParam {
	return []NamedParam{
		{"zumutbar_band1_end", p.Band1End},
		{"zumutbar_band2_end", p.Band2End},
		{"zumutbar_grund_rate1", p.RatesGrund[0]},
		{"zumutbar_grund_rate2", p.RatesGrund[1]},
		{"zumutbar_grund_rate3", p.RatesGrund[2]},
		{"zumutbar_split_rate1", p.RatesSplit[0]},
		{"zumutbar_split_rate2", p.RatesSplit[1]},
		{"zumutbar_split_rate3", p.RatesSplit[2]},
		{"kv_bonus_free", p.BonusFree},
	}
}
