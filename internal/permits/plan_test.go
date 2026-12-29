package permits

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPassportRenewal(t *testing.T) {
	h := uuid.New()
	p := doc(h, KindPassport, dp(2017, 5, 11), dp(2027, 5, 10), "")
	all := []Document{p}
	if !de.dueOn(p).Equal(d(2026, 11, 10)) {
		t.Errorf("due %s", de.dueOn(p))
	}
	if k := de.renewalKey(p, all, d(2026, 9, 10)); k != "" {
		t.Errorf("too early: %q", k)
	}
	k := de.renewalKey(p, all, d(2026, 9, 11))
	if k != "permits.renew:"+p.ID.String()+":2027-05-10" {
		t.Errorf("key %q", k)
	}
	if s := de.stateOf(p, all, d(2026, 11, 10)); s != StateExpiring {
		t.Errorf("state %s", s)
	}
	if s := de.stateOf(p, all, d(2026, 1, 1)); s != StateValid {
		t.Errorf("state %s", s)
	}
	// A new passport replaces it: no to-do, state superseded.
	n := doc(h, KindPassport, dp(2026, 10, 1), dp(2036, 9, 30), "")
	all = append(all, n)
	if de.renewalKey(p, all, d(2026, 11, 1)) != "" || de.stateOf(p, all, d(2026, 11, 1)) != StateSuperseded {
		t.Error("superseded passport still due")
	}
	// Another person's passport does not replace it.
	o := doc(uuid.New(), KindPassport, dp(2026, 10, 1), dp(2036, 9, 30), "")
	if superseded(p, []Document{p, o}) {
		t.Error("superseded by someone else's passport")
	}
	title, notes := de.of().RenewalText(p, *docEnd(p), "Max", d(2026, 11, 1), "ru")
	if !strings.Contains(title, "10.05.2027") || !strings.Contains(title, "(Max)") || !strings.Contains(notes, "§56") {
		t.Errorf("text %q / %q", title, notes)
	}
}

func TestResidenceRenewal(t *testing.T) {
	h := uuid.New()
	ae := doc(h, KindResidencePermit, dp(2022, 10, 8), dp(2026, 8, 15), "§ 30 Abs. 1 AufenthG")
	all := []Document{ae}
	if !de.dueOn(ae).Equal(d(2026, 6, 20)) {
		t.Errorf("8 weeks before: %s", de.dueOn(ae))
	}
	today := d(2026, 11, 21)
	if s := de.stateOf(ae, all, today); s != StateExpired {
		t.Errorf("state %s", s)
	}
	if de.renewalKey(ae, all, today) == "" {
		t.Error("an expired title needs a to-do")
	}
	title, notes := de.of().RenewalText(ae, *docEnd(ae), "", today, "en")
	if !strings.Contains(title, "ended 15.08.2026") || !strings.Contains(notes, "§81 Abs. 4") {
		t.Errorf("text %q / %q", title, notes)
	}
	// The Fiktionsbescheinigung replaces it.
	fik := doc(h, KindFiktion, dp(2026, 8, 3), dp(2027, 2, 3), "")
	if de.renewalKey(ae, append(all, fik), today) != "" {
		t.Error("covered by the Fiktionsbescheinigung")
	}
	// A title that ended more than a year ago is history.
	old := doc(h, KindBlueCard, dp(2020, 1, 1), dp(2024, 1, 1), "")
	if de.renewalKey(old, []Document{old}, today) != "" {
		t.Error("old title made a to-do")
	}
	// The Niederlassungserlaubnis replaces any temporary title; its card is renewed 8 weeks before.
	ne := doc(h, KindSettlementPermit, dp(2024, 11, 12), dp(2033, 8, 21), "")
	bc := doc(h, KindBlueCard, dp(2023, 4, 11), dp(2027, 4, 10), "")
	if !superseded(bc, []Document{bc, ne}) || superseded(ne, []Document{bc, ne}) {
		t.Error("NE vs Blue Card")
	}
	if s := de.stateOf(ne, []Document{ne}, today); s != StateValid || !de.dueOn(ne).Equal(d(2033, 6, 26)) {
		t.Errorf("NE card %s %s", s, de.dueOn(ne))
	}
	ne.ExpiresOn = nil
	if s := de.stateOf(ne, []Document{ne}, today); s != StateUnlimited {
		t.Errorf("NE without card date %s", s)
	}
	pin := Document{ID: uuid.New(), HolderID: &h, Kind: KindPINLetter, Status: StatusConfirmed}
	if de.stateOf(pin, nil, today) != StateUndated || de.renewalKey(pin, nil, today) != "" {
		t.Error("PIN letter")
	}
	prop := ae
	prop.Status = StatusProposed
	if de.stateOf(prop, nil, today) != StateProposed || de.renewalKey(prop, nil, today) != "" {
		t.Error("a proposal makes no to-do")
	}
}

func TestOtherRenewals(t *testing.T) {
	h := uuid.New()
	dl := doc(h, KindDrivingLicence, dp(2022, 10, 10), dp(2037, 10, 9), "")
	if !de.dueOn(dl).Equal(d(2037, 7, 9)) {
		t.Errorf("licence %s", de.dueOn(dl))
	}
	egk := doc(h, KindHealthCard, nil, dp(2028, 4, 30), "")
	if !de.dueOn(egk).Equal(d(2028, 4, 2)) {
		t.Errorf("eGK %s", de.dueOn(egk))
	}
}

func TestAbsenceKey(t *testing.T) {
	tr := Trip{ID: uuid.New(), LeftOn: d(2026, 6, 1), Status: StatusConfirmed}
	if k, _ := de.absenceKey(tr, d(2026, 9, 1)); k != "" {
		t.Errorf("too early %q", k)
	}
	k, by := de.absenceKey(tr, d(2026, 10, 15))
	if k == "" || !by.Equal(d(2026, 12, 1)) {
		t.Errorf("open trip %q %s", k, by)
	}
	// A planned return after six months warns at once; one within six months never does.
	late, soon := d(2027, 1, 15), d(2026, 9, 1)
	tr.ReturnedOn = &late
	if k, _ := de.absenceKey(tr, d(2026, 6, 2)); k == "" {
		t.Error("planned long stay")
	}
	tr.ReturnedOn = &soon
	if k, _ := de.absenceKey(tr, d(2026, 6, 2)); k != "" {
		t.Error("short stay warned")
	}
	// Past stays and proposals make none.
	tr.ReturnedOn = &late
	if k, _ := de.absenceKey(tr, d(2027, 2, 1)); k != "" {
		t.Error("past stay warned")
	}
	tr.Status = StatusProposed
	if k, _ := de.absenceKey(tr, d(2026, 10, 15)); k != "" {
		t.Error("proposal warned")
	}
}

func TestNEKeyAndFamily(t *testing.T) {
	h := Holder{ID: uuid.New(), GermanLevel: "b1"}
	ready := d(2025, 1, 1)
	r := Readiness{NE: &Settlement{Track: "blue_card", ReadyOn: &ready}}
	if de.neKey(h, r, d(2024, 11, 5)) != "" || de.neKey(h, r, d(2024, 11, 6)) == "" {
		t.Error("NE to-do 8 weeks before")
	}
	r.Settled = true
	if de.neKey(h, r, d(2025, 2, 1)) != "" {
		t.Error("settled")
	}
	other := uuid.New()
	bc := doc(other, KindBlueCard, dp(2024, 1, 1), dp(2028, 1, 1), "")
	if !familyOfBlueCard(h.ID, []Document{bc}, d(2026, 1, 1)) || familyOfBlueCard(other, []Document{bc}, d(2026, 1, 1)) {
		t.Error("familyOfBlueCard")
	}
	ne := doc(other, KindSettlementPermit, dp(2025, 1, 1), dp(2032, 1, 1), "")
	if familyOfBlueCard(h.ID, []Document{bc, ne}, d(2026, 1, 1)) {
		t.Error("a Blue Card replaced by an NE still counted")
	}
}

func TestTexts(t *testing.T) {
	ready := d(2025, 1, 1)
	s := &Settlement{Basis: "§ 18c Abs. 2 AufenthG", ReadyOn: &ready, TitleMonths: 20, RequiredMonths: 21, RVMonths: 19,
		Checks: []Check{{Key: "language", Level: "b1"}, {Key: "test", OK: true}, {Key: "livelihood"}}}
	for _, l := range []string{"ru", "en"} {
		title, notes := de.of().SettlementText("Max", s, l)
		if !strings.Contains(title, "01.01.2025") || !strings.Contains(notes, "B1") {
			t.Errorf("%s: %q %q", l, title, notes)
		}
		title, notes = de.of().AbsenceText("Max", d(2026, 12, 1), 6, "§ 51 Abs. 1 Nr. 7 AufenthG", l)
		if !strings.Contains(title, "01.12.2026") || !strings.Contains(notes, "§12b") {
			t.Errorf("%s: %q %q", l, title, notes)
		}
		if !strings.Contains(reviewText(l), "ВНЖ") && !strings.Contains(reviewText(l), "permits") {
			t.Error("review")
		}
		for _, k := range Kinds {
			if k == KindPINLetter || k == KindOther {
				continue
			}
			dd := doc(uuid.New(), k, nil, dp(2027, 1, 1), "")
			if title, _ := de.of().RenewalText(dd, *docEnd(dd), "", d(2026, 12, 1), l); title == "" {
				t.Errorf("%s %s: no title", l, k)
			}
		}
	}
}
