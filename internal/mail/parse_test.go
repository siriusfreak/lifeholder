package mail

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseMessage(t *testing.T) {
	t.Run("plain text with quote and list-unsubscribe", func(t *testing.T) {
		raw := rawMail(`"REWE Markt" <ebon@rewe.de>`, "=?utf-8?q?Dein_eBon_vom_18.11.2026?=",
			"Summe: 54,12 EUR\r\n\r\nAm 17.11.2026 schrieb Bob <bob@example.com>:\r\n> alte Nachricht",
			"List-Unsubscribe: <mailto:unsub@rewe.de>")
		p, err := parseMessage([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if p.FromAddr != "ebon@rewe.de" || p.FromName != "REWE Markt" || p.Subject != "Dein eBon vom 18.11.2026" ||
			!p.ListUnsubscribe || p.Date.IsZero() {
			t.Fatalf("headers: %+v", p)
		}
		if p.Text != "Summe: 54,12 EUR" {
			t.Fatalf("text = %q", p.Text)
		}
	})
	t.Run("html only with a pdf attachment", func(t *testing.T) {
		raw := rawMailWithPDF("Vodafone <rechnung@vodafone.de>", "Ihre Rechnung November",
			`<html><body><h1>Rechnung</h1><p>Betrag: <b>39,99 €</b></p><img src="https://t.example/p.gif"></body></html>`)
		p, err := parseMessage([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(p.Text, "# Rechnung") || !strings.Contains(p.Text, "**39,99 €**") || strings.Contains(p.Text, "p.gif") {
			t.Fatalf("html not converted to markdown: %q", p.Text)
		}
		if len(p.Attachments) != 1 || p.Attachments[0].Filename != "Rechnung.pdf" || !isPDF(p.Attachments[0]) {
			t.Fatalf("attachments: %+v", p.Attachments)
		}
		if p.ListUnsubscribe {
			t.Error("no List-Unsubscribe header")
		}
	})
	t.Run("sender verification", func(t *testing.T) {
		const gmailPass = "Authentication-Results: mx.google.com;\r\n       dkim=pass header.i=@datev.de header.s=s1 header.b=abc;\r\n" +
			"       spf=pass (google.com: domain of noreply@datev.de designates 1.2.3.4 as permitted sender) smtp.mailfrom=noreply@datev.de;\r\n" +
			"       dmarc=pass (p=REJECT sp=REJECT dis=NONE) header.from=datev.de"
		tests := []struct {
			name    string
			from    string
			headers []string
			want    bool
		}{
			{"gmail reports dmarc pass", "DATEV <noreply@datev.de>", []string{gmailPass}, true},
			{"no authentication results", "DATEV <noreply@datev.de>", nil, false},
			{"dmarc fail", "DATEV <noreply@datev.de>", []string{"Authentication-Results: mx.google.com; dmarc=fail (p=REJECT) header.from=datev.de"}, false},
			{"pass for another domain", "DATEV <noreply@datev.de>", []string{"Authentication-Results: mx.google.com; dmarc=pass header.from=evil.example"}, false},
			{"forged header from another server", "DATEV <noreply@datev.de>", []string{"Authentication-Results: mx.evil.example; dmarc=pass header.from=datev.de"}, false},
			{"forged gmail header below gmail's own", "DATEV <noreply@datev.de>", []string{
				"Authentication-Results: mx.google.com; dmarc=fail header.from=datev.de",
				"Authentication-Results: mx.google.com; dmarc=pass header.from=datev.de"}, false},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				p, err := parseMessage([]byte(rawMail(tc.from, "Neue Lohnabrechnung", "x", tc.headers...)))
				if err != nil {
					t.Fatal(err)
				}
				if p.SenderVerified != tc.want {
					t.Fatalf("SenderVerified = %v, want %v", p.SenderVerified, tc.want)
				}
			})
		}
	})
	t.Run("not a pdf despite the name", func(t *testing.T) {
		if isPDF(parsedAttachment{Filename: "x.pdf", MIMEType: "application/pdf", Data: []byte("<html>")}) {
			t.Error("a fake pdf passed")
		}
	})
}

func TestClassifyByRules(t *testing.T) {
	tests := []struct {
		name string
		in   ruleInput
		want ruleResult
	}{
		{"carrier needs the llm for tracking", ruleInput{FromAddr: "noreply@dhl.de"}, ruleResult{Kind: KindShipping, Merchant: "DHL"}},
		{"subdomain of a bank is final", ruleInput{FromAddr: "info@mail.dkb.de", SenderVerified: true}, ruleResult{Kind: KindBank, Final: true, Merchant: "DKB"}},
		{"payroll portal", ruleInput{FromAddr: "noreply@datev.de", SenderVerified: true}, ruleResult{Kind: KindPayslipNotice, Final: true, Merchant: "DATEV"}},
		{"forged payroll portal is only a hint", ruleInput{FromAddr: "noreply@datev.de"}, ruleResult{Kind: KindPayslipNotice, Merchant: "DATEV"}},
		{"forged bank is only a hint", ruleInput{FromAddr: "info@dkb.de"}, ruleResult{Kind: KindBank, Merchant: "DKB"}},
		{"look-alike domain is not the bank", ruleInput{FromAddr: "x@notdkb.de"}, ruleResult{}},
		{"social", ruleInput{FromAddr: "a@b.example", Labels: []string{"INBOX", "CATEGORY_SOCIAL"}}, ruleResult{Kind: KindNewsletter, Final: true}},
		// Gmail allows no «_» in a user name: the freemail senders below are no real mailboxes.
		{"person on freemail", ruleInput{FromAddr: "erika_muster@gmail.com"}, ruleResult{Kind: KindPersonal, Final: true}},
		{"freemail newsletter is not personal", ruleInput{FromAddr: "verein_muster@gmail.com", ListUnsubscribe: true}, ruleResult{}},
		{"promotion without a deal", ruleInput{FromAddr: "news@shop.example", Subject: "Unsere Neuheiten",
			Labels: []string{"CATEGORY_PROMOTIONS"}, ListUnsubscribe: true}, ruleResult{Kind: KindNewsletter, Final: true}},
		{"promotion with a discount", ruleInput{FromAddr: "news@bahn.de", Subject: "25 % Rabatt auf Ihre nächste Reise",
			Labels: []string{"CATEGORY_PROMOTIONS"}, ListUnsubscribe: true}, ruleResult{Kind: KindOffer}},
		{"russian promo code in body", ruleInput{FromAddr: "a@shop.example", Body: "Ваш промокод: ABC",
			Labels: []string{"CATEGORY_PROMOTIONS"}, ListUnsubscribe: true}, ruleResult{Kind: KindOffer}},
		{"unknown shop mail goes to the llm", ruleInput{FromAddr: "order@zalando.de"}, ruleResult{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyByRules(tc.in); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestGmailMethodSet pins the Gmail port (§9.3): reading, labels and label changes only; no
// send, draft, trash, delete, filter or settings path exists.
func TestGmailMethodSet(t *testing.T) {
	typ := reflect.TypeFor[Gmail]()
	var got []string
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	want := []string{"CreateLabel", "GetRaw", "History", "Labels", "ListMessageIDs", "ModifyLabels", "Profile"}
	if !slices.Equal(got, want) {
		t.Fatalf("Gmail methods = %v, want %v", got, want)
	}
	for _, m := range got {
		for _, banned := range []string{"Send", "Draft", "Trash", "Delete", "Filter", "Forward", "Setting"} {
			if strings.Contains(m, banned) {
				t.Errorf("method %s mutates beyond labels", m)
			}
		}
	}
}
