package agenttools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestMaskResult(t *testing.T) {
	owner := uuid.New()
	id := uuid.NewString()
	out := map[string]any{
		"items": []any{
			map[string]any{"id": id, "kind": "document", "title": "Rechnung Anna Muster", "amount": "12.50", "total_eur": 99.0,
				"excerpt": "IBAN DE89 3704 0044 0532 0130 00, bitte zahlen", "date": "2026-11-02", "count": 3.0},
		},
		"balance": "1.234,56 EUR",
	}
	out, env := Sealer{Sources: SourceTable{"t": {Untrusted: []string{SourceScan}}}}.Seal("t", out, owner)
	if env.Untrusted["items[].excerpt"].Source != SourceScan {
		t.Fatalf("envelope = %+v", env.Untrusted)
	}
	none, counts := MaskResult(out, env, Masking{})
	if len(counts) != 0 || none["balance"] != "1.234,56 EUR" {
		t.Fatalf("nothing to mask: %v %v", none, counts)
	}
	got, counts := MaskResult(out, env, Masking{Classes: []string{"iban", MaskAmount, MaskMemberName}, Members: []string{"Anna Muster"}})
	b, _ := json.Marshal(got)
	s := string(b)
	for _, want := range []string{`"title":"Rechnung ‹member›"`, `"amount":"‹amount›"`, `"total_eur":"‹amount›"`, `"balance":"‹amount›"`,
		"[IBAN_DE_1]", `"id":"` + id + `"`, `"date":"2026-11-02"`, `"count":3`, `"envelope":`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if counts["iban"] != 1 || counts[MaskAmount] != 3 || counts[MaskMemberName] != 1 {
		t.Fatalf("counts = %v", counts)
	}
	got, counts = MaskResult(out, env, Masking{Classes: []string{MaskDocumentText}})
	b, _ = json.Marshal(got)
	if !strings.Contains(string(b), "‹document text, ") || strings.Contains(string(b), "bitte zahlen") || counts[MaskDocumentText] < 1 {
		t.Fatalf("document text: %s %v", b, counts)
	}
	if c, ok := CanonicalMask([]string{"amount", "iban"}); !ok || strings.Join(c, ",") != "iban,amount" {
		t.Fatalf("canonical = %v %v", c, ok)
	}
	if _, ok := CanonicalMask([]string{"secrets"}); ok {
		t.Fatal("unknown class accepted")
	}
}

func TestResultNeedsApproval(t *testing.T) {
	if !ResultNeedsApproval(map[string]any{"results": []any{map[string]any{"status": "executed"},
		map[string]any{"status": "refused", "error_class": "needs_approval", "decide_url": "https://x/decide/1"}}}) {
		t.Fatal("needs_approval not seen")
	}
	if ResultNeedsApproval(map[string]any{"results": []any{map[string]any{"status": "refused", "error_class": "expired"}}}) {
		t.Fatal("an expired plan is no approval")
	}
}
