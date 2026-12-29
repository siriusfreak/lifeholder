package llm

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestDetectClasses(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     map[Class]int
	}{
		{"iban grouped", "Bitte überweisen an DE89 3704 0044 0532 0130 00 BIC COBADEFFXXX", map[Class]int{ClassIBAN: 1}},
		{"iban compact and foreign", "IBAN: DE89370400440532013000, GB82WEST12345698765432", map[Class]int{ClassIBAN: 2}},
		{"iban bad checksum", "DE89 3704 0044 0532 0130 01", nil},
		{"sepa creditor id is no iban", "Gläubiger-Identifikationsnummer DE98ZZZ09999999999", nil},
		{"passport", "Passport No. C01X00T47, valid until 2031", map[Class]int{ClassIDDocument: 1}},
		{"residence permit", "Residence permit number: Y1234567X", map[Class]int{ClassIDDocument: 1}},
		{"russian passport", "загранпаспорт 72 1234567", map[Class]int{ClassIDDocument: 1}},
		{"passwort is no passport", "Passwort: Sommer2024", nil},
		{"mrz", "P<D<<MUSTERMANN<<ERIKA<<<<<<<<<<<<<<<<<<<<<<\nC01X00T478D<<6408125F2702283<<<<<<<<<<<<<<<4", map[Class]int{ClassIDDocument: 1}},
		{"card", "Karte 4111 1111 1111 1111 belastet", map[Class]int{ClassCard: 1}},
		{"masked card stays", "Visa ****1111", nil},
		{"card failing luhn", "4111 1111 1111 1112", nil},
		{"phone international", "Rückruf unter +49 30 1234567 oder +49 (0)151 23456789", map[Class]int{ClassPhone: 2}},
		{"phone bracketed labelled", "Phone: (415) 555-0132", map[Class]int{ClassPhone: 1}},
		{"national number without label", "Kundennummer 030 12345678", nil},
		{"amounts and dates", "Summe 1.234.567,89 EUR am 2026-11-22, Rechnung 2026-000123", nil},
		// The national identifiers are a country pack's (packs/de/redact_test.go): the core alone
		// has no recogniser of them.
		{"tax id without a pack", "Tax ID: 86095742719", nil},
		{"sv-nr without a pack", "65 170839 J 00 3", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := map[Class]int{}
			for _, sp := range detect(tc.in) {
				got[sp.class]++
			}
			if len(got) != len(tc.want) {
				t.Fatalf("detect(%q) = %v, want %v", tc.in, got, tc.want)
			}
			for c, n := range tc.want {
				if got[c] != n {
					t.Fatalf("detect(%q) = %v, want %v", tc.in, got, tc.want)
				}
			}
		})
	}
}

func TestPlaceholdersRoundTrip(t *testing.T) {
	in := "Von DE89 3704 0044 0532 0130 00 an DE89370400440532013000; Karte 4111 1111 1111 1111; Tel +49 30 1234567"
	masked, back, red := Placeholders(in)
	for _, leak := range []string{"3704", "4111", "1234567"} {
		if strings.Contains(masked, leak) {
			t.Fatalf("masked text leaks %q: %s", leak, masked)
		}
	}
	// The same IBAN in two spellings is one placeholder; its country stays visible.
	if strings.Count(masked, "[IBAN_DE_1]") != 2 || strings.Contains(masked, "IBAN_DE_2") {
		t.Fatalf("masked = %s", masked)
	}
	if red.Masked[ClassIBAN] != 1 || red.Masked[ClassCard] != 1 || red.Masked[ClassPhone] != 1 {
		t.Fatalf("redaction = %+v", red)
	}
	// The answer gets the originals back, also when the model dropped the brackets; unknown
	// placeholders stay.
	ans := back(`{"iban":"[IBAN_DE_1]","card":"CARD_1","x":"[PHONE_9]"}`)
	if ans != `{"iban":"DE89 3704 0044 0532 0130 00","card":"4111 1111 1111 1111","x":"[PHONE_9]"}` {
		t.Fatalf("unmasked = %s", ans)
	}
	kept, _, red := Placeholders(in, ClassPhone)
	if !strings.Contains(kept, "+49 30 1234567") || red.Kept[ClassPhone].N != 1 {
		t.Fatalf("kept = %s %+v", kept, red)
	}
}

// echoLLM answers with the request's text and calls a tool with it, so a test sees what the
// backend received and what comes back.
type echoLLM struct {
	name string
	mu   sync.Mutex
	seen []*model.LLMRequest
	err  error
}

func (e *echoLLM) Name() string { return e.name }

func (e *echoLLM) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		e.mu.Lock()
		e.seen = append(e.seen, req)
		e.mu.Unlock()
		if e.err != nil {
			yield(nil, e.err)
			return
		}
		var b strings.Builder
		for _, c := range req.Contents {
			for _, p := range c.Parts {
				b.WriteString(p.Text)
			}
		}
		resp := &model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			genai.NewPartFromText(b.String()),
			{FunctionCall: &genai.FunctionCall{Name: "lookup", Args: map[string]any{"q": b.String()}}},
		}}, ModelVersion: e.name + "-v1", UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 4}}
		yield(resp, nil)
	}
}

type callSink struct {
	mu    sync.Mutex
	calls []Call
}

func (s *callSink) LogCall(_ context.Context, c Call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, c)
}

type prefsFunc func(context.Context, scope.Scope) ([]Class, error)

func (f prefsFunc) DisabledClasses(ctx context.Context, s scope.Scope) ([]Class, error) {
	return f(ctx, s)
}

func TestRedactingModel(t *testing.T) {
	primary, fallback := &echoLLM{name: "claude", err: errors.New("overloaded")}, &echoLLM{name: "glm"}
	sink := &callSink{}
	p := NewProvider(Backend{Name: "anthropic", Build: func(string) model.LLM { return primary }},
		WithFallbackBackend(Backend{Name: ProviderOpenAICompat, Build: func(string) model.LLM { return fallback }}, "glm"))
	p.UseCallLog(sink)
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	p.UseRedactionPrefs(prefsFunc(func(_ context.Context, s scope.Scope) ([]Class, error) {
		if s != me {
			t.Errorf("settings read for %v", s)
		}
		return []Class{ClassPhone}, nil
	}))
	ctx := scope.With(context.Background(), me)

	toolResult := map[string]any{"accounts": []any{map[string]any{"iban": "DE89370400440532013000"}}}
	req := &model.LLMRequest{
		Config: &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText("Example: Karte 4111111111111111", genai.RoleUser)},
		Contents: []*genai.Content{
			genai.NewContentFromText("Meine IBAN DE89370400440532013000, Tel +49 30 1234567", genai.RoleUser),
			{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{Name: "accounts", Response: toolResult}}}},
		},
	}
	var got []*model.LLMResponse
	for r, err := range p.Model("claude-sonnet-5-5", Policy{AllowFallback: true, Task: "agent.turn"}).GenerateContent(ctx, req, false) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}

	// Both backends saw the same masked request; the caller's request is untouched.
	for _, be := range []*echoLLM{primary, fallback} {
		sent := be.seen[0]
		if txt := sent.Contents[0].Parts[0].Text; txt != "Meine IBAN [IBAN_DE_1], Tel +49 30 1234567" {
			t.Fatalf("%s saw %q", be.name, txt)
		}
		if sys := sent.Config.SystemInstruction.Parts[0].Text; sys != "Example: Karte [CARD_1]" {
			t.Fatalf("%s system %q", be.name, sys)
		}
		js, _ := json.Marshal(sent.Contents[1].Parts[0].FunctionResponse.Response)
		if strings.Contains(string(js), "DE89") || !strings.Contains(string(js), "[IBAN_DE_1]") {
			t.Fatalf("%s tool result %s", be.name, js)
		}
	}
	if req.Contents[0].Parts[0].Text != "Meine IBAN DE89370400440532013000, Tel +49 30 1234567" ||
		toolResult["accounts"].([]any)[0].(map[string]any)["iban"] != "DE89370400440532013000" {
		t.Fatal("the caller's request was changed")
	}
	// The answer and the tool call carry the original again.
	ans := got[len(got)-1].Content.Parts
	if !strings.Contains(ans[0].Text, "DE89370400440532013000") || !strings.Contains(ans[1].FunctionCall.Args["q"].(string), "DE89370400440532013000") {
		t.Fatalf("answer %q / %v", ans[0].Text, ans[1].FunctionCall.Args)
	}

	// One log row per backend that saw the request: the failed primary and the answering fallback.
	if len(sink.calls) != 2 {
		t.Fatalf("calls %+v", sink.calls)
	}
	first, second := sink.calls[0], sink.calls[1]
	if first.Provider != "anthropic" || first.Outcome != OutcomeError || second.Provider != ProviderOpenAICompat ||
		second.Model != "glm-v1" || second.Outcome != OutcomeOK || second.Usage.InputTokens != 10 || second.Scope != me ||
		second.Task != "agent.turn" {
		t.Fatalf("calls %+v / %+v", first, second)
	}
	if r := second.Redaction; r.Masked[ClassIBAN] != 1 || r.Masked[ClassCard] != 1 || r.Kept[ClassPhone] != (Kept{N: 1, Reason: KeptBySetting}) {
		t.Fatalf("redaction %+v", r)
	}
}

func TestRedactionTaskKeepsAndFailClosed(t *testing.T) {
	be := &echoLLM{name: "claude"}
	p := NewProvider(Backend{Name: "anthropic", Build: func(string) model.LLM { return be }})
	sink := &callSink{}
	p.UseCallLog(sink)
	p.UseRedactionPrefs(prefsFunc(func(context.Context, scope.Scope) ([]Class, error) {
		return nil, errors.New("db down")
	}))
	ctx := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText(
		"IBAN DE89370400440532013000 Tel +49 30 1234567", genai.RoleUser)}}
	run := func(pol Policy) string {
		for _, err := range p.Model("m", pol).GenerateContent(ctx, req, false) {
			if err != nil {
				t.Fatal(err)
			}
		}
		return be.seen[len(be.seen)-1].Contents[0].Parts[0].Text
	}
	// The verbatim transcription keeps the IBAN; the phone is still masked.
	if got := run(Policy{Task: "document_extraction.v3"}); got != "IBAN DE89370400440532013000 Tel [PHONE_1]" {
		t.Fatalf("document extraction sent %q", got)
	}
	// Settings unreadable: every class is masked.
	if got := run(Policy{Task: "mail_classification.v1"}); got != "IBAN [IBAN_DE_1] Tel [PHONE_1]" {
		t.Fatalf("mail sent %q", got)
	}
	// A caller may keep a class for one call.
	if got := run(Policy{Task: "x", Keep: KeepClasses(ClassPhone)}); got != "IBAN [IBAN_DE_1] Tel +49 30 1234567" {
		t.Fatalf("keep sent %q", got)
	}
	if k := sink.calls[0].Redaction.Kept[ClassIBAN]; k != (Kept{N: 1, Reason: KeptByTask}) {
		t.Fatalf("kept %+v", sink.calls[0].Redaction)
	}

	// No scope: masked as well, and nothing is logged (there is nobody to show it to).
	n := len(sink.calls)
	for _, err := range p.Model("m", Policy{}).GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := be.seen[len(be.seen)-1].Contents[0].Parts[0].Text; got != "IBAN [IBAN_DE_1] Tel [PHONE_1]" || len(sink.calls) != n {
		t.Fatalf("unscoped call sent %q, logged %d", got, len(sink.calls)-n)
	}
}

func TestBudgetRefusalIsNotLogged(t *testing.T) {
	p := NewProvider(Backend{Name: "anthropic", Build: func(string) model.LLM { return &echoLLM{name: "c"} }},
		WithBudget(budgetFunc(func(context.Context) error { return ErrBudgetExceeded })))
	sink := &callSink{}
	p.UseCallLog(sink)
	ctx := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	for range p.Model("m", Policy{}).GenerateContent(ctx, &model.LLMRequest{}, false) {
	}
	if len(sink.calls) != 0 {
		t.Fatalf("a call the budget stopped was logged: %+v", sink.calls)
	}
}

func TestExtractorUnmasksTheAnswer(t *testing.T) {
	// The model copies the placeholder into the JSON; the extraction holds the real IBAN.
	be := &fakeLLM{name: "claude", outs: []outcome{{resp: text(`{"iban":"[IBAN_DE_1]"}`)}}}
	p := NewProvider(Backend{Name: "anthropic", Build: func(string) model.LLM { return be }})
	sink := &callSink{}
	p.UseCallLog(sink)
	ex := NewExtractor(p, "m", nil)
	ctx := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	out, err := ex.Extract(ctx, ExtractRequest{Task: "payroll_payslip.v1", Text: "Auszahlung an DE89370400440532013000",
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["iban"],"properties":{"iban":{"type":"string"}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if string(out.JSON) != `{"iban":"DE89370400440532013000"}` {
		t.Fatalf("json %s", out.JSON)
	}
	if sent := be.reqs[0].Contents[0].Parts[0].Text; strings.Contains(sent, "DE89") {
		t.Fatalf("sent %q", sent)
	}
	if len(sink.calls) != 1 || sink.calls[0].Task != "payroll_payslip.v1" {
		t.Fatalf("calls %+v", sink.calls)
	}
}

// TestDetectReviewGaps pins the formats a review found unmasked: each case gives the exact masked
// text, so a partial match (a stray bracket, a second value left over) fails too.
func TestDetectReviewGaps(t *testing.T) {
	tabs := strings.Repeat("\t", 48)
	for _, tc := range []struct{ name, in, want string }{
		{"two ibans in a row", "DE89370400440532013000 DE44500105175407324931", "[IBAN_DE_1] [IBAN_DE_2]"},
		{"two grouped ibans in a row", "DE89 3704 0044 0532 0130 00 DE44 5001 0517 5407 3249 31", "[IBAN_DE_1] [IBAN_DE_2]"},
		{"iban across a line break", "IBAN: DE89 3704 0044\n0532 0130 00 BIC", "IBAN: [IBAN_DE_1] BIC"},
		{"iban lower case", "iban de89 3704 0044 0532 0130 00", "iban [IBAN_DE_1]"},
		{"iban no-break spaces", "DE89 3704 0044 0532 0130 00", "[IBAN_DE_1]"},
		{"iban dashes", "DE89-3704-0044-0532-0130-00", "[IBAN_DE_1]"},
		{"invalid candidate before a real iban", "XX12 DE89 3704 0044 0532 0130 00", "XX12 [IBAN_DE_1]"},
		{"lower-case word is no iban", "id42 and some more text here and there", "id42 and some more text here and there"},
		{"phone de area in brackets", "Tel. +49 (30) 1234567", "Tel. [PHONE_1]"},
		{"phone ru intl", "тел.: +7 (495) 123-45-67", "тел.: [PHONE_1]"},
		{"phone ru mobile", "+7 (916) 123-45-67", "[PHONE_1]"},
		{"phone us", "Phone: +1 (415) 555-0132", "Phone: [PHONE_1]"},
		{"phone ru national trunk", "тел. 8 (916) 123-45-67", "тел. [PHONE_1]"},
		{"phone national bracket whole", "Tel.: (030) 1234567", "Tel.: [PHONE_1]"},
		{"bracket number without label", "Artikel (030) 1234567", "Artikel (030) 1234567"},
		{"ru passport with №", "паспорт серия 45 12 № 345678", "паспорт серия [DOC_NO_1]"},
		{"ru passport with номер", "паспорт: серия 4512, номер 345678", "паспорт: серия [DOC_NO_1]"},
		{"document number after a table layout", "Document number" + tabs + "C01X00T47", "Document number" + tabs + "[DOC_NO_1]"},
		{"date and number after label", "Tax ID of 12.03.2024 123", "Tax ID of 12.03.2024 123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			masked, back, _ := Placeholders(tc.in)
			if masked != tc.want {
				t.Fatalf("Placeholders(%q) = %q, want %q", tc.in, masked, tc.want)
			}
			if got := back(masked); collapseSpace(got) != collapseSpace(tc.in) {
				t.Fatalf("back(%q) = %q, want %q", masked, got, tc.in)
			}
		})
	}
}

// TestUnmaskKeepsJSONValid: a value broken across lines comes back on one line, so an extraction
// answer that quotes it stays valid JSON.
func TestUnmaskKeepsJSONValid(t *testing.T) {
	masked, back, _ := Placeholders("IBAN DE89 3704 0044\n0532 0130 00")
	answer := back(`{"iban":"` + strings.TrimPrefix(masked, "IBAN ") + `"}`)
	var v map[string]string
	if err := json.Unmarshal([]byte(answer), &v); err != nil {
		t.Fatalf("answer %q is not JSON: %v", answer, err)
	}
	if v["iban"] != "DE89 3704 0044 0532 0130 00" {
		t.Fatalf("iban = %q", v["iban"])
	}
}
