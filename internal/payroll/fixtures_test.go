package payroll

import "strings"

// Synthetic texts in the layout of DATEV's current prints (LOGN17 payslip, its English LOGE16 twin
// "Pay Advice", the LStB print LO4727 and its English LO4911, the DEÜV Meldebescheinigung). All
// names and numbers are made up.

// datevMonth is a DATEV "Abrechnung der Brutto/Netto-Bezüge" as the documents extraction transcribes
// it: the employer's return address with "*", the Steuer block split into L (laufend) and S
// (sonstige Bezüge) rows with Steuer-Brutto and Lohnsteuer on one line, the SV row with several
// labels, and the cumulative "Verdienstbescheinigung" block BETWEEN the monthly values and the
// payout. Placeholders: {MONTH} {GROSS} {L_TG} {L_LST} {S_LINE} {NET} {PAY} {YTD_TG} {YTD_LST} {EXTRA}.
const datevMonth = `Abrechnung der Brutto/Netto-Bezüge für {MONTH}
ABC/DEF 1234567/12345/101
25.{MM}.2025 Blatt: 1
Form.-Nr. LOGN17
Personal-Nr. 00101 Geburtsdatum 01.02.90 StKl 1 St.-Tg. 30
SV-Nummer 12010290X123 Krankenkasse Beispiel BKK KK % 17,10 PGRS 101 BGRS 9111
Eintritt 01.04.21
Steuer-ID 12345678901
Muster Werke GmbH*Musterallee 5*10115 Berlin
*Pers.-Nr. 00101* B/N DEF
Erika Beispiel
Beispielweg 1
12345 Musterstadt

Brutto-Bezüge
200 Festbezug Lohn/Gehalt L L J 9.000,00
201 Funktionszulage L L J 500,00
{EXTRA}869 Sachbezug ST+SV frei F F J 50,00
Gesamt-Brutto {GROSS}

Steuer/Sozialversicherung
St L Steuer-Brutto {L_TG} Lohnsteuer {L_LST}
{S_LINE}Steuerrechtliche Abzüge {L_LST}
SV L RV-Brutto 8.050,00 AV-Brutto 8.050,00 RV-Beitrag 748,65 AV-Beitrag 104,65 PV-Beitrag Z 853,30
SV-rechtliche Abzüge 853,30
Netto-Verdienst {NET}

Verdienstbescheinigung
Gesamt-Brutto 99.999,99 SV-Brutto 56.350,00
Steuer-Brutto {YTD_TG}
Lohnsteuer {YTD_LST} RV-Beitrag 5.240,55
AV-Beitrag 732,55
Steuerfreie Bezüge 975,00

Netto-Bezüge/Netto-Abzüge
9979 Reisekostenerstattung 180,00
9994 Sachbezug 50,00-
9996 Gesamtbeitrag zur KV 942,64-

Bank Beispielbank
Konto DE00 1234 5678 9012 3456 78
SV-AG-Anteil 1.380,15 Zus. AG-Kosten 410,25 Gesamtkosten 11.340,40
Auszahlungsbetrag {PAY}
- Dies ist eine Entgeltbescheinigung nach § 108 Abs. 3 Satz 1 der Gewerbeordnung -`

// datevSlip fills datevMonth.
func datevSlip(month, mm, gross, ltg, llst, sLine, net, pay, ytdTG, ytdLSt, extra string) string {
	return strings.NewReplacer("{MONTH}", month, "{MM}", mm, "{GROSS}", gross, "{L_TG}", ltg, "{L_LST}", llst,
		"{S_LINE}", sLine, "{NET}", net, "{PAY}", pay, "{YTD_TG}", ytdTG, "{YTD_LST}", ytdLSt, "{EXTRA}", extra).Replace(datevMonth)
}

// A regular month: 9.550 gross (incl. 50 tax-free Sachbezug), YTD Steuer-Brutto far above it.
var datevMarch = datevSlip("März 2025", "03", "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81",
	"28.500,00", "5.100,00", "")

// A bonus month: the S row is the bonus (sonstiger Bezug).
var datevJuly = datevSlip("Juli 2025", "07", "16.550,00", "9.500,00", "1.700,00",
	"St S Steuer-Brutto 7.000,00 Lohnsteuer 2.800,00\n", "10.296,70", "9.559,81", "73.500,00", "17.300,00",
	"224 Bonus S E J 7.000,00\n")

// An RSU vesting month: the geldwerter Vorteil of the shares and the tax-free Aktien-Freibetrag are in
// the gross, the S row taxes them; the payout is far below the gross.
var datevRSU = datevSlip("Mai 2026", "05", "51.550,00", "9.500,00", "1.700,00",
	"S Steuer-Brutto 40.000,00 Lohnsteuer 16.800,00 Solidaritätszuschlag 924,00\n", "31.222,70", "1.480,00",
	"78.000,00", "23.600,00", "230 GWV RSU Zuteilung S E J 40.000,00\n232 Aktienfreibetrag F F J 2.000,00\n")

// datevMarchEN is DATEV's English print of datevMarch ("Pay Advice", LOGE16): other labels, an
// unlabeled S row, the YTD block called "Statement of earnings", US date.
const datevMarchEN = `Pay Advice
Form.-Nr. LOGE16
for March 2025
ABC/DEF 1234567/12345/101
03/25/2025
Page: 1
Pers. no. 00101
Tax factor/Class 1
Muster Werke GmbH*Musterallee 5*10115 Berlin
Erika Beispiel
Beispielweg 1
12345 Musterstadt

Payments
200 Festbezug Lohn/Gehalt L L J 9.000,00
201 Funktionszulage L L J 500,00
869 Sachbezug ST+SV frei F F J 50,00
Total gross income 9.550,00

Tax/Social Security
L Taxable gross income 9.500,00 Wage tax 1.700,00
Tax deductions 1.700,00
So L Contr.income(PI) 8.050,00 Contr.income(UI) 8.050,00 PI Contribution 748,65 UI Contribution 104,65 Z
Soc. sec. deductions 853,30
Net income 6.896,70

Statement of earnings
Total gross income 29.000,00; Contr. inc. (Soc.sec.) 24.150,00
Tax. gross income 28.500,00
Wage tax 5.100,00; PI Contribution 2.245,95

Non-taxable/non-contributory payments and deductions
9979 Reisekostenerstattung 180,00
9994 Sachbezug 50,00-

Bank Beispielbank
Net pay 6.159,81`

// datevLStB is DATEV's "Ausdruck der elektronischen Lohnsteuerbescheinigung" (LO4727): boilerplate
// under the title, line 1 without years, the employer in the address block with its Steuernummer.
// Placeholders: {FROM} {TO} {GROSS} {LST} {DATE} {TITLE}.
const datevLStB = `{TITLE}Ausdruck der elektronischen Lohnsteuerbescheinigung für 2025
Nachstehende Daten wurden maschinell an die Finanzverwaltung übermittelt.
ABC/DEF 1234567/12345/101
1. Bescheinigungszeitraum vom - bis: {FROM}-{TO}
3. Bruttoarbeitslohn einschl. Sachbezüge: {GROSS} EUR
4. Einbehaltene Lohnsteuer von 3.: {LST} EUR
20. Steuerfreie Verpflegungszuschüsse bei Auswärtstätigkeit: 1.000,00
22. Arbeitgeberanteil/-zuschuss a) zur gesetzlichen Rentenversicherung: 7.000,00
23. Arbeitnehmeranteil a) zur gesetzlichen Rentenversicherung: 7.000,00
24. Steuerfreie Arbeitgeberzuschüsse a) zur gesetzlichen Krankenversicherung: 4.000,00
24. c) zur gesetzlichen Pflegeversicherung: 900,00
25. Arbeitnehmerbeiträge zur gesetzlichen Krankenversicherung: 8.000,00
26. Arbeitnehmerbeiträge zur sozialen Pflegeversicherung: 2.000,00
27. Arbeitnehmerbeiträge zur Arbeitslosenversicherung: 1.000,00
Muster Werke GmbH*Musterallee 5*10115 Berlin
LStB DEF
*Pers.-Nr. 00101*
Erika Beispiel
Beispielweg 1
12345 Musterstadt
Datum: {DATE}
Identifikationsnummer: 12345678901
Steuerklasse/Faktor: 1
Anschrift und Steuernummer des Arbeitgebers: Muster Werke GmbH, Musterallee 5, 10115 Berlin, 1127012345678
Form.-Nr. LO4727`

func lstb(title, from, to, gross, lst, date string) string {
	return strings.NewReplacer("{TITLE}", title, "{FROM}", from, "{TO}", to, "{GROSS}", gross, "{LST}", lst, "{DATE}", date).
		Replace(datevLStB)
}

// lstbEN is the English print (LO4911) of an LStB: employer block over several lines.
const lstbEN = `Electronic certificate of wage tax deduction for 2025
Following data have been automatically transmitted to the fiscal administration.
Muster Werke GmbH*Musterallee 5*10115 Berlin
1. Period of certification from - until: 01.02.-31.12.
3. Gross wage incl. benefits in kind: 120.000,00
4. Withheld wage tax from 3: 30.000,00
Date: 18.12.2025
22. a) Employer contribution/subsidy to statutory pension: 7.000,00
24. c) to statutory nursing care insurance: 900,00
Employer address and tax-number:
Muster Werke GmbH
Musterallee 5
10115 Berlin
1127012345678
Additional statements:
Form.-Nr. LO4911`

// meldebescheinigung is the DEÜV notice to social insurance: wage figures, but no payslip.
const meldebescheinigung = `Meldebescheinigung zur Sozialversicherung
gemäß § 25 DEÜV
VKZ: ABC/DEF 1234567/00101
Datum: 23.01.2026
Muster Werke GmbH*Musterallee 5*10115 Berlin
Erika Beispiel
Beitragspflichtiges Bruttoarbeitsentgelt 64.250,00 EUR
Zeitraum 01.01.2025 - 31.12.2025`
