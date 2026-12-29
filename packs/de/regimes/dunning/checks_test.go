package dunning

import (
	"slices"
	"testing"
)

func codes(ev Evaluation) []string {
	var out []string
	for _, f := range ev.Findings {
		out = append(out, f.Code)
	}
	return out
}

func TestEvaluate(t *testing.T) {
	today := day("2026-11-21")
	f := Parse(ReadInput{Text: inkassoText, Issuer: "Musterinkasso GmbH"})
	l := letterOf(f)
	ev := eval(CheckInput{Letter: l, Today: today})
	got := codes(ev)
	for _, want := range []string{FTimeBarredSoon, FCollectionHigh, FCollectionSimple, FUnknownClaim} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	for _, not := range []string{FTimeBarred, FInterestHigh, FDunningFeeHigh, FRDGMissing, FCollectionOverMax} {
		if slices.Contains(got, not) {
			t.Errorf("unexpected %s in %v", not, got)
		}
	}
	if ev.Deadline == nil || date(*ev.Deadline) != "2026-11-17" || ev.DeadlineKind != "pay_by" || ev.Fees == nil {
		t.Errorf("deadline %v %s", ev.Deadline, ev.DeadlineKind)
	}
	if ev.Replies[0] != ReplyFees {
		t.Errorf("replies %v", ev.Replies)
	}

	// Paid before the letter: the payment crossed it.
	p := &Payment{Date: day("2023-04-02"), Amount: dec("89.90"), Name: "Fernsprech Nordwest"}
	ev = eval(CheckInput{Letter: l, Payment: p, Today: today})
	if !slices.Contains(codes(ev), FPaidBefore) || slices.Contains(codes(ev), FUnknownClaim) || ev.Replies[0] != ReplyPaid {
		t.Errorf("paid %v %v", codes(ev), ev.Replies)
	}

	// Time-barred: a claim of 2022 asked for in 2026.
	old := l
	old.ClaimDate, old.LetterDate = dp("2022-05-10"), dp("2026-02-01")
	ev = eval(CheckInput{Letter: old, Today: today})
	if !slices.Contains(codes(ev), FTimeBarred) || ev.LimitationEnd == nil || date(*ev.LimitationEnd) != "2025-12-31" ||
		ev.Replies[0] != ReplyTimeBarred {
		t.Errorf("time-barred %v %v", codes(ev), ev.LimitationEnd)
	}

	// Fees over the maximum, a fee on the first reminder, 40 € flat, interest above the legal rate.
	shop := Letter{Stage: StageMahnung, Level: 1, Creditor: "Shop", LetterDate: dp("2026-11-01"),
		Principal: decp("50"), DunningFees: decp("5"), FlatFee40: true, InterestRate: decp("9.5")}
	ev = eval(CheckInput{Letter: shop, Today: today})
	for _, want := range []string{FDunningFeeFirst, FFlatFee40, FInterestHigh, FClaimDateUnknown} {
		if !slices.Contains(codes(ev), want) {
			t.Errorf("shop: missing %s in %v", want, codes(ev))
		}
	}
	// A second Mahnung of 5 € is more than the costs of a letter.
	second := shop
	second.Level, second.FlatFee40, second.InterestRate = 2, false, nil
	ev = eval(CheckInput{Letter: second, Earlier: []Letter{shop}, Today: today})
	if !slices.Contains(codes(ev), FDunningFeeHigh) || slices.Contains(codes(ev), FDunningFeeFirst) {
		t.Errorf("second %v", codes(ev))
	}
	ink := Letter{Stage: StageInkasso, Collector: "X Inkasso", LetterDate: dp("2026-11-01"), Principal: decp("40"),
		CollectionFees: decp("70")}
	ev = eval(CheckInput{Letter: ink, Today: today})
	for _, want := range []string{FCollectionOverMax, FRDGMissing, FNoDefaultShown} {
		if !slices.Contains(codes(ev), want) {
			t.Errorf("ink: missing %s in %v", want, codes(ev))
		}
	}
	// A lawyer after an Inkasso: § 13f RDG.
	law := ink
	law.Stage = StageLawyer
	ev = eval(CheckInput{Letter: law, Earlier: []Letter{ink}, Today: today})
	if !slices.Contains(codes(ev), FDoubleCosts) {
		t.Errorf("lawyer %v", codes(ev))
	}

	// A Mahnbescheid: Widerspruch within two weeks of service, even when time-barred.
	mb := Letter{Stage: StageCourtOrder, LetterDate: dp("2026-11-04"), ReceivedOn: dp("2026-11-06"),
		ClaimDate: dp("2021-01-10"), Principal: decp("300")}
	// Read from a scan, the filing day is no service day: the order's own date counts (earlier, safe).
	if ev := eval(CheckInput{Letter: mb, Today: today}); date(*ev.Deadline) != "2026-11-18" {
		t.Errorf("court from a scan %v", ev.Deadline)
	}
	// Correcting other facts (FactsManual) does not make the filing day a service day.
	if ev := eval(CheckInput{Letter: mb, Today: today}); date(*ev.Deadline) != "2026-11-18" {
		t.Errorf("court after an edit %v", ev.Deadline)
	}
	mb.ReceivedManual = true // the owner typed the date on the envelope
	ev = eval(CheckInput{Letter: mb, Today: today})
	if ev.DeadlineKind != "widerspruch" || date(*ev.Deadline) != "2026-11-20" || !slices.Contains(codes(ev), FCourtDeadline) ||
		!slices.Contains(codes(ev), FTimeBarred) {
		t.Errorf("court %v %v %s", codes(ev), ev.Deadline, ev.DeadlineKind)
	}
	// A public creditor: no BGB/RVG checks.
	pub := shop
	pub.PublicLaw = true
	ev = eval(CheckInput{Letter: pub, Today: today})
	if got := codes(ev); !slices.Contains(got, FPublicLaw) || slices.Contains(got, FDunningFeeFirst) ||
		slices.Contains(got, FClaimDateUnknown) || slices.Contains(got, FUnknownClaim) {
		t.Errorf("public %v", got)
	}
}

// TestVerjaehrungToday: the Einrede can be raised now, so a period that ended after the letter
// still counts — unless a Mahnbescheid served in time suspended it (§ 204 Abs. 1 Nr. 3 BGB).
func TestVerjaehrungToday(t *testing.T) {
	l := Letter{Stage: StageInkasso, LetterDate: dp("2025-11-01"), ClaimDate: dp("2022-05-01"),
		Principal: decp("100")}
	ev := eval(CheckInput{Letter: l, Today: day("2026-11-21")})
	if !slices.Contains(codes(ev), FTimeBarred) || slices.Contains(codes(ev), FTimeBarredSoon) || ev.Replies[0] != ReplyTimeBarred {
		t.Errorf("barred now %v %v", codes(ev), ev.Replies)
	}
	mb := Letter{Stage: StageCourtOrder, LetterDate: dp("2025-12-10"), ClaimDate: dp("2022-05-01")}
	if ev := eval(CheckInput{Letter: mb, Today: day("2026-11-21")}); slices.Contains(codes(ev), FTimeBarred) {
		t.Errorf("a Mahnbescheid in time suspends %v", codes(ev))
	}
	later := l
	later.LetterDate = dp("2026-11-10")
	if ev := eval(CheckInput{Letter: later, Earlier: []Letter{mb}, Today: day("2026-11-21")}); slices.Contains(codes(ev), FTimeBarred) {
		t.Errorf("suspended by the case's Mahnbescheid %v", codes(ev))
	}
}
