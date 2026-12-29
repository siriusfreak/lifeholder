package documents

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMonthsFromTexts(t *testing.T) {
	sep := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	// A September print with a second sheet and the Rückrechnungen of April..August after it.
	texts := []string{
		"Abrechnung der Brutto/Netto-Bezüge für September 2026\n25.10.2026 Blatt: 1",
		"25.10.2026 Blatt: 2\nAuszahlungsbetrag 6.159,81",
		"Abrechnung der Brutto/Netto-\nBezüge für April 2026\nRückrechnung",
		"ABRECHNUNG DER BRUTTO/NETTO-BEZÜGE FÜR MAI 2026",
		"Abrechnung der Brutto/Netto-Bezüge für Juni 2026",
		"Pay Advice for July 2026",
		"Abrechnung der Brutto/Netto-Bezüge für 08/2026",
		"Abrechnung der Brutto/Netto-Bezüge für März 2026",
	}
	pm := monthsFromTexts(texts, "")
	var months []string
	for _, p := range pm.Pages {
		months = append(months, p.Month)
	}
	if !pm.Reliable || !slices.Equal(months, []string{"2026-09", "2026-09", "2026-04", "2026-05", "2026-06", "2026-07", "2026-08", "2026-03"}) ||
		pm.Pages[1].Source != MonthContinued || pm.Pages[0].Source != MonthFromHeader {
		t.Fatalf("map = %+v", pm)
	}
	if own, ok := pm.OwnPages(sep); !ok || !slices.Equal(own, []int{1, 2}) {
		t.Errorf("own = %v %v", own, ok)
	}
	if _, ok := pm.OwnPages(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("october found in a september print")
	}

	// Layouts whose title words are part of the printed form: only «für <Monat> <Jahr>» is text,
	// in the page head after the personnel numbers. Further down it is not a title.
	pm = monthsFromTexts([]string{
		"Muster GmbH * Musterstr. 1 * 10115 Berlin\nB/N * Pers.-Nr. 00001\nMax Muster\n1234567/89/001 für Juni 2026 23.06.2026\nFestbezug",
		"Example GmbH * Pers.No. 00001 * Dept.No. 1\nMax Muster\n1234567/89/001 for August 2026 08/21/2026\nBasic salary",
		"Blatt 2\nFestbezug 1.000,00\n" + strings.Repeat("Lohnart 100,00\n", 60) + "Nachzahlung für Mai 2026",
	}, "")
	if !pm.Reliable || pm.Pages[0].Month != "2026-06" || pm.Pages[1].Month != "2026-08" ||
		pm.Pages[2].Month != "2026-08" || pm.Pages[2].Source != MonthContinued {
		t.Fatalf("short titles: %+v", pm)
	}

	// A first page without title: not reliable, own_month refuses.
	pm = monthsFromTexts([]string{"Deckblatt", texts[0]}, "")
	if pm.Reliable || pm.Pages[0].Month != "" || pm.Pages[1].Month != "2026-09" {
		t.Fatalf("cover page: %+v", pm)
	}
	if _, ok := pm.OwnPages(sep); ok {
		t.Error("unreliable map resolved")
	}

	// A scan without text layer: the transcription's titles, one per page, as a guess.
	tr := "Abrechnung der Brutto/Netto-Bezüge für September 2026 ... Abrechnung der Brutto/Netto-Bezüge für April 2026 Rückrechnung"
	pm = monthsFromTexts([]string{"", ""}, tr)
	if pm.Reliable || pm.Pages[0].Month != "2026-09" || pm.Pages[1].Month != "2026-04" || pm.Pages[1].Source != MonthFromTranscription {
		t.Fatalf("transcription: %+v", pm)
	}
	// ...but only when they add up to the pages.
	pm = monthsFromTexts([]string{"", "", ""}, tr)
	if pm.Reliable || pm.Pages[0].Month != "" {
		t.Fatalf("transcription mismatch: %+v", pm)
	}
}

func TestParsePages(t *testing.T) {
	for in, want := range map[string][]int{"": nil, "1": {1}, "1-2,5": {1, 2, 5}, " 5, 1-2 ,2": {5, 1, 2}, "3-3": {3}} {
		got, err := ParsePages(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParsePages(%q) = %v %v", in, got, err)
		}
	}
	for _, in := range []string{"0", "2-1", "a", "1-", "1,,2", "1-501", "-3"} {
		if _, err := ParsePages(in); err == nil {
			t.Errorf("ParsePages(%q) accepted", in)
		}
	}
	for want, in := range map[string][]int{"": nil, "1": {1}, "1-2,5": {1, 2, 5}, "1-3,7-8": {1, 2, 3, 7, 8}, "5,1-2": {5, 1, 2}} {
		if got := FormatPages(in); got != want {
			t.Errorf("FormatPages(%v) = %q", in, got)
		}
	}
	parts, err := CombinedParts(nil, "")
	if err != nil || len(parts) != 0 {
		t.Error(err)
	}
}
