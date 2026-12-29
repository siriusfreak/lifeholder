package subscriptions

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite the German brands golden (testdata/german_brands.golden.json)")

// germanGolden records what subscriptions makes of every name of the former Go tables (the
// golden's keys): its brand and display name, identity key, platform, the brands a free text names,
// the category guessed from the name alone and with a finance category, the tax hint per category
// and why none. It was recorded from the Go tables before they moved into the German pack (K6); an
// edit of the German data that changes an answer changes the golden (-update), and the diff is
// its review.
const germanGolden = "testdata/german_brands.golden.json"

func brandAnswers(s string) map[string]string {
	o := map[string]string{}
	put := func(k, v string) {
		if v != "" {
			o[k] = v
		}
	}
	put("brand", brandOf(s))
	if b := brandIn(s); b != nil {
		put("display", b.display)
	}
	put("identity", identityKey(s))
	put("platform", platformOf(s))
	var in []string
	for _, b := range brandsInText(s) {
		in = append(in, b.key)
	}
	put("in_text", strings.Join(in, ","))
	put("category", string(GuessCategory(s, "")))
	put("category_insurance", string(GuessCategory(s, "insurance.health")))
	var hints []string
	for _, c := range Categories {
		if k, share := TaxHint(c, s); k != "" {
			hints = append(hints, fmt.Sprintf("%s=%s:%s", c, k, share))
		}
	}
	put("hints", strings.Join(hints, ","))
	put("reason", TaxHintReason("", s))
	put("via", wrappedMerchant(BookingIn{Name: "PayPal", Purpose: s}))
	return o
}

func TestGermanBrandsGolden(t *testing.T) {
	raw, err := os.ReadFile(germanGolden)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]map[string]string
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
			vj, _ := json.Marshal(brandAnswers(k))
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
		got := brandAnswers(k)
		fields := map[string]bool{}
		for f := range got {
			fields[f] = true
		}
		for f := range want[k] {
			fields[f] = true
		}
		for _, f := range slices.Sorted(func(yield func(string) bool) {
			for f := range fields {
				if !yield(f) {
					return
				}
			}
		}) {
			if got[f] != want[k][f] {
				if n++; n <= 20 {
					t.Errorf("%q %s = %q, golden %q", k, f, got[f], want[k][f])
				}
			}
		}
	}
	if n > 20 {
		t.Errorf("... %d differences in all (go test -run TestGermanBrandsGolden -update rewrites the golden)", n)
	}
}
