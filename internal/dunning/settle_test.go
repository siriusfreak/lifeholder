package dunning

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Synthetic fixtures (names, numbers, amounts, dates and IBANs are invented): a furniture store's factoring house's Mahnungen paid off in monthly instalments,
// an old time-barred tradesman's bill, a streaming service's amountless «payment reminder» followed by the
// PayPal debit, a rail operator's Mahnung paid twice the next day, a reminder crossing its debit,
// a forwarding-order bill nobody wrote about again, an insurer's premium letter, a shop's reminder
// mail and its 1. Mahnung, an amountless «final notice», a court order.

const (
	ibanRail    = "DE02100100109999999901"
	ibanFactor  = "DE96600000000000000077"
	ibanInsurer = "DE42300000000000000055"
)

func booking(d, amount, name, purpose, iban string) finport.Booking {
	return finport.Booking{ID: uuid.New(), BookingDate: day(d), Amount: dec(amount), Name: name, Purpose: purpose,
		CounterpartyIBAN: iban, Currency: "EUR", AccountName: "Girokonto"}
}

// runPure does what Check does for the letters, without the database: pick each letter's payment,
// then settle the statuses.
func runPure(ls []Letter, bs []finport.Booking, today time.Time) CheckResult {
	var res CheckResult
	sure := map[uuid.UUID]bool{}
	for i := range ls {
		l := &ls[i]
		if l.Status == StatusDismissed {
			continue
		}
		if old, ok := l.link(RolePayment); ok && old.Manual {
			sure[l.ID] = true
			continue
		}
		p, ok := choosePayment(*l, nil, bs, nil, today)
		l.Links = nil
		setPaymentSnap(l, Payment{})
		if p != nil {
			l.Links = []Link{{ToKind: "transaction", ToID: p.TxID, Role: RolePayment}}
			setPaymentSnap(l, *p)
		}
		sure[l.ID] = ok
	}
	settle(deLaw, deBE.Rules, ls, sure, today, &res)
	return res
}

func letterOf(stage, creditor, letterDay string) Letter {
	return Letter{ID: uuid.New(), Stage: stage, Creditor: creditor, LetterDate: dp(letterDay), Status: StatusOpen,
		Currency: "EUR", CreatedAt: day(letterDay)}
}

func byID(ls []Letter, id uuid.UUID) Letter {
	for _, l := range ls {
		if l.ID == id {
			return l
		}
	}
	return Letter{}
}

func TestSettleShapes(t *testing.T) {
	today := day("2026-11-21")

	// Factoring of a furniture purchase: two letters about one invoice (the second adds another invoice); paid off in
	// monthly instalments to the factoring house's bank name, purpose naming the invoice number.
	factor1 := letterOf(StageMahnung, "Moebelfinanz AG (für Möbelhaus Beispielhof GmbH)", "2022-11-14")
	factor1.InvoiceRefs, factor1.ClaimDate, factor1.Principal, factor1.IBAN = []string{"55500111A"}, dp("2022-11-14"),
		decp("512.40"), ibanFactor
	factor2 := letterOf(StageMahnung, "Moebelfinanz AG (im Auftrag von Möbelhaus Beispielhof GmbH)", "2023-02-27")
	factor2.InvoiceRefs, factor2.ClaimDate, factor2.Principal, factor2.IBAN = []string{"55500111A", "55500999C"},
		dp("2023-02-27"), decp("1946.18"), ibanFactor
	// The same house about another invoice, never paid: time-barred since 31.12.2025.
	barred := letterOf(StageMahnung, "Moebelfinanz AG (für Möbelhaus Beispielhof GmbH)", "2022-12-12")
	barred.InvoiceRefs, barred.ClaimDate, barred.Principal, barred.DunningFees, barred.Total, barred.IBAN =
		[]string{"77700222E"}, dp("2022-09-20"), decp("274.80"), decp("6.00"), decp("280.80"), ibanFactor
	lab := letterOf(StageMahnung, "Malerbetrieb Beispiel GmbH", "2022-08-17")
	lab.InvoiceRefs, lab.ClaimDate, lab.Principal = []string{"388877766"}, dp("2022-08-17"), decp("67.45")

	// Streaming: amountless payment reminders by mail, each followed by the PayPal debit.
	host1 := letterOf(StageReminder, "donotreply@streamingdienst.de", "2026-06-15")
	host1.InvoiceRefs = []string{"SD-1234567"}
	host2 := letterOf(StageReminder, "donotreply@streamingdienst.de", "2026-07-15")
	host2.InvoiceRefs = []string{"SD-1239999"}
	// Another service's reminder with an amount and no debit in the bank data: stays open.
	host3 := letterOf(StageReminder, "Hörbuchdienst Online GmbH", "2026-01-29")
	host3.InvoiceRefs, host3.Principal, host3.Total = []string{"89000111222"}, decp("12.38"), decp("12.38")

	// Rail: a Mahnung paid twice the day after (a duplicate), a reminder crossing its debit.
	rail1 := letterOf(StageMahnung, "Fernbahn Vertrieb GmbH", "2025-06-16")
	rail1.Principal, rail1.Total, rail1.IBAN = decp("48.70"), decp("48.70"), ibanRail
	rail2 := letterOf(StageReminder, "Fernbahn Vertrieb GmbH", "2026-04-20")
	rail2.Principal, rail2.Total, rail2.IBAN = decp("139.00"), decp("139.00"), ibanRail

	// A forwarding-order bill nobody wrote about again; an insurer's premium letter read as a Mahnung
	// (its premium is debited every month: a name match only, never «paid» by itself).
	post := letterOf(StageMahnung, "Postdienst AG", "2025-02-10")
	post.Reference, post.InvoiceRefs, post.Principal = "WOV99-123456", []string{"2025-099999"}, decp("29.90")
	insurer := letterOf(StageMahnung, "Rechtsschutz Kappa Versicherungs-AG", "2025-04-14")
	insurer.ClaimDate, insurer.Principal, insurer.IBAN = dp("2025-04-14"), decp("28.17"), "DE11500000000000000011"

	// A shop: the reminder mail (no amount, no number) and the 1. Mahnung five days later: one case.
	shopMail := letterOf(StageReminder, "www.beispieltickets.de", "2025-07-07")
	shopLetter := letterOf(StageMahnung, "Beispieltickets.de (Inh. Erika Beispiel)", "2025-07-12")
	shopLetter.Level, shopLetter.InvoiceRefs, shopLetter.Principal = 1, []string{"K-12345-678901"}, decp("118.60")

	// Recent: an amountless «final notice» and a court order from 2022 (never archived).
	notice := letterOf(StageMahnung, "Linkdienst Support", "2026-02-01")
	court := letterOf(StageCourtOrder, "Altgläubiger GmbH", "2022-05-02")
	court.ClaimDate, court.Principal = dp("2021-06-01"), decp("120.00")
	// A fresh Inkasso letter about a time-barred claim: the Einrede must be raised — open.
	fresh := letterOf(StageInkasso, "Altversand GmbH", "2026-10-01")
	fresh.Collector, fresh.ClaimDate, fresh.Principal = "Musterinkasso GmbH", dp("2021-04-01"), decp("59.00")

	ls := []Letter{factor1, factor2, barred, lab, host1, host2, host3, rail1, rail2, post, insurer, shopMail, shopLetter,
		notice, court, fresh}

	var bs []finport.Booking
	for _, m := range []string{"02-03", "03-03", "04-01", "05-02", "06-03", "07-01", "08-01", "09-01"} {
		bs = append(bs, booking("2025-"+m, "-96.00", "Moebelfinanz Nordost AG", "55500111A-7300"+m[:2]+"- Moebelfinanz AG Rechnung 55500111A", ibanFactor))
	}
	bs = append(bs, booking("2025-10-01", "-17.36", "Moebelfinanz Nordost AG", "55500111A-739912- Moebelfinanz AG Rechnung 55500111A", ibanFactor),
		booking("2026-06-15", "-7.14", "PAYPAL *STREAMINGDIENST GMBH", "", ""),
		booking("2026-07-15", "-7.14", "PAYPAL *STREAMINGDIENST GMBH", "", ""),
		booking("2026-08-03", "-7.14", "STREAMINGDIENST", "", ""),
		booking("2025-06-17", "-48.70", "Fernbahn Vertrieb GmbH", "100012345678 DATUM 17.06.2025", ibanRail),
		booking("2025-06-17", "-48.70", "Fernbahn Vertrieb GmbH", "100087654321 DATUM 16.06.2025", ibanRail),
		booking("2026-04-14", "-139.00", "Fernbahn Vertrieb GmbH", "Ihre Jahreskarte 1234", ibanRail),
		booking("2026-04-20", "-139.00", "Fernbahn Vertrieb GmbH", "100012345678 DATUM 20.04.2026", ibanRail),
		booking("2025-02-19", "-8.47", "Ratenkauf Bank AB", "PAYPAL .POSTDIENST AG", ""))
	// The premium changed in June: the May debit is the old amount.
	bs = append(bs, booking("2025-05-02", "-31.02", "Rechtsschutz Kappa AG", "Vers. nr. 1234", "DE99999999999999999999"))
	for _, m := range []string{"2025-06-02", "2025-07-01", "2025-08-01"} {
		bs = append(bs, booking(m, "-28.17", "Rechtsschutz Kappa AG", "Vers. nr. 1234", "DE99999999999999999999"))
	}

	res := runPure(ls, bs, today)
	want := map[uuid.UUID]struct{ status, reason, basis, on string }{
		factor1.ID: {StatusPaid, "", BasisInstalments, "2025-10-01"},
		// The second letter also claims another invoice: 785.36 € of instalments fall short of its
		// 1946.18 € — not paid, and nobody wrote about it since: archived.
		factor2.ID:    {StatusStale, StaleQuiet, "", "2026-11-21"},
		barred.ID:     {StatusStale, StaleTimeBarred, "", "2026-11-21"},
		lab.ID:        {StatusStale, StaleTimeBarred, "", "2026-11-21"},
		host1.ID:      {StatusPaid, "", BasisReminderDebit, "2026-06-15"},
		host2.ID:      {StatusPaid, "", BasisReminderDebit, "2026-07-15"},
		host3.ID:      {StatusOpen, "", "", ""},
		rail1.ID:      {StatusPaid, "", BasisIBAN, "2025-06-17"},
		rail2.ID:      {StatusPaid, "", BasisReminderDebit, "2026-04-20"},
		post.ID:       {StatusStale, StaleQuiet, "", "2026-11-21"},
		insurer.ID:    {StatusStale, StaleQuiet, BasisName, "2026-11-21"},
		shopMail.ID:   {StatusStale, StaleQuiet, "", "2026-11-21"},
		shopLetter.ID: {StatusStale, StaleQuiet, "", "2026-11-21"},
		notice.ID:     {StatusOpen, "", "", ""},
		court.ID:      {StatusOpen, "", "", ""},
		fresh.ID:      {StatusOpen, "", "", ""},
	}
	for _, l := range ls {
		w := want[l.ID]
		on := ""
		if l.StatusOn != nil {
			on = date(*l.StatusOn)
		}
		if l.Status != w.status || l.StaleReason != w.reason || l.Snap.PaymentBasis != w.basis || on != w.on ||
			l.Status != StatusOpen && !l.StatusAuto {
			t.Errorf("%s %s: status %s/%s basis %q on %q auto %t, want %+v", l.Creditor, date(*l.LetterDate), l.Status,
				l.StaleReason, l.Snap.PaymentBasis, on, l.StatusAuto, w)
		}
	}
	if f := byID(ls, factor1.ID); f.Snap.PaymentCount != 9 || !f.Snap.PaymentAmount.Equal(dec("785.36")) {
		t.Errorf("instalments %d %v", f.Snap.PaymentCount, f.Snap.PaymentAmount)
	}
	if res.Paid != 5 || res.Stale != 7 {
		t.Errorf("run %+v", res)
	}
	// The shop's reminder mail and its Mahnung are one case; the two streaming reminders are not.
	vs := views(deLaw, deBE.Rules, ls, today)
	caseOf := map[uuid.UUID]View{}
	for _, v := range vs {
		caseOf[v.ID] = v
	}
	if caseOf[shopMail.ID].CaseID != caseOf[shopLetter.ID].CaseID || len(caseOf[shopLetter.ID].Steps) != 2 ||
		caseOf[shopLetter.ID].Steps[0].Stage != StageReminder {
		t.Errorf("shop case %+v", caseOf[shopLetter.ID].Steps)
	}
	if caseOf[host1.ID].CaseID == caseOf[host2.ID].CaseID || caseOf[barred.ID].CaseID == caseOf[factor1.ID].CaseID {
		t.Error("different invoices merged into one case")
	}
	// Idempotent: a second run changes nothing.
	before := make([]string, len(ls))
	for i, l := range ls {
		before[i] = fingerprint(l)
	}
	if res := runPure(ls, bs, today); res.Paid != 0 || res.Stale != 0 || res.Opened != 0 {
		t.Errorf("rerun %+v", res)
	}
	for i, l := range ls {
		if fingerprint(l) != before[i] {
			t.Errorf("rerun changed %s", l.Creditor)
		}
	}

	// Reversible: the Postdienst writes again (a new Mahnung of the same reference): both open, the
	// archived one with a new to-do.
	again := letterOf(StageMahnung, "Postdienst AG", "2026-11-12")
	again.Reference, again.Principal = "WOV99-123456", decp("34.90")
	ls = append(ls, again)
	res = runPure(ls, bs, today)
	if p := byID(ls, post.ID); p.Status != StatusOpen || p.StatusAuto || p.StaleReason != "" || p.StatusOn != nil ||
		res.Opened != 1 {
		t.Errorf("reopened %+v %+v", p.Status, res)
	}
	// The streaming debit is reversed (gone from the bank data): the reminder opens again.
	var noHost []finport.Booking
	for _, b := range bs {
		if b.Name != "PAYPAL *STREAMINGDIENST GMBH" || b.BookingDate.Month() != time.June {
			noHost = append(noHost, b)
		}
	}
	runPure(ls, noHost, today)
	if h := byID(ls, host1.ID); h.Status != StatusOpen {
		// The next debit (15.07.) is the reminder's window too: the first debit after it counts.
		if h.Snap.PaymentOn == nil || date(*h.Snap.PaymentOn) != "2026-07-15" {
			t.Errorf("host1 after reversal %s %v", h.Status, h.Snap.PaymentOn)
		}
	}
}

func TestSettleOwnerDecides(t *testing.T) {
	today := day("2026-11-21")
	quiet := letterOf(StageMahnung, "Altshop GmbH", "2024-03-01")
	quiet.Principal = decp("19.99")
	// The owner reopened it: the run leaves it open.
	kept := quiet
	kept.ID, kept.KeepOpen = uuid.New(), true
	kept.Creditor = "Anderer Shop GmbH"
	// Disputed by the owner: never touched.
	disputed := quiet
	disputed.ID, disputed.Status, disputed.Creditor = uuid.New(), StatusDisputed, "Dritter Shop GmbH"
	ls := []Letter{quiet, kept, disputed}
	runPure(ls, nil, today)
	if ls[0].Status != StatusStale || ls[1].Status != StatusOpen || ls[2].Status != StatusDisputed {
		t.Errorf("statuses %s %s %s", ls[0].Status, ls[1].Status, ls[2].Status)
	}
	// A name-and-principal match after a Mahnung (maybe next month's bill) settles nothing by itself,
	// but a payment of the principal with the Mahngebühr (± fees) does.
	m := letterOf(StageMahnung, "Vodafone GmbH", "2026-10-15")
	m.Principal, m.DunningFees, m.Total = decp("39.99"), decp("2.50"), decp("42.49")
	bill := booking("2026-11-01", "-39.99", "Vodafone GmbH", "", "")
	if p, sure := choosePayment(m, nil, []finport.Booking{bill}, nil, today); p == nil || sure {
		t.Errorf("bill %+v %t", p, sure)
	}
	withFee := booking("2026-11-02", "-42.49", "Vodafone GmbH", "", "")
	withFee.Amount = decimal.RequireFromString("-42.49")
	m.Total = decp("50.00") // the letter's total adds interest; 42.49 = principal + Mahngebühr
	if p, sure := choosePayment(m, nil, []finport.Booking{withFee}, nil, today); p == nil || !sure {
		t.Errorf("principal + fee %+v %t", p, sure)
	}
	// A name match long after the letter (letter + 60 days) is not looked at.
	late := booking("2027-01-20", "-39.99", "Vodafone GmbH", "", "")
	if p, _ := choosePayment(m, nil, []finport.Booking{late}, nil, day("2027-02-01")); p != nil {
		t.Errorf("late %+v", p)
	}
	// A running instalment plan (no final rate yet, short of the claim) is no payment.
	run := letterOf(StageInkasso, "Kreditor AG", "2026-01-10")
	run.Collector, run.Reference, run.Principal = "Musterinkasso GmbH", "IK-777", decp("1000.00")
	var bs []finport.Booking
	for _, d := range []string{"2026-02-01", "2026-03-01", "2026-04-01"} {
		bs = append(bs, booking(d, "-100.00", "Musterinkasso GmbH", "IK-777 Rate", ""))
	}
	if p := instalments(run, nil, bs, today); p != nil {
		t.Errorf("running plan %+v", p)
	}
}

// Regressions from review: a claim is never settled by a payment of another claim of the same
// creditor, and an archived claim is not reopened by a letter about another one.
func TestSettleSeparateClaims(t *testing.T) {
	today := day("2026-11-21")
	const iban = "DE55100000000000000033"

	// An amountless Mahnung between two of different amounts does not chain them into one case: the
	// 80 € debit pays the 80 € claim only.
	a := letterOf(StageMahnung, "Kabelnetz GmbH", "2026-05-01")
	a.Principal, a.IBAN = decp("50.00"), iban
	b := letterOf(StageMahnung, "Kabelnetz GmbH", "2026-06-10")
	b.IBAN = iban
	c := letterOf(StageMahnung, "Kabelnetz GmbH", "2026-07-20")
	c.Principal, c.IBAN = decp("80.00"), iban
	ls := []Letter{a, b, c}
	runPure(ls, []finport.Booking{booking("2026-07-25", "-80.00", "Kabelnetz GmbH", "", iban)}, today)
	vs := map[uuid.UUID]View{}
	for _, v := range views(deLaw, deBE.Rules, ls, today) {
		vs[v.ID] = v
	}
	if vs[a.ID].CaseID == vs[c.ID].CaseID {
		t.Error("50 € and 80 € claims chained into one case")
	}
	if l := byID(ls, a.ID); l.Status != StatusOpen {
		t.Errorf("50 € claim %s", l.Status)
	}
	if l := byID(ls, c.ID); l.Status != StatusPaid {
		t.Errorf("80 € claim %s", l.Status)
	}

	// The month's debit after an amountless payment reminder pays the reminder, not the older Mahnung
	// of another amount it joined.
	m := letterOf(StageMahnung, "Funknetz AG", "2026-06-10")
	m.Principal = decp("50.00")
	r := letterOf(StageReminder, "Funknetz AG", "2026-07-10")
	ls = []Letter{m, r}
	runPure(ls, []finport.Booking{booking("2026-07-15", "-30.00", "Funknetz AG", "Rechnung Juli", "")}, day("2026-08-01"))
	if l := byID(ls, r.ID); l.Status != StatusPaid {
		t.Errorf("reminder %s", l.Status)
	}
	if l := byID(ls, m.ID); l.Status != StatusOpen {
		t.Errorf("Mahnung of 50 € paid by a 30 € debit: %s", l.Status)
	}

	// An instalment plan that stopped short of a known claim is no payment.
	ik := letterOf(StageInkasso, "Kreditor AG", "2025-01-10")
	ik.Collector, ik.Reference, ik.Principal = "Musterinkasso GmbH", "IK-888", decp("1000.00")
	var bs []finport.Booking
	for _, x := range [][2]string{{"2025-02-01", "-100.00"}, {"2025-03-01", "-100.00"}, {"2025-04-01", "-50.00"}} {
		bs = append(bs, booking(x[0], x[1], "Musterinkasso GmbH", "IK-888 Rate", ""))
	}
	if p := instalments(ik, nil, bs, today); p != nil {
		t.Errorf("stopped plan %+v", p)
	}
	// Unknown claim amount: the final rate still ends the plan.
	ik.Principal = nil
	if p := instalments(ik, nil, bs, today); p == nil || p.Count != 3 {
		t.Errorf("ended plan %+v", p)
	}

	// A time-barred claim stays archived when its creditor writes about another invoice.
	old := letterOf(StageMahnung, "Moebelfinanz AG", "2022-11-15")
	old.InvoiceRefs, old.ClaimDate, old.Principal = []string{"11100222E"}, dp("2022-11-15"), decp("300.50")
	ls = []Letter{old}
	runPure(ls, nil, today)
	if ls[0].Status != StatusStale || ls[0].StaleReason != StaleTimeBarred {
		t.Fatalf("old %s/%s", ls[0].Status, ls[0].StaleReason)
	}
	other := letterOf(StageMahnung, "Moebelfinanz AG", "2026-11-10")
	other.InvoiceRefs, other.Principal = []string{"99900111F"}, decp("120.00")
	ls = append(ls, other)
	if res := runPure(ls, nil, today); res.Opened != 0 || ls[0].Status != StatusStale {
		t.Errorf("reopened by another claim: %s %+v", ls[0].Status, res)
	}
	// A newer letter about the same invoice does reopen it (the Einrede must be raised).
	same := letterOf(StageInkasso, "Moebelfinanz AG", "2026-11-12")
	same.InvoiceRefs = []string{"11100222E"}
	ls = append(ls, same)
	if res := runPure(ls, nil, today); res.Opened != 1 || ls[0].Status != StatusOpen {
		t.Errorf("same claim %s %+v", ls[0].Status, res)
	}
}
