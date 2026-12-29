package documents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestNormalizeTaxPerson(t *testing.T) {
	for in, want := range map[string]string{"owner": "self", "spouse": "other_member", "self": "self",
		"other_member": "other_member", "joint": "joint", "unknown": "unknown", "": "unknown", "partner": "unknown"} {
		if got := NormalizeTaxPerson(in); got != want {
			t.Errorf("NormalizeTaxPerson(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMemberNamed(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	ms := []namedMember{{a, "Anna Müller"}, {b, "Boris"}, {c, "  "}}
	for _, tc := range []struct {
		text string
		want uuid.UUID
		ok   bool
	}{
		{"Lohnabrechnung für Herrn BORIS MUELLER", b, true},
		{"Frau Anna Mueller, Musterweg 1", a, true},
		{"Eheleute Anna und Boris Müller", uuid.Nil, false},
		{"Anna Schmidt", uuid.Nil, false},
		{"Borisov GmbH", uuid.Nil, false},
		{"", uuid.Nil, false},
	} {
		got, ok := memberNamed(ms, tc.text)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%q: %v %v", tc.text, got, ok)
		}
	}
}

// An extraction that says the document concerns one person is matched against the members' names
// printed on it (ADR 0008 §6): another member's payslip added by Anna is that member's; a letter
// naming both, or an answer of joint, keeps the model's word.
func TestExtractMatchesTheTaxPerson(t *testing.T) {
	for _, tc := range []struct {
		name, person, text, want string
		member                   bool
	}{
		{"another member's", "self", "Entgeltabrechnung Herr Boris Muster", "other_member", true},
		{"the owner's", "other_member", "Rechnung an Anna Muster", "self", true},
		{"both named", "self", "Anna Muster und Boris Muster", "self", false},
		{"joint", "joint", "Boris Muster", "joint", false},
		{"nobody named", "self", "Kassenbon", "self", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			if err := f.db.AsSystem(ctx, "test", func(tx pgx.Tx) error {
				for id, n := range map[uuid.UUID]string{f.hh.A.UserID: "Anna Muster", f.hh.B.UserID: "Boris"} {
					if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2 WHERE id = $1`, id, n); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			answer := strings.Replace(strings.Replace(sampleExtraction, `"person":"joint"`, `"person":"`+tc.person+`"`, 1),
				`"full_text":"Bescheid für 2025 über Einkommensteuer"`, `"full_text":"`+tc.text+`"`, 1)
			ex := &fakeExtractor{res: &llm.Extraction{JSON: json.RawMessage(answer), Provider: "anthropic", Model: "m", Attempts: 1}}
			doc := f.upload(t, f.hh.A, pdf, scope.Household)
			w := NewExtractWorker(f.db, f.blobs, ex, f.outbox, false, discard)
			if _, err := jobstest.Run(t, f.db, w, ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: doc.ID}, nil); err != nil {
				t.Fatal(err)
			}
			got, err := f.svc.Get(ctx, f.hh.B, doc.ID)
			if err != nil {
				t.Fatal(err)
			}
			var x struct {
				TaxRelevance struct {
					Person   string `json:"person"`
					MemberID string `json:"person_member_id"`
					Category string `json:"category"`
				} `json:"tax_relevance"`
				FullText string `json:"full_text"`
			}
			if err := json.Unmarshal(got.Extracted, &x); err != nil {
				t.Fatal(err)
			}
			wantMember := ""
			if tc.member {
				wantMember = f.hh.B.UserID.String()
				if tc.want == "self" {
					wantMember = f.hh.A.UserID.String()
				}
			}
			if x.TaxRelevance.Person != tc.want || x.TaxRelevance.MemberID != wantMember || x.TaxRelevance.Category != "none" ||
				x.FullText != tc.text {
				t.Errorf("stored %+v", x)
			}
		})
	}
	// "Boris" alone is a name of two letters or more: the match needs every word of it.
	if _, ok := memberNamed([]namedMember{{uuid.New(), "Boris"}}, "Boris Muster"); !ok {
		t.Error("a first name alone does not match")
	}
}

// The v2 schema takes v2's persons and refuses v1's.
func TestExtractionSchemaV2Persons(t *testing.T) {
	ex := llm.NewExtractor(scriptedSource{scriptedModel{sampleExtraction}}, "claude-sonnet-5-5", discard)
	if _, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: ExtractionTask, Instructions: instructions("en", prompts.Default()).Text,
		Text: "x", Schema: ExtractionSchema}); err != nil {
		t.Fatalf("v2 answer: %v", err)
	}
	old := strings.Replace(sampleExtraction, `"person":"joint"`, `"person":"spouse"`, 1)
	ex = llm.NewExtractor(scriptedSource{scriptedModel{old}}, "claude-sonnet-5-5", discard)
	if _, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: ExtractionTask, Instructions: "x", Text: "x",
		Schema: ExtractionSchema}); err == nil {
		t.Error("v1's spouse accepted by the v2 schema")
	}
}
