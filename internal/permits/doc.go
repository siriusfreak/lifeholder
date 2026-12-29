// Package permits keeps identity documents and residence permits per person («Документы и ВНЖ»,
// ARCHITECTURE.md §9.40):
//
//   - Holders: the people whose documents a member keeps (the member themself, the spouse's papers the
//     member scanned, a child). Private to the member (CHECK).
//   - Documents: passport, ID card, residence titles (Aufenthaltserlaubnis, Blaue Karte EU,
//     Niederlassungserlaubnis, Daueraufenthalt-EU, Fiktionsbescheinigung), driving licence, eAT PIN letter,
//     Gesundheitskarte. Typed by hand or proposed from the member's own extracted documents (parse.go reads
//     the eAT's «KARTE GÜLTIG BIS» / «TITEL GÜLTIG BIS» / «TITEL UNBEFRISTET» / remarks, passport «Date of
//     expiry», the eGK's «Ablaufdatum», MRZ and name fields). Private until the owner shares one item.
//   - To-dos (tasks/port, always the owner's private to-dos): passport and ID card 6 months before expiry,
//     a temporary residence title 8 weeks before its end (berlin.de: extensions from 8 weeks before, the
//     appointment ideally 4–6 weeks before; §81 Abs. 4 AufenthG Fiktionswirkung only for an application
//     before the end), an NE/Daueraufenthalt card 8 weeks before the card ends, a driving licence 3 months
//     (§24a FeV: 15 years), a Gesundheitskarte 4 weeks; the Niederlassungserlaubnis when its months are
//     reached; a stay abroad nearing the re-entry period (§51 Abs. 1 Nr. 7, Abs. 9, Abs. 10 AufenthG).
//   - Readiness (readiness.go): Niederlassungserlaubnis after a Blue Card (§18c Abs. 2: 27 months, 21 with
//     B1, pension contributions for the period), as a skilled worker (§18c Abs. 1: 3 years, 36 months, B1)
//     or generally (§9 Abs. 2: 5 years, 60 months, B1; §9 Abs. 3: one spouse's contributions suffice);
//     Einbürgerung (§10 StAG since 27.06.2024: 5 years, B1, Einbürgerungstest, Lebensunterhalt, a permanent
//     right of residence or a listed title; §12b StAG: an absence over 6 months interrupts).
//     Pension months are the person's own payslips with an RV contribution (payroll/port) plus months the
//     person typed from the DRV Versicherungsverlauf.
//   - Days abroad (trips.go): stays abroad proposed from the member's calendar (flights and trains out of
//     and back to Germany, hotel stays abroad) or typed by hand; counted per person.
package permits
