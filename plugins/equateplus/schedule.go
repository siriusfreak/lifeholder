package equateplus

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// The owner's unvested RSU schedule (§9.75): EquatePlus «Upcoming asset availability»
// (UPCOMING_ASSET_AVAILABILITY.csv) lists every future vest — Plan, Available from («15 Feb 2027»,
// «15 Sept 2027»), Instrument type, Quantity, Current value, Current value (unit) — as the plan
// valued it when the file was made. invest replaces the owner's schedule with it on every import.

// maxUpcomingRows bounds a schedule.
const maxUpcomingRows = 500

var upcomingColumns = map[string]string{"plan": "plan", "available from": "date", "instrument type": "type",
	"quantity": "qty", "current value": "value", "current value (unit)": "unit"}

// IsSchedule reports whether data is an «Upcoming asset availability» download.
func IsSchedule(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	line, _, _ := bytes.Cut(data, []byte("\n"))
	l := strings.ToLower(string(line))
	return strings.Contains(l, "available from") && strings.Contains(l, "quantity")
}

// ReadSchedule reads the schedule of future vests.
func ReadSchedule(data []byte) ([]invest.UpcomingVest, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: not UTF-8 text", invest.ErrBadFile)
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
	}
	col := map[string]int{}
	for i, h := range header {
		if k, ok := upcomingColumns[strings.ToLower(strings.Join(strings.Fields(h), " "))]; ok {
			col[k] = i
		}
	}
	if _, ok := col["date"]; !ok {
		return nil, fmt.Errorf("%w: not an upcoming asset availability download", invest.ErrBadFile)
	}
	if _, ok := col["qty"]; !ok {
		return nil, fmt.Errorf("%w: no quantity column", invest.ErrBadFile)
	}
	var out []invest.UpcomingVest
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", invest.ErrBadFile, err)
		}
		if blankRecord(rec) {
			continue
		}
		get := func(k string) string {
			if i, ok := col[k]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		day, ok := parseEQPDate(get("date"))
		if !ok {
			return nil, fmt.Errorf("%w: date %q", invest.ErrBadFile, get("date"))
		}
		qty, ok := allocNumber(get("qty"))
		if !ok || !qty.IsPositive() {
			return nil, fmt.Errorf("%w: quantity %q", invest.ErrBadFile, get("qty"))
		}
		v := invest.UpcomingVest{Plan: truncate(get("plan"), 100), InstrumentType: truncate(get("type"), 100), Date: day, Shares: qty}
		if s := get("value"); s != "" {
			val, ok := allocNumber(s)
			if !ok || val.IsNegative() {
				return nil, fmt.Errorf("%w: value %q", invest.ErrBadFile, s)
			}
			v.FileValue = &val
			v.FileCurrency = firstNonEmpty(eqpCurrency(get("unit")), eqpCurrencyOf(get("unit")), eqpCurrencyOf(s))
			if v.FileCurrency == "" {
				v.FileValue = nil // a value in an unknown currency says nothing
			}
		}
		out = append(out, v)
		if len(out) > maxUpcomingRows {
			return nil, fmt.Errorf("%w: more than %d rows", invest.ErrBadFile, maxUpcomingRows)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no rows", invest.ErrBadFile)
	}
	return out, nil
}
