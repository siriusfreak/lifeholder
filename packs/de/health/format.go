package health

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// pct formats a rate in % with two decimals in the locale («2,90 %» / «2.90%»).
func pct(v decimal.Decimal, locale string) string {
	if locale != "ru" {
		return v.StringFixed(2) + "%"
	}
	return strings.Replace(v.StringFixed(2), ".", ",", 1) + " %"
}

// num1 formats a number with the precision it has («7,3» / «7.3»).
func num1(v decimal.Decimal, locale string) string {
	if locale != "ru" {
		return v.String()
	}
	return strings.Replace(v.String(), ".", ",", 1)
}

// eur formats whole or cent euros («1 234 €» / «€1,234»).
func eur(v decimal.Decimal, locale string) string {
	neg := v.IsNegative()
	v = v.Abs()
	whole := v.Truncate(0).StringFixed(0)
	var groups []string
	for len(whole) > 3 {
		groups = append([]string{whole[len(whole)-3:]}, groups...)
		whole = whole[:len(whole)-3]
	}
	groups = append([]string{whole}, groups...)
	cents := ""
	if !v.Equal(v.Truncate(0)) {
		cents = v.StringFixed(2)[len(v.StringFixed(2))-3:]
	}
	sign := ""
	if neg {
		sign = "−"
	}
	if locale != "ru" {
		return sign + "€" + strings.Join(groups, ",") + cents
	}
	return sign + strings.Join(groups, " ") + strings.Replace(cents, ".", ",", 1) + " €"
}

var ruMonths = []string{"январь", "февраль", "март", "апрель", "май", "июнь", "июль", "август", "сентябрь", "октябрь", "ноябрь", "декабрь"}

func monthLabel(t time.Time, locale string) string {
	if locale != "ru" {
		return t.Format("January 2006")
	}
	return fmt.Sprintf("%s %d", ruMonths[t.Month()-1], t.Year())
}

func dayLabel(t time.Time, locale string) string {
	if locale != "ru" {
		return t.Format("2 January 2006")
	}
	return t.Format("02.01.2006")
}
