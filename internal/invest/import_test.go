package invest

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParsePDFExtraction(t *testing.T) {
	doc := uuid.New()
	raw := json.RawMessage(`{"document_kind":"income_statement","events":[
	  {"kind":"dividend","isin":"US0378331005","name":"Apple Inc.","date":"2026-02-15","quantity":"40","price_eur":null,
	   "amount_eur":"9.20","fee_eur":null,"kapest_eur":"1.04","soli_eur":"0.05","kist_eur":null,"foreign_tax_eur":"1.38","reference":"D-1"},
	  {"kind":"buy","isin":"US0378331006","name":"bad isin","date":"2026-02-15","quantity":"1","price_eur":"1","amount_eur":"1",
	   "fee_eur":null,"kapest_eur":null,"soli_eur":null,"kist_eur":null,"foreign_tax_eur":null,"reference":null}
	],"tax_statement":null}`)
	b, st, err := ParsePDFExtraction(raw, BrokerTradeRepublic, doc)
	if err != nil || st != nil {
		t.Fatalf("parse: %v %+v", err, st)
	}
	if b.Skipped != 1 || len(b.Events) != 2 {
		t.Fatalf("batch = %+v", b)
	}
	div, wht := b.Events[0], b.Events[1]
	if div.Kind != KindDividend || !div.AmountEUR.Equal(d("9.2")) || !div.TaxEUR.Equal(d("-1.09")) ||
		div.KapEStEUR == nil || !div.KapEStEUR.Equal(d("-1.04")) || div.KiStEUR != nil || div.SourceID != "pdf:"+doc.String()+":0" {
		t.Errorf("dividend = %+v", div)
	}
	if wht.Kind != KindWithholding || !wht.AmountEUR.Equal(d("-1.38")) || wht.SourceID != div.SourceID+":wht" {
		t.Errorf("withholding = %+v", wht)
	}

	stmt := json.RawMessage(`{"document_kind":"annual_tax_statement","events":[],"tax_statement":{"year":2025,
	  "capital_income":"812.40","stock_gains":"0","stock_losses":"1140.00","other_losses":"0","exemption_used":"801.00",
	  "kapest":"2.85","soli":"0.15","kist":"0","foreign_tax_credited":"12.10"}}`)
	_, st, err = ParsePDFExtraction(stmt, BrokerTradeRepublic, doc)
	if err != nil || st == nil || st.Year != 2025 || !st.StockLosses.Equal(d("1140")) || !st.ExemptionUsed.Equal(d("801")) {
		t.Fatalf("statement = %+v %v", st, err)
	}
	if _, _, err := ParsePDFExtraction(json.RawMessage(`{"document_kind":"other","events":[],"tax_statement":null}`),
		BrokerTradeRepublic, doc); !errors.Is(err, ErrBadFile) {
		t.Errorf("empty document: %v", err)
	}
}

func TestDailyAt(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata")
	}
	s := DailyAt{Hour: 6, Minute: 5, Loc: berlin}
	tests := []struct{ now, want string }{
		{"2026-11-20T04:00:00Z", "2026-11-20T05:05:00Z"}, // 05:00 CET → 06:05 CET today
		{"2026-11-20T05:05:00Z", "2026-11-21T05:05:00Z"}, // exactly at → tomorrow
		{"2026-07-01T12:00:00Z", "2026-07-02T04:05:00Z"}, // CEST
	}
	for _, tc := range tests {
		now, _ := time.Parse(time.RFC3339, tc.now)
		if got := s.Next(now).UTC().Format(time.RFC3339); got != tc.want {
			t.Errorf("Next(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}
}

func TestParseDecimal(t *testing.T) {
	for in, want := range map[string]string{"1234.56": "1234.56", "1.234,56": "1234.56", "1,234.56": "1234.56",
		"-12,5": "-12.5", " 7 ": "7"} {
		got, ok := parseDecimal(in)
		if !ok || !got.Equal(d(want)) {
			t.Errorf("parseDecimal(%q) = %s %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "-", "abc"} {
		if _, ok := parseDecimal(bad); ok {
			t.Errorf("parseDecimal(%q) ok", bad)
		}
	}
}
