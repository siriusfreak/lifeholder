package tax

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The German vocabularies of the opened value sets (ADR 0006 §6, ADR 0002 §3). Until T2 the
// database CHECKs held these lists; now the columns keep only a shape (migration
// 20270204020000_tax_vocabulary_expand.sql) and the German system validates the values in Go, with
// exactly the lists the CHECKs had, so what the database refused before is refused here before it is
// written (vocab_test.go pins the lists).

// storedCategories are the item categories a German item may carry: the ones a person enters
// (Categories) and the ones only rules write (Krankheitskosten, the Pflege-Pauschbetrag, Unterhalt).
var storedCategories = append(slices.Clone(Categories), CatKrankheit, CatPflege, CatUnterhalt)

// storedForms are the Anlagen a German finding may be filed under (tax_findings.form): the ones of
// the overview (Forms) and the Anlagen of the außergewöhnliche Belastungen and of Unterhalt.
var storedForms = append(slices.Clone(Forms), FormAGB, FormUnterhalt)

// Churches are the church-tax memberships.
var Churches = []Church{ChurchNone, ChurchEv, ChurchRk, ChurchOther}

// Depreciations are the depreciation methods of an accepted purchase line.
var Depreciations = []string{DeprImmediate, DeprGWG, DeprOneYear, DeprLinear}

// kzShape is a Kennzahl: three digits (tax_items.kz, whose CHECK stays).
var kzShape = regexp.MustCompile(`^[0-9]{3}$`)

// Validate implements taxsys.System: the German values of each opened value set. German person
// attributes are columns of their own (tax class, church, state), so a German person's attrs are
// the empty object.
func (deSystem) Validate(f taxsys.Field, value string) error {
	ok := false
	switch f {
	case taxsys.FieldItemCategory:
		ok = slices.Contains(storedCategories, Category(value))
	case taxsys.FieldItemFormRef:
		ok = kzShape.MatchString(value)
	case taxsys.FieldFindingForm:
		ok = slices.Contains(storedForms, Form(value))
	case taxsys.FieldPersonTaxClass:
		ok = slices.Contains(TaxClasses, value)
	case taxsys.FieldPersonState:
		ok = slices.Contains(States, value)
	case taxsys.FieldPersonChurch:
		ok = slices.Contains(Churches, Church(value))
	case taxsys.FieldPersonAttrs:
		obj, err := taxsys.SettingsObject([]byte(value))
		ok = err == nil && len(obj) == 0
	case taxsys.FieldPurchaseCategory:
		ok = LineCategory(value).Valid()
	case taxsys.FieldDepreciation:
		ok = slices.Contains(Depreciations, value)
	case taxsys.FieldInsuranceType:
		ok = ValidInsuranceType(value)
	}
	if !ok {
		return taxsys.Unknown(f, value)
	}
	return nil
}

// writeSystem is the tax system whose vocabularies the store's writes are checked against: the
// German one, the only system (as newYearJurisdiction). A second system passes the system of the
// row's year (or the household's country, for the registers that have no year) here.
var writeSystem taxsys.System = deSystem{}

// checkValue is the check before a write of an opened value set (taxsys.ValidateValue): the column's
// shape and the system's list. Its error is ErrInvalid, so the API answers invalid_argument.
func checkValue(f taxsys.Field, value string) error {
	if err := taxsys.ValidateValue(writeSystem, f, value); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// checkValues is checkValue over several values; the first failure wins. An empty optional value
// ("" = NULL: no tax class or state yet, no Kennzahl) is not checked.
func checkValues(vs ...fieldValue) error {
	for _, v := range vs {
		if v.value == "" && v.optional {
			continue
		}
		if err := checkValue(v.field, v.value); err != nil {
			return err
		}
	}
	return nil
}

// fieldValue is one value for checkValues.
type fieldValue struct {
	field    taxsys.Field
	value    string
	optional bool
}
