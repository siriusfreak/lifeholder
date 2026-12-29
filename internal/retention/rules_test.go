package retention

import (
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }

var me = uuid.MustParse("00000000-0000-0000-0000-00000000000a")

func doc(typ, title, cat string, date string) Document {
	d := Document{ID: uuid.New(), OwnerID: me, DocType: typ, Title: title, TaxCategory: cat, HasCopy: true,
		OriginalLocation: "Ordner 1", CreatedAt: day("2026-01-01")}
	if date != "" {
		d.Date = ptr(day(date))
	}
	return d
}

// Every rule cites a law (a § or Art. with its act).
func TestEveryRuleHasSource(t *testing.T) {
	cite := regexp.MustCompile(`§\s*\d+[a-z]?.*\b(UStG|AO|BGB|ZPO|SGB VI|AufenthG|StAG|FeV|PStG)\b`)
	seen := map[string]bool{}
	for _, r := range Rules {
		if !cite.MatchString(r.Source) {
			t.Errorf("rule %s: source %q cites no law", r.Code, r.Source)
		}
		seen[r.Code] = true
	}
	for _, c := range []string{RuleNeverPermit, RuleNeverCivil, RulePayslip, RuleLease, RuleHandwerker, RuleTax, RuleInvoice, RuleReceipt} {
		if !seen[c] {
			t.Errorf("rule %s has no table row", c)
		}
	}
}

// A Handwerker invoice from 2023 may be shredded from 1 January 2026 (§14b Abs. 1 Satz 5 UStG).
func TestHandwerkerInvoice(t *testing.T) {
	d := doc("invoice", "Malerbetrieb Schulz Rechnung", "Handwerkerleistung_35a", "2023-06-14")
	dec := Decide(d, Context{Viewer: me})
	if dec.Rule != RuleHandwerker || dec.KeepUntil == nil || !dec.KeepUntil.Equal(day("2025-12-31")) {
		t.Fatalf("decision %+v", dec)
	}
	if dec.Shreddable(day("2025-12-31")) {
		t.Error("shreddable on 31.12.2025")
	}
	if !dec.Shreddable(day("2026-01-01")) {
		t.Error("not shreddable on 1.1.2026")
	}
	// A known Bescheid for 2023 under Vorbehalt keeps it until the Festsetzungsfrist.
	c := Context{Viewer: me, Bescheide: map[int]Bescheid{2023: {Issued: day("2024-07-01"), Vorbehalt: true}}}
	if dec := Decide(d, c); dec.KeepUntil == nil || !dec.KeepUntil.Equal(day("2028-12-31")) {
		t.Errorf("under Vorbehalt %+v", dec)
	}
}

func TestNeverRules(t *testing.T) {
	for _, tc := range []struct{ title, text, rule string }{
		{"Aufenthaltstitel", "", RuleNeverPermit},
		{"Scan 12", "Bundesrepublik Deutschland Reisepass", RuleNeverPermit},
		{"Geburtsurkunde Anna", "", RuleNeverCivil},
		{"Arbeitszeugnis ACME", "", RuleNeverCivil},
		{"Testament", "", RuleNeverCivil},
	} {
		d := doc("other", tc.title, "", "2001-01-01")
		d.Text = tc.text
		dec := Decide(d, Context{Viewer: me})
		if dec.Rule != tc.rule || !dec.Never() || dec.Shreddable(day("2100-01-01")) {
			t.Errorf("%s: %+v", tc.title, dec)
		}
	}
	// An invoice naming an Urkunde (a translation) is an invoice.
	d := doc("invoice", "Übersetzung Geburtsurkunde", "", "2020-03-01")
	if dec := Decide(d, Context{Viewer: me}); dec.Rule != RuleInvoice {
		t.Errorf("translation invoice %+v", dec)
	}
}

func TestTaxEvidence(t *testing.T) {
	d := doc("receipt", "Fachbuch", "Werbungskosten", "2024-03-10")
	d.TaxYear = ptr(2024)
	dec := Decide(d, Context{Viewer: me})
	if dec.Rule != RuleTax || dec.Condition != CondBescheid || !dec.KeepUntil.Equal(day("2031-12-31")) {
		t.Fatalf("no Bescheid %+v", dec)
	}
	// Regression: a final Bescheid issued 2025-06-02 can still be changed until the Festsetzungsfrist
	// ends (§§ 169, 170, 172 ff. AO): the evidence and the Bescheid itself stay until 31.12.2029.
	c := Context{Viewer: me, Bescheide: map[int]Bescheid{2024: {Issued: day("2025-06-02")}}}
	dec = Decide(d, c)
	if dec.Condition != "" || dec.KeepUntil == nil || !dec.KeepUntil.Equal(day("2029-12-31")) {
		t.Fatalf("final Bescheid %+v", dec)
	}
	if dec.Shreddable(day("2025-08-01")) || dec.Shreddable(day("2029-12-31")) || !dec.Shreddable(day("2030-01-01")) {
		t.Error("final Bescheid: wrong shred day")
	}
	n := doc("tax_notice", "Bescheid für 2024 über Einkommensteuer", "", "2025-06-02")
	n.TaxYear = ptr(2024)
	if dec := Decide(n, c); dec.Rule != RuleTax || dec.Shreddable(day("2025-08-01")) {
		t.Errorf("Bescheid itself %+v", dec)
	}
}

func TestIsBescheid(t *testing.T) {
	d := doc("tax_notice", "Bescheid für 2024 über Einkommensteuer", "", "2025-06-02")
	d.Text = "Die Festsetzung steht unter dem Vorbehalt der Nachprüfung (§ 164 AO)."
	y, b, ok := IsBescheid(d)
	if !ok || y != 2024 || !b.Vorbehalt {
		t.Fatalf("%d %+v %v", y, b, ok)
	}
	d.Text += " Der Vorbehalt der Nachprüfung wird aufgehoben."
	if _, b, _ := IsBescheid(d); b.Vorbehalt {
		t.Error("lifted Vorbehalt still counted")
	}
}

func TestPayslip(t *testing.T) {
	d := doc("payslip", "Verdienstabrechnung 03/2022", "", "2022-03-31")
	if dec := Decide(d, Context{Viewer: me}); dec.Condition != CondKontenklaerung || dec.Shreddable(day("2030-01-01")) {
		t.Errorf("no pension data %+v", dec)
	}
	k := KontenStatus{HasVerlauf: true, Through: ptr(day("2023-12-31"))}
	dec := Decide(d, Context{Viewer: me, Konten: &k})
	if dec.Condition != "" || !dec.Shreddable(day("2026-01-01")) {
		t.Errorf("clarified %+v", dec)
	}
	k.OpenFindings = 1
	if dec := Decide(d, Context{Viewer: me, Konten: &k}); dec.Condition != CondKontenklaerung {
		t.Errorf("open findings %+v", dec)
	}
	d.OwnerID = uuid.New()
	k.OpenFindings = 0
	if dec := Decide(d, Context{Viewer: me, Konten: &k}); dec.Condition != CondOwnerPension {
		t.Errorf("spouse's payslip %+v", dec)
	}
}

func TestLease(t *testing.T) {
	d := doc("contract", "Mietvertrag Wohnung", "", "2019-05-01")
	d.Issuer = "Hausverwaltung Müller GmbH"
	if dec := Decide(d, Context{Viewer: me}); dec.Rule != RuleLease || dec.Condition != CondKautionUnknown {
		t.Fatalf("untracked %+v", dec)
	}
	c := Context{Viewer: me, Deposits: []Deposit{{Counterparty: "Hausverwaltung Müller", Open: true, OwnerID: me}}}
	if dec := Decide(d, c); dec.Condition != CondKautionOpen {
		t.Errorf("open %+v", dec)
	}
	// A contract linked to a «Договоры» subscription that speaks of the flat is a lease by its link.
	linked := doc("contract", "Vertrag Nr. 4711", "", "2019-05-01")
	linked.Issuer = "Hausverwaltung Müller GmbH"
	if dec := Decide(linked, Context{Viewer: me}); dec.Rule == RuleLease {
		t.Errorf("unlinked contract taken for a lease %+v", dec)
	}
	linked.Links = []string{"subscription:contract"}
	if dec := Decide(linked, Context{Viewer: me}); dec.Rule != RuleLease {
		t.Errorf("linked lease %+v", dec)
	}
	c.Deposits = []Deposit{{Counterparty: "Hausverwaltung Müller", PaidOn: ptr(day("2025-02-10")), OwnerID: me},
		{Counterparty: "Vonovia", Open: true, OwnerID: me}}
	dec := Decide(d, c)
	// § 548 Abs. 1 BGB: six months after the Kaution came back.
	if dec.Condition != "" || !dec.KeepUntil.Equal(day("2025-08-10")) || dec.Shreddable(day("2025-08-10")) ||
		!dec.Shreddable(day("2025-08-11")) {
		t.Errorf("repaid %+v", dec)
	}
}

// Regression: an earlier flat's repaid Kaution, a landlord sharing only a legal form or trade word, or the
// spouse's private deposit never make the current lease shreddable.
func TestLeaseOtherKaution(t *testing.T) {
	spouse := uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	cur := doc("contract", "Mietvertrag Wohnung Neukölln", "", "2024-05-01")
	cur.Issuer = "Neue Wohnbau GmbH"
	today := day("2026-11-21")
	for name, deps := range map[string][]Deposit{
		"legal-form word": {{Counterparty: "Alte Wohnbau GmbH Berlin", PaidOn: ptr(day("2024-08-01")), OwnerID: me}},
		"no name match":   {{Counterparty: "Vermieter Schulz", PaidOn: ptr(day("2024-03-01")), OwnerID: me}},
		"before lease":    {{Counterparty: "Neue Wohnbau GmbH", PaidOn: ptr(day("2024-03-01")), OwnerID: me}},
		"spouse private":  {{Counterparty: "Neue Wohnbau GmbH", PaidOn: ptr(day("2025-01-01")), OwnerID: spouse}},
	} {
		dec := Decide(cur, Context{Viewer: spouse, Deposits: deps})
		if dec.Rule != RuleLease || dec.Shreddable(today) || dec.Condition != CondKautionUnknown {
			t.Errorf("%s: %+v", name, dec)
		}
	}
	// The household's own deposit with the same landlord, repaid after the lease began, decides.
	dec := Decide(cur, Context{Viewer: spouse, Deposits: []Deposit{{Counterparty: "Neue Wohnbau", Shared: true,
		OwnerID: spouse, PaidOn: ptr(day("2026-01-15"))}}})
	if !dec.KeepUntil.Equal(day("2026-07-15")) || !dec.Shreddable(today) {
		t.Errorf("shared own deposit %+v", dec)
	}
}

func TestInvoiceAndReceipt(t *testing.T) {
	if dec := Decide(doc("invoice", "Telekom", "none", "2021-05-05"), Context{}); dec.Rule != RuleInvoice ||
		!dec.KeepUntil.Equal(day("2024-12-31")) {
		t.Errorf("invoice %+v", dec)
	}
	if dec := Decide(doc("receipt", "Media Markt", "", "2024-02-29"), Context{}); dec.Rule != RuleReceipt ||
		!dec.KeepUntil.Equal(day("2026-03-01")) {
		t.Errorf("receipt %+v", dec)
	}
	if dec := Decide(doc("bank_letter", "Kontoauszug", "", "2020-01-01"), Context{}); dec.Rule != "" {
		t.Errorf("bank letter %+v", dec)
	}
}
