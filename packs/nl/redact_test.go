package nl_test

import (
	"testing"

	nl "github.com/siriusfreak/lifeholder/packs/nl"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The redaction corpus of the Dutch pack (ADR 0004 §9): the BSN with positives, near-misses and
// eleven-test failures, the Dutch labels of the core's recognisers, and the gating: a household of
// another pack never gets them. Every number here is synthetic (the eleven-test examples of the
// public BSN documentation, 111222333 and 123456782, and numbers made to pass or fail the test).

var dutch = llm.Locality{Pack: nl.ID, Languages: []string{"nl", "en"}}

func found(s string, rs *llm.Recognizers) map[llm.Class]int {
	out := map[llm.Class]int{}
	for _, f := range llm.Find(s, rs) {
		out[f.Class]++
	}
	return out
}

func TestBSNValid(t *testing.T) {
	for n, want := range map[string]bool{
		"111222333": true, "123456782": true, "999999990": true,
		"123456789": false, "111222334": false, "000000000": false, "12345678": false, "1234567820": false, "12345678a": false,
	} {
		if got := nl.BSNValid(n); got != want {
			t.Errorf("BSNValid(%s) = %v", n, got)
		}
	}
}

func TestDutchCorpus(t *testing.T) {
	rs := llm.RecognizersFor(dutch)
	if got := rs.Key(); got != "core+nl" {
		t.Errorf("the Dutch household's set is %q", got)
	}
	for _, tc := range []struct {
		name, in string
		want     map[llm.Class]int
	}{
		{"bsn labelled", "BSN: 111222333", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"bsn long label", "Uw burgerservicenummer is 123456782.", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"fiscal number", "Fiscaal nummer 123 456 782", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"sofinummer", "sofi-nummer: 111.222.333", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"grouped without label", "Kenmerk 1112.22.333 vermelden", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"english label", "Tax ID 123456782", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"nine digits without label", "Factuurnummer 123456782", nil},
		{"failing eleven-test", "BSN: 123456789", nil},
		{"inside a longer number", "BSN 11122233344", nil},
		{"mixed separators", "BSN 111.222-333", nil},
		{"iban is no bsn", "IBAN NL91 ABNA 0417 1643 00", map[llm.Class]int{llm.ClassIBAN: 1}},
		{"passport", "Paspoortnummer: NX1234AB5", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"residence document", "Verblijfsdocument nr. Y12345678", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"mobile", "Mobiel: 06-12345678", map[llm.Class]int{llm.ClassPhone: 1}},
		{"landline", "Telefoon 020 123 4567", map[llm.Class]int{llm.ClassPhone: 1}},
		{"international", "Bel +31 20 123 4567", map[llm.Class]int{llm.ClassPhone: 1}},
		{"a number without label", "Ordernummer 0201234567", nil},
	} {
		got := found(tc.in, rs)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %q found %v, want %v", tc.name, tc.in, got, tc.want)
			continue
		}
		for c, n := range tc.want {
			if got[c] != n {
				t.Errorf("%s: %q found %v, want %v", tc.name, tc.in, got, tc.want)
			}
		}
	}
}

// TestBothClasses: the BSN is found as social_security and as tax_id, so that a member who lets one
// class through still has the other mask it.
func TestBothClasses(t *testing.T) {
	for _, r := range []llm.Recognizer{nl.BSNRecognizer, nl.BSNTaxIDRecognizer} {
		if got := r.Find("nummer 1112.22.333", nil); len(got) != 1 || got[0].Norm != "111222333" {
			t.Errorf("%s: %v", r.Class(), got)
		}
	}
	if nl.BSNRecognizer.Class() != llm.ClassSocialSecurity || nl.BSNTaxIDRecognizer.Class() != llm.ClassTaxID {
		t.Error("classes")
	}
}

// TestGating: the Dutch recognisers are the Dutch household's; a household of another or no pack
// does not get them, the layer's default (household unknown) does.
func TestGating(t *testing.T) {
	for _, loc := range []llm.Locality{{Pack: "de", Languages: []string{"de", "en", "ru"}}, {Languages: []string{"en"}}} {
		if got := found("BSN: 111222333 en Paspoortnummer: NX1234AB5", llm.RecognizersFor(loc)); got[llm.ClassSocialSecurity] != 0 ||
			got[llm.ClassTaxID] != 0 {
			t.Errorf("%+v masks the BSN: %v", loc, got)
		}
	}
	if got := found("BSN: 111222333", llm.DefaultRecognizers()); got[llm.ClassSocialSecurity] != 1 {
		t.Errorf("the default set does not mask the BSN: %v", got)
	}
}
