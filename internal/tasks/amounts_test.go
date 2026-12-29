package tasks

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestRuAmounts(t *testing.T) {
	// «_» stands for the no-break space the sums are written with.
	nb := func(s string) string { return strings.ReplaceAll(s, "_", "\u00a0") }
	cases := []struct{ in, want string }{
		{"Банк: баланс расходится с проводками на -7.82 EUR", "Банк: баланс расходится с проводками на -7,82_€"},
		{"доплата по счёту (-13.572,40 EUR) при сумме 47.310,55; уточнить", "доплата по счёту (-13_572,40_€) при сумме 47_310,55; уточнить"},
		{"оплатить счёт 3150,25 EUR (можно двумя частями)", "оплатить счёт 3_150,25_€ (можно двумя частями)"},
		{"списания 185,40 EUR.", "списания 185,40_€."},
		{"оплатить 1,234.50 EUR и 0,57 €, 12,00 EUR", "оплатить 1_234,50_€ и 0,57_€, 12,00_€"},
		{"уже 1 920,35 € — без изменений", "уже 1_920,35_€ — без изменений"},
		// A no-break space before the currency, as letters often have it.
		{"выплата 13.572,40\u00a0EUR", "выплата 13_572,40_€"},
		// Whole euros, with a currency only.
		{"залог 1.234 EUR и взнос 500 EUR, ещё 2.000€", "залог 1_234,00_€ и взнос 500,00_€, ещё 2_000,00_€"},
		{"в 2026 году 3 200 участников, 1.234 штук", "в 2026 году 3 200 участников, 1.234 штук"},
		// Dates, periods and bare point decimals are not sums.
		{"показания на 14.11.2026, период 01.01.2025–30.04.2025", "показания на 14.11.2026, период 01.01.2025–30.04.2025"},
		{"до 10.3. и 12.11 сообщить", "до 10.3. и 12.11 сообщить"},
		// Only Russian text is rewritten.
		{"Pay -7.82 EUR", "Pay -7.82 EUR"},
	}
	for i := range cases {
		cases[i].want = nb(cases[i].want)
	}
	for _, c := range cases {
		if got := ruAmounts(c.in); got != c.want {
			t.Errorf("ruAmounts(%q) = %q, want %q", c.in, got, c.want)
		}
		if again := ruAmounts(c.want); again != c.want {
			t.Errorf("ruAmounts not idempotent on %q: %q", c.want, again)
		}
	}
}

func TestNormalizeAmountsOnlyInGeneratedTitles(t *testing.T) {
	gen, err := NewTask{Title: "Банк: разница -7.82 EUR", Origin: OriginAction}.normalize()
	if err != nil || gen.Title != "Банк: разница -7,82\u00a0€" {
		t.Errorf("generated = %q, %v", gen.Title, err)
	}
	own, err := NewTask{Title: "Вернуть 7.82 EUR", Origin: OriginUser}.normalize()
	if err != nil || own.Title != "Вернуть 7.82 EUR" {
		t.Errorf("own = %q, %v", own.Title, err)
	}
}

func TestPlanLongActionKeepsWholeText(t *testing.T) {
	today := *day("2026-11-20")
	tail := "сообщить управляющей компании актуальные банковские реквизиты"
	action := "Проверить расчёт до 30.11.2026; " + strings.Repeat("при доплате перевести сумму 1234,50 EUR; ", 5) + tail
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Source: "upload", DocType: "other",
		Title: "Abrechnung", Date: day("2026-11-01"), Deadline: day("2026-11-30"), ActionRequired: action, CreatedAt: t0}
	got := planDocument(d, today, "ru", defaultLaw)
	if len(got) != 1 {
		t.Fatalf("plan = %+v", got)
	}
	p := got[0]
	if len([]rune(p.Title)) != maxActionTitle || !strings.HasSuffix(p.Title, "…") {
		t.Errorf("title = %q", p.Title)
	}
	if !strings.Contains(p.Notes, tail) || !strings.HasSuffix(p.Notes, "\n\nДокумент: Abrechnung") ||
		!strings.Contains(p.Notes, "1\u00a0234,50\u00a0€") {
		t.Errorf("notes = %q", p.Notes)
	}

	d.ActionRequired = "Подписать и вернуть договор"
	if p := planDocument(d, today, "ru", defaultLaw); len(p) != 1 || p[0].Notes != "Документ: Abrechnung" {
		t.Errorf("short action = %+v", p)
	}
}

func TestSyncNotes(t *testing.T) {
	for notes, want := range map[string]bool{
		"":                     true,
		"Документ: Abrechnung": true,
		"Document: Bill":       true,
		"Длинное действие целиком\n\nДокумент: Abrechnung":        true,
		"Позвонить в понедельник":                                 false,
		"Длинное действие\n\nДокумент: Abrechnung\n\nмоя заметка": false,
		"моя заметка\nвторая строка\n\nДокумент: Abrechnung":      false,
	} {
		if got := syncNotes(notes); got != want {
			t.Errorf("syncNotes(%q) = %v, want %v", notes, got, want)
		}
	}
}
