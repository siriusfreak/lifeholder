package tax

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules of the Nebenkosten track (§9.34; roadmap #4, T12, T13):
//
//	R080 §35a lines of a statement (labour stated) → suggested items in the allocation year
//	R081 eligible lines without a labour share → ask the landlord for the Bescheinigung
//	R082 statement after the §556 Abs. 3 BGB deadline with a Nachzahlung → not owed
//	R083 the tenant's objection window (§556 Abs. 3 Satz 5 BGB) is open
//	R084 a §35a item or craftsman's invoice paid in cash → not accepted (§35a Abs. 5 Satz 3)
//
// R080–R083 run per owner over the owner's own statements: the spouse's evaluation never drafts
// from them (a shared statement's findings and items are the owner's, visible to both). A finding
// of a private statement is private. R042 (the old «there is a statement» hint) is superseded for
// every document that has a parsed statement.

func nebenkostenRules() []Rule {
	return []Rule{
		{"R080", ruleNKCredit},
		{"R081", ruleNKCertificate},
		{"R082", ruleNKLate},
		{"R083", ruleNKObjection},
		{"R084", ruleCash35a},
	}
}

// ownNK returns the viewer's own statements (all of them in pure tests without a viewer).
func (c *RuleContext) ownNK() []NKStatement {
	var out []NKStatement
	for _, st := range c.Facts.Nebenkosten {
		if c.Viewer == uuid.Nil || st.OwnerID == c.Viewer {
			out = append(out, st)
		}
	}
	return out
}

// nkCovers reports a document with a parsed statement (R042 then stays quiet).
func (c *RuleContext) nkCovers(doc uuid.UUID) bool {
	return slices.ContainsFunc(c.Facts.Nebenkosten, func(st NKStatement) bool { return st.DocumentID == doc })
}

func nkCites(st NKStatement, extra ...Source) []Citation {
	out := []Citation{evidenceCite(memberDocument, st.DocumentID, truncate(nkTitle(st), 80))}
	for _, s := range extra {
		out = append(out, lawCite(s))
	}
	return out
}

func nkTitle(st NKStatement) string {
	if st.Title != "" {
		return st.Title
	}
	return "Nebenkostenabrechnung " + st.PeriodLabel()
}

func nkKey(st NKStatement) string { return "nk:" + st.DocumentID.String() }

// confirmedNK reports a statement's item of a class the household already confirmed this year.
func (c *RuleContext) confirmedNK(st NKStatement, class NKClass) bool {
	key := nkItemKey(st.DocumentID, class)
	return slices.ContainsFunc(c.Items, func(it Item) bool {
		return it.Origin == "rule:R080" && it.OriginKey == key && it.Status == ItemConfirmed
	})
}

// nkCoversPurchase reports a purchase backed by a parsed statement: its §35a lines are R080's, so the
// register (R040) does not suggest them a second time.
func (c *RuleContext) nkCoversPurchase(p *Purchase) bool {
	return slices.ContainsFunc(p.Members, func(m PurchaseMember) bool {
		return m.SubjectKind == memberDocument && c.nkCovers(m.SubjectID)
	})
}

// nkLinkedElsewhere reports a §35a item R080 did not draft that already stands on the statement: a
// manual item with the statement as evidence (the R042 days) or a register line of the statement's
// purchase. R080/R081 then add nothing, so the same labour is never claimed twice.
func (c *RuleContext) nkLinkedElsewhere(st NKStatement) bool {
	onDoc := map[uuid.UUID]bool{}
	for _, rl := range c.lines {
		if slices.ContainsFunc(rl.P.Members, func(m PurchaseMember) bool {
			return m.SubjectKind == memberDocument && m.SubjectID == st.DocumentID
		}) {
			onDoc[rl.L.ID] = true
		}
	}
	return slices.ContainsFunc(c.Items, func(it Item) bool {
		if !it.Category.Is35a() || it.Status == ItemRejected || it.Origin == "rule:R080" {
			return false
		}
		if it.PurchaseLineID != nil && onDoc[*it.PurchaseLineID] {
			return true
		}
		return slices.ContainsFunc(it.Evidence, func(ev EvidenceLink) bool {
			return ev.Kind == memberDocument && ev.ToID == st.DocumentID
		})
	})
}

var nkClassLabel = map[NKClass]string{
	NKHaushaltsnah: "haushaltsnahe Dienstleistungen (§35a Abs. 2 EStG)",
	NKHandwerker:   "Handwerkerleistungen (§35a Abs. 3 EStG)",
}

// --- R080 ---

func ruleNKCredit(c *RuleContext) []Draft {
	var out []Draft
	year := c.Year.Year
	for _, st := range c.ownNK() {
		sh := st.Share(year)
		hh, hw := sh.Labour[NKHaushaltsnah], sh.Labour[NKHandwerker]
		if (!hh.IsPositive() && !hw.IsPositive()) || c.nkLinkedElsewhere(st) {
			continue
		}
		priv := st.Visibility != scope.Household
		var items []ItemDraft
		addHH, addHW := decimal.Zero, decimal.Zero
		for _, cl := range []NKClass{NKHaushaltsnah, NKHandwerker} {
			lab := sh.Labour[cl]
			if !lab.IsPositive() {
				continue
			}
			l := lab
			items = append(items, ItemDraft{Category: nkCategory(cl),
				Description: truncate("Nebenkostenabrechnung "+st.PeriodLabel()+": "+nkClassLabel[cl], 200),
				Amount:      lab, Labour: &l, PaidOn: st.IssuedOn, OriginKey: nkItemKey(st.DocumentID, cl),
				Evidence: []EvidenceRef{{Kind: memberDocument, ID: st.DocumentID, Role: "certificate"}},
				Private:  priv, Sync: true})
			if c.confirmedNK(st, cl) {
				continue
			}
			if cl == NKHaushaltsnah {
				addHH = lab
			} else {
				addHW = lab
			}
		}
		if !addHH.IsPositive() && !addHW.IsPositive() {
			continue // everything is in the return already (confirmed items are never pruned)
		}
		saving := c.Saving(func(in *Input) {
			in.Haushaltsnah = in.Haushaltsnah.Add(addHH)
			in.Handwerker = in.Handwerker.Add(addHW)
		})
		variant := ""
		if st.Allocation == NKAllocVorauszahlung {
			variant = "vorauszahlung"
		}
		// The title's credit is the saving itself: after the caps (§35a Abs. 2/3), the tariff tax and
		// what the household already claims, not 20 % of the labour.
		credit := saving
		out = append(out, Draft{Key: nkKey(st), Variant: variant, Severity: SevHint, Form: FormHaushaltsnah,
			Effect: positive(saving), Private: priv, Suggest: items,
			Params: map[string]string{"period": st.PeriodLabel(), "title": truncate(nkTitle(st), 120),
				"haushaltsnah_eur": money(hh), "handwerker_eur": money(hw), "credit_eur": money(credit)},
			Cites: append(nkCites(st, srcEStG35a, srcBFHVIR2420, srcBMF35a2016, srcBMF35a2021), paramCite("§35a Satz", c.Params.Rate35a))})
	}
	return out
}

// --- R081 ---

func ruleNKCertificate(c *RuleContext) []Draft {
	var out []Draft
	year := c.Year.Year
	for _, st := range c.ownNK() {
		sh := st.Share(year)
		hh, hw := sh.Unknown[NKHaushaltsnah], sh.Unknown[NKHandwerker]
		if (!hh.IsPositive() && !hw.IsPositive()) || c.nkLinkedElsewhere(st) {
			continue
		}
		// The upper bound: as if all of it were labour (the credit cannot be more).
		bound := c.Saving(func(in *Input) {
			in.Haushaltsnah = in.Haushaltsnah.Add(hh)
			in.Handwerker = in.Handwerker.Add(hw)
		})
		var kinds []string
		for _, l := range st.Lines {
			if l.Labour != nil {
				continue
			}
			name := nkKindDE[l.Kind]
			if name == "" {
				name = l.Kind
			}
			if !slices.Contains(kinds, name) {
				kinds = append(kinds, name)
			}
		}
		out = append(out, Draft{Key: nkKey(st), Variant: "no_certificate", Severity: SevWarn, Form: FormHaushaltsnah,
			Effect: positive(bound), Private: st.Visibility != scope.Household,
			Params: map[string]string{"period": st.PeriodLabel(), "title": truncate(nkTitle(st), 120),
				"amount_eur": money(hh.Add(hw)), "lines": truncate(strings.Join(kinds, ", "), 200)},
			Cites: nkCites(st, srcBMF35a2016, srcEStG35aAbs5, srcBFHVIR2420)})
	}
	return out
}

// --- R082 ---

// nkInYear reports a statement whose §556 findings belong to year: the year it was issued.
func nkInYear(st NKStatement, year int) bool { return st.IssueYear() == year }

func ruleNKLate(c *RuleContext) []Draft {
	var out []Draft
	for _, st := range c.ownNK() {
		if !nkInYear(st, c.Year.Year) || !st.Nachzahlung().IsPositive() {
			continue
		}
		p, _ := NebenkostenParamsFor(st.IssueYear())
		l := st.Lateness(p)
		if l == NKOnTime {
			continue
		}
		due := st.AbrechnungDue(p)
		nz := st.Nachzahlung()
		// The Nachzahlung is rent, not tax: no Effect (it would count into the tax potential). Only a
		// certain «late» is an action; «late_check» asks for the Zugang.
		sev := SevAction
		if l == NKMaybeLate {
			sev = SevWarn
		}
		out = append(out, Draft{Key: nkKey(st), Variant: string(l), Severity: sev, Form: FormHaushaltsnah,
			Private: st.Visibility != scope.Household,
			Params:  map[string]string{"period": st.PeriodLabel(), "amount_eur": money(nz), "date": due.Format(time.DateOnly)},
			Cites:   append(nkCites(st, srcBGB556Abs3), paramCite("Abrechnungsfrist", p.AbrechnungsfristMonths))})
	}
	return out
}

// --- R083 ---

func ruleNKObjection(c *RuleContext) []Draft {
	var out []Draft
	today := dayOf(c.Today)
	for _, st := range c.ownNK() {
		if !nkInYear(st, c.Year.Year) {
			continue
		}
		p, _ := NebenkostenParamsFor(st.IssueYear())
		od := st.ObjectionDue(p)
		if od == nil || od.Before(today) || st.Zugang().After(today) {
			continue
		}
		d := Draft{Key: nkKey(st), Severity: SevInfo, Form: FormHaushaltsnah, Deadline: od,
			Private: st.Visibility != scope.Household,
			Params:  map[string]string{"period": st.PeriodLabel(), "deadline": od.Format(time.DateOnly)},
			Cites:   append(nkCites(st, srcBGB556Abs3), paramCite("Einwendungsfrist", p.EinwendungsfristMonths))}
		if nz := st.Nachzahlung(); nz.IsPositive() && st.Lateness(p) == NKOnTime {
			d.Variant, d.Severity = "nachzahlung", SevHint
			d.Params["amount_eur"] = money(nz)
		}
		out = append(out, d)
	}
	return out
}

// --- R084 (T13) ---

func ruleCash35a(c *RuleContext) []Draft {
	if len(c.Facts.PaymentHints) == 0 {
		return nil
	}
	docs := map[uuid.UUID]TaxDocument{}
	for _, d := range c.Facts.Documents {
		docs[d.ID] = d
	}
	docTitle := func(id uuid.UUID) string {
		if d, ok := docs[id]; ok && d.Title != "" {
			return d.Title
		}
		return id.String()[:8]
	}
	var out []Draft
	linked := map[uuid.UUID]bool{}
	for _, it := range c.Items {
		if !it.Category.Is35a() {
			continue
		}
		for _, ev := range it.Evidence {
			if ev.Kind == memberDocument {
				linked[ev.ToID] = true
			}
		}
		// §35a Abs. 5 Satz 3 EStG names only Abs. 2 and 3: a Minijob im Privathaushalt (Abs. 1) may be
		// paid in cash.
		if it.Category == CatMinijob {
			continue
		}
		// Register lines have R040.cash; statement items are paid by the landlord.
		if it.Status == ItemRejected || it.PurchaseLineID != nil || it.Origin == "rule:R080" {
			continue
		}
		for _, ev := range it.Evidence {
			if ev.Kind != memberDocument || c.Facts.PaymentHints[ev.ToID] != "cash" {
				continue
			}
			// Household only when the item and the document are (a private document's fact stays private).
			d, known := docs[ev.ToID]
			priv := it.Visibility != scope.Household || !known || d.Visibility != scope.Household
			var effect *decimal.Decimal
			if it.Status == ItemConfirmed {
				id := it.ID
				effect = positive(c.Worth(func(in *Input) {
					for _, x := range c.Items {
						if x.ID == id {
							addItem(in, map[uuid.UUID]int{}, x.Category, nil, x.Deductible().Neg())
						}
					}
				}))
			}
			out = append(out, Draft{Key: it.ID.String(), Variant: "item", Severity: SevWarn, Form: FormHaushaltsnah,
				Effect: effect, Private: priv,
				Params: map[string]string{"item": truncate(it.Description, 120), "document": truncate(docTitle(ev.ToID), 120)},
				Cites: []Citation{evidenceCite(SubjectItem, it.ID, it.Description), evidenceCite(memberDocument, ev.ToID, truncate(docTitle(ev.ToID), 80)),
					lawCite(srcEStG35aAbs5), lawCite(srcBMF35a2016)}})
			break
		}
	}
	for _, d := range c.Facts.Documents {
		if d.DocType != "invoice_service" || linked[d.ID] || c.Facts.PaymentHints[d.ID] != "cash" ||
			(c.Viewer != uuid.Nil && d.UserID != c.Viewer) {
			continue
		}
		params := map[string]string{"document": truncate(docTitle(d.ID), 120)}
		out = append(out, Draft{Key: d.ID.String(), Variant: "document", Severity: SevWarn, Form: FormHaushaltsnah,
			Private: d.Visibility != scope.Household, Params: params,
			Cites: []Citation{evidenceCite(memberDocument, d.ID, truncate(docTitle(d.ID), 80)), lawCite(srcEStG35aAbs5), lawCite(srcBMF35a2016)}})
	}
	return out
}
