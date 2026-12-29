package tax

import (
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func draftLines(nos ...int) []lineDraft {
	out := make([]lineDraft, len(nos))
	for i, n := range nos {
		amt := dec(fmt.Sprintf("%d.17", 10+i))
		out[i] = lineDraft{Line: PurchaseLine{LineNo: n, AmountOrig: &amt, TextHash: fmt.Sprint("draft-", i)}}
	}
	return out
}

func lineNos(ls []lineDraft) []int {
	out := make([]int, len(ls))
	for i, l := range ls {
		out[i] = l.Line.LineNo
	}
	return out
}

// TestAlignLinesKeepsRange: new numbers never pass the difference line (the CHECK allows 0..999),
// the difference line keeps 999 and no item takes a stored 999.
func TestAlignLinesKeepsRange(t *testing.T) {
	whole := PurchaseLine{LineNo: 0, AmountOrig: ptr(dec("100.00")), TextHash: "whole", Decision: DecisionPending}
	diffStored := PurchaseLine{LineNo: differenceLineNo, AmountOrig: ptr(dec("1.00")), TextHash: "diff", Decision: DecisionPending}
	tests := []struct {
		name   string
		stored []PurchaseLine
		draft  []lineDraft
		want   []int
	}{
		// An older shape: stored as one whole line, the source now lists items and a difference.
		{"whole to items and difference", []PurchaseLine{whole}, draftLines(1, 2, differenceLineNo), []int{3, 4, differenceLineNo}},
		{"stored difference", []PurchaseLine{whole, diffStored}, draftLines(1, differenceLineNo), []int{2, differenceLineNo}},
		// An item whose amount equals the stored difference must not take number 999.
		{"item never takes 999", []PurchaseLine{diffStored},
			[]lineDraft{{Line: PurchaseLine{LineNo: 1, AmountOrig: ptr(dec("1.00")), TextHash: "item"}}}, []int{2}},
		// The way back: items and a difference collapse into one whole line, which keeps number 0.
		{"items to whole", []PurchaseLine{{LineNo: 1, TextHash: "a"}, {LineNo: 2, TextHash: "b"}, diffStored},
			draftLines(0), []int{0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := lineNos(alignLines(tc.stored, tc.draft))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("line numbers %v, want %v", got, tc.want)
			}
		})
	}

	// Numbers run out above the stored ones: they wrap to the lowest free one, never past 998.
	stored := []PurchaseLine{{LineNo: maxItemLines, TextHash: "last"}}
	got := lineNos(alignLines(stored, draftLines(1, 2, differenceLineNo)))
	if !slices.Equal(got, []int{1, 2, differenceLineNo}) {
		t.Fatalf("wrapped numbers %v", got)
	}
	// More lines than numbers: the draft's own numbering stands.
	full := make([]PurchaseLine, 0, maxItemLines)
	for n := 1; n <= maxItemLines; n++ {
		full = append(full, PurchaseLine{LineNo: n, TextHash: "s", Decision: DecisionAccepted})
	}
	got = lineNos(alignLines(full, draftLines(1, differenceLineNo)))
	if !slices.Equal(got, []int{1, differenceLineNo}) {
		t.Fatalf("exhausted numbers %v", got)
	}
}

// TestRefreshWholeLineGainsItems: a purchase stored as one whole line whose receipt later lists
// items that do not add up (a difference line) refreshes instead of failing on the line_no CHECK.
func TestRefreshWholeLineGainsItems(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Shop",
		Currency: "EUR", Total: ptr(dec("100.00")), Date: dp(day(2025, 6, 2))}
	f.src.mail = []MailPurchase{r}
	f.refresh(t, A, 2025)
	ps := f.purchases(t, A, 2025)
	if len(ps) != 1 || len(ps[0].Lines) != 1 || ps[0].Lines[0].LineNo != 0 {
		t.Fatalf("whole purchase: %+v", ps)
	}

	r.Items = []PurchaseItem{item("Widget", "30.00"), item("Gadget", "40.00")}
	f.src.mail = []MailPurchase{r}
	st, err := f.svc.RefreshPurchases(t.Context(), A, 2025, false)
	if err != nil {
		t.Fatalf("refresh with items: %v", err)
	}
	ps = f.purchases(t, A, 2025)
	if st.Updated != 1 || len(ps) != 1 || len(ps[0].Lines) != 3 {
		t.Fatalf("items: %+v %+v", st, ps)
	}
	for _, l := range ps[0].Lines {
		switch {
		case l.Description == differenceDescription:
			if l.LineNo != differenceLineNo || l.Class.Category != LineNone {
				t.Errorf("difference line %d %+v", l.LineNo, l.Class)
			}
		case l.LineNo < 1 || l.LineNo >= differenceLineNo:
			t.Errorf("item %q numbered %d", l.Description, l.LineNo)
		}
	}
	if st := f.refresh(t, A, 2025); st.Changed() {
		t.Errorf("second run changed: %+v", st)
	}
}
