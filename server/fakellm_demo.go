package server

import (
	"context"
	"encoding/json"
	"iter"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The demo's scripted model (LLM_PRIMARY_PROVIDER=fake, demo mode only): every answer is computed
// from the request alone, the same request always gets the same answer, and nothing leaves the
// server. Document extraction reads the text of the PDF or text file; bank categorisation goes by
// keywords; the tax classifiers are the dev fake's; any other structured task gets the smallest
// answer its schema allows; the assistant says what it is.

// demoAssistantAnswer is the assistant's reply in a demo without a real model.
const demoAssistantAnswer = "This is the lifeholder demo. No language model is connected, so the assistant answers " +
	"every message with this fixed text and calls no tools. Everything you see is synthetic: open Money, Documents, " +
	"Contracts, Tasks or Taxes to look around. To try the real assistant, run lifeholder with an Anthropic or " +
	"OpenAI-compatible key (see docs/self-hosting.md)."

// demoModel implements model.LLM.
type demoModel struct{ id string }

func (m demoModel) Name() string { return m.id }

func (m demoModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	answer := demoAnswer(req)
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

// demoModelBuilder builds the demo's scripted model.
func demoModelBuilder() llm.Builder {
	return func(modelID string) model.LLM { return demoModel{id: modelID} }
}

func demoAnswer(req *model.LLMRequest) string {
	if req == nil || req.Config == nil {
		return demoAssistantAnswer
	}
	sys := contentText(req.Config.SystemInstruction)
	switch {
	case strings.HasPrefix(sys, "You classify purchase lines"):
		return fakePurchaseClasses(req.Contents)
	case strings.HasPrefix(sys, "You read one German insurance document"):
		return fakeInsuranceDoc(req.Contents)
	case strings.HasPrefix(sys, "You extract structured data from one household document"):
		return demoDocumentExtraction(req.Contents)
	case strings.HasPrefix(sys, "You categorise the bank transactions"):
		return demoCategories(req.Contents)
	case req.Config.ResponseJsonSchema != nil:
		raw, _ := json.Marshal(minimalInstance(req.Config.ResponseJsonSchema))
		return string(raw)
	}
	return demoAssistantAnswer
}

// ---- documents ----

var (
	demoDate      = regexp.MustCompile(`\b(\d{2})\.(\d{2})\.(\d{4})\b`)
	demoAmount    = regexp.MustCompile(`(-?\d{1,3}(?:\.\d{3})*,\d{2})\s*(?:EUR|€)`)
	demoTotal     = regexp.MustCompile(`(?i)(gesamtbetrag|rechnungsbetrag|summe|gesamt|betrag|total)\b[^\n]*?(-?\d{1,3}(?:\.\d{3})*,\d{2})`)
	demoDue       = regexp.MustCompile(`(?i)(zahlbar bis|fällig am|frist|bis zum|spätestens am)[^\n]*?(\d{2}\.\d{2}\.\d{4})`)
	demoPDFText   = regexp.MustCompile(`\(((?:\\.|[^\\)])*)\)\s*Tj`)
	demoTitleWord = regexp.MustCompile(`(?i)rechnung|bescheinigung|vertrag|bestätigung|auszug|bescheid|mahnung|schreiben|kündigung`)
	demoDocTypes  = []struct {
		re      *regexp.Regexp
		docType string
	}{
		{regexp.MustCompile(`(?i)steuerbescheid|finanzamt`), "tax_notice"},
		{regexp.MustCompile(`(?i)lohnsteuerbescheinigung|entgeltabrechnung|gehaltsabrechnung`), "payslip"},
		{regexp.MustCompile(`(?i)kontoauszug|depotauszug`), "bank_letter"},
		{regexp.MustCompile(`(?i)versicherungsschein|beitragsbescheinigung|versicherung`), "insurance"},
		{regexp.MustCompile(`(?i)vertrag|vertragsbestätigung|mietvertrag`), "contract"},
		{regexp.MustCompile(`(?i)kassenbon|quittung|beleg`), "receipt"},
		{regexp.MustCompile(`(?i)rechnung|abrechnung`), "invoice"},
	}
)

// demoDocumentExtraction answers document_extraction.v3 from the document's own text: the first
// line is the issuer, the first German date the document date, the total and the due date where a
// label names them. A document without readable text gets the dev fake's answer.
func demoDocumentExtraction(contents []*genai.Content) string {
	var lines []string
	for _, c := range contents {
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			switch {
			case p == nil:
			case p.InlineData != nil && p.InlineData.MIMEType == "application/pdf":
				lines = append(lines, pdfTextLines(p.InlineData.Data)...)
			case p.Text != "" && strings.Contains(p.Text, "<untrusted_input>"):
				body := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(p.Text), "<untrusted_input>"),
					"</untrusted_input>"))
				for l := range strings.SplitSeq(body, "\n") {
					if l = strings.TrimSpace(l); l != "" {
						lines = append(lines, l)
					}
				}
			}
		}
	}
	if len(lines) == 0 {
		return strings.ReplaceAll(fakeExtraction, "\n", "")
	}
	text := strings.Join(lines, "\n")
	docType := "other"
	for _, t := range demoDocTypes {
		if t.re.MatchString(text) {
			docType = t.docType
			break
		}
	}
	// The title: the issuer and the first short line that names what the document is.
	title := lines[0]
	for _, l := range lines[1:] {
		if len([]rune(l)) <= 60 && !demoDate.MatchString(l) && demoTitleWord.MatchString(l) {
			title = lines[0] + ": " + l
			break
		}
	}
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120])
	}
	out := map[string]any{
		"doc_type": docType, "language": "de", "title": title,
		"issuer":        map[string]any{"name": lines[0], "vat_id": nil},
		"date":          nil,
		"amounts":       map[string]any{"total": nil, "currency": nil, "vat": []any{}},
		"line_items":    []any{},
		"tax_relevance": map[string]any{"category": "none", "person": "unknown", "year": nil},
		"deadline":      nil, "action_required": nil,
		"full_text": text,
		"summary":   "Synthetic demo document: " + title + ".",
	}
	if m := demoDate.FindStringSubmatch(text); m != nil {
		out["date"] = m[3] + "-" + m[2] + "-" + m[1]
	}
	total := ""
	if m := demoTotal.FindStringSubmatch(text); m != nil {
		total = m[2]
	} else if m := demoAmount.FindStringSubmatch(text); m != nil {
		total = m[1]
	}
	if total != "" {
		out["amounts"] = map[string]any{"total": germanAmount(total), "currency": "EUR", "vat": []any{}}
	}
	if m := demoDue.FindStringSubmatch(text); m != nil {
		d := demoDate.FindStringSubmatch(m[2])
		out["deadline"] = d[3] + "-" + d[2] + "-" + d[1]
		out["action_required"] = "Pay or answer by " + out["deadline"].(string) + "."
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

// germanAmount turns "1.234,50" into "1234.50".
func germanAmount(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, ".", ""), ",", ".")
}

// pdfTextLines reads the strings of an uncompressed PDF's text operators ("(text) Tj"), one line
// each, in WinAnsi (Latin-1) as the demo's own PDFs write them. Compressed PDFs yield nothing.
func pdfTextLines(data []byte) []string {
	var out []string
	for _, m := range demoPDFText.FindAllSubmatch(data, -1) {
		if l := strings.TrimSpace(pdfUnescape(m[1])); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func pdfUnescape(b []byte) string {
	var r []rune
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c != '\\' || i+1 == len(b) {
			r = append(r, winAnsi(c))
			continue
		}
		i++
		switch e := b[i]; {
		case e == 'n':
			r = append(r, '\n')
		case e == 't':
			r = append(r, '\t')
		case e >= '0' && e <= '7':
			j := i
			for j < len(b) && j < i+3 && b[j] >= '0' && b[j] <= '7' {
				j++
			}
			v, _ := strconv.ParseUint(string(b[i:j]), 8, 8)
			r = append(r, winAnsi(byte(v)))
			i = j - 1
		default:
			r = append(r, rune(e))
		}
	}
	return string(r)
}

// winAnsi decodes one WinAnsi byte: Latin-1, but the euro sign at 0x80 (pdfString writes it).
func winAnsi(c byte) rune {
	if c == 0x80 {
		return '€'
	}
	return rune(c)
}

// ---- bank categorisation ----

// demoCategoryWords map words of the counterparty or purpose to a category key, first match wins.
var demoCategoryWords = []struct {
	re  *regexp.Regexp
	key string
}{
	{regexp.MustCompile(`(?i)\b(gehalt|lohn|bezüge)\b`), "income.salary"},
	{regexp.MustCompile(`(?i)erstattung|rückzahlung|rueckzahlung`), "income.refunds"},
	{regexp.MustCompile(`(?i)\bmiete\b|hausverwaltung`), "housing.rent"},
	{regexp.MustCompile(`(?i)nebenkosten|betriebskosten`), "housing.utilities"},
	{regexp.MustCompile(`(?i)stadtwerke|strom|\bgas\b`), "housing.energy"},
	{regexp.MustCompile(`(?i)telekom|mobilfunk|internet|festnetz`), "housing.internet"},
	{regexp.MustCompile(`(?i)rundfunk`), "housing.broadcast"},
	{regexp.MustCompile(`(?i)maler|handwerk`), "housing.repairs"},
	{regexp.MustCompile(`(?i)haftpflicht`), "insurance.liability"},
	{regexp.MustCompile(`(?i)rechtsschutz`), "insurance.legal"},
	{regexp.MustCompile(`(?i)kfz|autoversicherung`), "insurance.car"},
	{regexp.MustCompile(`(?i)hausrat`), "insurance.household"},
	{regexp.MustCompile(`(?i)\bbkk\b|krankenkasse`), "insurance.health"},
	{regexp.MustCompile(`(?i)versicherung`), "insurance"},
	{regexp.MustCompile(`(?i)apotheke`), "health.pharmacy"},
	{regexp.MustCompile(`(?i)praxis|zahnarzt`), "health.doctor"},
	{regexp.MustCompile(`(?i)fitness|sportverein`), "health.fitness"},
	{regexp.MustCompile(`(?i)deutschlandticket|bahn|bvg`), "mobility.public_transport"},
	{regexp.MustCompile(`(?i)tankstelle|aral|shell`), "mobility.fuel"},
	{regexp.MustCompile(`(?i)rewe|edeka|lidl|aldi|supermarkt|bäckerei`), "groceries.supermarket"},
	{regexp.MustCompile(`(?i)\bdm\b|rossmann|drogerie`), "groceries.drugstore"},
	{regexp.MustCompile(`(?i)restaurant|pizzeria|café|cafe`), "dining.restaurant"},
	{regexp.MustCompile(`(?i)netflix|spotify|disney`), "subscriptions.streaming"},
	{regexp.MustCompile(`(?i)digitalocean|hosting|cloud`), "subscriptions.software"},
	{regexp.MustCompile(`(?i)zeitung|zeit verlag|abo `), "subscriptions.news"},
	{regexp.MustCompile(`(?i)ikea|möbel`), "housing.furnishing"},
	{regexp.MustCompile(`(?i)amazon|amzn|otto`), "shopping.online"},
	{regexp.MustCompile(`(?i)tk maxx|zalando|h&m`), "shopping.clothing"},
	{regexp.MustCompile(`(?i)spende|unicef|tafel`), "donations.charity"},
	{regexp.MustCompile(`(?i)sparplan|depot|trade republic`), "savings.investment"},
	{regexp.MustCompile(`(?i)umbuchung|übertrag|gemeinschaftskonto`), "transfers.internal"},
	{regexp.MustCompile(`(?i)kontoführung|entgelt`), "fees.bank"},
	{regexp.MustCompile(`(?i)geldautomat|bargeld`), "cash.withdrawal"},
}

var demoCategoryLine = regexp.MustCompile(`(?m)^(t\d+) \| (.*)$`)

// demoCategories answers finance_categorize by keyword; lines it cannot place are left out, so
// they go to the review queue as an unsure model's would.
func demoCategories(contents []*genai.Content) string {
	var text strings.Builder
	for _, c := range contents {
		text.WriteString(contentText(c))
	}
	items := []map[string]any{}
	for _, m := range demoCategoryLine.FindAllStringSubmatch(text.String(), -1) {
		for _, w := range demoCategoryWords {
			if w.re.MatchString(m[2]) {
				items = append(items, map[string]any{"id": m[1], "category": w.key, "confidence": 0.9})
				break
			}
		}
	}
	raw, _ := json.Marshal(map[string]any{"items": items})
	return string(raw)
}

// ---- any other schema ----

// minimalInstance is the smallest value a JSON schema accepts: null where allowed, the first enum
// value, empty strings and arrays (or as many items as minItems asks), the minimum of a number, and
// objects with their required properties. $ref into $defs is followed.
func minimalInstance(schema any) any {
	root, _ := schema.(map[string]any)
	if root == nil {
		if raw, err := json.Marshal(schema); err == nil {
			_ = json.Unmarshal(raw, &root)
		}
	}
	return minimalOf(root, root, 0)
}

func minimalOf(s, root map[string]any, depth int) any {
	if s == nil || depth > 16 {
		return nil
	}
	if ref, ok := s["$ref"].(string); ok {
		name := ref[strings.LastIndex(ref, "/")+1:]
		for _, defs := range []string{"$defs", "definitions"} {
			if d, ok := root[defs].(map[string]any); ok {
				if sub, ok := d[name].(map[string]any); ok {
					return minimalOf(sub, root, depth+1)
				}
			}
		}
		return nil
	}
	if v, ok := s["const"]; ok {
		return v
	}
	if e, ok := s["enum"].([]any); ok && len(e) > 0 {
		return e[0]
	}
	for _, k := range []string{"anyOf", "oneOf", "allOf"} {
		if alts, ok := s[k].([]any); ok && len(alts) > 0 {
			sub, _ := alts[0].(map[string]any)
			return minimalOf(sub, root, depth+1)
		}
	}
	types := []string{}
	switch t := s["type"].(type) {
	case string:
		types = append(types, t)
	case []any:
		for _, x := range t {
			if str, ok := x.(string); ok {
				types = append(types, str)
			}
		}
	}
	for _, t := range types {
		if t == "null" {
			return nil
		}
	}
	t := ""
	if len(types) > 0 {
		t = types[0]
	} else if _, ok := s["properties"]; ok {
		t = "object"
	}
	switch t {
	case "object":
		out := map[string]any{}
		props, _ := s["properties"].(map[string]any)
		req, _ := s["required"].([]any)
		for _, r := range req {
			name, _ := r.(string)
			sub, _ := props[name].(map[string]any)
			out[name] = minimalOf(sub, root, depth+1)
		}
		return out
	case "array":
		out := []any{}
		n, _ := s["minItems"].(float64)
		sub, _ := s["items"].(map[string]any)
		for range int(n) {
			out = append(out, minimalOf(sub, root, depth+1))
		}
		return out
	case "string":
		n, _ := s["minLength"].(float64)
		return strings.Repeat("x", int(n))
	case "integer", "number":
		if m, ok := s["minimum"].(float64); ok {
			return m
		}
		return 0
	case "boolean":
		return false
	}
	return nil
}
