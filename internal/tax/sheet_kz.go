package tax

import "github.com/google/uuid"

// Kennzahlen of the filling sheet, checked against the official 2025 Vordrucke (ARCHITECTURE.md
// §9.82). Sources, all «- Oktober 2025 -» editions of the BMF Vordrucke:
//   - Anlage N 2025 (2025AnlN031NET–034NET): Kz 110/140/150/142 (Zeilen 5–8), Kz 110/111/114
//     (Zeilen 29, 30, 34: «aufgesucht an Tagen», Entfernung, öffentliche Verkehrsmittel), Kz 290/295
//     (Zeile 51), Kz 310 (Zeile 53), Kz 320 (Zeile 56), Kz 335/336 (Zeilen 58/59), Kz 330 (Zeile 60),
//     Kz 380 (Zeile 64, «Summe der weiteren Werbungskosten»; Zeile 62 names «Kontoführungsgebühren»).
//   - Anlage Vorsorgeaufwand 2025 (2025AnlVor241NET–243NET), Person A / Person B columns: Kz 300/400
//     (Zeile 4), 303/403 (Zeile 8), 304/404 (Zeile 9), 320/420 (Zeile 11), 323/423 (Zeile 13),
//     326/426 (Zeile 16, KV only — PV is Zeile 18, Kz 329/429), 330/430 (Zeile 19), 338/438
//     (Zeile 22), 350/450, 351/451, 352/452, 354/454 (Zeilen 23–27), 370/470 (Zeile 43); household
//     column Kz 501–504 (Zeilen 45–48).
//   - Anlage KAP 2025 (2025AnlKAP051–053), Person A / Person B: Kz 201/401 (Zeile 4), 202/402
//     (Zeile 5), 210/410 (Zeile 7), 212/412 (Zeile 8), 216/416 (Zeile 13), 217/417 (Zeile 16),
//     234/434 (Zeile 19), 232/432 (Zeile 20), 236/436 (Zeile 23), 280–284/480–484 (Zeilen 37–41).
//     Re-checked 2026-11 line by line against two copies of the «- Oktober 2025 -» Vordruck: the
//     smartsteuer.de Formular-Server copy (https://www.smartsteuer.de/online/steuerformulare-2023-2022-2021-2020/?file=85407)
//     and 2025AnlKAP051NET–053NET in https://www.buhl.de/steuer/wp-content/uploads/sites/31/2026/06/alle-formulare-2025.pdf.
//     Lines the sheet does not fill: Zeile 6 Kz 203 (church member, no KiSt withheld), Zeile 9 Kz 611
//     (Stillhalterprämien / Termingeschäfte), 10 Kz 219, 11 Kz 214 (Ersatzbemessungsgrundlage),
//     12 Kz 215 (other losses not set off), 14 Kz 615 (Verluste aus Termingeschäften), 15 Kz 616
//     (Forderungsausfall), 17 Kz 218, 18 Kz 230, 22 Kz 235, the right-hand «korrigierte Beträge»
//     column (Kz 220–229 / 621–626). Zeilen 14/15 stay on the 2025 form although the JStG 2024
//     dropped their loss limits from §20 Abs. 6 EStG (the current text has five Sätze, none on
//     Termingeschäfte or Forderungsausfall).
//     Semantics (BMF 16.05.2025 IV C 1 - S 2401/00008/014/051, Muster I and Rn. 32; Anleitung zur
//     Anlage KAP 2024): Zeilen 8–11 are «davon» parts of Zeile 7, the Steuerbescheinigung's share
//     gain being the positive difference of share gains and losses; Zeilen 12/13 are the
//     Verlustbescheinigung's losses, not part of Zeile 7; Zeile 19 holds gains and losses, which
//     Zeilen 20/22/23 repeat; Zeile 5 is the request for the unused Sparer-Pauschbetrag case.
// Anlage N reuses Kennzahlen across its sections: the Wege blocks (1./2./3. Angabe, Zeilen 29–34,
// 37–42, 45–50) number their lines 110–115, 130–135 and 150–155, which the Arbeitslohn lines also use
// (Zeile 5 Kz 110 Bruttoarbeitslohn, Zeile 7 Kz 150 Solidaritätszuschlag, Zeile 5 Kz 111 Steuerklasse 6,
// Zeile 26 Kz 135 Grenzgänger-Abzugsteuer). So brutto and arbeitstage both carry Kz 110 on the form:
// kzSharedOK (sheet_kz_test.go) lists the pairs. Zeile 30 Kz 111 is the einfache Entfernung; Kz 112
// (Zeile 31) is only the part of it driven by car. Reisekosten (trips_sheet.go): Zeile 69 Kz 410,
// Zeile 71 Kz 420, Zeilen 72–77 Kz 470–474 and 490; Zeilen 66–68 have no Kennzahl.
// Re-checked 2026-11 against two copies of the BMF Vordruck 2025AnlN031–034 («- Oktober 2025 -»):
// the buhl.de copy below and https://www.steuertipps.de/downloads/article/aav_11786726806/1/Anlage_N_2025.pdf.
// Copies used for the check: https://www.buhl.de/steuer/wp-content/uploads/sites/31/2026/02/Anlage_N_2025.pdf,
// https://www.buhl.de/steuer/wp-content/uploads/sites/31/2026/02/Anlage_Vorsorgeaufwand_2025.pdf and
// the smartsteuer.de copy of 2025AnlKAP051 (Formular-Server download of the BMF PDF).
//
// Verified means the Kennzahl is the form's for what the line holds. A line whose value only
// approximates the form's field stays unverified:
//   - gkv_self: the value holds KV and PV paid directly, the form splits them (Kz 326 / 329).
//   - ertraege_ausland: Zeile 19 is foreign-source income; domestic-source income at a foreign broker
//     belongs to Zeile 18 (Kz 230), which the broker data does not tell apart.
//   - auslaendische_steuer_angerechnet: whether a domestic certificate's foreign tax is the credited
//     (Zeile 40) or the creditable remainder (Zeile 41) depends on the certificate line it came from.
// The Arbeitszimmer line has its own parameter (params_arbeitszimmer.go); trips and medical lines
// keep theirs.

// kzInfo is a field's Person B Kennzahl ("" = the same as Person A: a form every spouse files on
// their own, like Anlage N) and whether the year's form confirms it.
type kzInfo struct {
	b   string
	ver bool
}

// kzByYear holds the checked Kennzahlen per year, keyed by form and field.
var kzByYear = map[int]map[Form]map[string]kzInfo{2025: kz2025}

var kz2025 = map[Form]map[string]kzInfo{
	FormN: {
		"brutto": {"", true}, "lohnsteuer": {"", true}, "soli": {"", true}, "kist": {"", true},
		"arbeitstage": {"", true}, "entfernung_km": {"", true}, "oepnv_kosten": {"", true},
		"ag_fahrtkosten": {"", true}, "ag_fahrtkosten_pauschal": {"", true}, "homeoffice_tage": {"", true},
		"gewerkschaft": {"", true}, "arbeitsmittel": {"", true}, "fortbildung": {"", true}, "weitere_wk": {"", true},
		"reise_summe": {"", true}, "reise_ag_ersatz": {"", true}, "vma_8h": {"", true}, "vma_anab": {"", true},
		"vma_24h": {"", true}, "vma_kuerzung": {"", true}, "vma_ausland": {"", true}, "vma_ag_ersatz": {"", true},
	},
	FormVorsorge: {
		"rv_an": {"400", true}, "rv_ag": {"404", true}, "kv_an": {"420", true}, "pv_an": {"423", true},
		"av_an": {"470", true}, "ruerup": {"403", true}, "gkv_self": {"426", false}, "gkv_self_refund": {"430", true},
		"kv_zusatz": {"438", true}, "pkv_basis": {"450", true}, "ppv_basis": {"451", true}, "pkv_refund": {"452", true},
		"pkv_zusatz": {"454", true},
		// One household column (Zeilen 44–48).
		"bu": {"", true}, "weitere_vers": {"", true}, "kapital_lv_alt": {"", true}, "rente_alt": {"", true},
	},
	FormKAP: {
		"guenstiger": {"401", true}, "ueberpruefung": {"402", true}, "ertraege_inland": {"410", true},
		"aktiengewinne_inland": {"412", true}, "aktienverluste": {"416", true}, "ertraege_ausland": {"434", false},
		"aktiengewinne_ausland": {"432", true}, "aktienverluste_ausland": {"436", true}, "sparer_genutzt": {"417", true},
		"kapest": {"480", true}, "soli_kap": {"481", true}, "kist_kap": {"482", true},
		"auslaendische_steuer_angerechnet": {"483", false},
		"auslaendische_steuer":             {"484", true},
	},
}

// kennzahl is a line's Kennzahl and whether it is verified for the year: the Person B column when
// the couple files jointly and the line is the second person's.
func (b *sheetBuilder) kennzahl(f field, person *uuid.UUID) (string, bool) {
	info, ok := kzByYear[b.c.Year.Year][f.form][f.key]
	if !ok {
		return f.kz, false
	}
	if info.b != "" && b.columnB(person) {
		return info.b, info.ver
	}
	return f.kz, info.ver
}

// columnB reports whether a person's values go into the Person B (Ehefrau / Person B) column: only
// in a joint return, for the second of the year's persons (stored order, by user id: the same for
// both spouses' views). Person A must be the same spouse as on the Hauptvordruck: check it in ELSTER.
func (b *sheetBuilder) columnB(person *uuid.UUID) bool {
	if person == nil || b.sheet.Assessment != AssessJoint {
		return false
	}
	spouse, ok := b.c.TaxUnit().Spouse()
	return ok && spouse == *person
}
