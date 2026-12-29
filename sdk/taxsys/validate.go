package taxsys

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Field names a value set of the tax tables whose database CHECK keeps only a shape (ADR 0006 §6,
// ADR 0002 §3): the tax system that owns the row says which values it knows (System.Validate). A
// value without a namespace is the German system's (stored before packs existed); a pack's own values
// are written "<namespace>:<key>" ("nl:zorgkosten.specifiek").
type Field string

const (
	FieldItemCategory     Field = "item.category"              // tax_items.category
	FieldItemFormRef      Field = "item.form_ref"              // tax_items.form_ref (DE: the Kennzahl, also in kz)
	FieldFindingForm      Field = "finding.form"               // tax_findings.form
	FieldPersonTaxClass   Field = "person.tax_class"           // tax_persons.tax_class
	FieldPersonState      Field = "person.state"               // tax_persons.state
	FieldPersonChurch     Field = "person.church"              // tax_persons.church
	FieldPersonAttrs      Field = "person.attrs"               // tax_persons.attrs, a JSON object
	FieldPurchaseCategory Field = "purchase_line.category"     // tax_purchase_lines.category
	FieldDepreciation     Field = "purchase_line.depreciation" // tax_purchase_lines.depreciation
	FieldInsuranceType    Field = "insurance.type"             // tax_insurances.ins_type
)

// Fields lists every field, in declaration order.
var Fields = []Field{FieldItemCategory, FieldItemFormRef, FieldFindingForm, FieldPersonTaxClass, FieldPersonState,
	FieldPersonChurch, FieldPersonAttrs, FieldPurchaseCategory, FieldDepreciation, FieldInsuranceType}

// ErrInvalidValue reports a value a tax system does not know for a field, or one outside the field's
// database shape. The engine maps it to its invalid-argument error.
var ErrInvalidValue = errors.New("taxsys: invalid value")

// shapes are the database CHECKs of the fields (migrations/20270204020000_tax_vocabulary_expand.sql);
// FieldPersonAttrs is checked as a JSON object instead.
var shapes = map[Field]*regexp.Regexp{
	FieldItemCategory:     regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_]+(\.[a-z0-9_]+)+$`),
	FieldItemFormRef:      regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._/-]{0,59}$`),
	FieldFindingForm:      regexp.MustCompile(`^([a-z]{2}:)?[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`),
	FieldPersonTaxClass:   regexp.MustCompile(`^([a-z]{2}:)?[A-Za-z0-9_]{1,20}$`),
	FieldPersonState:      regexp.MustCompile(`^([a-z]{2}:)?[A-Z0-9]{1,3}$`),
	FieldPersonChurch:     regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_]{1,40}$`),
	FieldPurchaseCategory: regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_]+(\.[a-z0-9_]+)*$`),
	FieldDepreciation:     regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_]{1,40}$`),
	FieldInsuranceType:    regexp.MustCompile(`^([a-z]{2}:)?[a-z0-9_]{1,40}$`),
}

// maxLen bounds the fields whose shape does not (the categories' CHECKs add length ≤ 60).
var maxLen = map[Field]int{FieldItemCategory: 60, FieldPurchaseCategory: 60}

// CheckShape reports a value the database would refuse for f (ErrInvalidValue). Validate of every
// system implies it; the engine calls both, so no system can accept what the column cannot hold.
func CheckShape(f Field, value string) error {
	if f == FieldPersonAttrs {
		if !jsonObject([]byte(value)) {
			return fmt.Errorf("%w: %s must be a JSON object", ErrInvalidValue, f)
		}
		return nil
	}
	re, ok := shapes[f]
	if !ok {
		return fmt.Errorf("%w: unknown field %q", ErrInvalidValue, f)
	}
	if n, ok := maxLen[f]; (ok && len(value) > n) || !re.MatchString(value) {
		return fmt.Errorf("%w: %s %q", ErrInvalidValue, f, value)
	}
	return nil
}

// Unknown is the error a system returns for a value of the right shape it does not know.
func Unknown(f Field, value string) error {
	return fmt.Errorf("%w: %s %q is not a value of this tax system", ErrInvalidValue, f, value)
}

// ValidateValue is what the engine checks before it writes value into f's column: the database shape,
// then the system's own list.
func ValidateValue(s System, f Field, value string) error {
	if err := CheckShape(f, value); err != nil {
		return err
	}
	return s.Validate(f, value)
}

// jsonObject reports whether b is a JSON object.
func jsonObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' {
		return false
	}
	var m map[string]json.RawMessage
	return json.Unmarshal(b, &m) == nil
}
