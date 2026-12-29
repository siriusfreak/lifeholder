package i18n

import (
	"testing"
	"testing/fstest"
)

func TestKeyedCatalogue(t *testing.T) {
	r := NewRegistry(Config{})
	c, err := r.Register("keyed", Interface, Messages{
		"deadline": {RU: "Срок", EN: "Deadline"},
		"in_days":  {RU: "через %d дн.", EN: "in %d days"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{"locales/de.yaml": {Data: []byte("deadline: Frist\nin_days: in %d Tagen\n")}}
	if c.WithOverlays(fsys, "locales") != c {
		t.Fatal("WithOverlays returns the catalogue")
	}
	// The literal's answers stay, de is the overlay's, another locale reads en.
	m := c.Message("deadline")
	if m.Pick(RU) != "Срок" || m.Pick(EN) != "Deadline" || m.Pick(DE) != "Frist" || m.Pick("nl") != "Deadline" {
		t.Errorf("Message = %v", m)
	}
	if got := c.Message("in_days").Sprintf(3); got.Pick(RU) != "через 3 дн." || got.Pick(DE) != "in 3 Tagen" || got.Pick(EN) != "in 3 days" {
		t.Errorf("Sprintf = %v", got)
	}
	if got := c.Message("nope"); got.Pick(DE) != "nope" {
		t.Errorf("unknown key = %v", got)
	}
	if cov := r.Coverage(DE); cov != 1 {
		t.Errorf("de coverage = %v", cov)
	}
	defer func() {
		if recover() == nil {
			t.Error("an overlay with an unknown key does not panic")
		}
	}()
	c.WithOverlays(fstest.MapFS{"locales/de.yaml": {Data: []byte("other: x\n")}}, "locales")
}
