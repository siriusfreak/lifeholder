package region

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/siriusfreak/lifeholder/packs/de/data"
	port "github.com/siriusfreak/lifeholder/sdk/region"
)

func d(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

var laender = []string{"DE-BB", "DE-BE", "DE-BW", "DE-BY", "DE-HB", "DE-HE", "DE-HH", "DE-MV", "DE-NI", "DE-NW",
	"DE-RP", "DE-SH", "DE-SL", "DE-SN", "DE-ST", "DE-TH"}

// TestCatalogues is the catalogue validation of ADR 0004 §9 for the German files: every Land has
// one, it decodes and validates (load), and the verification policy holds: DE-BE is today's
// verified calendar except its new one-off day, the other Länder are unverified.
func TestCatalogues(t *testing.T) {
	rs, err := load(data.FS)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, r := range rs {
		codes = append(codes, r.Code)
		if r.Country != Country || r.Name == "" || r.Calendar.Code() != r.Code {
			t.Errorf("%s: country %q, name %q, calendar %s", r.Code, r.Country, r.Name, r.Calendar.Code())
		}
		if loc := r.Calendar.Location(); loc.String() != "Europe/Berlin" {
			t.Errorf("%s: location %s", r.Code, loc)
		}
		for year := 1990; year <= 2100; year++ { // every entry, the one-off days included
			for _, h := range r.Calendar.Holidays(year) {
				switch {
				case r.Code == DefaultRegion && h.Key == "aufstand_1953_2028":
					if h.Source.Verified {
						t.Errorf("%s %s: a new value ships unverified", r.Code, h.Key)
					}
				case r.Code == DefaultRegion:
					if !h.Source.Verified || h.Source.URL == "" {
						t.Errorf("%s %s: DE-BE is verified, with a URL", r.Code, h.Key)
					}
				case h.Source.Verified:
					t.Errorf("%s %s: verified without a second reviewer", r.Code, h.Key)
				}
			}
		}
	}
	if !slices.Equal(codes, laender) {
		t.Errorf("regions %v, want the sixteen Länder %v", codes, laender)
	}
}

func TestLoadRejects(t *testing.T) {
	good := `{"catalog":"holidays","schema":1,"version":"2026-12-25","region":"DE-XX","country":"DE","name":"X",
		"timezone":"Europe/Berlin","source":{"label":"law","verified":false},"entries":[{"key":"neujahr","name":"Neujahr","date":"01-01"}]}`
	if _, err := load(fstest.MapFS{"holidays/DE-XX.yaml": {Data: []byte(good)}}); err != nil {
		t.Fatalf("good file: %v", err)
	}
	for name, tc := range map[string]struct{ file, body, want string }{
		"file name":    {"holidays/DE-YY.yaml", good, "does not match the file name"},
		"other land":   {"holidays/NL.yaml", strings.ReplaceAll(strings.ReplaceAll(good, `"DE-XX"`, `"NL"`), `"DE"`, `"NL"`), "is not DE"},
		"broken entry": {"holidays/DE-XX.yaml", strings.Replace(good, `"01-01"`, `"02-30"`, 1), `DE-XX.yaml: entry "neujahr": date`},
	} {
		_, err := load(fstest.MapFS{tc.file: {Data: []byte(tc.body)}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if _, err := load(fstest.MapFS{}); err == nil {
		t.Error("no files accepted")
	}
}

// TestRegistered: the registration the pack hands the region port (packs/de enables it).
func TestRegistered(t *testing.T) {
	port.Register(Registration())
	port.Register(Registration()) // the same again, as the deprecated internal/platform/region/de does
	if got := port.Codes(); !slices.Equal(got, laender) {
		t.Errorf("registered %v", got)
	}
	if r, ok := port.CountryDefault(Country); !ok || r.Code != DefaultRegion {
		t.Errorf("CountryDefault(DE) = %s, %v", r.Code, ok)
	}
	if r := port.Default(); r.Code != DefaultRegion || r.Country != Country {
		t.Errorf("Default() = %s", r.Code)
	}
	if r, ok := port.Lookup("DE-BY"); !ok || r.Name != "Bayern" {
		t.Errorf("Lookup(DE-BY) = %+v, %v", r, ok)
	}
	if _, ok := Region("DE-XX"); ok {
		t.Error("Region(DE-XX) found")
	}
}

// Berlin vectors, moved from tasks/port/frist.

func TestBerlinHolidays(t *testing.T) {
	cal := Berlin().Calendar
	for _, s := range []string{"2026-01-01", "2026-03-08", "2026-04-03", "2026-04-06", "2026-05-01", "2026-05-14",
		"2026-05-25", "2026-10-03", "2026-12-25", "2026-12-26", "2025-05-08", "2025-04-18", "2027-03-26", "2020-05-08"} {
		if !cal.IsHoliday(d(s), port.ForDeadline) || !cal.IsHoliday(d(s), port.ForWork) {
			t.Errorf("%s should be a Berlin holiday", s)
		}
	}
	for _, s := range []string{"2026-05-08", "2026-11-01", "2026-06-04", "2018-03-08", "2026-12-24", "2026-12-31", "2026-10-31"} {
		if cal.IsHoliday(d(s), port.ForDeadline) || cal.IsHoliday(d(s), port.ForWork) {
			t.Errorf("%s is not a Berlin holiday", s)
		}
	}
	if n := len(cal.Holidays(2026)); n != 10 {
		t.Errorf("2026 has %d Berlin holidays, want 10", n)
	}
	if hs := cal.Holidays(2028); !slices.ContainsFunc(hs, func(h port.Holiday) bool { return h.Date.Equal(d("2028-06-17")) }) {
		t.Error("17 June 2028 is a one-off Berlin holiday")
	}
	may1 := slices.DeleteFunc(cal.Holidays(2008), func(h port.Holiday) bool { return !h.Date.Equal(d("2008-05-01")) })
	if len(may1) != 2 || may1[0].Key != "tag_der_arbeit" || may1[1].Key != "christi_himmelfahrt" {
		t.Errorf("1 May 2008 = %+v, want Tag der Arbeit and Christi Himmelfahrt in catalogue order", may1)
	}
}

func TestNextWorkday(t *testing.T) {
	cases := map[string]string{
		"2026-11-20": "2026-11-20", // Friday
		"2026-11-21": "2026-11-23", // Saturday
		"2026-12-25": "2026-12-28", // Christmas Friday + weekend
		"2027-03-26": "2027-03-30", // Karfreitag → Ostermontag → Tuesday
		"2026-03-08": "2026-03-09", // Frauentag on a Sunday
	}
	for in, want := range cases {
		if got := Berlin().Calendar.NextWorkday(d(in), port.ForDeadline).Format(time.DateOnly); got != want {
			t.Errorf("NextWorkday(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestAddMonths(t *testing.T) {
	cases := []struct {
		from string
		n    int
		want string
	}{{"2026-01-31", 1, "2026-02-28"}, {"2028-01-31", 1, "2028-02-29"}, {"2026-11-24", 1, "2026-12-24"},
		{"2026-12-15", 1, "2027-01-15"}, {"2026-08-31", 3, "2026-11-30"}, {"2026-03-31", -1, "2026-02-28"}}
	for _, c := range cases {
		if got := Berlin().Rules.AddMonths(d(c.from), c.n).Format(time.DateOnly); got != c.want {
			t.Errorf("AddMonths(%s, %d) = %s, want %s", c.from, c.n, got, c.want)
		}
	}
}

func TestServedAndAppeal(t *testing.T) {
	cases := []struct{ issued, bekannt, frist string }{
		// Thursday + 4 = Monday; one month = Wednesday 2026-12-23.
		{"2026-11-19", "2026-11-23", "2026-12-23"},
		// Wednesday + 4 = Sunday → Monday 12.01. (§108 Abs. 3 AO); + 1 month = Thursday 12.02.
		{"2026-01-07", "2026-01-12", "2026-02-12"},
		// Before 2025: three days.
		{"2024-12-02", "2024-12-05", "2025-01-06"}, // 05.01.2025 is a Sunday
		// From 2025: four days; posted 2025-12-22 → 26.12. holiday → 29.12. (Monday); frist 29.01.2026.
		{"2025-12-22", "2025-12-29", "2026-01-29"},
		// Bekanntgabe 2026-01-31 is a Saturday → Monday 02.02.; + 1 month = 02.03.
		{"2026-01-27", "2026-02-02", "2026-03-02"},
		// Frist ends on Karfreitag 2027 (26.03.) → Tuesday 30.03. after Ostermontag.
		{"2027-02-22", "2027-02-26", "2027-03-30"},
	}
	rules := Berlin().Rules
	for _, c := range cases {
		dl, ok := rules.Appeal(Einspruch, d(c.issued), port.ChannelPost)
		if !ok || dl.Served.Format(time.DateOnly) != c.bekannt || dl.Due.Format(time.DateOnly) != c.frist {
			t.Errorf("Appeal(%s) = %s/%s, want %s/%s", c.issued, dl.Served.Format(time.DateOnly), dl.Due.Format(time.DateOnly), c.bekannt, c.frist)
		}
		if got := rules.Served(d(c.issued), port.ChannelPost).Format(time.DateOnly); got != c.bekannt {
			t.Errorf("Served(%s) = %s, want %s", c.issued, got, c.bekannt)
		}
		if dl.Citation.Label == "" || !dl.Citation.Verified {
			t.Errorf("Appeal(%s): citation %+v", c.issued, dl.Citation)
		}
	}
}

func TestChannels(t *testing.T) {
	rules := Berlin().Rules
	issued := d("2026-11-19") // Thursday
	for ch, want := range map[port.Channel]string{
		port.ChannelPost: "2026-11-23", port.ChannelRegistered: "2026-11-23", port.ChannelElectronic: "2026-11-23",
		port.ChannelHanded: "2026-11-19",
	} {
		if got := rules.Served(issued, ch).Format(time.DateOnly); got != want {
			t.Errorf("Served(%s, %s) = %s, want %s", issued.Format(time.DateOnly), ch, got, want)
		}
	}
	// Handed over on a Saturday: served that day, the month runs from it.
	if dl, _ := rules.Appeal(Widerspruch, d("2026-11-21"), port.ChannelHanded); dl.Served.Format(time.DateOnly) != "2026-11-21" ||
		dl.Due.Format(time.DateOnly) != "2026-12-21" {
		t.Errorf("handed Widerspruch = %+v", dl)
	}
	if _, ok := rules.Appeal("nl:bezwaar", issued, port.ChannelPost); ok {
		t.Error("nl:bezwaar is not a German appeal kind")
	}
}

func TestAppealKinds(t *testing.T) {
	ks := Berlin().Rules.AppealKinds()
	if len(ks) != 2 || ks[0].Kind != Einspruch || ks[1].Kind != Widerspruch {
		t.Fatalf("AppealKinds = %+v", ks)
	}
	for _, k := range ks {
		if k.Name == "" || k.LabelKey == "" || k.Term.Length != (port.Duration{Months: 1}) || !strings.HasPrefix(k.Citation.URL, "https://") {
			t.Errorf("%s: %+v", k.Kind, k)
		}
	}
	ks[0].Documents[0] = "changed"
	if Berlin().Rules.AppealKinds()[0].Documents[0] != "tax_notice" {
		t.Error("AppealKinds returns shared slices")
	}
}

// TestLaender are vectors of the other Länder (verified: false data, checked here against the
// catalogue's own intent, not the law).
func TestLaender(t *testing.T) {
	type vec struct {
		code, day string
		work      bool // a day off
		deadline  bool // a deadline holiday
	}
	for _, v := range []vec{
		{"DE-BY", "2026-01-06", true, true},   // Heilige Drei Könige
		{"DE-BW", "2026-06-04", true, true},   // Fronleichnam: Easter 5 April + 60
		{"DE-NW", "2026-11-01", true, true},   // Allerheiligen
		{"DE-BY", "2026-08-15", false, false}, // Mariä Himmelfahrt: only in Catholic municipalities
		{"DE-SL", "2026-08-15", true, true},   // Mariä Himmelfahrt in the whole Saarland
		{"DE-BY", "2026-08-08", false, false}, // Augsburger Friedensfest: only in Augsburg
		{"DE-SN", "2026-11-18", true, true},   // Buß- und Bettag: the Wednesday on or after 16 November
		{"DE-SN", "2025-11-19", true, true},
		{"DE-SN", "2027-11-17", true, true},
		{"DE-SN", "2026-06-04", false, false}, // Fronleichnam: only in listed municipalities
		{"DE-TH", "2026-09-20", true, true},   // Weltkindertag since 2019
		{"DE-TH", "2018-09-20", false, false},
		{"DE-MV", "2023-03-08", true, true}, // Frauentag since 2023
		{"DE-MV", "2022-03-08", false, false},
		{"DE-HB", "2018-10-31", true, true}, // Reformationstag since 2018
		{"DE-HH", "2017-10-31", false, false},
		{"DE-BB", "2026-04-05", true, true}, // Ostersonntag
		{"DE-HE", "2026-05-24", true, true}, // Pfingstsonntag
		{"DE-BE", "2026-10-31", false, false},
		{"DE-BE", "2026-06-04", false, false},
	} {
		r, ok := Region(v.code)
		if !ok {
			t.Fatalf("no region %s", v.code)
		}
		if got := r.Calendar.IsHoliday(d(v.day), port.ForWork); got != v.work {
			t.Errorf("%s %s: day off = %v, want %v", v.code, v.day, got, v.work)
		}
		if got := r.Calendar.IsHoliday(d(v.day), port.ForDeadline); got != v.deadline {
			t.Errorf("%s %s: deadline holiday = %v, want %v", v.code, v.day, got, v.deadline)
		}
	}
	// Every Land has the nine nationwide holidays.
	nationwide := []string{"neujahr", "karfreitag", "ostermontag", "tag_der_arbeit", "christi_himmelfahrt",
		"pfingstmontag", "tag_der_deutschen_einheit", "weihnachtstag_1", "weihnachtstag_2"}
	for _, r := range Regions() {
		n := 0
		for _, h := range r.Calendar.Holidays(2026) {
			if slices.Contains(nationwide, h.Key) && h.Work && h.Deadline {
				n++
			}
		}
		if n != 9 {
			t.Errorf("%s has %d of the nine nationwide holidays", r.Code, n)
		}
	}
	// Each Land's rules roll over its own holidays: a Bescheid posted on Monday 2025-10-27 is
	// served on Friday 31 October, Reformationstag in Sachsen, so there on Monday 3 November.
	sn, _ := Region("DE-SN")
	be := Berlin()
	if got := sn.Rules.Served(d("2025-10-27"), port.ChannelPost).Format(time.DateOnly); got != "2025-11-03" {
		t.Errorf("DE-SN Served(2025-10-27) = %s, want 2025-11-03", got)
	}
	if got := be.Rules.Served(d("2025-10-27"), port.ChannelPost).Format(time.DateOnly); got != "2025-10-31" {
		t.Errorf("DE-BE Served(2025-10-27) = %s, want 2025-10-31", got)
	}
	by, _ := Region("DE-BY")
	if got := by.Rules.Served(d("2026-01-02"), port.ChannelPost).Format(time.DateOnly); got != "2026-01-07" {
		t.Errorf("DE-BY Served(2026-01-02) = %s, want 2026-01-07 (6 January is Heilige Drei Könige)", got)
	}
	if got := be.Rules.Served(d("2026-01-02"), port.ChannelPost).Format(time.DateOnly); got != "2026-01-06" {
		t.Errorf("DE-BE Served(2026-01-02) = %s, want 2026-01-06", got)
	}
}
