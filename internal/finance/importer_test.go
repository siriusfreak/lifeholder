package finance

import (
	"testing"

	"golang.org/x/text/encoding/charmap"
)

// Synthetic statements in the banks' export layouts (no real account data).

const dkbCSV = `"Girokonto";"DE02 1203 0000 0000 2020 51"
""
"Kontostand vom 18.11.2026:";"1.234,56 €"
""
"Buchungsdatum";"Wertstellung";"Status";"Zahlungspflichtige*r";"Zahlungsempfänger*in";"Verwendungszweck";"Umsatztyp";"IBAN";"Betrag (€)";"Gläubiger-ID";"Mandatsreferenz";"Kundenreferenz"
"18.11.26";"18.11.26";"Gebucht";"Max Mustermann";"REWE Markt GmbH";"REWE SAGT DANKE 12345 Kartenzahlung";"Ausgang";"";"-54,12";"";"";""
"15.11.26";"15.11.26";"Gebucht";"Arbeitgeber GmbH";"Max Mustermann";"Gehalt 11/2026";"Eingang";"DE89370400440532013000";"4.120,00";"";"";""
"03.11.26";"03.11.26";"Gebucht";"Max Mustermann";"Vermieter Hausverwaltung";"Miete 11/2026";"Ausgang";"DE75512108001245126199";"-1.240,00";"";"MR-1";""
"19.11.26";"19.11.26";"Vorgemerkt";"Max Mustermann";"Shell";"Tanken";"Ausgang";"";"-60,00";"";"";""
`

const dkbCSVOverlap = `"Girokonto";"DE02 1203 0000 0000 2020 51"
""
"Buchungsdatum";"Wertstellung";"Status";"Zahlungspflichtige*r";"Zahlungsempfänger*in";"Verwendungszweck";"Umsatztyp";"IBAN";"Betrag (€)";"Gläubiger-ID";"Mandatsreferenz";"Kundenreferenz"
"18.11.26";"18.11.26";"Gebucht";"Max Mustermann";"Netflix International B.V.";"Netflix Abo";"Ausgang";"";"-13,99";"";"";""
"18.11.26";"18.11.26";"Gebucht";"Max Mustermann";"REWE Markt GmbH";"REWE SAGT DANKE 12345 Kartenzahlung";"Ausgang";"";"-54,12";"";"";""
"15.11.26";"15.11.26";"Gebucht";"Arbeitgeber GmbH";"Max Mustermann";"Gehalt 11/2026";"Eingang";"DE89370400440532013000";"4.120,00";"";"";""
"03.11.26";"03.11.26";"Gebucht";"Max Mustermann";"Vermieter Hausverwaltung";"Miete 11/2026";"Ausgang";"DE75512108001245126199";"-1.240,00";"";"MR-1";""
`

const ingCSV = `Umsatzanzeige;Datei erstellt am: 18.11.2026 10:00
;Letztes Update: aktuell

IBAN;DE12 5001 0517 0648 4898 90
Kontoname;Girokonto
Bank;ING
Kunde;Max Mustermann
Zeitraum;01.11.2026 - 18.11.2026
Saldo;1.180,44;EUR

Sortierung;Datum absteigend

In der CSV-Datei finden Sie alle bereits gebuchten Umsätze. Die vorgemerkten Umsätze werden nicht aufgenommen.

Buchung;Wertstellungsdatum;Auftraggeber/Empfänger;Buchungstext;Verwendungszweck;Saldo;Währung;Betrag;Währung
18.11.2026;18.11.2026;Techniker Krankenkasse;Lastschrift;Beitrag 11/2026;1.180,44;EUR;-212,40;EUR
12.11.2026;12.11.2026;DB Vertrieb GmbH;Lastschrift;Deutschlandticket;1.392,84;EUR;-63,00;EUR
`

const n26CSV = `"Booking Date","Value Date","Partner Name","Partner Iban",Type,"Payment Reference","Account Name","Amount (EUR)","Original Amount","Original Currency","Exchange Rate"
2026-11-18,2026-11-18,"Spotify","",Presentment,"Spotify P2A","Main Account",-10.99,,,
2026-11-17,2026-11-17,"Anna Beispiel","DE89370400440532013000",Credit Transfer,"Pizza","Main Account",12.50,,,
`

const sparkasseCSV = `"Auftragskonto";"Buchungstag";"Valutadatum";"Buchungstext";"Verwendungszweck";"Glaeubiger ID";"Mandatsreferenz";"Kundenreferenz (End-to-End)";"Sammlerreferenz";"Lastschrift Ursprungsbetrag";"Auslagenersatz Ruecklastschrift";"Beguenstigter/Zahlungspflichtiger";"Kontonummer/IBAN";"BIC (SWIFT-Code)";"Betrag";"Waehrung";"Info"
"DE75512108001245126199";"14.11.26";"14.11.26";"FOLGELASTSCHRIFT";"Rechnung 11/2026 Kundennr 123";"DE12ZZZ00000012345";"MR-77";"E2E-1";"";"";"";"Telekom Deutschland GmbH";"DE02120300000000202051";"BYLADEM1001";"-39,95";"EUR";"Umsatz gebucht"
"DE75512108001245126199";"20.11.26";"20.11.26";"KARTENZAHLUNG";"Lidl";"";"";"";"";"";"";"Lidl";"";"";"-12,00";"EUR";"Umsatz vorgemerkt"
`

const commerzbankCSV = `Buchungstag;Wertstellung;Umsatzart;Buchungstext;Betrag;Währung;Auftraggeberkonto;Bankleitzahl Auftraggeberkonto;IBAN Auftraggeberkonto;Kategorie
18.11.2026;18.11.2026;Lastschrift;Stadtwerke Musterstadt Abschlag Strom 11/2026;-85,00;EUR;1234567890;20040000;DE89370400440532013000;Wohnen
;;Kartenzahlung;Vorgemerkt: Baeckerei Schmidt;-4,20;EUR;1234567890;20040000;DE89370400440532013000;Lebensmittel
`

const camt02 = `<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02">
 <BkToCstmrStmt>
  <GrpHdr><MsgId>1</MsgId></GrpHdr>
  <Stmt>
   <Id>S1</Id>
   <Acct><Id><IBAN>DE02120300000000202051</IBAN></Id><Ccy>EUR</Ccy><Svcr><FinInstnId><BIC>BYLADEM1001</BIC><Nm>Deutsche Kreditbank AG</Nm></FinInstnId></Svcr></Acct>
   <Bal><Tp><CdOrPrtry><Cd>OPBD</Cd></CdOrPrtry></Tp><Amt Ccy="EUR">100.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-11-01</Dt></Dt></Bal>
   <Bal><Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp><Amt Ccy="EUR">3305.88</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-11-18</Dt></Dt></Bal>
   <Ntry>
    <Amt Ccy="EUR">54.12</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts>BOOK</Sts>
    <BookgDt><Dt>2026-11-18</Dt></BookgDt><ValDt><Dt>2026-11-18</Dt></ValDt>
    <AcctSvcrRef>REF-1</AcctSvcrRef>
    <BkTxCd><Prtry><Cd>NMSC+106+9310</Cd><Issr>DK</Issr></Prtry></BkTxCd>
    <NtryDtls><TxDtls>
     <Refs><EndToEndId>NOTPROVIDED</EndToEndId></Refs>
     <RltdPties><Cdtr><Nm>REWE Markt GmbH</Nm></Cdtr><CdtrAcct><Id><IBAN>DE75512108001245126199</IBAN></Id></CdtrAcct></RltdPties>
     <RmtInf><Ustrd>REWE SAGT DANKE</Ustrd><Ustrd>12345 Berlin</Ustrd></RmtInf>
    </TxDtls></NtryDtls>
   </Ntry>
   <Ntry>
    <Amt Ccy="EUR">4120.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Sts>BOOK</Sts>
    <BookgDt><Dt>2026-11-15</Dt></BookgDt>
    <AcctSvcrRef>REF-2</AcctSvcrRef>
    <BkTxCd><Prtry><Cd>NTRF+153+9310</Cd></Prtry></BkTxCd>
    <NtryDtls><TxDtls>
     <RltdPties><Dbtr><Nm>Arbeitgeber GmbH</Nm></Dbtr><DbtrAcct><Id><IBAN>DE89370400440532013000</IBAN></Id></DbtrAcct></RltdPties>
     <RmtInf><Ustrd>Gehalt 11/2026</Ustrd></RmtInf>
    </TxDtls></NtryDtls>
   </Ntry>
   <Ntry>
    <Amt Ccy="EUR">60.00</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts>PDNG</Sts>
    <BookgDt><Dt>2026-11-19</Dt></BookgDt>
   </Ntry>
   <Ntry>
    <Amt Ccy="EUR">300.00</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts>BOOK</Sts>
    <BookgDt><Dt>2026-11-05</Dt></BookgDt>
    <AcctSvcrRef>REF-3</AcctSvcrRef>
    <NtryDtls>
     <TxDtls>
      <Refs><MndtId>M-1</MndtId></Refs>
      <AmtDtls><TxAmt><Amt Ccy="EUR">212.40</Amt></TxAmt></AmtDtls>
      <RltdPties><Cdtr><Nm>Techniker Krankenkasse</Nm><Id><PrvtId><Othr><Id>DE98ZZZ09999999999</Id></Othr></PrvtId></Id></Cdtr></RltdPties>
      <RmtInf><Ustrd>Beitrag 11/2026</Ustrd></RmtInf>
     </TxDtls>
     <TxDtls>
      <AmtDtls><TxAmt><Amt Ccy="EUR">87.60</Amt></TxAmt></AmtDtls>
      <RltdPties><Cdtr><Nm>HUK-COBURG</Nm></Cdtr></RltdPties>
      <RmtInf><Ustrd>Kfz-Versicherung</Ustrd></RmtInf>
     </TxDtls>
    </NtryDtls>
   </Ntry>
  </Stmt>
 </BkToCstmrStmt>
</Document>`

const camt08 = `<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
 <BkToCstmrStmt><Stmt>
  <Acct><Id><IBAN>DE12500105170648489890</IBAN></Id><Ccy>EUR</Ccy></Acct>
  <Ntry>
   <Amt Ccy="EUR">13.99</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>
   <BookgDt><DtTm>2026-11-18T10:00:00+01:00</DtTm></BookgDt>
   <NtryDtls><TxDtls>
    <RltdPties><Cdtr><Pty><Nm>Netflix International B.V.</Nm></Pty></Cdtr></RltdPties>
    <RmtInf><Ustrd>Netflix Abo</Ustrd></RmtInf>
   </TxDtls></NtryDtls>
  </Ntry>
 </Stmt></BkToCstmrStmt>
</Document>`

const mt940 = `:20:STARTUMSE
:25:12030000/0000202051
:28C:00000/001
:60F:C261101EUR1234,56
:61:2611181118DR54,12NMSCNONREF
:86:106?00KARTENZAHLUNG?100931?20SVWZ+REWE SAGT DANKE 1234?215 Berlin?30BYLADEM1001?31DE0212030000
0000202051?32REWE Markt GmbH
:61:2611151115CR4120,00NMSCNONREF//BANKREF1
:86:153?00LOHN GEHALT?20EREF+GEH-11 MREF+M-9 CRED+DE98ZZZ09999999999?21 SVWZ+Gehalt 11/2026?32Arbeitgeber GmbH
:61:2601021231DR10,00NMSCNONREF
:86:805?00ABSCHLUSS?20Kontofuehrung
:62F:C261118EUR5290,44
-
`

func TestDetect(t *testing.T) {
	is := DefaultImporters()
	tests := []struct {
		name, file string
		data       []byte
		want       string
	}{
		{"camt.053.001.02", "stmt.xml", []byte(camt02), "camt053"},
		{"camt.053.001.08", "stmt.xml", []byte(camt08), "camt053"},
		{"mt940", "umsatz.sta", []byte(mt940), "mt940"},
		{"dkb", "umsatz.csv", []byte(dkbCSV), "csv:dkb"},
		{"ing windows-1252", "ing.csv", win1252(t, ingCSV), "csv:ing"},
		{"n26", "n26.csv", []byte(n26CSV), "csv:n26"},
		{"sparkasse", "spk.csv", []byte(sparkasseCSV), "csv:sparkasse"},
		{"commerzbank", "cb.csv", []byte(commerzbankCSV), "csv:commerzbank"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			imp, err := is.Pick(tc.file, tc.data)
			if err != nil || imp.Format() != tc.want {
				t.Fatalf("picked %v %v, want %s", imp, err, tc.want)
			}
		})
	}
	if _, err := is.Pick("a.pdf", []byte("%PDF-1.7")); err != ErrUnknownFormat {
		t.Fatalf("pdf: %v", err)
	}
}

func win1252(t *testing.T, s string) []byte {
	t.Helper()
	b, err := charmap.Windows1252.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type wantTx struct {
	date, amount, counterparty, iban, purpose, code, sourceID, creditor, mandate string
}

func check(t *testing.T, st Statement, iban string, want []wantTx) {
	t.Helper()
	if st.IBAN != iban {
		t.Errorf("iban = %q, want %q", st.IBAN, iban)
	}
	if len(st.Transactions) != len(want) {
		t.Fatalf("got %d transactions, want %d: %+v", len(st.Transactions), len(want), st.Transactions)
	}
	for i, w := range want {
		g := st.Transactions[i]
		got := wantTx{g.BookingDate.Format("2006-01-02"), g.Amount.StringFixed(2), g.Counterparty, g.CounterpartyIBAN,
			g.Purpose, g.BankTxCode, g.SourceTxID, g.CreditorID, g.MandateRef}
		if w.code == "*" {
			got.code = "*"
		}
		if got != w {
			t.Errorf("tx %d:\n got  %+v\n want %+v", i, got, w)
		}
		if g.Raw == nil {
			t.Errorf("tx %d has no raw fields", i)
		}
	}
}

func TestCAMT053(t *testing.T) {
	st, err := CAMT053{}.Parse([]byte(camt02))
	if err != nil {
		t.Fatal(err)
	}
	check(t, st, "DE02120300000000202051", []wantTx{
		{"2026-11-18", "-54.12", "REWE Markt GmbH", "DE75512108001245126199", "REWE SAGT DANKE 12345 Berlin", "NMSC+106+9310", "REF-1", "", ""},
		{"2026-11-15", "4120.00", "Arbeitgeber GmbH", "DE89370400440532013000", "Gehalt 11/2026", "NTRF+153+9310", "REF-2", "", ""},
		{"2026-11-05", "-212.40", "Techniker Krankenkasse", "", "Beitrag 11/2026", "", "REF-3/1", "DE98ZZZ09999999999", "M-1"},
		{"2026-11-05", "-87.60", "HUK-COBURG", "", "Kfz-Versicherung", "", "REF-3/2", "", ""},
	})
	if st.Balance == nil || st.Balance.StringFixed(2) != "3305.88" || st.BalanceAt.Format("2006-01-02") != "2026-11-18" {
		t.Errorf("balance = %v %v", st.Balance, st.BalanceAt)
	}
	if st.BankName != "Deutsche Kreditbank AG" {
		t.Errorf("bank = %q", st.BankName)
	}
	st, err = CAMT053{}.Parse([]byte(camt08))
	if err != nil {
		t.Fatal(err)
	}
	check(t, st, "DE12500105170648489890", []wantTx{
		{"2026-11-18", "-13.99", "Netflix International B.V.", "", "Netflix Abo", "", "", "", ""},
	})
	if _, err := (CAMT053{}).Parse([]byte("<Document><BkToCstmrStmt></BkToCstmrStmt></Document>")); err == nil {
		t.Error("empty camt accepted")
	}
}

// camtReversal: a returned direct debit (CRDT + RvslInd) and entries that carry only a per-statement
// NtryRef or the NONREF placeholder.
const camtReversal = `<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
 <BkToCstmrStmt><Stmt>
  <Acct><Id><IBAN>DE12500105170648489890</IBAN></Id><Ccy>EUR</Ccy></Acct>
  <Ntry>
   <NtryRef>1</NtryRef>
   <Amt Ccy="EUR">85.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><RvslInd>true</RvslInd><Sts><Cd>BOOK</Cd></Sts>
   <BookgDt><Dt>2026-11-20</Dt></BookgDt>
   <AcctSvcrRef>NONREF</AcctSvcrRef>
   <NtryDtls><TxDtls>
    <RltdPties><Dbtr><Pty><Nm>Vera Muster</Nm></Pty></Dbtr><Cdtr><Pty><Nm>Stadtwerke Musterstadt</Nm></Pty></Cdtr></RltdPties>
    <RmtInf><Ustrd>Ruecklastschrift Abschlag Strom</Ustrd></RmtInf>
   </TxDtls></NtryDtls>
  </Ntry>
  <Ntry>
   <NtryRef>2</NtryRef>
   <Amt Ccy="EUR">9.99</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>
   <BookgDt><Dt>2026-11-20</Dt></BookgDt>
   <NtryDtls><TxDtls>
    <RltdPties><Cdtr><Pty><Nm>Spotify AB</Nm></Pty></Cdtr></RltdPties>
    <RmtInf><Ustrd>Spotify</Ustrd></RmtInf>
   </TxDtls></NtryDtls>
  </Ntry>
 </Stmt></BkToCstmrStmt>
</Document>`

func TestCAMT053ReversalsAndReferences(t *testing.T) {
	st, err := CAMT053{}.Parse([]byte(camtReversal))
	if err != nil {
		t.Fatal(err)
	}
	check(t, st, "DE12500105170648489890", []wantTx{
		// Money comes back from the original creditor; NONREF is no id.
		{"2026-11-20", "85.00", "Stadtwerke Musterstadt", "", "Ruecklastschrift Abschlag Strom", "", "", "", ""},
		// NtryRef "2" is per statement, not an id.
		{"2026-11-20", "-9.99", "Spotify AB", "", "Spotify", "", "", "", ""},
	})
}

func TestMT940(t *testing.T) {
	st, err := MT940{}.Parse([]byte(mt940))
	if err != nil {
		t.Fatal(err)
	}
	check(t, st, "DE02120300000000202051", []wantTx{
		{"2026-11-18", "-54.12", "REWE Markt GmbH", "DE02120300000000202051", "REWE SAGT DANKE 12345 Berlin", "106", "", "", ""},
		{"2026-11-15", "4120.00", "Arbeitgeber GmbH", "", "Gehalt 11/2026", "153", "BANKREF1", "DE98ZZZ09999999999", "M-9"},
		// Value date 2 January, booked 31 December of the year before.
		{"2025-12-31", "-10.00", "", "", "Kontofuehrung", "805", "", "", ""},
	})
	if st.Balance == nil || st.Balance.StringFixed(2) != "5290.44" {
		t.Errorf("balance = %v", st.Balance)
	}
}

func TestCSVProfiles(t *testing.T) {
	tests := []struct {
		name string
		imp  FileImporter
		data []byte
		iban string
		want []wantTx
	}{
		{"dkb", csvProfiles()[0], []byte(dkbCSV), "DE02120300000000202051", []wantTx{
			{"2026-11-18", "-54.12", "REWE Markt GmbH", "", "REWE SAGT DANKE 12345 Kartenzahlung", "Ausgang", "", "", ""},
			{"2026-11-15", "4120.00", "Arbeitgeber GmbH", "DE89370400440532013000", "Gehalt 11/2026", "Eingang", "", "", ""},
			{"2026-11-03", "-1240.00", "Vermieter Hausverwaltung", "DE75512108001245126199", "Miete 11/2026", "Ausgang", "", "", "MR-1"},
		}},
		{"ing", csvProfiles()[2], win1252(t, ingCSV), "DE12500105170648489890", []wantTx{
			{"2026-11-18", "-212.40", "Techniker Krankenkasse", "", "Beitrag 11/2026", "Lastschrift", "", "", ""},
			{"2026-11-12", "-63.00", "DB Vertrieb GmbH", "", "Deutschlandticket", "Lastschrift", "", "", ""},
		}},
		{"n26", csvProfiles()[3], []byte(n26CSV), "", []wantTx{
			{"2026-11-18", "-10.99", "Spotify", "", "Spotify P2A", "Presentment", "", "", ""},
			{"2026-11-17", "12.50", "Anna Beispiel", "DE89370400440532013000", "Pizza", "Credit Transfer", "", "", ""},
		}},
		{"sparkasse", csvProfiles()[4], []byte(sparkasseCSV), "DE75512108001245126199", []wantTx{
			{"2026-11-14", "-39.95", "Telekom Deutschland GmbH", "DE02120300000000202051", "Rechnung 11/2026 Kundennr 123",
				"FOLGELASTSCHRIFT", "", "DE12ZZZ00000012345", "MR-77"},
		}},
		{"commerzbank", csvProfiles()[5], []byte(commerzbankCSV), "DE89370400440532013000", []wantTx{
			{"2026-11-18", "-85.00", "", "", "Stadtwerke Musterstadt Abschlag Strom 11/2026", "Lastschrift", "", "", ""},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, err := tc.imp.Parse(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			check(t, st, tc.iban, tc.want)
		})
	}
	st, _ := csvProfiles()[0].Parse([]byte(dkbCSV))
	if st.Balance == nil || st.Balance.StringFixed(2) != "1234.56" || st.BalanceAt == nil {
		t.Errorf("dkb balance = %v %v", st.Balance, st.BalanceAt)
	}
	bad := dkbCSV + `"xx";"18.11.26";"Gebucht";"a";"b";"c";"Ausgang";"";"zwölf";"";"";""` + "\n"
	if _, err := csvProfiles()[0].Parse([]byte(bad)); err == nil {
		t.Error("bad row accepted")
	}
}
