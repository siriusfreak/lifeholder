package permits

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

// de is the German residence law under test.
var de Law

func d(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }

func dp(y int, m time.Month, dd int) *time.Time { t := d(y, m, dd); return &t }

func eq(a, b *time.Time) bool { return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b)) }

// The transcriptions below follow the layouts the extractor produces for real cards (eAT front and back,
// a Russian passport, the eGK/EHIC), with invented people and numbers.

const eatBlueCard = `AUFENTHALTSTITEL X00000001 NAMEN Vornamen/SURNAMES Forenames MUSTERMANN Max GESCHLECHT/SEX M
STAATSANGEHÖRIGKEIT/NATIONALITY IND GEBURTSDATUM/DATE OF BIRTH 12 06 1988 ART DES TITELS/TYPE OF PERMIT BLAUE KARTE EU
KARTE GÜLTIG BIS/CARD EXPIRY 10 04 2027 ANMERKUNGEN/REMARKS 18g Abs. 1 S. 1 PASS(ERSATZ) 123 BIS 30 06 2031 RESIDENCE PERMIT
Rückseite: 1. ANMERKUNGEN/REMARKS ERWERBSTÄTIGKEIT SIEHE ZUSATZBLATT 2. AUSSTELLUNGSDATUM-BEHÖRDE/DATE OF ISSUE - AUTHORITY
11 04 2023 - Ausländerbehörde Musterstadt`

const eatSettlement = `NAMEN Vornamen/SURNAMES Forenames: MUSTERMANN Max. GESCHLECHT/SEX: M. STAATSANGEHÖRIGKEIT/NATIONALITY: IND.
KARTE GÜLTIG BIS/CARD EXPIRY: 21 08 2033. ART DES TITELS/TYPE OF PERMIT: NIEDERLASSUNGS-ERLAUBNIS. ANMERKUNGEN/REMARKS: 18C ABS. 2 S. 1 AUFENTHG.
Page 2 (back): 1. ANMERKUNGEN/REMARKS: TITEL UNBEFRISTET GÜLTIG. 2. AUSSTELLUNGSDATUM-BEHÖRDE/DATE OF ISSUE - AUTHORITY 12 11 2024 - Ausländerbehörde`

// One scan with two people: the spouse's passport, eAT and eGK, then the member's eAT and eGK.
const bundle = `Page 1: Фамилия / Surname: МУСТЕРФРАУ / MUSTERFRAU. Имя / Given names: ЕРИКА. Дата выдачи / Date of issue 02.09.2021
Дата окончания срока действия / Date of expiry: 01.09.2031. P<RUSMUSTERFRAU<<ERIKA<<<<<<<<<<<<<<<<<<<<<<<<<<
Page 2: AUFENTHALTSTITEL X00000002. Namen/Surnames Vornamen/Forenames: MUSTERFRAU Erika. Geschlecht/Sex: F.
Staatsangehörigkeit/Nationality: RUS. Art des Titels/Type of permit: AUFENTHALTSERLAUBNIS. Karte gültig bis/Card expiry: 15 08 2026.
Anmerkungen/Remarks: 30 ABS. 1 S. 1 NR. 3A AUFENTHG PASS(ERSATZ) 999 BIS 01 09 2031.
Page 3: 1. Anmerkungen/Remarks: TITEL GÜLTIG BIS 15 08 2026 ERWERBSTÄTIGKEIT ERLAUBT.
Page 4: Europäische Krankenversicherungskarte. 3. Name: MUSTERFRAU. 4. Vornamen: ERIKA. 5. Geburtsdatum: 23/11/1991. 9. Ablaufdatum: 30/04/2028
Page 6: AUFENTHALTSTITEL X00000003. Namen/Surnames Vornamen/Forenames: MUSTERMANN Max. Geschlecht/Sex: M.
Art des Titels/Type of permit: NIEDERLASSUNGSERLAUBNIS. Karte gültig bis/Card expiry: 21 08 2033. Anmerkungen/Remarks: 18C ABS. 2 S. 1 AUFENTHG.
Page 7: 1. Anmerkungen/Remarks: TITEL UNBEFRISTET GÜLTIG SIEHE ZUSATZBLATT.
Page 8: 3. Name: MUSTERMANN. 4. Vornamen: MAX. 5. Geburtsdatum: 12/06/1988. 9. Ablaufdatum: 31/01/2028`

func find(cs []Candidate, k Kind, hint string) *Candidate {
	for i := range cs {
		if cs[i].Kind == k && (hint == "" || residencelaw.SameName(cs[i].HolderHint, hint)) {
			return &cs[i]
		}
	}
	return nil
}

func TestParseBlueCard(t *testing.T) {
	cs := de.Parse(SourceDocument{ID: uuid.New(), Text: eatBlueCard})
	c := find(cs, KindBlueCard, "")
	if c == nil || len(cs) != 1 {
		t.Fatalf("candidates %+v", cs)
	}
	if c.HolderHint != "Max Mustermann" || !eq(c.ExpiresOn, dp(2027, 4, 10)) || !eq(c.TitleValidUntil, dp(2027, 4, 10)) ||
		c.Unlimited || !eq(c.IssuedOn, dp(2023, 4, 11)) || c.LegalBasis != "§ 18g Abs. 1 S. 1 AufenthG" || c.Country != "DEU" {
		t.Errorf("blue card %+v", c)
	}
}

func TestParseSettlementPermitIsUnlimited(t *testing.T) {
	c := find(de.Parse(SourceDocument{ID: uuid.New(), Text: eatSettlement}), KindSettlementPermit, "")
	if c == nil || !c.Unlimited || c.TitleValidUntil != nil || !eq(c.ExpiresOn, dp(2033, 8, 21)) ||
		c.LegalBasis != "§ 18c Abs. 2 S. 1 AufenthG" || !eq(c.IssuedOn, dp(2024, 11, 12)) {
		t.Errorf("NE %+v", c)
	}
}

func TestParseBundleSplitsPeople(t *testing.T) {
	cs := de.Parse(SourceDocument{ID: uuid.New(), Text: bundle})
	pass := find(cs, KindPassport, "Erika Musterfrau")
	if pass == nil || !eq(pass.ExpiresOn, dp(2031, 9, 1)) || !eq(pass.IssuedOn, dp(2021, 9, 2)) || pass.Country != "RUS" {
		t.Errorf("passport %+v in %+v", pass, cs)
	}
	ae := find(cs, KindResidencePermit, "Erika Musterfrau")
	if ae == nil || !eq(ae.TitleValidUntil, dp(2026, 8, 15)) || ae.LegalBasis != "§ 30 Abs. 1 S. 1 Nr. 3a AufenthG" {
		t.Errorf("AE %+v", ae)
	}
	if g := find(cs, KindHealthCard, "Erika Musterfrau"); g == nil || !eq(g.ExpiresOn, dp(2028, 4, 30)) {
		t.Errorf("eGK spouse %+v", g)
	}
	ne := find(cs, KindSettlementPermit, "Max Mustermann")
	if ne == nil || !ne.Unlimited || ne.TitleValidUntil != nil {
		t.Errorf("NE %+v", ne)
	}
	if g := find(cs, KindHealthCard, "Max Mustermann"); g == nil || !eq(g.ExpiresOn, dp(2028, 1, 31)) {
		t.Errorf("eGK member %+v", g)
	}
	if len(cs) != 5 {
		t.Errorf("%d candidates: %+v", len(cs), cs)
	}
}

func TestParseCopiesShareAKey(t *testing.T) {
	a := de.Parse(SourceDocument{ID: uuid.New(), Text: eatSettlement})
	b := de.Parse(SourceDocument{ID: uuid.New(), Text: bundle})
	ne := find(b, KindSettlementPermit, "Max Mustermann")
	if len(a) != 1 || ne == nil || a[0].Key(uuid.New()) != ne.Key(uuid.New()) {
		t.Error("the same card read from two scans must share its key")
	}
}

func TestParseIgnoresUnrelatedAndCodes(t *testing.T) {
	for _, text := range []string{
		"Rechnung Nr. 4711 gültig bis 31.12.2026",
		// A Führerschein portal code «gültig bis» is no licence.
		`TÜV Rheinland – Anmeldung im Führerscheinportal: Ihr Registrierungscode ABC Gültig bis: 27.09.2023`,
	} {
		if cs := de.Parse(SourceDocument{ID: uuid.New(), Text: text}); len(cs) != 0 {
			t.Errorf("%q: %+v", text, cs)
		}
	}
}

func TestParseFiktionAndPIN(t *testing.T) {
	fik := `Ausländerbehörde Musterstadt. Bestätigung des erlaubten Aufenthalts. Sie haben die Erteilung eines Aufenthaltstitels auf
der Grundlage des § 16b Abs. 1 S. 1 AufenthG beantragt. Diese Bescheinigung ist bis zum 14.05.2023 gültig. Sehr geehrter Herr Max Mustermann,`
	c := find(de.Parse(SourceDocument{ID: uuid.New(), Text: fik, Date: dp(2023, 2, 8)}), KindFiktion, "")
	if c == nil || !eq(c.TitleValidUntil, dp(2023, 5, 14)) || c.LegalBasis != "§ 16b Abs. 1 S. 1 AufenthG" ||
		c.HolderHint != "Max Mustermann" {
		t.Errorf("Fiktion %+v", c)
	}
	pin := `Ihr elektronischer Aufenthaltstitel: PIN-Brief. Sehr geehrte Frau Erika Musterfrau, mit der Online-Ausweisfunktion ...`
	p := find(de.Parse(SourceDocument{ID: uuid.New(), Text: pin, Date: dp(2025, 7, 29)}), KindPINLetter, "")
	if p == nil || p.HolderHint != "Erika Musterfrau" || !eq(p.IssuedOn, dp(2025, 7, 29)) {
		t.Errorf("PIN %+v", p)
	}
}

func TestParseDrivingLicence(t *testing.T) {
	text := `FÜHRERSCHEIN Bundesrepublik Deutschland 1. MUSTERMANN 2. MAX 3. 12.06.1988 Musterstadt 4a. 10.10.2022 4b. 09.10.2037 4c. Stadt Musterstadt`
	c := find(de.Parse(SourceDocument{ID: uuid.New(), Text: text}), KindDrivingLicence, "")
	if c == nil || !eq(c.ExpiresOn, dp(2037, 10, 9)) || !eq(c.IssuedOn, dp(2022, 10, 10)) {
		t.Errorf("licence %+v", c)
	}
}

func TestNames(t *testing.T) {
	if !residencelaw.SameName("Ivan Petrov", "PETROV Ivan") || !residencelaw.SameName("Иван Петров", "Ivan Petrov") ||
		residencelaw.SameName("Erika Musterfrau", "Erika Beispiel") || !residencelaw.SameName("Max", "Max Mustermann") {
		t.Error("sameName")
	}
	if got := personName("АННА", "IVANOVA"); got != "Anna Ivanova" {
		t.Errorf("personName %q", got)
	}
	if legalBasis("30 ABS. 1 S. 1 NR. 3D VAR. 2") != "§ 30 Abs. 1 S. 1 Nr. 3d Var. 2 AufenthG" {
		t.Error(legalBasis("30 ABS. 1 S. 1 NR. 3D VAR. 2"))
	}
	if mkDate(2026, 2, 30) != nil || mkDate(2026, 2, 28) == nil {
		t.Error("mkDate")
	}
}
