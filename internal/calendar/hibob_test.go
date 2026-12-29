package calendar

import "testing"

// Every HiBob path maps a policy to the same kind: parental, unpaid and special leave are off.
func TestHiBobPolicyKinds(t *testing.T) {
	csv := "Policy type;Start date;End date;Duration;Status\n" +
		"Parental leave;01/06/2026;01/06/2026;1 day;Approved\n" +
		"Sonderurlaub;02/06/2026;02/06/2026;1 day;Approved\n" +
		"Urlaub;03/06/2026;03/06/2026;1 day;Approved\n" +
		"Unpaid leave;04/06/2026;04/06/2026;1 day;Approved\n" +
		"Sick;05/06/2026;05/06/2026;1 day;Approved\n"
	fi, err := ParseExport("t.csv", []byte(csv))
	if err != nil || len(fi.Leaves) != 5 {
		t.Fatalf("export = %+v %v", fi, err)
	}
	for i, want := range []Kind{KindOff, KindOff, KindVacation, KindOff, KindSick} {
		if fi.Leaves[i].Kind != want {
			t.Errorf("%s = %s, want %s", fi.Leaves[i].Label, fi.Leaves[i].Kind, want)
		}
		if k, _ := HiBobKind(fi.Leaves[i].Label); k != want {
			t.Errorf("HiBobKind %s = %s, want %s", fi.Leaves[i].Label, k, want)
		}
	}
	ics := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:p@test\r\nSUMMARY:Parental leave\r\nDTSTART;VALUE=DATE:20260601\r\nDTEND;VALUE=DATE:20260602\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:o@test\r\nSUMMARY:Out of office\r\nDTSTART;VALUE=DATE:20260603\r\nDTEND;VALUE=DATE:20260604\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	got, err := ParseICS([]byte(ics))
	if err != nil || len(got) != 2 || got[0].Kind != KindOff || got[1].Kind != KindVacation {
		t.Errorf("feed = %+v %v", got, err)
	}
}

// An export splits a half first / last day: the full days and the half days apart, under refs
// derived from the request's (a session sync derives the same, timeoff_session.go); a cancelled
// split row removes every part.
func TestParseExportSplitsHalfDays(t *testing.T) {
	hdr := "Policy type;Start date;Start date portion;End date;End date portion;Duration;Status\n"
	fi, err := ParseExport("t.csv", []byte(hdr+"Holiday;02/03/2026;Afternoon;06/03/2026;Morning;4 days;Approved\n"))
	if err != nil || len(fi.Leaves) != 3 {
		t.Fatalf("export = %+v %v", fi, err)
	}
	want := SplitHalfDays(Leave{Ref: HiBobRef("Holiday", Date(2026, 3, 2), Date(2026, 3, 6), true, ""), Kind: KindVacation,
		From: Date(2026, 3, 2), To: Date(2026, 3, 6), Label: "Holiday"}, true, true)
	if len(want) != 3 {
		t.Fatalf("split = %+v", want)
	}
	for i, l := range fi.Leaves {
		if s := want[i]; s.Ref != l.Ref || !s.From.Equal(l.From) || !s.To.Equal(l.To) || s.HalfDay != l.HalfDay || s.Kind != l.Kind {
			t.Errorf("export row %+v, split row %+v", l, s)
		}
	}
	if l := fi.Leaves[0]; l.HalfDay || !l.From.Equal(Date(2026, 3, 3)) || !l.To.Equal(Date(2026, 3, 5)) {
		t.Errorf("full part = %+v", l)
	}
	gone, err := ParseExport("t.csv", []byte(hdr+"Holiday;02/03/2026;Afternoon;06/03/2026;Morning;4 days;Cancelled\n"))
	if err != nil || len(gone.Gone) != 3 {
		t.Errorf("cancelled = %+v %v", gone, err)
	}
}
