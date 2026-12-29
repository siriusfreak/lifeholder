package taxsys

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

func TestMergeSettings(t *testing.T) {
	for _, c := range []struct {
		settings, choice, want string
	}{
		{"", "", `{}`},
		{`{}`, `{"assessment":"joint"}`, `{"assessment":"joint"}`},
		{`{"assessment":"auto","with_advisor":true}`, `{"assessment":"separate"}`, `{"assessment":"separate","with_advisor":true}`},
		{`{"b":1,"a":{"x":1}}`, `{"a":{"y":2}}`, `{"a":{"y":2},"b":1}`}, // top-level keys replace, sorted
		{`{"allocation":{"nl:box3":0.5}}`, `null`, `{"allocation":{"nl:box3":0.5}}`},
	} {
		got, err := MergeSettings(json.RawMessage(c.settings), json.RawMessage(c.choice))
		if err != nil || string(got) != c.want {
			t.Errorf("MergeSettings(%s, %s) = %s, %v; want %s", c.settings, c.choice, got, err, c.want)
		}
	}
	for _, bad := range []string{`[]`, `"joint"`, `1`, `{`} {
		if _, err := MergeSettings(json.RawMessage(bad), nil); !errors.Is(err, ErrSettings) {
			t.Errorf("settings %s: err = %v", bad, err)
		}
		if _, err := MergeSettings(nil, json.RawMessage(bad)); !errors.Is(err, ErrSettings) {
			t.Errorf("choice %s: err = %v", bad, err)
		}
	}
}

func TestJurisdictionAndNamespace(t *testing.T) {
	for code, ok := range map[string]bool{"DE": true, "NL": true, "de": false, "DEU": false, "": false, "D1": false} {
		if ValidJurisdiction(code) != ok {
			t.Errorf("ValidJurisdiction(%q) = %v", code, !ok)
		}
	}
	if Namespace("DE") != "de" || Namespace("NL") != "nl" {
		t.Errorf("namespaces %q %q", Namespace("DE"), Namespace("NL"))
	}
	for s, ok := range map[ParamState]bool{ParamsProposal: true, ParamsProvisional: true, ParamsFinal: true, "": false, "draft": false} {
		if s.Valid() != ok {
			t.Errorf("ParamState(%q).Valid() = %v", s, !ok)
		}
	}
}

// fake is the smallest System: two years, two variants.
type fake struct{}

var _ System = fake{}

func (fake) Jurisdiction() string { return "XX" }
func (fake) Years() []YearParams {
	return []YearParams{{Year: 2025, Version: "xx-1", State: ParamsFinal}, {Year: 2026, Version: "xx-2", State: ParamsProvisional}}
}
func (fake) Evaluate(context.Context, Snapshot) (Evaluation, error) {
	return Evaluation{Result: fakeResult{}}, nil
}
func (fake) Estimate(context.Context, Snapshot, Scenario) (Result, error)    { return fakeResult{}, nil }
func (fake) Deadlines(int, json.RawMessage, region.DeadlineRules) []Deadline { return nil }
func (fake) Prepayments(int, []Notice, region.DeadlineRules) []Instalment    { return nil }
func (fake) Validate(f Field, v string) error {
	if v == "xx:known" || f == FieldPersonAttrs {
		return nil
	}
	return Unknown(f, v)
}

type fakeResult struct{}

func (fakeResult) Variants() []Variant {
	return []Variant{{Key: "xx:a", Total: decimal.NewFromInt(1)}, {Key: "xx:b"}}
}
func (r fakeResult) Chosen(json.RawMessage) Variant { return r.Variants()[0] }

func TestYearOfAndVariantByKey(t *testing.T) {
	if y, ok := YearOf(fake{}, 2026); !ok || y.Version != "xx-2" || y.State != ParamsProvisional {
		t.Errorf("YearOf(2026) = %+v, %v", y, ok)
	}
	if _, ok := YearOf(fake{}, 2024); ok {
		t.Error("YearOf(2024) found a year the system does not have")
	}
	if v, ok := VariantByKey(fakeResult{}, "xx:b"); !ok || v.Key != "xx:b" {
		t.Errorf("VariantByKey(xx:b) = %+v, %v", v, ok)
	}
	if _, ok := VariantByKey(fakeResult{}, "xx:c"); ok {
		t.Error("VariantByKey found a missing key")
	}
}
