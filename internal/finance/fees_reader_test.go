package finance

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestForeignFromRecord(t *testing.T) {
	tests := []struct {
		name             string
		eb               string
		details, purpose string
		want             string // "amount ccy rate fee" or "" for nil
	}{
		{"enable banking instructed amount, rate per EUR", `{"unit_currency":"EUR","exchange_rate":"1.0834",
			"instructed_amount":{"currency":"USD","amount":"25.00"}}`, "", "", "25 USD 1.0834 0"},
		{"enable banking rate per unit is inverted", `{"unit_currency":"GBP","exchange_rate":"1.25",
			"instructed_amount":{"currency":"GBP","amount":"10.00"}}`, "", "", "10 GBP 0.8 0"},
		{"enable banking EUR instructed amount is no conversion", `{"instructed_amount":{"currency":"EUR","amount":"10.00"}}`,
			"", "", ""},
		{"amex english details", "", "Foreign Spend Amount: 25.00 UNITED STATES DOLLARS Commission Amount: 0.46 Currency Exchange Rate: 1.0834",
			"", "25 USD 1.0834 0.46"},
		{"amex german details", "", "Fremdwährungsbetrag: 120,00 Schweizer Franken Umrechnungskurs: 0,9412", "", "120 CHF 0.9412 0"},
		{"dkb purpose", "", "", "VISA Debitkartenumsatz Original 25,00 USD 1 Euro=1,0834 USD", "25 USD 1.0834 0"},
		{"sparkasse purpose with AEE", "", "", "STARBUCKS LONDON GBP 4,50 Kurs 0,8521 Auslandseinsatzentgelt 0,09", "4.5 GBP 0.8521 0.09"},
		{"code after amount", "", "", "Kartenzahlung 1.234,50 CZK", "1234.5 CZK 0 0"},
		{"no foreign amount", "", "", "REWE SAGT DANKE 25,00", ""},
		{"EUR is not foreign", "", "", "Kartenzahlung EUR 25,00", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var eb []byte
			if tc.eb != "" {
				eb = []byte(tc.eb)
			}
			got := ForeignFromRecord(eb, tc.details, tc.purpose)
			s := ""
			if got != nil {
				s = got.Amount.String() + " " + got.Currency + " " + got.Rate.String() + " " + got.Fee.String()
			}
			if s != tc.want {
				t.Fatalf("got %q, want %q", s, tc.want)
			}
		})
	}
}

func TestParseLocaleNumber(t *testing.T) {
	for in, want := range map[string]string{"1.234,56": "1234.56", "1,234.56": "1234.56", "25,00": "25", "25.00": "25",
		"1'234.50": "1234.5", "1,0834": "1.0834", "-3,10": "3.1", "1.000.000": "1000000"} {
		got, ok := parseLocaleNumber(in)
		if !ok || got.String() != want {
			t.Errorf("%q: got %s %v, want %s", in, got, ok, want)
		}
	}
	if _, ok := parseLocaleNumber("abc"); ok {
		t.Error("abc parsed")
	}
}

// The fee audit reads payments only (no credits, no transfers), own ones with OwnOnly, the
// spouse's shared ones otherwise, with the account's kind and the FX record of the raw booking.
func TestFeeReader(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	own := f.account(t, A, "DE89370400440532013000", scope.Private)
	joint := f.account(t, B, "DE02120300000000202051", scope.Household)
	priv := f.account(t, B, "DE02370400440054540402", scope.Private)
	fx := raw("2026-06-03", "-94.00", "SHOP NYC", "Kartenzahlung")
	fx.Raw = map[string]any{"format": "enablebanking", "exchange_rate": map[string]any{"unit_currency": "EUR",
		"exchange_rate": "1.0700", "instructed_amount": map[string]any{"currency": "USD", "amount": "100.00"}}}
	vd := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	fx.ValueDate = &vd
	f.ingest(t, A, own, fx, raw("2026-06-04", "-5.95", "Sparkasse", "Entgelt Kontoführung"),
		raw("2026-06-05", "100.00", "Arbeitgeber", "Gehalt"))
	f.ingest(t, B, joint, raw("2026-06-06", "-3.00", "Bank", "Entgelt Rücklastschrift"))
	f.ingest(t, B, priv, raw("2026-06-07", "-1.00", "Bank", "private"))

	// A cash entry (§9.48) is no account fee, whatever its note says.
	since := vd.AddDate(0, 0, -10)
	w, err := NewCashBook(f.svc, nil).CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Bar", FeedSince: &since})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewCashBook(f.svc, nil).AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, Date: vd,
		Amount: decimal.RequireFromString("12.00"), CategoryKey: "fees.bank", Note: "Gebühr Rücklastschrift"}); err != nil {
		t.Fatal(err)
	}

	// An ATM withdrawal the wallet is fed with becomes a transfer to the wallet, but its bank side
	// still carries the ATM Entgelt (and, abroad, the conversion): the audit keeps reading it.
	f.ingest(t, A, own, raw("2026-06-08", "-102.00", "Fremd GA 77", "Bargeldauszahlung Entgelt 2,00 EUR"),
		raw("2026-06-09", "-40.00", "Eigenes Sparkonto", "Umbuchung"))
	atm := idByName(t, f, A, "Fremd GA 77")
	f.setRuleCategory(t, A, atm, "cash.withdrawal")
	if _, err := NewCashBook(f.svc, nil).UpdateCashWallet(ctx, A, w.ID, port.CashWalletPatch{Feed: new(true),
		FeedSince: &since}); err != nil {
		t.Fatal(err)
	}
	if st := f.txState(t, A, atm); !st.Transfer {
		t.Fatalf("the withdrawal was not fed: %+v", st)
	}
	// A plain transfer between own accounts stays out.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET is_transfer = true WHERE id = $1`, idByName(t, f, A, "Eigenes Sparkonto"))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	r := NewFeeReader(f.db)
	all, err := r.FeeBookings(ctx, A, port.FeeBookingFilter{From: vd.AddDate(0, 0, -10), To: vd.AddDate(0, 0, 30)})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("visible %+v", all)
	}
	if all[3].ID != atm || all[3].AccountKind != "checking" {
		t.Fatalf("fed withdrawal %+v", all[3])
	}
	got := all[0]
	if got.Foreign == nil || got.Foreign.Currency != "USD" || !got.Foreign.Amount.Equal(decimal.RequireFromString("100")) ||
		!got.Foreign.Rate.Equal(decimal.RequireFromString("1.07")) || got.ValueDate == nil || got.AccountKind != "checking" {
		t.Fatalf("fx booking %+v %+v", got, got.Foreign)
	}
	if !all[2].Shared || all[2].OwnerID != B.UserID {
		t.Fatalf("shared %+v", all[2])
	}
	mine, err := r.FeeBookings(ctx, A, port.FeeBookingFilter{From: vd.AddDate(0, 0, -10), To: vd.AddDate(0, 0, 30), OwnOnly: true})
	if err != nil || len(mine) != 3 {
		t.Fatalf("own %+v %v", mine, err)
	}
}
