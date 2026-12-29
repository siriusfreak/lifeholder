package export

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// cell is one value written twice: the CSV text (for spreadsheets: decimal comma in de/ru, dates
// ISO 8601) and the JSON value (exact: money and numbers as decimal strings, null when unknown).
type cell struct {
	csv  string
	json any
}

var null = cell{csv: "", json: nil}

// formatCell converts a source value for its column type. Unknown Go types are a programming error of
// the source and fail the table (tests cover every adapter).
func formatCell(v any, t ColType, lang string) (cell, error) {
	switch x := v.(type) {
	case nil:
		if t == TypeList {
			return cell{csv: "", json: []string{}}, nil
		}
		return null, nil
	case *string:
		if x == nil {
			return null, nil
		}
		return formatCell(*x, t, lang)
	case *time.Time:
		if x == nil {
			return null, nil
		}
		return formatCell(*x, t, lang)
	case *decimal.Decimal:
		if x == nil {
			return null, nil
		}
		return formatCell(*x, t, lang)
	case *float64:
		if x == nil {
			return null, nil
		}
		return formatCell(*x, t, lang)
	case *int:
		if x == nil {
			return null, nil
		}
		return formatCell(*x, t, lang)
	case *uuid.UUID:
		if x == nil || *x == uuid.Nil {
			return null, nil
		}
		return formatCell(*x, t, lang)
	}
	switch t {
	case TypeText:
		s, ok := v.(string)
		if !ok {
			// Named string types of the modules (a category key, a status) are plain text.
			if rv := reflect.ValueOf(v); rv.Kind() == reflect.String {
				s, ok = rv.String(), true
			}
		}
		if !ok {
			return cell{}, fmt.Errorf("export: %T in a text column", v)
		}
		return cell{csv: safeText(s), json: s}, nil
	case TypeDate, TypeDateTime:
		tm, ok := v.(time.Time)
		if !ok {
			return cell{}, fmt.Errorf("export: %T in a date column", v)
		}
		if tm.IsZero() {
			return null, nil
		}
		s := tm.Format("2006-01-02")
		if t == TypeDateTime {
			s = tm.UTC().Format(time.RFC3339)
		}
		return cell{csv: s, json: s}, nil
	case TypeMoney, TypeNumber:
		var d decimal.Decimal
		switch n := v.(type) {
		case decimal.Decimal:
			d = n
		case float64:
			d = decimal.NewFromFloat(n)
		case int:
			d = decimal.NewFromInt(int64(n))
		default:
			return cell{}, fmt.Errorf("export: %T in a number column", v)
		}
		s := d.String()
		if t == TypeMoney {
			s = d.StringFixed(2)
		}
		return cell{csv: localDecimal(s, lang), json: s}, nil
	case TypeInt:
		var n int64
		switch i := v.(type) {
		case int:
			n = int64(i)
		case int64:
			n = i
		case int32:
			n = int64(i)
		default:
			return cell{}, fmt.Errorf("export: %T in an integer column", v)
		}
		return cell{csv: strconv.FormatInt(n, 10), json: n}, nil
	case TypeBool:
		b, ok := v.(bool)
		if !ok {
			return cell{}, fmt.Errorf("export: %T in a boolean column", v)
		}
		return cell{csv: boolText(b, lang), json: b}, nil
	case TypeID:
		id, ok := v.(uuid.UUID)
		if !ok {
			return cell{}, fmt.Errorf("export: %T in an id column", v)
		}
		if id == uuid.Nil {
			return null, nil
		}
		return cell{csv: id.String(), json: id.String()}, nil
	case TypeList:
		xs, ok := v.([]string)
		if !ok {
			return cell{}, fmt.Errorf("export: %T in a list column", v)
		}
		if xs == nil {
			xs = []string{}
		}
		return cell{csv: safeText(strings.Join(xs, ", ")), json: xs}, nil
	}
	return cell{}, fmt.Errorf("export: unknown column type %q", t)
}

// safeText keeps a spreadsheet from running a cell as a formula (CSV injection): a text starting with
// = + - @ or a control character gets a leading apostrophe. JSON keeps the text as it is.
func safeText(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n':
		return "'" + s
	}
	return s
}

// localDecimal writes the decimal separator of the archive language for the CSV (German and Russian
// spreadsheets read «12,50»; JSON keeps «12.50»).
func localDecimal(s, lang string) string {
	if lang == "en" {
		return s
	}
	return strings.Replace(s, ".", ",", 1)
}

func boolText(b bool, lang string) string {
	key := "cell.no"
	if b {
		key = "cell.yes"
	}
	return archive.ForChain(langChain(lang)).T(key, nil)
}

// jsonRow writes one record as a JSON object with the columns in their declared order.
func jsonRow(cols []Column, cells []cell) ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, c := range cols {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(c.Key)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(cells[i].json)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}
