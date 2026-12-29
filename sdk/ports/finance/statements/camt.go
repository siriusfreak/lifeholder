package statements

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/text/encoding/charmap"
)

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// CAMT053 reads ISO 20022 bank-to-customer statements (camt.053.001.02 up to .08; most German
// banks export it). Only booked entries are imported; a batch entry with per-transaction amounts
// becomes one transaction per detail.
type CAMT053 struct{}

// Format implements FileImporter.
func (CAMT053) Format() string { return string(TxCAMT053) }

// Detect implements FileImporter.
func (CAMT053) Detect(_ string, head []byte) int {
	h := string(head)
	switch {
	case strings.Contains(h, "camt.053"):
		return 100
	case strings.Contains(h, "<BkToCstmrStmt"):
		return 90
	}
	return 0
}

type camtAmount struct {
	Ccy   string `xml:"Ccy,attr"`
	Value string `xml:",chardata"`
}

type camtDate struct {
	Dt   string `xml:"Dt"`
	DtTm string `xml:"DtTm"`
}

func (d camtDate) parse() (time.Time, bool) {
	if d.Dt != "" {
		t, err := time.Parse(time.DateOnly, strings.TrimSpace(d.Dt))
		return t, err == nil
	}
	if d.DtTm != "" {
		s := strings.TrimSpace(d.DtTm)
		if len(s) >= 10 {
			t, err := time.Parse(time.DateOnly, s[:10])
			return t, err == nil
		}
	}
	return time.Time{}, false
}

type camtAccount struct {
	IBAN string `xml:"Id>IBAN"`
	Othr string `xml:"Id>Othr>Id"`
}

// camtParty covers both the .02 layout (Cdtr/Nm) and the .08 one (Cdtr/Pty/Nm).
type camtParty struct {
	Nm      string `xml:"Nm"`
	PtyNm   string `xml:"Pty>Nm"`
	OthrID  string `xml:"Id>PrvtId>Othr>Id"`
	PtyOthr string `xml:"Pty>Id>PrvtId>Othr>Id"`
}

func (p camtParty) name() string {
	if p.Nm != "" {
		return p.Nm
	}
	return p.PtyNm
}

func (p camtParty) id() string {
	if p.OthrID != "" {
		return p.OthrID
	}
	return p.PtyOthr
}

type camtBkTxCd struct {
	Prtry string `xml:"Prtry>Cd"`
	Domn  string `xml:"Domn>Cd"`
	Fmly  string `xml:"Domn>Fmly>Cd"`
	Sub   string `xml:"Domn>Fmly>SubFmlyCd"`
}

func (c camtBkTxCd) code() string {
	if c.Prtry != "" {
		return c.Prtry
	}
	return strings.Trim(strings.Join([]string{c.Domn, c.Fmly, c.Sub}, "+"), "+")
}

type camtTxDtls struct {
	EndToEndID string      `xml:"Refs>EndToEndId"`
	MndtID     string      `xml:"Refs>MndtId"`
	AcctSvcRef string      `xml:"Refs>AcctSvcrRef"`
	TxAmt      *camtAmount `xml:"AmtDtls>TxAmt>Amt"`
	BkTxCd     camtBkTxCd  `xml:"BkTxCd"`
	Dbtr       camtParty   `xml:"RltdPties>Dbtr"`
	DbtrAcct   camtAccount `xml:"RltdPties>DbtrAcct"`
	UltmtDbtr  camtParty   `xml:"RltdPties>UltmtDbtr"`
	Cdtr       camtParty   `xml:"RltdPties>Cdtr"`
	CdtrAcct   camtAccount `xml:"RltdPties>CdtrAcct"`
	UltmtCdtr  camtParty   `xml:"RltdPties>UltmtCdtr"`
	Ustrd      []string    `xml:"RmtInf>Ustrd"`
	AddtlInf   string      `xml:"AddtlTxInf"`
}

// camtStatus is "BOOK" (.02) or <Cd>BOOK</Cd> (.08).
type camtStatus struct {
	Text string `xml:",chardata"`
	Cd   string `xml:"Cd"`
}

type camtEntry struct {
	NtryRef    string       `xml:"NtryRef"`
	Amt        camtAmount   `xml:"Amt"`
	CdtDbtInd  string       `xml:"CdtDbtInd"`
	RvslInd    string       `xml:"RvslInd"`
	Sts        camtStatus   `xml:"Sts"`
	BookgDt    camtDate     `xml:"BookgDt"`
	ValDt      camtDate     `xml:"ValDt"`
	AcctSvcRef string       `xml:"AcctSvcrRef"`
	BkTxCd     camtBkTxCd   `xml:"BkTxCd"`
	TxDtls     []camtTxDtls `xml:"NtryDtls>TxDtls"`
	AddtlInf   string       `xml:"AddtlNtryInf"`
}

type camtBalance struct {
	Type      string     `xml:"Tp>CdOrPrtry>Cd"`
	Amt       camtAmount `xml:"Amt"`
	CdtDbtInd string     `xml:"CdtDbtInd"`
	Dt        camtDate   `xml:"Dt"`
}

type camtStatement struct {
	Acct struct {
		IBAN string `xml:"Id>IBAN"`
		Ccy  string `xml:"Ccy"`
		Bank string `xml:"Svcr>FinInstnId>Nm"`
	} `xml:"Acct"`
	Bal  []camtBalance `xml:"Bal"`
	Ntry []camtEntry   `xml:"Ntry"`
}

type camtDocument struct {
	Stmts []camtStatement `xml:"BkToCstmrStmt>Stmt"`
}

// Parse implements FileImporter. A file with several statements of one account (a month of
// daily statements) is merged; statements of different accounts are rejected.
func (CAMT053) Parse(data []byte) (Statement, error) {
	var doc camtDocument
	dec := xml.NewDecoder(bytes.NewReader(data))
	// Statements declare UTF-8 or ISO-8859-1 (some Sparkassen); Windows-1252 decodes both Latin ones.
	dec.CharsetReader = func(charset string, r io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "iso-8859-1", "iso-8859-15", "latin1", "windows-1252", "cp1252":
			return charmap.Windows1252.NewDecoder().Reader(r), nil
		}
		return nil, fmt.Errorf("unsupported charset %q", charset)
	}
	if err := dec.Decode(&doc); err != nil {
		return Statement{}, fmt.Errorf("%w: camt.053: %v", ErrInvalid, err)
	}
	if len(doc.Stmts) == 0 {
		return Statement{}, fmt.Errorf("%w: camt.053 without statements", ErrInvalid)
	}
	var st Statement
	var latest time.Time
	for _, s := range doc.Stmts {
		iban := NormalizeIBAN(s.Acct.IBAN)
		if st.IBAN != "" && iban != st.IBAN {
			return Statement{}, fmt.Errorf("%w: the file holds statements of several accounts", ErrInvalid)
		}
		st.IBAN, st.Currency = iban, strings.TrimSpace(s.Acct.Ccy)
		if s.Acct.Bank != "" {
			st.BankName = clean(s.Acct.Bank)
		}
		for _, b := range s.Bal {
			if b.Type == "OPBD" || b.Type == "PRCD" {
				camtOpening(&st, b)
				continue
			}
			if b.Type != "CLBD" {
				continue
			}
			at, ok := b.Dt.parse()
			if !ok || at.Before(latest) {
				continue
			}
			amt, err := decimal.NewFromString(strings.TrimSpace(b.Amt.Value))
			if err != nil {
				continue
			}
			if b.CdtDbtInd == "DBIT" {
				amt = amt.Neg()
			}
			latest = at
			st.Balance, st.BalanceAt = &amt, &at
		}
		for _, e := range s.Ntry {
			txs, err := camtEntryTransactions(e, st.Currency)
			if err != nil {
				return Statement{}, err
			}
			st.Transactions = append(st.Transactions, txs...)
		}
	}
	return st, nil
}

// camtOpening keeps the earliest opening balance of the file: OPBD is dated the first day of the
// period (bookings from that day on), PRCD the previous day's close (bookings after it).
func camtOpening(st *Statement, b camtBalance) {
	at, ok := b.Dt.parse()
	if !ok {
		return
	}
	if b.Type == "PRCD" {
		at = at.AddDate(0, 0, 1)
	}
	if st.OpeningFrom != nil && !at.Before(*st.OpeningFrom) {
		return
	}
	amt, err := decimal.NewFromString(strings.TrimSpace(b.Amt.Value))
	if err != nil {
		return
	}
	if b.CdtDbtInd == "DBIT" {
		amt = amt.Neg()
	}
	st.Opening, st.OpeningFrom = &amt, &at
}

func camtEntryTransactions(e camtEntry, defaultCcy string) ([]RawTransaction, error) {
	status := strings.TrimSpace(e.Sts.Cd)
	if status == "" {
		status = strings.TrimSpace(e.Sts.Text)
	}
	if status != "" && status != "BOOK" {
		return nil, nil
	}
	booking, ok := e.BookgDt.parse()
	if !ok {
		return nil, fmt.Errorf("%w: camt.053 entry without booking date", ErrInvalid)
	}
	// CdtDbtInd is the direction of this entry, reversals included (ISO 20022, DK guide): a
	// returned direct debit (Rücklastschrift) is CRDT with RvslInd=true, money coming back.
	debit := e.CdtDbtInd == "DBIT"
	// The related parties of a reversal keep the roles of the original transaction, so the
	// counterparty is on the original side.
	partyDebit := debit != strings.EqualFold(strings.TrimSpace(e.RvslInd), "true")
	base := RawTransaction{BookingDate: booking, Currency: e.Amt.Ccy, BankTxCode: e.BkTxCd.code()}
	if base.Currency == "" {
		base.Currency = defaultCcy
	}
	if v, ok := e.ValDt.parse(); ok {
		base.ValueDate = &v
	}
	details := e.TxDtls
	split := len(details) > 1
	for _, d := range details {
		if d.TxAmt == nil {
			split = false
		}
	}
	if !split {
		amt, err := signed(e.Amt.Value, debit)
		if err != nil {
			return nil, err
		}
		t := base
		t.Amount = amt
		// NtryRef is unique within one statement only (banks number 1, 2, 3 … daily): it is no
		// id. Without the bank's reference, dedupe falls back to the content hash.
		t.SourceTxID = bankRef(e.AcctSvcRef)
		if len(details) > 0 {
			applyCAMTDetails(&t, details[0], partyDebit)
		}
		if t.Purpose == "" {
			t.Purpose = clean(e.AddtlInf)
		}
		t.Raw = camtRaw(e, nil)
		return []RawTransaction{t}, nil
	}
	out := make([]RawTransaction, 0, len(details))
	for i, d := range details {
		amt, err := signed(d.TxAmt.Value, debit)
		if err != nil {
			return nil, err
		}
		t := base
		t.Amount = amt
		if ref := firstNonEmpty(bankRef(d.AcctSvcRef), bankRef(e.AcctSvcRef)); ref != "" {
			t.SourceTxID = fmt.Sprintf("%s/%d", ref, i+1)
		}
		applyCAMTDetails(&t, d, partyDebit)
		t.Raw = camtRaw(e, &details[i])
		out = append(out, t)
	}
	return out, nil
}

func applyCAMTDetails(t *RawTransaction, d camtTxDtls, debit bool) {
	party, acct, ultimate := d.Dbtr, d.DbtrAcct, d.UltmtDbtr
	if debit {
		party, acct, ultimate = d.Cdtr, d.CdtrAcct, d.UltmtCdtr
	}
	t.Counterparty = clean(firstNonEmpty(party.name(), ultimate.name()))
	t.CounterpartyIBAN = NormalizeIBAN(acct.IBAN)
	t.CreditorID = clean(d.Cdtr.id())
	t.MandateRef = clean(d.MndtID)
	if e2e := clean(d.EndToEndID); e2e != "NOTPROVIDED" {
		t.EndToEndID = e2e
	}
	t.Purpose = clean(strings.Join(d.Ustrd, " "))
	if t.Purpose == "" {
		t.Purpose = clean(d.AddtlInf)
	}
	if c := d.BkTxCd.code(); c != "" {
		t.BankTxCode = c
	}
}

func camtRaw(e camtEntry, d *camtTxDtls) map[string]any {
	raw := map[string]any{"format": "camt053", "entry_ref": e.NtryRef, "acct_svcr_ref": e.AcctSvcRef,
		"bank_tx_code": e.BkTxCd.code(), "additional_info": clean(e.AddtlInf)}
	if d != nil {
		raw["detail_acct_svcr_ref"] = d.AcctSvcRef
	}
	return raw
}

func signed(v string, debit bool) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(strings.TrimSpace(v))
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("%w: amount %q", ErrInvalid, v)
	}
	d = d.Abs().Round(2)
	if debit {
		d = d.Neg()
	}
	return d, nil
}

// bankRef is a servicer reference usable as an id: placeholders mean "none".
func bankRef(s string) string {
	s = strings.TrimSpace(s)
	switch strings.ToUpper(s) {
	case "NONREF", "NOTPROVIDED":
		return ""
	}
	return s
}
