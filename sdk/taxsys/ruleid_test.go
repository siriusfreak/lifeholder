package taxsys

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeRuleID(t *testing.T) {
	for id, want := range map[string]string{
		"R010":              "R010",
		"de:R010":           "R010",
		"nl:ALLOC01":        "nl:ALLOC01", // another system's rule keeps its namespace
		"core:PARAMS_FINAL": "core:PARAMS_FINAL",
		"":                  "",
	} {
		if got := NormalizeRuleID("de", id); got != want {
			t.Errorf("NormalizeRuleID(de, %q) = %q, want %q", id, got, want)
		}
	}
	if got := NormalizeRuleID("", "de:R010"); got != "de:R010" {
		t.Errorf("no namespace: %q", got)
	}
	for id, want := range map[string]string{"R010": "de:R010", "de:R010": "de:R010", "core:X": "core:X", "": ""} {
		if got := QualifyRuleID("de", id); got != want {
			t.Errorf("QualifyRuleID(de, %q) = %q, want %q", id, got, want)
		}
	}
}

func TestRuleIDForms(t *testing.T) {
	for _, c := range []struct {
		ids  []string
		want []string
	}{
		{[]string{"R010"}, []string{"R010", "de:R010"}},
		{[]string{"de:R010"}, []string{"R010", "de:R010"}},
		{[]string{"R010", "de:R010", "R011"}, []string{"R010", "de:R010", "R011", "de:R011"}},
		{[]string{"core:X"}, []string{"core:X"}},
		{nil, []string{}},
	} {
		if got := RuleIDForms("de", c.ids...); !slices.Equal(got, c.want) {
			t.Errorf("RuleIDForms(%v) = %v, want %v", c.ids, got, c.want)
		}
	}
	if got := OriginForms("de", "rule:R013", "manual", "rule:de:R036"); !slices.Equal(got,
		[]string{"rule:R013", "rule:de:R013", "manual", "rule:R036", "rule:de:R036"}) {
		t.Errorf("OriginForms = %v", got)
	}
	for o, want := range map[string]string{"rule:de:R013": "rule:R013", "rule:R013": "rule:R013", "manual": "manual",
		"rule:nl:X1": "rule:nl:X1"} {
		if got := NormalizeOrigin("de", o); got != want {
			t.Errorf("NormalizeOrigin(%q) = %q, want %q", o, got, want)
		}
	}
	for o, want := range map[string]string{"rule:R013": "rule:de:R013", "rule:de:R013": "rule:de:R013", "manual": "manual",
		"rule:nl:X1": "rule:nl:X1", "rule:core:PARAMS_FINAL": "rule:core:PARAMS_FINAL"} {
		if got := QualifyOrigin("de", o); got != want {
			t.Errorf("QualifyOrigin(%q) = %q, want %q", o, got, want)
		}
	}
	// The qualified forms have the shape the database accepts since the contract; the bare ones not.
	for _, f := range RuleIDForms("de", "R010", "R133") {
		if ValidRuleID(f) != strings.HasPrefix(f, "de:") {
			t.Errorf("ValidRuleID(%q) = %v", f, ValidRuleID(f))
		}
	}
	for o, want := range map[string]string{"rule:R013": "rule:de:R013", "rule:de:R013": "rule:de:R013", "manual": "manual",
		"rule:nl:X1": "rule:nl:X1", "": ""} {
		if got := CanonicalOrigin(o); got != want {
			t.Errorf("CanonicalOrigin(%q) = %q, want %q", o, got, want)
		}
	}
}

// CanonicalRuleID gives a bare id, a German rule's, its namespace and leaves everything else: the
// qualified ids of any system and the instruction cites of a plan.
func TestCanonicalRuleID(t *testing.T) {
	for id, want := range map[string]string{
		"R010":                    "de:R010",
		"R133":                    "de:R133",
		"de:R010":                 "de:R010",
		"nl:ALLOC01":              "nl:ALLOC01",
		"core:PARAMS_FINAL":       "core:PARAMS_FINAL",
		"tax_purchase_class.v1@3": "tax_purchase_class.v1@3",
		"R10":                     "R10",
		"R0100":                   "R0100",
		"r010":                    "r010",
		" R010":                   " R010",
		"":                        "",
	} {
		if got := CanonicalRuleID(id); got != want {
			t.Errorf("CanonicalRuleID(%q) = %q, want %q", id, got, want)
		}
	}
	if got := CanonicalRuleID("R010"); got != QualifyRuleID(LegacyNamespace, "R010") || !ValidRuleID(got) {
		t.Errorf("CanonicalRuleID(R010) = %q", got)
	}
}

func TestValidRuleID(t *testing.T) {
	for id, ok := range map[string]bool{
		"R010": false, "de:R010": true, "nl:ALLOC01": true, "core:PARAMS_FINAL": true, "de:R010.v2": true,
		"R10": false, "r010": false, "R0100": false, "DE:R010": false, "de:": false, "de:_x": false,
		"toolongns:R010": false, "de:" + strings.Repeat("x", 41): false, "": false,
	} {
		if ValidRuleID(id) != ok {
			t.Errorf("ValidRuleID(%q) = %v, want %v", id, !ok, ok)
		}
	}
}

// The shapes keep every value the closed CHECKs of before accepted (migration
// 20270204020000_tax_vocabulary_expand.sql), take a namespaced pack value and refuse what the column
// must never hold.
func TestCheckShape(t *testing.T) {
	ok := map[Field][]string{
		FieldItemCategory:     {"wk.arbeitsmittel", "35a.handwerker", "ag.unterhalt", "vors.gkv_basis_self", "nl:zorgkosten.specifiek"},
		FieldItemFormRef:      {"380", "N.wk", "nl:box3.bank"},
		FieldFindingForm:      {"main", "N", "KAP-INV", "AgB", "Vorsorgeaufwand", "nl:IB"},
		FieldPersonTaxClass:   {"I", "IV_F", "VI", "nl:x"},
		FieldPersonState:      {"BE", "TH", "nl:NH"},
		FieldPersonChurch:     {"none", "ev", "rk", "other", "nl:none"},
		FieldPersonAttrs:      {"{}", `{"ruling": true}`, " { } "},
		FieldPurchaseCategory: {"unclassified", "none", "insurance", "wk.arbeitsmittel", "agb.krankheit", "nl:zorgkosten"},
		FieldDepreciation:     {"immediate", "gwg", "one_year", "linear", "nl:afschrijving"},
		FieldInsuranceType:    {"unknown", "kv_pkv_basis", "rente_alt_kapitalwahl", "nl:zorgverzekering"},
	}
	bad := map[Field][]string{
		FieldItemCategory:     {"", "wk", "WK.arbeitsmittel", "nl:zorgkosten", "x.y" + strings.Repeat("z", 60), "wk.a b", "nld:x.y"},
		FieldItemFormRef:      {"", " 380", strings.Repeat("1", 61), "-x"},
		FieldFindingForm:      {"", "-N", "N O", strings.Repeat("N", 41)},
		FieldPersonTaxClass:   {"", "IV F", strings.Repeat("I", 21)},
		FieldPersonState:      {"", "be", "BERL", "DE-BE"},
		FieldPersonChurch:     {"", "EV", "röm"},
		FieldPersonAttrs:      {"", "[]", "null", "1", "{"},
		FieldPurchaseCategory: {"", "wk.", ".x", "Insurance"},
		FieldDepreciation:     {"", "GWG", "one year"},
		FieldInsuranceType:    {"", "BU", "kv pkv"},
	}
	for _, f := range Fields {
		if len(ok[f]) == 0 || len(bad[f]) == 0 {
			t.Errorf("field %s has no cases", f)
		}
		for _, v := range ok[f] {
			if err := CheckShape(f, v); err != nil {
				t.Errorf("CheckShape(%s, %q) = %v", f, v, err)
			}
		}
		for _, v := range bad[f] {
			if err := CheckShape(f, v); !errors.Is(err, ErrInvalidValue) {
				t.Errorf("CheckShape(%s, %q) = %v, want ErrInvalidValue", f, v, err)
			}
		}
	}
	if err := CheckShape("item.colour", "red"); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("unknown field: %v", err)
	}
}

func TestValidateValue(t *testing.T) {
	if err := ValidateValue(fake{}, FieldItemCategory, "xx:known"); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("a value outside the shape passes because the system knows it: %v", err) // no dot: not a category
	}
	if err := ValidateValue(fake{}, FieldDepreciation, "xx:known"); err != nil {
		t.Errorf("known value: %v", err)
	}
	if err := ValidateValue(fake{}, FieldDepreciation, "gwg"); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("a value the system does not know: %v", err)
	}
}
