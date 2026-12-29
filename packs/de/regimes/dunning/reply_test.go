package dunning

import (
	"strings"
	"testing"
)

func TestReplies(t *testing.T) {
	l := Letter{Stage: StageInkasso, Creditor: "Fernsprech Nordwest GmbH", Collector: "Musterinkasso GmbH",
		Reference: "IK-2026-778812", InvoiceRefs: []string{"4711-2023-99"}, LetterDate: dp("2026-11-03"), ClaimDate: dp("2022-03-15"),
		Principal: decp("89.90"), CollectionFees: decp("91.26")}
	today := day("2026-11-21")
	p := &Payment{Date: day("2022-04-02"), Amount: dec("89.90"), Name: "Fernsprech Nordwest"}
	ev := eval(CheckInput{Letter: l, Payment: p, Today: today})
	in := ReplyInput{SenderName: "Max Beispiel", SenderAddress: "Beispielstr. 1\n10115 Berlin"}
	for _, kind := range ReplyKinds {
		in.Kind = kind
		r, err := reply(l, ev, p, in, today)
		if err != nil {
			t.Fatal(err)
		}
		if r.Recipient != "Musterinkasso GmbH" || !strings.Contains(r.Subject, "IK-2026-778812") ||
			!strings.Contains(r.Subject, "Gläubiger: Fernsprech Nordwest GmbH") || r.PlaceDate != "Berlin, 21.11.2026" ||
			!strings.HasSuffix(r.Body, "Max Beispiel") || len(r.Law) == 0 || len(r.Sources) == 0 {
			t.Errorf("%s: %+v", kind, r)
		}
		switch kind {
		case ReplyPaid:
			if !strings.Contains(r.Body, "89,90 €") || !strings.Contains(r.Body, "02.04.2022") || !strings.Contains(r.Body, "§ 362") {
				t.Errorf("paid: %s", r.Body)
			}
		case ReplyTimeBarred:
			if !strings.Contains(r.Body, "Einrede der Verjährung") || !strings.Contains(r.Body, "31.12.2025") ||
				!strings.Contains(r.Body, "kein Anerkenntnis") {
				t.Errorf("time-barred: %s", r.Body)
			}
		case ReplyDisputed:
			if !strings.Contains(r.Body, "§ 13a Abs. 1 und 2 RDG") || !strings.Contains(r.Body, "bestreite") {
				t.Errorf("disputed: %s", r.Body)
			}
		case ReplyFees:
			if !strings.Contains(r.Body, "§ 13e Abs. 1 RDG") || !strings.Contains(r.Body, "66,19 €") {
				t.Errorf("fees: %s", r.Body)
			}
		}
	}
	if _, err := reply(l, ev, p, ReplyInput{Kind: "send"}, today); err == nil {
		t.Error("unknown kind accepted")
	}
	if got := germanMoney("1234.5"); got != "1.234,50 €" {
		t.Errorf("money %s", got)
	}
	// A Mahnbescheid's cover letter names the Widerspruch.
	mb := l
	mb.Stage = StageCourtOrder
	r, _ := reply(mb, eval(CheckInput{Letter: mb, Today: today}), nil, ReplyInput{Kind: ReplyTimeBarred}, today)
	if !strings.HasPrefix(r.Subject, "Widerspruch gegen den Mahnbescheid") || !strings.Contains(r.Body, "Gesamtwiderspruch") {
		t.Errorf("court reply %+v", r)
	}
}

// TestCourtReplyWording: the Widerspruch/Einspruch goes to the court (§ 694 Abs. 1 ZPO), an
// Einspruch is no «Gesamtwiderspruch».
func TestCourtReplyWording(t *testing.T) {
	vb := Letter{Stage: StageEnforcementOrder, Creditor: "Shop Beispiel", Collector: "Musterinkasso GmbH",
		Reference: "26-1234567-0-1", LetterDate: dp("2026-11-02")}
	r, err := reply(vb, eval(CheckInput{Letter: vb, Today: day("2026-11-21")}), nil,
		ReplyInput{Kind: ReplyDisputed}, day("2026-11-21"))
	if err != nil || strings.Contains(r.Body, "Gesamtwiderspruch") || !strings.Contains(r.Recipient, "Mahngericht") ||
		strings.Contains(r.Recipient, "Musterinkasso") {
		t.Errorf("einspruch %+v %v", r, err)
	}
	// The Verjährung reply does not claim a period ran out that has not.
	m := Letter{Stage: StageMahnung, Creditor: "Laden", LetterDate: dp("2026-11-02"), ClaimDate: dp("2026-08-01")}
	r, _ = reply(m, eval(CheckInput{Letter: m, Today: day("2026-11-21")}), nil, ReplyInput{Kind: ReplyTimeBarred},
		day("2026-11-21"))
	if strings.Contains(r.Body, "abgelaufen") {
		t.Errorf("verjährung not passed %q", r.Body)
	}
}
