package emergency

import "testing"

// Every locale of the binder labels the same keys. (That every permit kind has a doc_type
// label is checked in server, which may import both modules.)
func TestBinderDictCoversLocales(t *testing.T) {
	ru := binderDict["ru"]
	if len(binderDict) != len(BinderLangs) {
		t.Errorf("binderDict has %d locales, BinderLangs %d", len(binderDict), len(BinderLangs))
	}
	for _, lang := range BinderLangs {
		dict, ok := binderDict[lang]
		if !ok {
			t.Errorf("no binder texts for %s", lang)
			continue
		}
		for k := range ru {
			if _, ok := dict[k]; !ok {
				t.Errorf("%s: missing %q", lang, k)
			}
		}
		for k := range dict {
			if _, ok := ru[k]; !ok {
				t.Errorf("%s: %q not in ru", lang, k)
			}
		}
	}
}
