package page

import "testing"

func TestSize(t *testing.T) {
	for in, want := range map[int32]int{0: Default, -5: Default, 1: 1, 50: 50, 200: 200, 201: Max, 1 << 30: Max} {
		if got := Size(in); got != want {
			t.Errorf("Size(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestInfo(t *testing.T) {
	i := Info("abc", 12, true)
	if i.GetNextPageToken() != "abc" || i.GetTotalSize() != 12 || !i.GetTruncated() {
		t.Errorf("Info = %v", i)
	}
	if Info("", 1<<40, false).GetTotalSize() != 1<<31-1 {
		t.Error("Info does not cap total_size")
	}
}
