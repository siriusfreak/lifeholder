package tax

import (
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The Reisekosten lines of Anlage N (2025 form lines 65–77; checked against the official 2025
// Vordruck, srcAnlageN2025; verified for 2025 in kz2025). The 2026 form keeps the Kennzahlen as far
// as known; the sheet marks them "to verify" until the 2026 Vordruck is checked. Values come only from confirmed items the viewer sees: the
// owner's trips items (private, or shared by the owner), never from the trips themselves.

var tripFields = []field{
	{FormN, "reise_fahrt", "", "Reisekosten: Fahrtkosten (Zeile 66)", "EUR", false},
	{FormN, "reise_uebernachtung", "", "Reisekosten: Übernachtungskosten (Zeile 67)", "EUR", false},
	{FormN, "reise_neben", "", "Reisekosten: Reisenebenkosten (Zeile 68)", "EUR", false},
	{FormN, "reise_summe", "410", "Gesamtsumme der Aufwendungen für Reisekosten", "EUR", false},
	{FormN, "reise_ag_ersatz", "420", "Reisekosten: vom Arbeitgeber steuerfrei ersetzt", "EUR", false},
	{FormN, "vma_8h", "470", "Verpflegung Inland: Tage mit Abwesenheit von mehr als 8 Stunden (ohne Übernachtung)", "days", false},
	{FormN, "vma_anab", "471", "Verpflegung Inland: An- und Abreisetage (mehrtägig mit Übernachtung)", "days", false},
	{FormN, "vma_24h", "472", "Verpflegung Inland: Tage mit Abwesenheit von 24 Stunden", "days", false},
	{FormN, "vma_kuerzung", "473", "Kürzungsbeträge wegen Mahlzeitengestellung", "EUR", false},
	{FormN, "vma_ausland", "474", "Verpflegungsmehraufwendungen bei Auswärtstätigkeit im Ausland", "EUR", false},
	{FormN, "vma_ag_ersatz", "490", "Verpflegung: vom Arbeitgeber steuerfrei ersetzt", "EUR", false},
}

func init() {
	for y, fs := range fieldsByYear {
		fieldsByYear[y] = append(slices.Clip(fs), tripFields...)
	}
}

// tripPart is the key part of a trips item ("trips:<owner>:<part>").
func tripPart(it Item) string {
	if !strings.HasPrefix(it.OriginKey, "trips:") {
		return ""
	}
	return it.OriginKey[strings.LastIndex(it.OriginKey, ":")+1:]
}

// tripLines adds the person's Reisekosten lines when they have trips items.
func (b *sheetBuilder) tripLines(u *uuid.UUID) {
	if !b.hasWhere(func(it Item) bool { return isTripLine(it) && samePerson(it.PersonUserID, u) }) {
		return
	}
	of := func(pred func(Item) bool) (decimal.Decimal, []Citation) {
		var sum decimal.Decimal
		var cites []Citation
		for _, it := range b.c.Items {
			if !b.counts(it) || !isTripLine(it) || !samePerson(it.PersonUserID, u) || !pred(it) {
				continue
			}
			sum = sum.Add(it.Deductible())
			cites = append(cites, evidenceCite(SubjectItem, it.ID, it.Description))
		}
		return sum, cites
	}
	part := func(p string) func(Item) bool { return func(it Item) bool { return tripPart(it) == p } }
	kz := func(k string) func(Item) bool { return func(it Item) bool { return it.Kz == k } }
	law := lawCite(srcAnlageN2025)
	for _, l := range []struct{ key, part string }{{"reise_fahrt", "fahrt"}, {"reise_uebernachtung", "uebernachtung"},
		{"reise_neben", "neben"}} {
		v, c := of(part(l.part))
		b.addEUR(FormN, u, l.key, v, append(c, law)...)
	}
	for _, l := range []struct{ key, kz string }{{"reise_summe", "410"}, {"reise_ag_ersatz", "420"}} {
		v, c := of(kz(l.kz))
		b.addEUR(FormN, u, l.key, v.Abs(), append(c, law)...)
	}
	x, ok := ExtraParamsFor(b.c.Year.Year)
	for _, l := range []struct {
		key, kz string
		rate    Param
	}{{"vma_8h", "470", x.VerpflegungPartial}, {"vma_anab", "471", x.VerpflegungPartial}, {"vma_24h", "472", x.VerpflegungFull}} {
		v, c := of(kz(l.kz))
		days := 0
		if ok && l.rate.Value.IsPositive() {
			days = int(v.Div(l.rate.Value).Round(0).IntPart())
		}
		b.add(FormN, u, l.key, strconv.Itoa(days), append(c, paramCite("Verpflegungspauschale", l.rate))...)
	}
	for _, l := range []struct{ key, kz string }{{"vma_kuerzung", "473"}, {"vma_ausland", "474"}, {"vma_ag_ersatz", "490"}} {
		v, c := of(kz(l.kz))
		b.addEUR(FormN, u, l.key, v.Abs(), append(c, law)...)
	}
}
