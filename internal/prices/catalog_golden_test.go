package prices

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite the German chains golden (testdata/german_shops.golden.json)")

// germanGolden records the chain shopOf finds for every name of the former Go tables (the golden's
// keys) and whether a receipt line of that text is a service. It was recorded from the Go table
// before it moved into the German pack's merchant catalogue (K6); an edit of the German data that
// changes an answer changes the golden (-update), and the diff is its review.
const germanGolden = "testdata/german_shops.golden.json"

func shopAnswer(s string) string {
	sh := shopOf(s)
	return fmt.Sprintf("%s|%s|%v|%v|%v|%v", sh.Key, sh.Name, sh.Service, sh.Everyday, sh.Travel, isService(Shop{}, s))
}

func TestGermanShopsGolden(t *testing.T) {
	raw, err := os.ReadFile(germanGolden)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) < 900 {
		t.Fatalf("the golden has %d keys", len(want))
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if *updateGolden {
		var b strings.Builder
		b.WriteString("{\n")
		for i, k := range keys {
			kj, _ := json.Marshal(k)
			vj, _ := json.Marshal(shopAnswer(k))
			fmt.Fprintf(&b, "%s: %s", kj, vj)
			if i < len(keys)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString("}\n")
		if err := os.WriteFile(germanGolden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	n := 0
	for _, k := range keys {
		if got := shopAnswer(k); got != want[k] {
			if n++; n <= 20 {
				t.Errorf("%q = %s, golden %s", k, got, want[k])
			}
		}
	}
	if n > 20 {
		t.Errorf("... %d differences in all (go test -run TestGermanShopsGolden -update rewrites the golden)", n)
	}
}
