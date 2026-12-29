package money

import (
	"errors"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

func TestToProto(t *testing.T) {
	for in, want := range map[string]string{
		"0": "0.00", "12": "12.00", "12.3": "12.30", "-12.34": "-12.34", "1.235": "1.235", "1.2300": "1.23",
		"0.0001": "0.0001", "1.23456": "1.2346", "1.23455": "1.2346", "1.23445": "1.2344", "-0.5": "-0.50",
		"123456789012345.12": "123456789012345.12",
	} {
		got := ToProto(New(decimal.RequireFromString(in), "EUR"))
		if got.GetAmount() != want || got.GetCurrency() != "EUR" {
			t.Errorf("ToProto(%s) = %v, want %s", in, got, want)
		}
	}
	if OptionalToProto(nil) != nil {
		t.Error("OptionalToProto(nil) is not nil")
	}
}

func TestFromProto(t *testing.T) {
	for _, a := range []string{"0", "12.34", "-0.5", "123456789012345.1234"} {
		m, err := FromProto(&commonv1.Money{Amount: a, Currency: "USD"})
		if err != nil || !m.Amount.Equal(decimal.RequireFromString(a)) || m.Currency != "USD" {
			t.Errorf("FromProto(%s) = %v, %v", a, m, err)
		}
	}
	cases := []struct {
		in    *commonv1.Money
		field string
		rule  string
	}{
		{nil, "", RuleRequired},
		{&commonv1.Money{Amount: "", Currency: "EUR"}, "amount", RulePattern},
		{&commonv1.Money{Amount: "1e5", Currency: "EUR"}, "amount", RulePattern},
		{&commonv1.Money{Amount: "+1", Currency: "EUR"}, "amount", RulePattern},
		{&commonv1.Money{Amount: ".5", Currency: "EUR"}, "amount", RulePattern},
		{&commonv1.Money{Amount: "1,50", Currency: "EUR"}, "amount", RulePattern},
		{&commonv1.Money{Amount: "1.23456", Currency: "EUR"}, "amount", RulePattern},
		{&commonv1.Money{Amount: "1", Currency: "eur"}, "currency", RulePattern},
		{&commonv1.Money{Amount: "1", Currency: ""}, "currency", RulePattern},
	}
	for _, c := range cases {
		_, err := FromProto(c.in)
		var fe *apperr.FieldError
		if !errors.As(err, &fe) || fe.Field != c.field || fe.RuleID != c.rule {
			t.Errorf("FromProto(%v) = %v, want %s/%s", c.in, err, c.field, c.rule)
		}
	}
	if m, err := OptionalFromProto(nil); m != nil || err != nil {
		t.Errorf("OptionalFromProto(nil) = %v, %v", m, err)
	}
	if _, err := OptionalFromProto(&commonv1.Money{Amount: "x"}); err == nil {
		t.Error("OptionalFromProto accepted x")
	}
}

// What ToProto writes, FromProto reads back to the same amount.
func TestRoundTrip(t *testing.T) {
	for _, a := range []string{"0", "-0.01", "99999999999.99", "0.1234", "7"} {
		in := New(decimal.RequireFromString(a), "EUR")
		out, err := FromProto(ToProto(in))
		if err != nil || !out.Amount.Equal(in.Amount) || out.Currency != in.Currency {
			t.Errorf("round trip %s: %v, %v", a, out, err)
		}
	}
	if s := New(decimal.RequireFromString("-3"), "EUR").String(); s != "-3.00 EUR" {
		t.Errorf("String = %q", s)
	}
}
