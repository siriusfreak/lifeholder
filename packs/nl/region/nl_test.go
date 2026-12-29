package region

import (
	"slices"
	"testing"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/region"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

// TestDeadlineDays: the Atw holidays and equated days of 2025-2028, the weekday ones of each year
// as docs/research/nl/process-and-deadlines.md §2 lists them (2026 and 2027 equal Rijksoverheid's
// list plus the decree Stcrt. 2025, 24713). King's Day 2025 fell on a Sunday and is celebrated on
// Saturday 26 April: neither is a weekday, so the table's weekdays do not depend on it.
func TestDeadlineDays(t *testing.T) {
	want := map[int][]string{
		2025: {"2025-01-01", "2025-04-18", "2025-04-21", "2025-05-05", "2025-05-29", "2025-06-09", "2025-12-25", "2025-12-26"},
		2026: {"2026-01-01", "2026-01-02", "2026-04-03", "2026-04-06", "2026-04-27", "2026-05-05", "2026-05-14",
			"2026-05-15", "2026-05-25", "2026-12-25"},
		2027: {"2027-01-01", "2027-03-26", "2027-03-29", "2027-04-27", "2027-05-05", "2027-05-06", "2027-05-07", "2027-05-17"},
		2028: {"2028-04-14", "2028-04-17", "2028-04-27", "2028-04-28", "2028-05-05", "2028-05-25", "2028-05-26",
			"2028-06-05", "2028-12-25", "2028-12-26"},
	}
	cal := Region().Calendar
	for year, days := range want {
		var got []string
		for d := day(time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")); d.Year() == year; d = d.AddDate(0, 0, 1) {
			if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday && cal.IsHoliday(d, port.ForDeadline) {
				got = append(got, d.Format("2006-01-02"))
			}
		}
		if !slices.Equal(got, days) {
			t.Errorf("%d: weekday deadline holidays\n%v\nwant\n%v", year, got, days)
		}
	}
}

// TestDaysOff: the equated days, Good Friday and 5 May (outside the modelled lustrum) are deadline
// days but working days; King's Day, Ascension and the second Christmas day are both.
func TestDaysOff(t *testing.T) {
	cal := Region().Calendar
	for _, c := range []struct {
		day            string
		work, deadline bool
	}{
		{"2026-01-02", false, true}, {"2026-05-15", false, true}, {"2026-04-03", false, true},
		{"2026-05-05", false, true}, {"2026-04-27", true, true}, {"2026-05-14", true, true},
		{"2026-12-26", true, true}, {"2026-12-24", false, false}, {"2026-04-05", true, false},
	} {
		d := day(c.day)
		if got := cal.IsHoliday(d, port.ForWork); got != c.work {
			t.Errorf("%s: a day off = %v, want %v", c.day, got, c.work)
		}
		if got := cal.IsHoliday(d, port.ForDeadline); got != c.deadline {
			t.Errorf("%s: a deadline holiday = %v, want %v", c.day, got, c.deadline)
		}
	}
	if loc := cal.Location(); loc.String() != "Europe/Amsterdam" {
		t.Errorf("zone %s", loc)
	}
	for _, h := range cal.Holidays(2026) {
		if h.Source.Verified {
			t.Errorf("%s ships verified: no second reviewer has checked it (ADR 0004 §10)", h.Key)
		}
		if h.Source.URL == "" || h.Source.Checked == "" {
			t.Errorf("%s: source %+v", h.Key, h.Source)
		}
	}
}

// TestAtwVectors are the deadline vectors of the research (process-and-deadlines.md §2, computed
// from art. 1-4 Atw and art. 6:7, 6:8 Awb): the six-week objection term over King's Day, Ascension,
// 5 May and the equated days, the two-working-day minimum of art. 2 Atw, a term over three months
// (art. 4) and a tax term, neither rolled.
func TestAtwVectors(t *testing.T) {
	r := Region().Rules
	for _, c := range []struct {
		name, issued, served, due string
	}{
		{"decision of Thu 2 Apr 2026: ends on Ascension, 15 May is equated, then a weekend", "2026-04-02", "2026-04-02", "2026-05-18"},
		{"decision of Wed 24 Mar 2027: ends on 5 May, Ascension, 7 May equated, weekend", "2027-03-24", "2027-03-24", "2027-05-10"},
		{"decision of Thu 16 Mar 2028: ends on King's Day, 28 Apr equated, weekend", "2028-03-16", "2028-03-16", "2028-05-01"},
		{"decision of Thu 12 Nov 2026: ends on Christmas Eve, no holiday", "2026-11-12", "2026-11-12", "2026-12-24"},
		{"decision of Sat 25 Jul 2026: ends on a Saturday", "2026-07-25", "2026-07-25", "2026-09-07"},
	} {
		for _, ch := range []port.Channel{port.ChannelPost, port.ChannelRegistered, port.ChannelElectronic, port.ChannelHanded} {
			d, ok := r.Appeal(Bezwaar, day(c.issued), ch)
			if !ok || d.Served.Format("2006-01-02") != c.served || d.Due.Format("2006-01-02") != c.due {
				t.Errorf("%s (%s): served %s due %s, want %s %s", c.name, ch, d.Served.Format("2006-01-02"),
					d.Due.Format("2006-01-02"), c.served, c.due)
			}
			if d.Citation.Label == "" || d.Citation.Verified {
				t.Errorf("%s: citation %+v", c.name, d.Citation)
			}
		}
	}
	if _, ok := r.Appeal("de:einspruch", day("2026-04-02"), port.ChannelPost); ok {
		t.Error("a German appeal kind in the Dutch rules")
	}

	for _, c := range []struct {
		name       string
		start, end string
		term       port.Term
		want       string
	}{
		// Art. 2 Atw: a three-day term from the day after Fri 24 Apr 2026 ends on King's Day; art. 1
		// moves it to Tue 28 Apr, which is the only working day in it, so it runs to Wed 29 Apr.
		{"three days over King's Day", "2026-04-24", "2026-04-27", port.Term{Kind: port.Statutory, Length: port.Duration{Days: 3}}, "2026-04-29"},
		// Two days are not a term of at least three days: art. 1 alone.
		{"two days over King's Day", "2026-04-25", "2026-04-27", port.Term{Kind: port.Statutory, Length: port.Duration{Days: 2}}, "2026-04-28"},
		// Art. 2 over a long weekend: the term contains Thu 14 May (Ascension), Fri 15 May (equated) and the weekend.
		{"three days from Ascension's eve", "2026-05-13", "2026-05-16", port.Term{Kind: port.Procedural, Length: port.Duration{Days: 3}}, "2026-05-19"},
		// A statutory date (no length): art. 1.
		{"a statutory day on a Sunday", "2026-12-27", "2026-12-27", port.Term{Kind: port.Statutory}, "2026-12-28"},
		// Art. 4: four months (art. 7:248 (4) BW, the Huurcommissie's request) end on Sunday 1 Nov 2026, unrolled.
		{"four months", "2026-07-01", "2026-11-01", port.Term{Kind: port.Statutory, Length: port.Duration{Months: 4}}, "2026-11-01"},
		{"one year", "2025-11-01", "2026-11-01", port.Term{Kind: port.Statutory, Length: port.Duration{Years: 1}}, "2026-11-01"},
		{"13 weeks", "2026-08-02", "2026-11-01", port.Term{Kind: port.Statutory, Length: port.Duration{Weeks: 13}}, "2026-11-01"},
		{"91 days", "2026-08-02", "2026-11-01", port.Term{Kind: port.Statutory, Length: port.Duration{Days: 91}}, "2026-11-01"},
		// 90 days are within art. 4 though they end after the day three months on (1 May): Sat 2 May
		// 2026 runs to Monday 4 May.
		{"90 days past three months", "2026-02-01", "2026-05-02", port.Term{Kind: port.Statutory, Length: port.Duration{Days: 90}}, "2026-05-04"},
		// A month and 65 days end after three months (5 May, a holiday): unrolled.
		{"a month and 65 days", "2026-02-01", "2026-05-05", port.Term{Kind: port.Statutory, Length: port.Duration{Months: 1, Days: 65}}, "2026-05-05"},
		// Three months is still within the Atw: Sunday 1 Nov 2026 runs to Monday.
		{"three months", "2026-08-01", "2026-11-01", port.Term{Kind: port.Statutory, Length: port.Duration{Months: 3}}, "2026-11-02"},
		// Tax terms: the filing date "before 1 May" (30 April) never rolls (§ 15 (1) BFB), also on a weekend.
		{"filing date on a Sunday", "2028-04-30", "2028-04-30", port.Term{Kind: port.Tax}, "2028-04-30"},
		// Contractual terms are not statutory terms [V].
		{"a notice period", "2026-04-26", "2026-05-31", port.Term{Kind: port.Contractual, Length: port.Duration{Months: 1}}, "2026-05-31"},
	} {
		if got := r.Roll(day(c.start), day(c.end), c.term).Format("2006-01-02"); got != c.want {
			t.Errorf("%s: Roll = %s, want %s", c.name, got, c.want)
		}
	}
	if got := r.AddMonths(day("2026-01-31"), 1).Format("2006-01-02"); got != "2026-02-28" {
		t.Errorf("AddMonths(31 Jan, 1) = %s", got)
	}
	kinds := r.AppealKinds()
	if len(kinds) != 1 || kinds[0].Kind != Bezwaar || kinds[0].Term.Length.Weeks != 6 {
		t.Errorf("appeal kinds %+v", kinds)
	}
	kinds[0].Documents[0] = "changed"
	if r.AppealKinds()[0].Documents[0] != "tax_notice" {
		t.Error("AppealKinds hands out its own slice")
	}
}

// TestRegistration: one region, the country's default, in Amsterdam's zone.
func TestRegistration(t *testing.T) {
	c := Registration()
	if c.Code != Country || c.Default != Code || len(c.Regions) != 1 || c.Regions[0].Name != "Nederland" ||
		c.Regions[0].Country != Country {
		t.Errorf("registration %+v", c)
	}
}
