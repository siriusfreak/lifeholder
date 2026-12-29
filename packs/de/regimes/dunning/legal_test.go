package dunning

import (
	"errors"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	deregion "github.com/siriusfreak/lifeholder/packs/de/region"
)

func TestLegal(t *testing.T) {
	if got := limitationEnd(day("2023-03-15")); date(got) != "2026-12-31" {
		t.Errorf("limitation %s", got)
	}
	// RVG 2025: 51.50 up to 500, +41.50 per 500 to 2000, +59.50 per 1000 to 10000; 31.50 up to 50 (Inkasso).
	t25, _ := tableOn(day("2026-11-03"))
	for v, want := range map[string]string{"40": "31.5", "89.9": "51.5", "500": "51.5", "500.01": "93", "1500": "134.5",
		"2000": "176", "2500": "235.5", "10000": "652", "13000": "707"} {
		if got := t25.fee(dec(v), true); !got.Equal(dec(want)) {
			t.Errorf("RVG 2025 %s: %s, want %s", v, got, want)
		}
	}
	if got := t25.fee(dec("40"), false); !got.Equal(dec("51.5")) {
		t.Errorf("RVG 2025 non-Inkasso 40: %s", got)
	}
	// RVG 2021 (a letter before June 2025): 49, 88 at 1000, 30 up to 50 from 1.10.2021.
	t21, _ := tableOn(day("2024-05-01"))
	for v, want := range map[string]string{"40": "30", "1000": "88", "2000": "166", "5000": "334", "10000": "614"} {
		if got := t21.fee(dec(v), true); !got.Equal(dec(want)) {
			t.Errorf("RVG 2021 %s: %s, want %s", v, got, want)
		}
	}
	if _, ok := tableOn(day("2020-12-31")); ok {
		t.Error("a table before 2021")
	}
	caps, _ := collectionCaps(dec("89.90"), day("2026-11-03"))
	// 0.9 × 51.50 = 46.35, Pauschale 9.27 → 55.62, gross 66.19; 1.3 → 66.95 + 13.39 = 80.34, gross 95.60.
	if !caps.Usual.Equal(dec("55.62")) || !caps.UsualGross.Equal(dec("66.19")) || !caps.Max.Equal(dec("80.34")) ||
		!caps.MaxGross.Equal(dec("95.6")) || !caps.Simple.Equal(dec("30.9")) {
		t.Errorf("caps %+v", caps)
	}
	// The Pauschale is capped at 20 €.
	big, _ := collectionCaps(dec("5000"), day("2026-11-03"))
	if want := dec("1.3").Mul(t25.fee(dec("5000"), true)).Round(2).Add(dec("20")); !big.Max.Equal(want) {
		t.Errorf("big %s want %s", big.Max, want)
	}
	if r, ok := maxConsumerRate(day("2026-11-03")); !ok || !r.Equal(dec("6.52")) {
		t.Errorf("rate %s", r)
	}
	if r, _ := maxConsumerRate(day("2025-03-01")); !r.Equal(dec("7.27")) {
		t.Errorf("rate 2025 %s", r)
	}
	// Two weeks from service, off the weekend: served Fri 06.11.2026 → Fri 20.11.; served Sat 07.11. → Mon 23.11.
	if got := courtDeadline(deBE.Rules, day("2026-11-06")); date(got) != "2026-11-20" {
		t.Errorf("court %s", got)
	}
	if got := courtDeadline(deBE.Rules, day("2026-11-07")); date(got) != "2026-11-23" {
		t.Errorf("court weekend %s", got)
	}
}

// Two weeks from service on Wednesday 23 December 2026 end on Wednesday 6 January 2027, Heilige
// Drei Könige in Bavaria: there the Widerspruch is due on the 7th (moved from internal/dunning's
// region_test.go).
func TestCourtDeadlineFollowsTheRegion(t *testing.T) {
	by, ok := deregion.Region("DE-BY")
	if !ok {
		t.Fatal("no DE-BY")
	}
	if got := courtDeadline(deBE.Rules, day("2026-12-23")); date(got) != "2027-01-06" {
		t.Errorf("Berlin: %s", date(got))
	}
	if got := courtDeadline(by.Rules, day("2026-12-23")); date(got) != "2027-01-07" {
		t.Errorf("Bavaria: %s", date(got))
	}
	mb := Letter{Stage: StageCourtOrder, LetterDate: dp("2026-12-21"), ReceivedOn: dp("2026-12-23"),
		ReceivedManual: true, Principal: decp("300")}
	if ev := eval(CheckInput{Letter: mb, Today: day("2026-12-28"), Rules: deBE.Rules}); date(*ev.Deadline) != "2027-01-06" {
		t.Errorf("Berlin rules: %s", date(*ev.Deadline))
	}
	if ev := eval(CheckInput{Letter: mb, Today: day("2026-12-28"), Rules: by.Rules}); date(*ev.Deadline) != "2027-01-07" {
		t.Errorf("Bavarian rules: %s", date(*ev.Deadline))
	}
}

// TestLaw: the law speaks German and answers through its methods what the functions compute.
func TestLaw(t *testing.T) {
	var law dunninglaw.Law = Law{}
	if law.Language() != "de" {
		t.Errorf("language %q", law.Language())
	}
	if stage, _, ok := law.Classify("", inkassoText); !ok || stage != StageInkasso {
		t.Errorf("classify %s %t", stage, ok)
	}
	l := withDay(letterOf(law.Parse(ReadInput{Text: inkassoText, Issuer: "Musterinkasso GmbH"})))
	ev := law.Evaluate(CheckInput{Letter: l, Today: day("2026-11-21"), Rules: deBE.Rules})
	r, err := law.Reply(l, ev, nil, ReplyInput{Kind: ReplyDisputed, SenderName: "Max Beispiel"}, day("2026-11-21"))
	if err != nil || r.Lang != "de" || !strings.Contains(r.Body, "bestreite") {
		t.Errorf("reply %+v %v", r, err)
	}
	if _, err := law.Reply(l, ev, nil, ReplyInput{Kind: "send"}, day("2026-11-21")); !errors.Is(err, dunninglaw.ErrInvalid) {
		t.Errorf("unknown kind: %v", err)
	}
}
