package tax

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// beforeT2 are the closed lists of the database CHECKs that migration
// 20270204020000_tax_vocabulary_expand.sql turned into shapes, as they stood on the database
// before it (its Down restores them). The German system accepts exactly these values, so moving the
// check from the database to Go changes nothing for a German household.
var beforeT2 = map[taxsys.Field][]string{
	taxsys.FieldItemCategory: {"35a.handwerker", "35a.haushaltsnah", "35a.minijob", "agb.krankheit", "agb.pflege",
		"ag.unterhalt", "sa.spende", "vors.bu", "vors.gkv_basis_self", "vors.kapital_lv_alt", "vors.kv_refund",
		"vors.kv_zusatz", "vors.pflege_zusatz", "vors.pkv_basis", "vors.ppv_basis", "vors.rente_alt", "vors.ruerup",
		"vors.versicherung", "wk.arbeitsmittel", "wk.fortbildung", "wk.gewerkschaft", "wk.other"},
	taxsys.FieldFindingForm: {"AgB", "AV", "Haushaltsnahe", "KAP", "KAP-INV", "main", "N", "Sonderausgaben", "Unterhalt",
		"Vorsorgeaufwand"},
	taxsys.FieldPersonTaxClass: {"I", "II", "III", "IV", "IV_F", "V", "VI"},
	taxsys.FieldPersonState: {"BW", "BY", "BE", "BB", "HB", "HH", "HE", "MV", "NI", "NW", "RP", "SL", "SN", "ST", "SH",
		"TH"},
	taxsys.FieldPersonChurch: {"none", "ev", "rk", "other"},
	taxsys.FieldPurchaseCategory: {"unclassified", "none", "wk.arbeitsmittel", "wk.fortbildung", "wk.gewerkschaft",
		"wk.other", "sa.spende", "35a.haushaltsnah", "35a.handwerker", "agb.krankheit", "insurance"},
	taxsys.FieldDepreciation: {"immediate", "gwg", "one_year", "linear"},
	taxsys.FieldInsuranceType: {"unknown", "kv_pkv_basis", "pv_ppv", "kv_gkv_voluntary", "kv_zusatz", "pflege_zusatz",
		"reise_kv", "bu", "unfall", "haftpflicht", "tierhalter_hp", "haus_grund_hp", "berufshaftpflicht", "kfz",
		"risiko_lv", "kapital_lv_alt", "rente_alt_kapitalwahl", "rente_alt", "kapital_lv_neu", "ruerup", "riester", "bav",
		"rechtsschutz", "hausrat", "wohngebaeude", "reise", "geraete", "gkv_statutory"},
	// tax_items.kz keeps its CHECK (three digits); form_ref is new and mirrors it for German items.
	taxsys.FieldItemFormRef: {"380", "502", "000", "999"},
	// tax_persons.attrs is new; German person attributes are columns, the object stays empty.
	taxsys.FieldPersonAttrs: {"{}", " {} "},
}

// formerlyRejected are values the closed CHECKs refused: each has the new shape (so the database
// takes it now) and the German system refuses it in Go.
var formerlyRejected = map[taxsys.Field][]string{
	taxsys.FieldItemCategory:     {"wk.bogus", "vors.riester", "nl:zorgkosten.specifiek", "de:wk.arbeitsmittel"},
	taxsys.FieldFindingForm:      {"Bogus", "Anlage-N", "nl:IB", "de:N", "kap"},
	taxsys.FieldPersonTaxClass:   {"VII", "iv", "IVF", "nl:x"},
	taxsys.FieldPersonState:      {"XX", "DE", "nl:NH", "B"},
	taxsys.FieldPersonChurch:     {"jedi", "evangelisch", "nl:none"},
	taxsys.FieldPurchaseCategory: {"wk.bogus", "vors.ruerup", "nl:zorgkosten", "pending"},
	taxsys.FieldDepreciation:     {"degressive", "gwg_pool", "nl:afschrijving"},
	taxsys.FieldInsuranceType:    {"bogus", "kfz_kasko", "nl:zorgverzekering"},
	taxsys.FieldItemFormRef:      {"38", "3800", "N.wk", "nl:box3.bank"},
	taxsys.FieldPersonAttrs:      {`{"ruling": true}`, `{"birth_class": "1960"}`},
}

func TestGermanVocabularyIsTheClosedListOfBefore(t *testing.T) {
	sys := deSystem{}
	for _, f := range taxsys.Fields {
		if len(beforeT2[f]) == 0 || len(formerlyRejected[f]) == 0 {
			t.Errorf("field %s has no cases", f)
		}
		for _, v := range beforeT2[f] {
			if err := taxsys.ValidateValue(sys, f, v); err != nil {
				t.Errorf("%s %q, accepted before T2: %v", f, v, err)
			}
		}
		for _, v := range formerlyRejected[f] {
			if err := taxsys.CheckShape(f, v); err != nil {
				t.Errorf("%s %q should have the new shape (the database takes it now): %v", f, v, err)
			}
			if err := taxsys.ValidateValue(sys, f, v); !errors.Is(err, taxsys.ErrInvalidValue) {
				t.Errorf("%s %q, refused before T2: Validate = %v", f, v, err)
			}
			if err := checkValue(f, v); !errors.Is(err, ErrInvalid) || !errors.Is(err, taxsys.ErrInvalidValue) {
				t.Errorf("%s %q: checkValue = %v, want ErrInvalid", f, v, err)
			}
		}
	}
	if err := (deSystem{}).Validate("item.colour", "red"); !errors.Is(err, taxsys.ErrInvalidValue) {
		t.Errorf("unknown field: %v", err)
	}
}

// The Go lists the German system validates with are the package's own vocabularies: a category,
// form or insurance type added to the code is accepted without a migration.
func TestGermanVocabularyFollowsTheCode(t *testing.T) {
	for _, c := range storedCategories {
		if err := checkValue(taxsys.FieldItemCategory, string(c)); err != nil {
			t.Errorf("category %s: %v", c, err)
		}
	}
	for _, c := range Categories {
		if !slices.Contains(storedCategories, c) {
			t.Errorf("category %s of the manual entry is not stored", c)
		}
	}
	for _, f := range storedForms {
		if err := checkValue(taxsys.FieldFindingForm, string(f)); err != nil {
			t.Errorf("form %s: %v", f, err)
		}
	}
	for _, it := range InsuranceTypes {
		if err := checkValue(taxsys.FieldInsuranceType, it); err != nil {
			t.Errorf("insurance type %s: %v", it, err)
		}
	}
	for _, c := range LineCategories {
		if err := checkValue(taxsys.FieldPurchaseCategory, string(c)); err != nil {
			t.Errorf("line category %s: %v", c, err)
		}
	}
	if n, want := len(storedCategories), len(beforeT2[taxsys.FieldItemCategory]); n != want {
		t.Errorf("%d stored categories, the CHECK had %d", n, want)
	}
	if n, want := len(storedForms), len(beforeT2[taxsys.FieldFindingForm]); n != want {
		t.Errorf("%d stored forms, the CHECK had %d", n, want)
	}
	if n, want := len(InsuranceTypes), len(beforeT2[taxsys.FieldInsuranceType]); n != want {
		t.Errorf("%d insurance types, the CHECK had %d", n, want)
	}
}

// Every SQL statement of the core that names a rule id or an origin names the stored form, the only
// one since the contract release (ADR 0006 §3 step 3, T10): a literal origin is qualified
// ('rule:de:R036'), and a rule id or origin parameter goes through storedRules or storedOrigins (= ANY),
// never compared directly with a value the engine holds local.
func TestStoreSQLNamesTheStoredForm(t *testing.T) {
	files, err := filepath.Glob("store*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("store files: %v %v", files, err)
	}
	literal := regexp.MustCompile(`'rule:(R[0-9]{3})'`)
	written := regexp.MustCompile(`SET origin = '([^']*)'`)
	param := regexp.MustCompile(`\b(rule_id|origin)\s*(=|<>|!=)\s*\$[0-9]`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		s := string(src)
		for _, m := range literal.FindAllString(s, -1) {
			t.Errorf("%s: %s names the bare form, which no row has since the contract", name, m)
		}
		for _, m := range written.FindAllStringSubmatch(s, -1) {
			if !strings.HasPrefix(m[1], "rule:"+ruleNS+":") {
				t.Errorf("%s: SET origin = '%s' writes an origin that is not qualified", name, m[1])
			}
		}
		for _, m := range param.FindAllString(s, -1) {
			t.Errorf("%s: %q compares a parameter directly; use = ANY(storedRules(...)) or storedOrigins", name, m)
		}
	}
}
