package tax

import (
	"testing"

	"github.com/google/uuid"
)

func TestRecordURLs(t *testing.T) {
	id := uuid.MustParse("3f1c0a4e-8b2d-4c6e-9f00-1a2b3c4d5e6f")
	if got := ItemURL(2025, id); got != "/papers/tax/2025/declaration/items?open=tax_item:"+id.String() {
		t.Errorf("ItemURL = %s", got)
	}
	if got := FindingURL(2024, id); got != "/papers/tax/2024/declaration/checks?open=tax_finding:"+id.String() {
		t.Errorf("FindingURL = %s", got)
	}
}
