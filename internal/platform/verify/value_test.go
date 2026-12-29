package verify

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type inner struct {
	Label string
	Kz    string
}

type withTags struct {
	Kind  string `json:"kind"`
	Skip  string `json:"-"`
	Dash  string `json:"-,"`
	Empty string `json:",omitempty"`
}

type marshalsItself struct{ v int }

func (m marshalsItself) MarshalJSON() ([]byte, error) { return []byte(`{"z":1,"a":[true,null]}`), nil }

type textual struct{ s string }

func (t *textual) MarshalText() ([]byte, error) { return []byte("text:" + t.s), nil }

type outer struct {
	inner
	UserID      uuid.UUID
	ZvE         decimal.Decimal
	MarginalTax decimal.NullDecimal
	When        time.Time
	Never       time.Time
	Due         *time.Time
	Missing     *inner
	Rows        []inner
	NilRows     []inner
	ByYear      map[int]string
	NilMap      map[string]int
	Tags        withTags
	Self        marshalsItself
	Text        textual
	Ratio       float64
	Count       uint8
	Raw         json.RawMessage
	Blob        []byte
	Fn          func()
	CreatedAt   time.Time
	UpdatedAt   *time.Time
	Email       string
	Label       string // wins over inner.Label
	private     int
}

func TestValue(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 7, 31, 14, 30, 0, 0, berlin)
	id := uuid.MustParse("6f1c2a52-5c1e-4c8e-9a6e-0d6d3c1b2a10")
	v := outer{inner: inner{Label: "inner", Kz: "110"}, UserID: id, ZvE: decimal.RequireFromString("1234.50"),
		When: when, Due: &when, Rows: []inner{{Label: "a"}}, ByYear: map[int]string{2026: "x", 2025: "y"},
		Tags: withTags{Kind: "law", Skip: "no", Dash: "yes"}, Text: textual{s: "t"}, Ratio: 0.42, Count: 7,
		Raw: json.RawMessage(`{"b": 2.50}`), Blob: []byte("hi"), CreatedAt: when, UpdatedAt: &when, Email: "a@example.com",
		Label: "outer", private: 1}
	got := Value(v, Omit("email"))
	var buf bytes.Buffer
	if err := Encode(&buf, got); err != nil {
		t.Fatal(err)
	}
	want := `{
  "blob": "aGk=",
  "by_year": {
    "2025": "y",
    "2026": "x"
  },
  "count": 7,
  "due": "2026-07-31T12:30:00Z",
  "kz": "110",
  "label": "outer",
  "marginal_tax": null,
  "missing": null,
  "never": null,
  "nil_map": {},
  "nil_rows": [],
  "ratio": 0.42,
  "raw": {
    "b": 2.50
  },
  "rows": [
    {
      "kz": "",
      "label": "a"
    }
  ],
  "self": {
    "a": [
      true,
      null
    ],
    "z": 1
  },
  "tags": {
    "-": "yes",
    "empty": "",
    "kind": "law"
  },
  "text": "text:t",
  "user_id": "6f1c2a52-5c1e-4c8e-9a6e-0d6d3c1b2a10",
  "when": "2026-07-31T12:30:00Z",
  "zv_e": "1234.5"
}
`
	if buf.String() != want {
		t.Errorf("Encode(Value(...)) =\n%s\nwant\n%s", buf.String(), want)
	}
	// Idempotent: the tree converts to itself, so encoding it again gives the same bytes.
	var again bytes.Buffer
	if err := Encode(&again, Value(got)); err != nil {
		t.Fatal(err)
	}
	if again.String() != want {
		t.Errorf("not idempotent:\n%s", again.String())
	}
	// A tree read back from the JSON is the same tree.
	back, err := Read(strings.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	if d := Diff(got, back); len(d) != 0 {
		t.Errorf("read back differs: %+v", d)
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{
		"UserID": "user_id", "HTTPAddr": "http_addr", "ZvE": "zv_e", "ESt": "e_st", "KiSt": "ki_st",
		"Credit35a": "credit35a", "RVEmployer": "rv_employer", "Kz": "kz", "ID": "id", "PayslipMonths": "payslip_months",
		"VP": "vp", "IBAN": "iban",
	} {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
}

// Decimals with the same value encode the same, whatever their scale.
func TestValueDecimalScale(t *testing.T) {
	a := Value(map[string]any{"x": decimal.RequireFromString("100.00"), "y": decimal.RequireFromString("-0.10")})
	b := Value(map[string]any{"x": decimal.NewFromInt(100), "y": decimal.RequireFromString("-0.1")})
	if d := Diff(a, b); len(d) != 0 {
		t.Errorf("diff = %+v", d)
	}
	if got := a.(map[string]any)["x"]; got != "100" {
		t.Errorf("100.00 = %v", got)
	}
}

func TestValueCycleBounded(t *testing.T) {
	type node struct{ Next any }
	n := &node{}
	n.Next = n
	var buf bytes.Buffer
	if err := Encode(&buf, n); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "nested too deep") {
		t.Errorf("a cycle is not cut off:\n%.200s", buf.String())
	}
}
