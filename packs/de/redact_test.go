package de_test

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	de "github.com/siriusfreak/lifeholder/packs/de"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The redaction corpus of the German pack (ADR 0004 §9): every recogniser with positives,
// near-misses and check-digit failures, the production-shaped inputs of the extraction tasks, and
// the parity with R1's layer for the German household.

// german is the set of the existing German household: the pack and the content languages every
// household had before it could set its own.
var german = llm.Locality{Pack: de.ID, Languages: []string{"de", "en", "ru"}}

func found(s string, rs *llm.Recognizers) map[llm.Class]int {
	out := map[llm.Class]int{}
	for _, f := range llm.Find(s, rs) {
		out[f.Class]++
	}
	return out
}

func TestRecognizersRegistered(t *testing.T) {
	if got := llm.RegisteredPacks(); len(got) != 1 || got[0] != de.ID {
		t.Errorf("packs %v", got)
	}
	if got := llm.RecognizersFor(german).Key(); got != "core+de+ru" {
		t.Errorf("the German household's set is %q", got)
	}
	if got := llm.RecognizersFor(llm.Locality{Languages: []string{"en"}}).Key(); got != "core" {
		t.Errorf("a household without a pack: %q", got)
	}
}

func TestGermanCorpus(t *testing.T) {
	rs := llm.RecognizersFor(german)
	for _, tc := range []struct {
		name, in string
		want     map[llm.Class]int
	}{
		{"iban grouped", "Bitte überweisen an DE89 3704 0044 0532 0130 00 BIC COBADEFFXXX", map[llm.Class]int{llm.ClassIBAN: 1}},
		{"sepa creditor id is no iban", "Gläubiger-Identifikationsnummer DE98ZZZ09999999999", nil},
		{"vat id is no tax id", "USt-IdNr.: DE123456789", nil},
		{"tax id labelled", "Steuer-ID: 86095742719", map[llm.Class]int{llm.ClassTaxID: 1}},
		{"tax id under its long label", "Steueridentifikationsnummer\n\t86095742719", map[llm.Class]int{llm.ClassTaxID: 1}},
		{"tax id grouped without label", "Identifikationsnummer 86 095 742 719", map[llm.Class]int{llm.ClassTaxID: 1}},
		{"tax id grouped, no label at all", "Ihre Nummer 86 095 742 719 bitte angeben", map[llm.Class]int{llm.ClassTaxID: 1}},
		{"tax id under an English label", "Tax ID 86095742719", map[llm.Class]int{llm.ClassTaxID: 1}},
		{"tax id under a Russian label", "ИНН 86095742719", map[llm.Class]int{llm.ClassTaxID: 1}},
		{"eleven digits without label", "Bestellnummer 86095742719", nil},
		{"tax id bad check digit", "IdNr 86095742718", nil},
		{"tax id with a digit four times", "IdNr 11112345678", nil},
		{"tax id in mixed separators", "IdNr 86.095-742 719", nil},
		{"sv-nr", "Versicherungsnummer 65 170839 J 00 3", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"sv-nr compact", "RVNR 15070649C103", map[llm.Class]int{llm.ClassSocialSecurity: 1}},
		{"sv-nr bad check", "65170839J004", nil},
		{"sv-nr impossible birth month", "65171339J003", nil},
		{"passport", "Reisepass Nr. C01X00T47, gültig bis 2031", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"passport number word", "Pass-Nr.: C01X00T47", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"permit", "Aufenthaltstitel-Nr.: Y1234567X", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"blue card", "Blaue Karte EU Nr. Y7654321X", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"russian passport", "загранпаспорт 72 1234567", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"russian series and number", "паспорт серия 45 12 № 345678", map[llm.Class]int{llm.ClassIDDocument: 1}},
		{"passwort is no passport", "Passwort: Sommer2024", nil},
		{"card", "Karte 4111 1111 1111 1111 belastet", map[llm.Class]int{llm.ClassCard: 1}},
		{"phone international", "Rückruf unter +49 30 1234567 oder +49 (0)151 23456789", map[llm.Class]int{llm.ClassPhone: 2}},
		{"phone national labelled", "Tel.: 030 12345678, Fax 030/1234569", map[llm.Class]int{llm.ClassPhone: 2}},
		{"phone national in brackets", "Telefon (030) 1234567", map[llm.Class]int{llm.ClassPhone: 1}},
		{"phone russian trunk", "тел. 8 (916) 123-45-67", map[llm.Class]int{llm.ClassPhone: 1}},
		{"national number without label", "Kundennummer 030 12345678", nil},
		{"amounts and dates", "Summe 1.234.567,89 EUR am 2026-11-22, Rechnung 2026-000123", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := found(tc.in, rs)
			if len(got) != len(tc.want) {
				t.Fatalf("Find(%q) = %v, want %v", tc.in, got, tc.want)
			}
			for c, n := range tc.want {
				if got[c] != n {
					t.Fatalf("Find(%q) = %v, want %v", tc.in, got, tc.want)
				}
			}
		})
	}
}

// TestGermanReviewGaps pins the German formats a review of R1 found unmasked, with the exact
// masked text (moved here from the core's tests with the recognisers).
func TestGermanReviewGaps(t *testing.T) {
	tabs := strings.Repeat("\t", 48)
	rs := llm.RecognizersFor(german)
	for _, tc := range []struct{ name, in, want string }{
		{"tax id after a table layout", "Identifikationsnummer" + tabs + "86095742719", "Identifikationsnummer" + tabs + "[TAX_ID_1]"},
		{"tax id dashes", "Steuer-ID 86-095-742-719", "Steuer-ID [TAX_ID_1]"},
		{"tax id 3-3-3-2", "Steuer-ID 860 957 427 19", "Steuer-ID [TAX_ID_1]"},
		{"date and number after label", "Steuer-ID vom 12.03.2024 123", "Steuer-ID vom 12.03.2024 123"},
		{"phone national bracket whole", "Tel.: (030) 1234567", "Tel.: [PHONE_1]"},
		{"phone de area in brackets", "Tel. +49 (30) 1234567", "Tel. [PHONE_1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			masked, _, _ := llm.PlaceholdersWith(rs, tc.in)
			if masked != tc.want {
				t.Fatalf("masked %q, want %q", masked, tc.want)
			}
		})
	}
}

// A household of another country, without this pack, gets neither the German identifiers nor the
// German words: the core and its own languages only.
func TestNotTheGermanPackHousehold(t *testing.T) {
	rs := llm.RecognizersFor(llm.Locality{Languages: []string{"nl", "en"}})
	for _, in := range []string{"Steuer-ID: 86095742719", "Versicherungsnummer 65 170839 J 00 3", "Tel.: 030 12345678",
		"Reisepass Nr. C01X00T47", "паспорт серия 45 12 № 345678"} {
		if got := found(in, rs); len(got) != 0 {
			t.Errorf("%q: %v", in, got)
		}
	}
	for in, c := range map[string]llm.Class{"IBAN NL91 ABNA 0417 1643 00": llm.ClassIBAN, "Passport No. C01X00T47": llm.ClassIDDocument,
		"Phone: +31 20 1234567": llm.ClassPhone, "phone (415) 555-0132": llm.ClassPhone} {
		if got := found(in, rs); got[c] != 1 || len(got) != 1 {
			t.Errorf("%q: %v", in, got)
		}
	}
	// Unknown households fail closed: every recogniser of the binary masks.
	if got := found("Steuer-ID: 86095742719", llm.DefaultRecognizers()); got[llm.ClassTaxID] != 1 {
		t.Errorf("the default set misses the German tax id: %v", got)
	}
}

// A German household whose pack is not enabled (LIFEHOLDER_PACKS=none) still has German identifiers in its
// mail and documents: the layer masks them with the compiled pack's recognisers (prompts.Locality names the
// country's pack when none is enabled).
func TestGermanHouseholdWithoutThePackIsMaskedAsGerman(t *testing.T) {
	t.Cleanup(func() { prompts.Use(nil) })
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	prompts.Use(prompts.NewResolver(nil, func(context.Context, scope.Scope) (string, []string, error) {
		return "DE", []string{"de", "en"}, nil
	}, nil))
	loc, ok := prompts.Locality(context.Background(), me)
	if !ok || loc.Pack != de.ID {
		t.Fatalf("locality %+v %v", loc, ok)
	}
	if got := found("Steuer-ID: 86095742719", llm.RecognizersFor(loc)); got[llm.ClassTaxID] != 1 {
		t.Errorf("a German household without the pack enabled: the tax id is not masked: %v", got)
	}
}

func TestCheckDigits(t *testing.T) {
	for n, want := range map[string]bool{"86095742719": true, "65929970489": true, "86095742718": false, "06095742719": false,
		"12345678901": false, "1234567890": false} {
		if de.TaxIDValid(n) != want {
			t.Errorf("TaxIDValid(%s) != %v", n, want)
		}
	}
	for n, want := range map[string]bool{"65170839J003": true, "15070649C103": true, "65170839J004": false, "65170839j003": false,
		"65003239J003": false} {
		if de.SVNrValid(n) != want {
			t.Errorf("SVNrValid(%s) != %v", n, want)
		}
	}
}

func TestPlaceholdersRoundTrip(t *testing.T) {
	in := "Von DE89 3704 0044 0532 0130 00 an DE89370400440532013000; Steuer-ID 86095742719; Tel +49 30 1234567"
	masked, back, red := llm.PlaceholdersWith(llm.RecognizersFor(german), in)
	for _, leak := range []string{"3704", "86095742719", "1234567"} {
		if strings.Contains(masked, leak) {
			t.Fatalf("masked text leaks %q: %s", leak, masked)
		}
	}
	// The same IBAN in two spellings is one placeholder; its country stays visible.
	if strings.Count(masked, "[IBAN_DE_1]") != 2 || strings.Contains(masked, "IBAN_DE_2") {
		t.Fatalf("masked = %s", masked)
	}
	if red.Masked[llm.ClassIBAN] != 1 || red.Masked[llm.ClassTaxID] != 1 || red.Masked[llm.ClassPhone] != 1 {
		t.Fatalf("redaction = %+v", red)
	}
	ans := back(`{"iban":"[IBAN_DE_1]","tax":"TAX_ID_1","x":"[PHONE_9]"}`)
	if ans != `{"iban":"DE89 3704 0044 0532 0130 00","tax":"86095742719","x":"[PHONE_9]"}` {
		t.Fatalf("unmasked = %s", ans)
	}
	kept, _, red := llm.Placeholders(in, llm.ClassPhone)
	if !strings.Contains(kept, "+49 30 1234567") || red.Kept[llm.ClassPhone].N != 1 || red.Masked[llm.ClassTaxID] != 1 {
		t.Fatalf("kept = %s %+v", kept, red)
	}
}

// Production-shaped German inputs of the extraction tasks (§9.62 × the extractors): the layer
// masks the identifiers and nothing the task reads — amounts, dates, tax years, ISIN/WKN, the
// Steuernummer, BIC, Gläubiger-ID, customer, contract, order and meter numbers stay as they are.
var extractionShapes = []struct {
	task     string
	keeps    []llm.Class // the task's classes sent unmasked
	text     string
	keep     []string // must reach the model unchanged
	masked   []string // must not reach the model
	maskedBy map[llm.Class]int
}{
	{task: "payroll_payslip.v1",
		text: "Brutto/Netto-Abrechnung für Januar 2026\nPersonalnummer 004711 Steuerklasse 4 Kinderfreibeträge 1,0\n" +
			"Steuer-ID 65 929 970 489 SV-Nummer 65 170839 J 00 3\nGesamtbrutto 5.230,00 Lohnsteuer 812,41 Solidaritätszuschlag 0,00\n" +
			"Entgeltumwandlung bAV 150,00 AG-Zuschuss bAV 22,50\nAuszahlungsbetrag 3.104,77 Überweisung an DE89 3704 0044 0532 0130 00",
		keep:     []string{"Januar 2026", "004711", "Steuerklasse 4", "5.230,00", "812,41", "150,00", "22,50", "3.104,77"},
		masked:   []string{"65 929 970 489", "170839", "DE89 3704"},
		maskedBy: map[llm.Class]int{llm.ClassTaxID: 1, llm.ClassSocialSecurity: 1, llm.ClassIBAN: 1}},
	{task: "payroll_certificate.v1",
		text: "Ausdruck der elektronischen Lohnsteuerbescheinigung für 2025\nIdentifikationsnummer: 65929970489\n" +
			"eTIN: MSTRHNZ12345678 Personalnummer 004711\n1. Dauer des Dienstverhältnisses 01.01.-31.12.\n" +
			"3. Bruttoarbeitslohn 62.760,00\n4. Einbehaltene Lohnsteuer 9.812,00\n5. Solidaritätszuschlag 0,00",
		keep:     []string{"2025", "MSTRHNZ12345678", "01.01.-31.12.", "62.760,00", "9.812,00"},
		masked:   []string{"65929970489"},
		maskedBy: map[llm.Class]int{llm.ClassTaxID: 1}},
	{task: "mail_classification.v2",
		text: "Ihre Bestellung 302-1234567-1234567 ist unterwegs. Sendungsnummer 00340434161234567890 (DHL).\n" +
			"Gesamtbetrag 45,90 EUR. Rabattcode SOMMER10 gültig bis 31.12.2026. Fragen? Tel. +49 30 1234567",
		keep:     []string{"302-1234567-1234567", "00340434161234567890", "45,90", "SOMMER10", "31.12.2026"},
		masked:   []string{"1234567\n", "+49 30 1234567"},
		maskedBy: map[llm.Class]int{llm.ClassPhone: 1}},
	{task: "broker_pdf.v1",
		text: "Wertpapierabrechnung Kauf Depot 1234567890 ISIN DE0005140008 WKN 514000 Stück 100 Kurs 21,34 EUR\n" +
			"Kurswert 2.134,00 EUR Provision 4,90 EUR Verrechnungskonto DE89370400440532013000 Valuta 03.11.2026",
		keep:     []string{"1234567890", "DE0005140008", "514000", "21,34", "2.134,00", "4,90", "03.11.2026"},
		masked:   []string{"DE89370400440532013000"},
		maskedBy: map[llm.Class]int{llm.ClassIBAN: 1}},
	{task: "tax_insurance_doc.v1",
		text: "Beitragsbescheinigung 2025 Versicherungsschein-Nr. 47110815-2 Privathaftpflicht\n" +
			"Beitrag 2025: 89,40 EUR, davon Basisabsicherung 0,00 EUR. Steuernummer 21/815/08150",
		keep:     []string{"47110815-2", "89,40", "21/815/08150", "2025"},
		maskedBy: map[llm.Class]int{}},
	{task: "subscription_terms.v2",
		text: "Vertragsnummer 4002 3311 77 Kundennummer 0301234567 Laufzeit 24 Monate ab 01.03.2025, Kündigungsfrist " +
			"3 Monate zum Laufzeitende. Gläubiger-ID DE98ZZZ09999999999 Mandatsreferenz MD-778812 BIC COBADEFFXXX",
		keep: []string{"4002 3311 77", "0301234567", "24 Monate", "01.03.2025", "3 Monate", "DE98ZZZ09999999999",
			"MD-778812", "COBADEFFXXX"},
		maskedBy: map[llm.Class]int{}},
	{task: "finance_categorize",
		text: "2026-11-03 -45,90 EUR AMZN Mktp DE*2K4L1 Amazon.de 302-1234567-1234567\n" +
			"2026-11-04 -1.200,00 EUR Miete Nov Hausverwaltung Schmidt DE02120300000000202051",
		keep:     []string{"2026-11-03", "-45,90", "AMZN Mktp DE*2K4L1", "302-1234567-1234567", "-1.200,00", "Miete Nov"},
		masked:   []string{"DE02120300000000202051"},
		maskedBy: map[llm.Class]int{llm.ClassIBAN: 1}},
	{task: "document_extraction.v3",
		keeps: []llm.Class{llm.ClassIBAN, llm.ClassTaxID, llm.ClassSocialSecurity, llm.ClassIDDocument},
		text:  "Rechnung 2026-0815 zahlbar auf DE89 3704 0044 0532 0130 00, Steuer-ID 65 929 970 489, Rückfragen Tel. 030 98765432",
		keep:  []string{"2026-0815", "DE89 3704 0044 0532 0130 00", "65 929 970 489"},
		masked: []string{
			"030 98765432"},
		maskedBy: map[llm.Class]int{llm.ClassPhone: 1}},
}

func TestRedactionKeepsWhatExtractionReads(t *testing.T) {
	keeps := llm.TaskKeeps()
	rs := llm.RecognizersFor(german)
	for _, c := range extractionShapes {
		t.Run(c.task, func(t *testing.T) {
			if fmt.Sprint(keeps[c.task]) != fmt.Sprint(c.keeps) && (len(keeps[c.task]) > 0 || len(c.keeps) > 0) {
				t.Fatalf("task keeps %v, the shape expects %v", keeps[c.task], c.keeps)
			}
			masked, back, red := llm.PlaceholdersWith(rs, c.text, c.keeps...)
			for _, k := range c.keep {
				if !strings.Contains(masked, k) {
					t.Errorf("%q masked away: %q", k, masked)
				}
			}
			for _, m := range c.masked {
				if strings.Contains(masked, m) {
					t.Errorf("%q sent: %q", m, masked)
				}
			}
			for cl, n := range c.maskedBy {
				if red.Masked[cl] != n {
					t.Errorf("%s masked %d, want %d (%+v)", cl, red.Masked[cl], n, red.Masked)
				}
			}
			if len(red.Masked) > len(c.maskedBy) {
				t.Errorf("masked %+v, want only %+v: %q", red.Masked, c.maskedBy, masked)
			}
			if got := back(masked); got != c.text && !strings.Contains(c.text, "\n") {
				t.Errorf("round trip %q", got)
			}
		})
	}
}

// transcriber is a model that copies the prompt's last text into {"full_text": …}, as
// document_extraction transcribes a document: the placeholders it was sent come back verbatim.
type transcriber struct {
	mu   sync.Mutex
	seen []string
}

func (*transcriber) Name() string { return "claude" }

func (m *transcriber) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		last := req.Contents[len(req.Contents)-1]
		in := last.Parts[len(last.Parts)-1].Text
		m.mu.Lock()
		m.seen = append(m.seen, in)
		m.mu.Unlock()
		js, _ := json.Marshal(map[string]string{"full_text": in})
		yield(&model.LLMResponse{Content: genai.NewContentFromText(string(js), genai.RoleModel),
			FinishReason: genai.FinishReasonStop}, nil)
	}
}

// A verbatim transcription through the whole layer (Provider → Extractor) comes back with every
// identifier the task had masked; a German household's request is masked with the German pack's
// recognisers, through the locality the composition root installs.
func TestTranscriptionSurvivesRedaction(t *testing.T) {
	doc := "Rechnung Nr. 2026-0815\nStadtwerke Musterstadt, Tel. 030 98765432, Fax +49 30 7654321\n" +
		"Zahlbar bis 15.12.2026: 123,45 EUR auf DE89 3704 0044 0532 0130 00 (BIC COBADEFFXXX)\n" +
		"Kartenzahlung mit 4111 1111 1111 1111 möglich. Steuer-ID 65 929 970 489"
	schema := json.RawMessage(`{"type":"object","additionalProperties":false,"required":["full_text"],"properties":{"full_text":{"type":"string"}}}`)
	ctx := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	for _, task := range []string{"document_extraction.v3", "payroll_payslip.v1"} {
		be := &transcriber{}
		p := llm.NewProvider(llm.Backend{Name: "anthropic", Build: func(string) model.LLM { return be }})
		p.UseLocality(func(context.Context, scope.Scope) (llm.Locality, bool) { return german, true })
		out, err := llm.NewExtractor(p, "m", nil).Extract(ctx, llm.ExtractRequest{Task: task, Text: doc, Schema: schema})
		if err != nil {
			t.Fatal(task, err)
		}
		var got struct {
			FullText string `json:"full_text"`
		}
		if err := json.Unmarshal(out.JSON, &got); err != nil {
			t.Fatal(task, err)
		}
		if !strings.Contains(got.FullText, doc) {
			t.Errorf("%s: transcription %q", task, got.FullText)
		}
		sent := be.seen[0]
		for _, never := range []string{"4111 1111", "030 98765432", "7654321"} {
			if strings.Contains(sent, never) {
				t.Errorf("%s: %q sent in %q", task, never, sent)
			}
		}
		keeps := task == "document_extraction.v3"
		if strings.Contains(sent, "DE89 3704") != keeps || strings.Contains(sent, "65 929 970 489") != keeps {
			t.Errorf("%s: sent %q", task, sent)
		}
		for _, k := range []string{"2026-0815", "15.12.2026", "123,45", "COBADEFFXXX"} {
			if !strings.Contains(sent, k) {
				t.Errorf("%s: %q missing in %q", task, k, sent)
			}
		}
	}
}

// TestRedactionEqualsR1: the German household and every request of an unknown household are
// masked exactly as R1's layer masked them, span for span, over the corpus above and many
// generated texts of labels, identifiers, near-misses and filler in German, English and Russian.
func TestRedactionEqualsR1(t *testing.T) {
	sets := map[string]*llm.Recognizers{"german household": llm.RecognizersFor(german), "unknown household": llm.DefaultRecognizers()}
	var corpus []string
	for _, c := range extractionShapes {
		corpus = append(corpus, c.text)
	}
	corpus = append(corpus, r1Fixed...)
	r := rand.New(rand.NewPCG(20261226, 8))
	for range 30000 {
		corpus = append(corpus, generated(r))
	}
	for name, rs := range sets {
		diffs := 0
		for _, s := range corpus {
			want := detect(s)
			got := llm.Find(s, rs)
			if !sameSpans(want, got) {
				diffs++
				if diffs <= 5 {
					t.Errorf("%s: %q\nR1:  %s\nnow: %s", name, s, spansString(want), foundString(got))
				}
			}
		}
		if diffs > 0 {
			t.Errorf("%s: %d of %d texts differ from R1", name, diffs, len(corpus))
		}
	}
}

func sameSpans(want []span, got []llm.Found) bool {
	if len(want) != len(got) {
		return false
	}
	for i, w := range want {
		g := got[i]
		if w.start != g.Start || w.end != g.End || string(w.class) != string(g.Class) || w.norm != g.Norm || w.hint != g.Hint {
			return false
		}
	}
	return true
}

func spansString(ss []span) string {
	var b strings.Builder
	for _, s := range ss {
		fmt.Fprintf(&b, "[%d,%d %s %s] ", s.start, s.end, s.class, s.norm)
	}
	return b.String()
}

func foundString(fs []llm.Found) string {
	var b strings.Builder
	for _, f := range fs {
		fmt.Fprintf(&b, "[%d,%d %s %s] ", f.Start, f.End, f.Class, f.Norm)
	}
	return b.String()
}

// r1Fixed are the inputs of R1's own tests.
var r1Fixed = []string{
	"Bitte überweisen an DE89 3704 0044 0532 0130 00 BIC COBADEFFXXX", "IBAN: DE89370400440532013000, GB82WEST12345698765432",
	"DE89 3704 0044 0532 0130 01", "Gläubiger-Identifikationsnummer DE98ZZZ09999999999", "USt-IdNr.: DE123456789",
	"Steuer-ID: 86095742719", "Identifikationsnummer 86 095 742 719", "Bestellnummer 86095742719", "IdNr 86095742718",
	"Versicherungsnummer 65 170839 J 00 3", "RVNR 15070649C103", "65170839J004", "Reisepass Nr. C01X00T47, gültig bis 2031",
	"Aufenthaltstitel-Nr.: Y1234567X", "загранпаспорт 72 1234567", "Passwort: Sommer2024",
	"P<D<<MUSTERMANN<<ERIKA<<<<<<<<<<<<<<<<<<<<<<\nC01X00T478D<<6408125F2702283<<<<<<<<<<<<<<<4",
	"Karte 4111 1111 1111 1111 belastet", "Visa ****1111", "4111 1111 1111 1112",
	"Rückruf unter +49 30 1234567 oder +49 (0)151 23456789", "Tel.: 030 12345678, Fax 030/1234569", "Kundennummer 030 12345678",
	"Summe 1.234.567,89 EUR am 2026-11-22, Rechnung 2026-000123",
	"Rechnung Nr. 2026-0815\nStadtwerke Musterstadt, Tel. 030 98765432, Fax +49 30 7654321\n" +
		"Zahlbar bis 15.12.2026: 123,45 EUR auf DE89 3704 0044 0532 0130 00 (BIC COBADEFFXXX)\n" +
		"Kartenzahlung mit 4111 1111 1111 1111 möglich. Steuer-ID 65 929 970 489",
	"Tel. (030) 1234567", "тел. 8 (916) 123-45-67", "Phone: (415) 555-0132", "18 (916) 123-45-67 тел 8 (916) 123-45-67",
	"паспорт серия 45 12 № 345678", "паспорт 4512, номер 345678", "вид на жительство № 82 1234567",
	"Passport No. C01X00T47", "ID card number L01X00T47", "Residence permit no. Y1234567X", "Document number 1234567890",
	"Personalausweisnummer L01X00T47", "Blaue Karte EU Nr. Y7654321X", "Fiktionsbescheinigung-Nr. F1234567",
	"Tax identification 86095742719", "TIN: 86095742719", "налоговый номер 86095742719", "ИНН 86095742719",
	"WhatsApp: +49 151 23456789", "☎ 030 1234567", "📞 0151/23456789", "Handy 0151 2345 6789", "Mobil: 0170-1234567",
	"Telefon:\n\t030 1234567", "Fax (030) 123 456 78", "0049 30 1234567", "Tel 0049 30 1234567",
}

// generated is a random text of labels, values and filler.
func generated(r *rand.Rand) string {
	pick := func(xs []string) string { return xs[r.IntN(len(xs))] }
	var parts []string
	for range 1 + r.IntN(6) {
		switch r.IntN(4) {
		case 0:
			parts = append(parts, pick(fillers))
		case 1:
			parts = append(parts, value(r))
		default:
			parts = append(parts, pick(labels)+pick(labelSeps)+value(r))
		}
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteString(pick(joins))
		}
		b.WriteString(p)
	}
	return b.String()
}

var (
	labels = []string{"Tel.", "Tel", "tel.", "Telefon", "Fon", "Mobil", "Mobile", "Handy", "Fax", "Rufnummer", "WhatsApp",
		"Signal", "Phone", "тел.", "Телефон", "☎", "📞", "Kundennummer", "Bestellnummer", "Steuer-ID", "St.-ID", "IdNr",
		"Id-Nr", "Identifikationsnummer", "Identifikations-Nummer", "Steueridentifikationsnummer", "Tax ID", "Tax identification",
		"TIN", "ИНН", "налоговый номер", "Reisepass", "Reisepass Nr.", "Pass-Nr.", "Passnummer", "Passport", "Passport No.",
		"Passport number", "Personalausweis", "Personalausweisnummer", "Ausweis-Nr.", "Ausweisnummer", "Dokumentennummer",
		"Document number", "Document no.", "Aufenthaltstitel", "Aufenthaltstitel-Nr.", "Aufenthaltserlaubnis Nr.",
		"Niederlassungserlaubnis", "Blaue Karte EU", "Blaue Karte Nr.", "Residence permit", "Residence permit number",
		"ID card", "ID card no.", "Fiktionsbescheinigung", "паспорт", "Паспорт", "загранпаспорт", "вид на жительство", "серия",
		"номер", "№", "Passwort", "Versicherungsnummer", "RVNR", "IBAN", "Konto", "Karte", "Nr.", "No."}
	labelSeps = []string{" ", ": ", ":", ". ", "\t", "\n", "  ", " (", " № ", " Nr. ", " number ", " серия ", ":\n\t"}
	joins     = []string{" ", "\n", ", ", "; ", "\t", " / ", "  ", ". "}
	fillers   = []string{"Sehr geehrte Damen und Herren", "Rechnung 2026-000123", "Summe 1.234,56 EUR", "am 12.03.2024",
		"Dear customer", "Здравствуйте", "Gläubiger-ID DE98ZZZ09999999999", "USt-IdNr.: DE123456789", "BIC COBADEFFXXX",
		"ISIN DE0005140008", "Steuernummer 21/815/08150", "Visa ****1111", "(", ")", "8", "0", "+", "Seite 2 von 4",
		"Postfach 10 20 30", "12345 Musterstadt", "MD-778812", "302-1234567-1234567"}
)

// value is a random identifier, near-miss or number.
func value(r *rand.Rand) string {
	switch r.IntN(16) {
	case 0:
		return taxID(r, r.IntN(4) == 0)
	case 1:
		return groupTaxID(taxID(r, r.IntN(4) == 0), r)
	case 2:
		return svNr(r, r.IntN(4) == 0)
	case 3:
		return iban(r)
	case 4:
		return card(r)
	case 5:
		return phone(r)
	case 6:
		return phone(r)
	case 7:
		return []string{"C01X00T47", "Y1234567X", "L01X00T47", "F1234567", "1234567890", "AB12", "c01x00t47"}[r.IntN(7)]
	case 8:
		return []string{"45 12 345678", "4512 345678", "4512, номер 345678", "45 12 № 345678", "72 1234567", "721234567"}[r.IntN(6)]
	case 9:
		return "P<D<<MUSTERMANN<<ERIKA<<<<<<<<<<<<<<<<<<<<<<\nC01X00T478D<<6408125F2702283<<<<<<<<<<<<<<<4"
	case 10:
		return strconv.Itoa(r.IntN(1_000_000_000))
	case 11:
		return fmt.Sprintf("%d.%03d,%02d", r.IntN(999), r.IntN(1000), r.IntN(100))
	case 12:
		return fmt.Sprintf("%02d.%02d.%04d", 1+r.IntN(28), 1+r.IntN(12), 1990+r.IntN(40))
	case 13:
		return digits(r, 9+r.IntN(5))
	case 14:
		return strings.Join([]string{digits(r, 3), digits(r, 3), digits(r, 3), digits(r, 2)}, []string{" ", ".", "-"}[r.IntN(3)])
	}
	return digits(r, 11)
}

func digits(r *rand.Rand, n int) string {
	var b strings.Builder
	for range n {
		b.WriteByte(byte('0' + r.IntN(10)))
	}
	return b.String()
}

// taxID is a valid Steuer-ID, or one with a wrong check digit.
func taxID(r *rand.Rand, wrong bool) string {
	for {
		n := digits(r, 10)
		if n[0] == '0' {
			continue
		}
		for c := range 10 {
			if de.TaxIDValid(n + strconv.Itoa(c)) {
				if wrong {
					return n + strconv.Itoa((c+1+r.IntN(9))%10)
				}
				return n + strconv.Itoa(c)
			}
		}
	}
}

func groupTaxID(n string, r *rand.Rand) string {
	if r.IntN(2) == 0 {
		return n[:2] + " " + n[2:5] + " " + n[5:8] + " " + n[8:]
	}
	return n[:3] + " " + n[3:6] + " " + n[6:9] + " " + n[9:]
}

// svNr is a valid Versicherungsnummer (with or without its spaces), or one with a wrong check digit.
func svNr(r *rand.Rand, wrong bool) string {
	for {
		n := fmt.Sprintf("%02d%02d%02d%02d%c%02d", r.IntN(100), 1+r.IntN(31), 1+r.IntN(12), r.IntN(100), 'A'+r.IntN(26), r.IntN(100))
		for c := range 10 {
			if de.SVNrValid(n + strconv.Itoa(c)) {
				if wrong {
					c = (c + 1 + r.IntN(9)) % 10
				}
				v := n + strconv.Itoa(c)
				if r.IntN(2) == 0 {
					return v[:2] + " " + v[2:8] + " " + v[8:9] + " " + v[9:11] + " " + v[11:]
				}
				return v
			}
		}
	}
}

// iban is a valid German IBAN, grouped or compact, sometimes with a broken check.
func iban(r *rand.Rand) string {
	bban := digits(r, 18)
	num, _ := new(big.Int).SetString(bban+"131400", 10) // D=13 E=14, check 00
	check := 98 - new(big.Int).Mod(num, big.NewInt(97)).Int64()
	v := fmt.Sprintf("DE%02d%s", check, bban)
	if r.IntN(5) == 0 {
		v = v[:len(v)-1] + strconv.Itoa((int(v[len(v)-1]-'0')+1)%10)
	}
	if r.IntN(2) == 0 {
		var b strings.Builder
		for i := 0; i < len(v); i += 4 {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(v[i:min(i+4, len(v))])
		}
		return b.String()
	}
	return v
}

func card(r *rand.Rand) string {
	for {
		n := "4" + digits(r, 15)
		sum := 0
		for i := range n {
			d := int(n[len(n)-1-i] - '0')
			if i%2 == 1 {
				if d *= 2; d > 9 {
					d -= 9
				}
			}
			sum += d
		}
		if sum%10 == 0 || r.IntN(8) == 0 {
			if r.IntN(2) == 0 {
				return n[:4] + " " + n[4:8] + " " + n[8:12] + " " + n[12:]
			}
			return n
		}
	}
}

func phone(r *rand.Rand) string {
	return []string{"+49 30 " + digits(r, 7), "+49 (0)151 " + digits(r, 8), "0049 30 " + digits(r, 7), "030 " + digits(r, 8),
		"030/" + digits(r, 7), "(030) " + digits(r, 7), "0151 " + digits(r, 8), "0170-" + digits(r, 7),
		"8 (916) " + digits(r, 3) + "-" + digits(r, 2) + "-" + digits(r, 2), "(415) 555-" + digits(r, 4),
		"+7 (495) " + digits(r, 3) + "-" + digits(r, 2) + "-" + digits(r, 2), "+31 20 " + digits(r, 7),
		"(030) " + digits(r, 3) + " " + digits(r, 3) + " " + digits(r, 2), "030 " + digits(r, 2) + "." + digits(r, 2) + "." + digits(r, 2),
		"8-916-" + digits(r, 7), "0" + digits(r, 1+r.IntN(11))}[r.IntN(16)]
}
