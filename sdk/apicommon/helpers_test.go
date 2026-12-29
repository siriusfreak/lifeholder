package apicommon

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestNewProblem(t *testing.T) {
	p := NewProblem(422, "validation", "bad input").WithErrors(FieldError{Field: "amount", Message: "required"})
	if p.Status != 422 || p.Title != "Unprocessable Entity" || p.Type != "about:blank" || *p.Code != "validation" ||
		*p.Detail != "bad input" || len(*p.Errors) != 1 {
		t.Fatalf("problem = %+v", p)
	}
	q := NewProblem(599, "", "")
	if q.Title != "Error" || q.Code != nil || q.Detail != nil || q.WithErrors().Errors != nil {
		t.Fatalf("problem = %+v", q)
	}
}

func TestMoney(t *testing.T) {
	m := NewMoney(decimal.RequireFromString("-12.3"), "EUR")
	if m.Amount != "-12.30" || m.Currency != "EUR" {
		t.Fatalf("money = %+v", m)
	}
	d, err := m.Decimal()
	if err != nil || !d.Equal(decimal.RequireFromString("-12.3")) {
		t.Fatalf("decimal = %v %v", d, err)
	}
	if _, err := (Money{Amount: "1e400x"}).Decimal(); err == nil {
		t.Fatal("garbage parsed")
	}
	if *Ptr(3) != 3 {
		t.Fatal("Ptr")
	}
}
