package tax

import "github.com/shopspring/decimal"

// medical adds the Anlage Außergewöhnliche Belastungen (§9.36) when the year has agb items:
// Krankheitskosten and the reimbursements as one household figure each (the Anlage asks for the
// couple's costs), the zumutbare Belastung the calculation used (informational: the Finanzamt
// computes it), and each person's Pflege-Pauschbetrag. A private Krankheitskosten item a shared
// total stands for is left out, like in the calculation.
func (b *sheetBuilder) medical() {
	if !b.hasItems(CatKrankheit, CatPflege) {
		return
	}
	superseded := b.c.medicalSuperseded()
	var costs, refunds decimal.Decimal
	var cites []Citation
	for _, it := range b.c.Items {
		if it.Category != CatKrankheit || it.Status != ItemConfirmed || superseded[it.ID] {
			continue
		}
		if _, dup := b.c.dups[it.ID]; dup {
			continue
		}
		if d := it.Deductible(); d.IsNegative() {
			refunds = refunds.Sub(d)
		} else {
			costs = costs.Add(d)
		}
		cites = append(cites, evidenceCite(SubjectItem, it.ID, it.Description))
	}
	for _, v := range b.c.medicalUnshared() { // netted private sums standing in for superseded items
		costs = costs.Add(v)
	}
	b.addEUR(FormAGB, nil, "krankheitskosten", costs, append(cites, lawCite(srcEStG33))...)
	b.addEUR(FormAGB, nil, "krankheit_erstattung", refunds, lawCite(srcEStHErsatz))
	v := b.c.Result.Chosen(b.c.Choice())
	b.addEUR(FormAGB, nil, "zumutbare_belastung", v.AGB.Zumutbar, lawCite(srcEStG33Abs3), lawCite(srcBFHVIR7514))
	for _, p := range b.c.Persons {
		if b.hasPersonItems(p.UserID, CatPflege) {
			b.addItems(FormAGB, uid(p.UserID), "pflege_pauschbetrag", CatPflege)
		}
	}
}
