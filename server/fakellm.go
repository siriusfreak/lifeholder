package server

import (
	"context"
	"encoding/json"
	"iter"
	"regexp"
	"strings"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// fakeExtraction is a valid document_extraction v3 answer for a household whose content languages
// include en, as every default household's do (v3's language enum is the household's content
// languages plus "other"). The fake model is compiled into every binary (tests use it without
// build tags) but only dev builds can select it from the environment.
const fakeExtraction = `{"doc_type":"other","language":"en","title":"Fake extraction",
"issuer":{"name":"Fake Issuer GmbH","vat_id":null},"date":"2026-01-02",
"amounts":{"total":"12.34","currency":"EUR","vat":[]},"line_items":[],
"tax_relevance":{"category":"none","person":"unknown","year":null},
"deadline":null,"action_required":null,"full_text":"fake transcription","summary":"Produced by the fake LLM."}`

// fakeModel answers every request with fakeExtraction.
type fakeModel struct{ id string }

func (m fakeModel) Name() string { return m.id }

func (m fakeModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	answer := strings.ReplaceAll(fakeExtraction, "\n", "")
	if req != nil && req.Config != nil && strings.HasPrefix(contentText(req.Config.SystemInstruction), "You classify purchase lines") {
		answer = fakePurchaseClasses(req.Contents)
	}
	if req != nil && req.Config != nil && strings.HasPrefix(contentText(req.Config.SystemInstruction), "You read one German insurance document") {
		answer = fakeInsuranceDoc(req.Contents)
	}
	return func(yield func(*model.LLMResponse, error) bool) {
		resp := &model.LLMResponse{
			Content:      genai.NewContentFromText(answer, genai.RoleModel),
			ModelVersion: m.id,
			TurnComplete: true,
		}
		llm.Annotate(resp, "fake", llm.Usage{InputTokens: 10, OutputTokens: 10})
		yield(resp, nil)
	}
}

// fakeModelBuilder builds the scripted model.
func fakeModelBuilder() llm.Builder {
	return func(modelID string) model.LLM { return fakeModel{id: modelID} }
}

func contentText(c *genai.Content) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range c.Parts {
		if p != nil {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

var (
	fakeClassRef  = regexp.MustCompile(`(?m)^(L\d+) \| [^|]* \| [^|]* \| ([^|]*) \|`)
	fakeComputer  = regexp.MustCompile(`(?i)laptop|macbook|thinkpad|notebook`)
	fakeFurniture = regexp.MustCompile(`(?i)bürostuhl|buerostuhl|schreibtisch`)
	fakeWorkThing = regexp.MustCompile(`(?i)monitor|tastatur|keyboard|webcam|headset`)
	fakeCourse    = regexp.MustCompile(`(?i)\bkurs\b|course|seminar`)
	fakeCraftsman = regexp.MustCompile(`(?i)arbeitskosten|malerarbeiten|handwerker|montage`)
	fakeMaterial  = regexp.MustCompile(`(?i)^material`)
)

// fakePurchaseClasses answers tax_purchase_class.v1 deterministically by keyword (dev runs, the
// seed-tax-demo data and the end-to-end checks): computers at the 50 % default, furniture and
// peripherals at 100 %, courses, craftsman labour (materials at no labour share), everything else none.
func fakePurchaseClasses(contents []*genai.Content) string {
	var text strings.Builder
	for _, c := range contents {
		text.WriteString(contentText(c))
	}
	var lines []map[string]any
	for _, m := range fakeClassRef.FindAllStringSubmatch(text.String(), -1) {
		cat, sub, reason, share, labour := "none", "none", "consumer_goods", any(nil), any(nil)
		desc := strings.TrimSpace(m[2])
		switch {
		case fakeComputer.MatchString(desc):
			cat, sub, reason, share = "wk.arbeitsmittel", "computer", "it_equipment", 0.5
		case fakeFurniture.MatchString(desc):
			cat, sub, reason, share = "wk.arbeitsmittel", "furniture", "office_furniture", 1.0
		case fakeWorkThing.MatchString(desc):
			cat, sub, reason, share = "wk.arbeitsmittel", "peripheral", "it_equipment", 1.0
		case fakeCourse.MatchString(desc):
			cat, sub, reason, share = "wk.fortbildung", "course", "course", 1.0
		case fakeCraftsman.MatchString(desc):
			cat, sub, reason, labour = "35a.handwerker", "service_labour", "craftsman_service", 1.0
		case fakeMaterial.MatchString(desc):
			cat, sub, reason, labour = "35a.handwerker", "service_labour", "craftsman_service", 0.0
		}
		lines = append(lines, map[string]any{"ref": m[1], "category": cat, "subcategory": sub, "confidence": 0.9,
			"work_share": share, "labour_share": labour, "reason": reason})
	}
	b, _ := json.Marshal(map[string]any{"lines": lines})
	return string(b)
}

var (
	fakeIssuer  = regexp.MustCompile(`(?m)issuer: (.+)$`)
	fakeYear    = regexp.MustCompile(`\b(20[2-9][0-9])\b`)
	fakePremium = regexp.MustCompile(`(\d+)[.,](\d{2})\s*(?:EUR|€)`)
)

// fakeInsuranceDoc answers tax_insurance_doc.v1: a Beitragsbescheinigung of the issuer for the first
// year and amount in the text (dev runs, the seed's certificate).
func fakeInsuranceDoc(contents []*genai.Content) string {
	var b strings.Builder
	for _, c := range contents {
		b.WriteString(contentText(c))
	}
	text := b.String()
	out := map[string]any{"doc_kind": "other", "insurer": nil, "policy_ref_tail": nil, "ins_type": "unknown",
		"confidence": 0.5, "policyholder_name": nil, "contract_start": nil, "year": nil, "annual_premium": nil,
		"basis_share_amount": nil, "haftpflicht_part": nil, "arbeitsrecht_part": nil, "refund_amount": nil}
	if m := fakeIssuer.FindStringSubmatch(text); m != nil {
		out["insurer"] = strings.TrimSpace(m[1])
	}
	if strings.Contains(strings.ToLower(text), "haftpflicht") {
		out["ins_type"], out["confidence"] = "haftpflicht", 0.9
	}
	if strings.Contains(strings.ToLower(text), "beitragsbescheinigung") {
		out["doc_kind"] = "beitragsbescheinigung"
	}
	body := text
	if _, after, ok := strings.Cut(text, "---"); ok {
		body = after
	}
	if m := fakeYear.FindStringSubmatch(body); m != nil {
		var y int
		for _, r := range m[1] {
			y = y*10 + int(r-'0')
		}
		out["year"] = y
	}
	if m := fakePremium.FindStringSubmatch(body); m != nil {
		out["annual_premium"] = m[1] + "." + m[2]
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}
