package server

import (
	"testing"

	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/permits"
)

// The binder lists permit documents as candidates, so every permit kind needs a doc_type
// label in every binder locale; otherwise a raw kind reaches the page.
func TestEmergencyBinderLabelsEveryPermitKind(t *testing.T) {
	for _, lang := range emergency.BinderLangs {
		for _, kind := range permits.Kinds {
			if emergency.BinderDocTypeLabel(lang, string(kind)) == "" {
				t.Errorf("%s: no label for permit kind %q", lang, kind)
			}
		}
	}
}
