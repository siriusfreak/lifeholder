package i18nfix

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite render.golden from the code as it is")

// TestRender: what Render answers in each locale, as render.golden has it. lhcodemod's test runs
// it again on the rewritten code: the rewrite must not change one text. The locales are what a
// users row holds (canonical tags without a country, ADR 0009 §3), "" and values no row holds; a
// tag with a country ("ru-RU") is where the fallback chain answers differently (its language).
func TestRender(t *testing.T) {
	var b strings.Builder
	for _, l := range []string{"ru", "en", "de", "", "RU", "xx"} {
		calls = 0
		fmt.Fprintf(&b, "[%s] %q calls=%d\n", l, Render(l, 3), calls)
		fmt.Fprintf(&b, "[%s n=1] %q\n", l, Render(l, 1))
	}
	if *update {
		if err := os.WriteFile("render.golden", []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("render.golden")
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("Render changed:\n%s\nwant\n%s", b.String(), want)
	}
}
