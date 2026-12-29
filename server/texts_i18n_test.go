package server

import (
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The composition root's texts (the share options of the emergency binder and the tax filling
// sheet) read German for a German member, from locales/de.yaml (I4c's root request).
func TestRootTextsInGerman(t *testing.T) {
	if got := texts.Message("emergency_binder_mine_only").Pick(i18n.DE); got != "Notfallordner — nur meins" {
		t.Errorf("de: %q", got)
	}
	if got := texts.Message("tax_filling_sheet").Sprintf(2026).Pick(i18n.DE); got != "Steuern 2026: Ausfüllhilfe" {
		t.Errorf("de: %q", got)
	}
	if got := texts.Message("tax_filling_sheet").Sprintf(2026).Pick(i18n.EN); got != "Tax 2026: filling sheet (Ausfüllhilfe)" {
		t.Errorf("en: %q", got)
	}
}
