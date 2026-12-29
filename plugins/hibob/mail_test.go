package hibob

import (
	"testing"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/ports/mail"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail/workday"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestReadNotice(t *testing.T) {
	sent := day(2025, 2, 20)
	kind, from, to, half, ok := ReadNotice("Your Holiday request for 3 Mar 2025 - 7 Mar 2025 has been approved", "", sent)
	if !ok || kind != port.WorkdayVacation || !from.Equal(day(2025, 3, 3)) || !to.Equal(day(2025, 3, 7)) || half {
		t.Errorf("holiday = %v %v %v %v %v", ok, kind, from, to, half)
	}
	kind, from, to, _, ok = ReadNotice("Time off approved", "Your Sick leave on 12/03/2025 was approved.", sent)
	if !ok || kind != port.WorkdaySick || !from.Equal(day(2025, 3, 12)) || !to.Equal(from) {
		t.Errorf("sick = %v %v %v %v", ok, kind, from, to)
	}
	if _, _, _, half, ok := ReadNotice("Your Holiday request for 14 Mar 2025 (half day) has been approved", "", sent); !ok || !half {
		t.Errorf("half day = %v %v", ok, half)
	}
	for _, s := range []string{"Your Holiday request for 3 Mar 2025 was declined", "New time off request pending: 3 Mar 2025",
		"Your Work from home request for 3 Mar 2025 has been approved"} {
		if _, _, _, _, ok := ReadNotice(s, "", sent); ok {
			t.Errorf("%q counted", s)
		}
	}
	// A cancelled or withdrawn leave revokes its range; an approval that mentions cancelling stays one.
	kind, from, to, _, ok = ReadNotice("Your Holiday request for 3 Mar 2025 - 7 Mar 2025 has been cancelled", "", sent)
	if !ok || kind != port.WorkdayRevoke || !from.Equal(day(2025, 3, 3)) || !to.Equal(day(2025, 3, 7)) {
		t.Errorf("cancelled = %v %v %v %v", ok, kind, from, to)
	}
	if kind, _, _, _, ok := ReadNotice("Time off update", "Your Holiday on 3 Mar 2025 was withdrawn.", sent); !ok || kind != port.WorkdayRevoke {
		t.Errorf("withdrawn = %v %v", ok, kind)
	}
	if kind, _, _, _, _ := ReadNotice("Your Holiday request for 3 Mar 2025 has been approved",
		"You can cancel it in HiBob.", sent); kind != port.WorkdayVacation {
		t.Errorf("approval mentioning cancel = %v", kind)
	}
	if _, _, _, _, ok := ReadNotice("New time off request pending: 3 Mar 2025", "You can cancel it.", sent); ok {
		t.Error("a pending request mentioning cancel counted")
	}
}

// The rule claims HiBob's mails (and forwards naming HiBob), nobody else's.
func TestMailRuleMatch(t *testing.T) {
	r := MailRule()
	if r.Name != ID || r.Senders != "" || len(r.Signals) != 1 || r.Signals[0] != MailSignal {
		t.Fatalf("rule %+v", r)
	}
	if err := port.CheckSignals(r.Signals); err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{"noreply@hibob.com": true, "notifications@mail.hibob.io": true, "desk@office.example": false} {
		if got := r.Match(mail.WorkdayMail{FromAddr: addr, Subject: "Time off approved"}); got != want {
			t.Errorf("%s = %v", addr, got)
		}
	}
	if !r.Match(mail.WorkdayMail{FromAddr: "me@example.org", Subject: "Fwd: approved", Body: "HiBob notification", Forwarded: true}) {
		t.Error("a forward naming HiBob")
	}
}
