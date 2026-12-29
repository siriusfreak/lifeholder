package region

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

func ptr[T any](v T) *T { return &v }

// testCatalog is a small catalogue with every kind of rule, and a day that counts for deadlines
// only (as the Dutch gelijkstelling days do).
func testCatalog() *HolidayCatalog {
	key := func(k string) catalog.Entry { return catalog.Entry{Key: k} }
	return &HolidayCatalog{
		Header: catalog.Header{Catalog: "holidays", Schema: 1, Version: "2026-12-25", Source: &Source{Label: "test law"}},
		Region: "XX-A", Country: "XX", Name: "Test", TimeZone: "Europe/Amsterdam",
		Entries: []HolidayRule{
			{Entry: key("new_year"), Name: "New Year", Date: "01-01"},
			{Entry: catalog.Entry{Key: "bridge", Source: &Source{Label: "decree", URL: "https://example.org/decree", Verified: true, Checked: "2026-12-24"}},
				Name: "Bridge day", On: "2026-01-02", Work: ptr(false)},
			{Entry: key("good_friday"), Name: "Good Friday", Easter: ptr(-2), Work: ptr(false)},
			{Entry: key("easter_monday"), Name: "Easter Monday", Easter: ptr(1)},
			{Entry: key("repentance"), Name: "Repentance", Weekday: "wednesday", OnOrAfter: "11-16"},
			{Entry: catalog.Entry{Key: "new_law", ValidFrom: "2027-01-01"}, Name: "New law day", Date: "06-15"},
			{Entry: catalog.Entry{Key: "old_law", ValidTo: "2025-12-31"}, Name: "Old law day", Date: "06-16"},
			{Entry: key("local"), Name: "Local day", Date: "08-15", Work: ptr(false), Deadline: ptr(false), Note: "one town"},
		},
	}
}

func TestCatalogCalendar(t *testing.T) {
	cal, err := NewCatalogCalendar(testCatalog())
	if err != nil {
		t.Fatal(err)
	}
	if cal.Code() != "XX-A" || cal.Location().String() != "Europe/Amsterdam" {
		t.Errorf("Code %s, Location %s", cal.Code(), cal.Location())
	}
	var got []string
	for _, h := range cal.Holidays(2026) {
		got = append(got, h.Date.Format(time.DateOnly)+" "+h.Key)
	}
	// Not new_law (valid from 2027) nor old_law (valid to 2025).
	want := []string{"2026-01-01 new_year", "2026-01-02 bridge", "2026-04-03 good_friday", "2026-04-06 easter_monday",
		"2026-08-15 local", "2026-11-18 repentance"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Holidays(2026) = %v\nwant %v", got, want)
	}
	if hs := cal.Holidays(2027); len(hs) != 6 || hs[3].Key != "new_law" {
		t.Errorf("Holidays(2027) = %+v", hs)
	}
	if hs := cal.Holidays(2025); len(hs) != 6 || hs[3].Key != "old_law" {
		t.Errorf("Holidays(2025) = %+v", hs)
	}
	// Holidays returns a copy: the cache cannot be changed through it.
	cal.Holidays(2026)[0].Name = "changed"
	if cal.Holidays(2026)[0].Name != "New Year" {
		t.Error("Holidays shares the cached slice")
	}
	if src := cal.Holidays(2026)[1].Source; !src.Verified || src.Label != "decree" {
		t.Errorf("entry source %+v", src)
	}
	if src := cal.Holidays(2026)[0].Source; src.Verified || src.Label != "test law" {
		t.Errorf("file source %+v", src)
	}

	// The bridge day (Friday) extends deadlines but is a working day.
	if !cal.IsWorkday(day("2026-01-02"), ForWork) || cal.IsWorkday(day("2026-01-02"), ForDeadline) {
		t.Error("2026-01-02: a working day ForWork, not ForDeadline")
	}
	if got := cal.NextWorkday(day("2026-01-01"), ForWork); !got.Equal(day("2026-01-02")) {
		t.Errorf("NextWorkday ForWork = %s", got.Format(time.DateOnly))
	}
	if got := cal.NextWorkday(day("2026-01-01"), ForDeadline); !got.Equal(day("2026-01-05")) {
		t.Errorf("NextWorkday ForDeadline = %s", got.Format(time.DateOnly))
	}
	// Good Friday: deadline holiday, working day.
	if !cal.IsHoliday(day("2026-04-03"), ForDeadline) || cal.IsHoliday(day("2026-04-03"), ForWork) {
		t.Error("Good Friday flags")
	}
	// The local day counts for nothing.
	if cal.IsHoliday(day("2026-08-15"), ForWork) || cal.IsHoliday(day("2026-08-15"), ForDeadline) {
		t.Error("local day counts")
	}
	// Outside the cached range the calendar still answers.
	if !cal.IsHoliday(day("1850-01-01"), ForWork) || !cal.IsHoliday(time.Date(2400, 1, 1, 0, 0, 0, 0, time.UTC), ForDeadline) {
		t.Error("years outside the cache")
	}
}

func TestParseHolidayCatalog(t *testing.T) {
	good, err := json.Marshal(testCatalog())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseHolidayCatalog("xx.json", good); err != nil {
		t.Fatalf("good: %v", err)
	}
	if _, err := ParseHolidayCatalog("xx.json", append(good, []byte(`{}`)...)); err == nil {
		t.Error("trailing data accepted")
	}
	if _, err := ParseHolidayCatalog("xx.json", []byte(`{"catalog":"holidays","unknown":1}`)); err == nil || !strings.HasPrefix(err.Error(), "xx.json: ") {
		t.Errorf("unknown field: %v", err)
	}
	for name, tc := range map[string]struct {
		edit func(c *HolidayCatalog)
		want string
	}{
		"catalog":         {func(c *HolidayCatalog) { c.Catalog = "merchants" }, "catalog is"},
		"schema":          {func(c *HolidayCatalog) { c.Schema = 2 }, "schema 2"},
		"version":         {func(c *HolidayCatalog) { c.Version = "2026-12" }, "version"},
		"region":          {func(c *HolidayCatalog) { c.Region = "xx-a" }, "not an ISO 3166 code"},
		"country":         {func(c *HolidayCatalog) { c.Country = "YY" }, "does not match region"},
		"name":            {func(c *HolidayCatalog) { c.Name = "" }, "name is empty"},
		"timezone":        {func(c *HolidayCatalog) { c.TimeZone = "" }, "timezone is empty"},
		"file source":     {func(c *HolidayCatalog) { c.Source.Verified = true }, "verified needs a url"},
		"duplicate key":   {func(c *HolidayCatalog) { c.Entries[1].Key = "new_year" }, `"new_year": duplicate key`},
		"bad key":         {func(c *HolidayCatalog) { c.Entries[0].Key = "New Year" }, "is not [a-z0-9_.-]"},
		"no key":          {func(c *HolidayCatalog) { c.Entries[0].Key = "" }, `entry "#1"`},
		"no name":         {func(c *HolidayCatalog) { c.Entries[0].Name = "" }, `"new_year": name is empty`},
		"two rules":       {func(c *HolidayCatalog) { c.Entries[0].Easter = ptr(1) }, "exactly one of"},
		"no rule":         {func(c *HolidayCatalog) { c.Entries[0].Date = "" }, "exactly one of"},
		"29 February":     {func(c *HolidayCatalog) { c.Entries[0].Date = "02-29" }, "not a day of every year"},
		"bad date":        {func(c *HolidayCatalog) { c.Entries[0].Date = "1-1" }, "not a day of every year"},
		"bad one-off":     {func(c *HolidayCatalog) { c.Entries[1].On = "2026-02-30" }, "on:"},
		"one-off valid":   {func(c *HolidayCatalog) { c.Entries[1].ValidFrom = "2026-01-01" }, "no validity"},
		"easter range":    {func(c *HolidayCatalog) { c.Entries[2].Easter = ptr(100) }, "out of range"},
		"weekday":         {func(c *HolidayCatalog) { c.Entries[4].Weekday = "mittwoch" }, "not an English weekday"},
		"weekday day":     {func(c *HolidayCatalog) { c.Entries[4].OnOrAfter = "" }, "on_or_after"},
		"valid order":     {func(c *HolidayCatalog) { c.Entries[5].ValidTo = "2026-12-31" }, "valid_to is before valid_from"},
		"valid from":      {func(c *HolidayCatalog) { c.Entries[5].ValidFrom = "2027" }, "valid_from"},
		"valid to":        {func(c *HolidayCatalog) { c.Entries[6].ValidTo = "x" }, "valid_to"},
		"status":          {func(c *HolidayCatalog) { c.Entries[0].Status = "draft" }, "status"},
		"no source":       {func(c *HolidayCatalog) { c.Source = nil }, "no source"},
		"verified no url": {func(c *HolidayCatalog) { c.Entries[1].Source.URL = "" }, "verified needs a url"},
		"checked":         {func(c *HolidayCatalog) { c.Entries[1].Source.Checked = "yesterday" }, "checked"},
		"no label":        {func(c *HolidayCatalog) { c.Entries[1].Source.Label = "" }, "label is empty"},
	} {
		c := testCatalog()
		tc.edit(c)
		b, _ := json.Marshal(c)
		_, err := ParseHolidayCatalog("xx.json", b)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if _, err := NewCatalogCalendar(c); err == nil {
			t.Errorf("%s: NewCatalogCalendar accepted it", name)
		}
	}
	c := testCatalog()
	c.Entries[0].Status = StatusProvisional
	c.Region, c.Country = "XX", "XX"
	if err := c.Validate(); err != nil {
		t.Errorf("provisional entry of a country without regions: %v", err)
	}
}

// A zone that does not load panics at the calendar's first use, naming it (the pack registry asks
// every calendar for its zone when it enables the pack, so that is at the start); "Local" is
// refused with the file.
func TestCatalogCalendarBadZone(t *testing.T) {
	c := testCatalog()
	c.TimeZone = "Local"
	if _, err := NewCatalogCalendar(c); err == nil || !strings.Contains(err.Error(), "Local") {
		t.Errorf("Local: %v", err)
	}
	c.TimeZone = "Nowhere/Atlantis"
	cal, err := NewCatalogCalendar(c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r == nil || !strings.Contains(r.(string), "Nowhere/Atlantis") {
			t.Errorf("recover() = %v", r)
		}
	}()
	cal.Location()
}

// The catalogue files are YAML; JSON reads the same (it is YAML).
func TestParseHolidayCatalogYAML(t *testing.T) {
	y := `catalog: holidays
schema: 1
version: 2026-12-25
region: XX-A
country: XX
name: Test
timezone: Europe/Amsterdam
source: {label: test law}
entries:
  - {key: new_year, name: New Year, date: "01-01"}
  - key: bridge
    name: Bridge day
    on: 2026-01-02
    work: false
    source: {label: decree, url: "https://example.org/decree", verified: true, checked: 2026-12-24}
`
	c, err := ParseHolidayCatalog("xx.yaml", []byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if c.Region != "XX-A" || len(c.Entries) != 2 || c.Entries[1].On != "2026-01-02" || *c.Entries[1].Work ||
		!c.Entries[1].Source.Verified || c.Version != "2026-12-25" {
		t.Errorf("decoded %+v", c)
	}
	if _, err := ParseHolidayCatalog("xx.yaml", []byte(y+"  - {key: x, name: X, date: \"02-02\", bogus: 1}\n")); err == nil ||
		!strings.Contains(err.Error(), "xx.yaml: ") || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unknown entry field: %v", err)
	}
	if k, ok := catalog.Kinds.Lookup("holidays"); !ok || k.IsOverridable() {
		t.Error("the holidays kind is declared and takes no overrides (a legal table)")
	}
}
