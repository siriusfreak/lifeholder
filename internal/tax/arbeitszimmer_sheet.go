package tax

import (
	"slices"

	"github.com/google/uuid"
)

// The Arbeitszimmer line of Anlage N (2025: Zeile 57, Kz 325; params_arbeitszimmer.go). Only the
// viewer's own evaluation fills it: the setup is private, so the spouse's sheet has no such line.

var azField = field{FormN, "arbeitszimmer", "325",
	"Häusliches Arbeitszimmer (Mittelpunkt): tatsächliche Aufwendungen oder Jahrespauschale", "EUR", false}

func init() {
	for y, fs := range fieldsByYear {
		fieldsByYear[y] = append(slices.Clip(fs), azField)
	}
}

// arbeitszimmer adds the line when the room counts for the person (u).
func (b *sheetBuilder) arbeitszimmer(u *uuid.UUID) {
	az := b.c.Facts.AZ
	if az == nil || !az.Applies() || u == nil || *u != az.UserID {
		return
	}
	cites := []Citation{lawCite(srcEStG4Nr6b), lawCite(az.Params.Form)}
	if az.Chosen.Key == AZVariantPauschale {
		cites = append(cites, paramCite("Jahrespauschale Arbeitszimmer", az.Params.Jahrespauschale))
	}
	for _, l := range az.Lines {
		if l.Include && l.Period >= 0 && az.Chosen.Key == AZVariantActual {
			for _, ev := range l.Evidence {
				if ev.Kind == "transaction" {
					cites = append(cites, evidenceCite(ev.Kind, ev.ID, l.Description))
				}
			}
		}
	}
	b.addEUR(FormN, u, "arbeitszimmer", az.Chosen.Arbeitszimmer, cites...)
	last := &b.sheet.Lines[len(b.sheet.Lines)-1]
	if last.Field == "arbeitszimmer" {
		last.Kz, last.KzVerified = az.Params.Kz, az.Params.KzVerified
	}
}
