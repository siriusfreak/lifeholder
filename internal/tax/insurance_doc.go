package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The insurance-document pass (spec §5.4, tax_insurance_doc.v1): one insurance document's
// transcription, in its owner's scope and never batched, gives the policy facts a certificate or an
// invoice states. Each document is read once per version; the result is cached in
// tax_insurance_docs (private to the owner unless the document is shared).

const (
	insuranceDocTask    = "tax_insurance_doc.v1"
	insuranceDocVersion = 1
	// maxInsuranceDocText bounds the transcription sent (a certificate fits easily).
	maxInsuranceDocText = 20000
)

// insuranceDocResult is the model's answer. Numbers are decimal strings ("" = not stated).
type insuranceDocResult struct {
	DocKind          string  `json:"doc_kind"`
	Insurer          string  `json:"insurer"`
	PolicyRefTail    string  `json:"policy_ref_tail"`
	InsType          string  `json:"ins_type"`
	Confidence       float64 `json:"confidence"`
	PolicyholderName string  `json:"policyholder_name"`
	ContractStart    string  `json:"contract_start"`
	Year             int     `json:"year"`
	AnnualPremium    string  `json:"annual_premium"`
	BasisShareAmount string  `json:"basis_share_amount"`
	HaftpflichtPart  string  `json:"haftpflicht_part"`
	ArbeitsrechtPart string  `json:"arbeitsrecht_part"`
	RefundAmount     string  `json:"refund_amount"`
}

var (
	insuranceDocKinds = []string{"versicherungsschein", "beitragsrechnung", "beitragsbescheinigung", "jahresmitteilung",
		"kuendigung", "other"}
	policyTail = regexp.MustCompile(`^[A-Za-z0-9-]{1,8}$`)
	decString  = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,2})?$`)
)

func insuranceDocSchema() json.RawMessage {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	str := `{"type":["string","null"]}`
	num := `{"type":["string","null"],"description":"decimal EUR amount like 1234.50, or null"}`
	return json.RawMessage(`{"type":"object","additionalProperties":false,"required":["doc_kind","insurer",` +
		`"policy_ref_tail","ins_type","confidence","policyholder_name","contract_start","year","annual_premium",` +
		`"basis_share_amount","haftpflicht_part","arbeitsrecht_part","refund_amount"],"properties":{` +
		`"doc_kind":{"type":"string","enum":` + enc(insuranceDocKinds) + `},` +
		`"insurer":` + str + `,` +
		`"policy_ref_tail":{"type":["string","null"],"description":"last 4 characters of the policy number only"},` +
		`"ins_type":{"type":"string","enum":` + enc(InsuranceTypes) + `},` +
		`"confidence":{"type":"number","minimum":0,"maximum":1},` +
		`"policyholder_name":` + str + `,` +
		`"contract_start":{"type":["string","null"],"description":"YYYY-MM-DD"},` +
		`"year":{"type":["integer","null"],"description":"the calendar year the amounts are for"},` +
		`"annual_premium":` + num + `,"basis_share_amount":` + num + `,"haftpflicht_part":` + num + `,` +
		`"arbeitsrecht_part":` + num + `,"refund_amount":` + num + `}}`)
}

// insuranceDocBase is the insurance-document pass's base prompt (ADR 0004 §1, roadmap T8): it names
// no country. A pack names the document ({{document}}; the German pack: "German insurance
// document"), the certificate of premiums paid for the tax return ({{certificate}}) and what each
// field means under its law ({{fields}}: the German policy types and the parts of a premium the
// German deductions need).
var insuranceDocBase = prompts.Register(prompts.Base{
	Task: "tax_insurance_doc",
	Text: map[string]string{"en": "You read one {{document}} of a private household (policy, premium invoice,\n" +
		"{{certificate}} for the tax return, annual statement or cancellation) and return what it states.\n{{fields}}"},
	Slots: map[string]map[string]string{
		"document":    {"en": "insurance document"},
		"certificate": {"en": "a certificate of the premiums paid"},
		"fields": {"en": "- doc_kind and ins_type: the schema's value that fits the document best; other and unknown when none does.\n" +
			"- year: the year the amounts are for. annual_premium: the premiums of that year. Leave basis_share_amount, " +
			"haftpflicht_part, arbeitsrecht_part and refund_amount null unless the document states exactly that amount.\n" +
			"- policy_ref_tail: only the last 4 characters of the policy number, never the full number.\n" +
			"- Amounts are decimal strings with a dot (1234.50). Use null for anything the document does not state.\n" +
			"- confidence: how sure you are about ins_type (0..1)."},
	},
})

// insuranceDocPass reads the cached results of the input's documents and runs the pass for the
// rest when the LLM layer is on. A budget stop leaves the remaining documents for the next run.
func (s *Service) insuranceDocPass(ctx context.Context, sc scope.Scope, in *insuranceInput) error {
	if len(in.docs) == 0 {
		return nil
	}
	var todo []DocumentPurchase
	fallback := false
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, d := range in.docs {
			var res insuranceDocResult
			v, err := s.insurance.GetDoc(ctx, tx, d.ID, &res)
			switch {
			case err == nil && v == insuranceDocVersion:
				in.docRes[d.ID] = res
				continue
			case err != nil && !errors.Is(err, ErrNotFound):
				return err
			}
			todo = append(todo, d)
		}
		var err error
		fallback, err = llmFallbackPrivate(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	if !s.classify.Enabled || s.extractor == nil || s.sources.DocPurchases == nil {
		return nil
	}
	for _, d := range todo {
		text, err := s.sources.DocPurchases.InsuranceText(ctx, sc, d.ID)
		if errors.Is(err, ErrNotFound) || err == nil && text == "" {
			continue
		}
		if err != nil {
			return fmt.Errorf("tax: insurance document text: %w", err)
		}
		if r := []rune(text); len(r) > maxInsuranceDocText {
			text = string(r[:maxInsuranceDocText])
		}
		// The prompt reads the household's pack (prompts.FromContext): the scope travels with ctx.
		res, err := s.readInsuranceDoc(scope.With(ctx, sc), d, text, fallback)
		var verr *llm.ValidationError
		switch {
		case errors.Is(err, llm.ErrBudgetExceeded):
			s.logger.InfoContext(ctx, "tax: insurance document pass waits for budget")
			return nil
		case errors.As(err, &verr) || errors.Is(err, llm.ErrRefused):
			res = insuranceDocResult{DocKind: "other", InsType: InsUnknown}
		case err != nil:
			return err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			return s.insurance.PutDoc(ctx, tx, sc, d.Visibility, d.ID, insuranceDocVersion, res)
		}); err != nil {
			return err
		}
		in.docRes[d.ID] = res
	}
	return nil
}

func (s *Service) readInsuranceDoc(ctx context.Context, d DocumentPurchase, text string, fallback bool) (insuranceDocResult, error) {
	header := fmt.Sprintf("issuer: %s\ndate: %s\n---\n", oneLine(d.IssuerName), dateOrDash(d))
	prompt := insuranceDocBase.Render(prompts.FromContext(ctx), i18n.EN, nil)
	ex, err := s.extractor.Extract(prompt.Context(ctx), llm.ExtractRequest{Task: insuranceDocTask, Instructions: prompt.Text,
		Text: header + text, Schema: insuranceDocSchema(), Policy: llm.Policy{AllowFallback: fallback}, Model: s.classify.Model})
	if err != nil {
		return insuranceDocResult{}, err
	}
	var raw struct {
		DocKind          string  `json:"doc_kind"`
		Insurer          *string `json:"insurer"`
		PolicyRefTail    *string `json:"policy_ref_tail"`
		InsType          string  `json:"ins_type"`
		Confidence       float64 `json:"confidence"`
		PolicyholderName *string `json:"policyholder_name"`
		ContractStart    *string `json:"contract_start"`
		Year             *int    `json:"year"`
		AnnualPremium    *string `json:"annual_premium"`
		BasisShareAmount *string `json:"basis_share_amount"`
		HaftpflichtPart  *string `json:"haftpflicht_part"`
		ArbeitsrechtPart *string `json:"arbeitsrecht_part"`
		RefundAmount     *string `json:"refund_amount"`
	}
	if err := json.Unmarshal(ex.JSON, &raw); err != nil || !slices.Contains(insuranceDocKinds, raw.DocKind) ||
		!ValidInsuranceType(raw.InsType) || raw.Confidence < 0 || raw.Confidence > 1 {
		return insuranceDocResult{}, &llm.ValidationError{Task: insuranceDocTask, Detail: "answer is not the schema's shape"}
	}
	num := func(p *string) string {
		if p == nil || !decString.MatchString(*p) {
			return ""
		}
		return *p
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	out := insuranceDocResult{DocKind: raw.DocKind, Insurer: truncate(str(raw.Insurer), 120), InsType: raw.InsType,
		Confidence: raw.Confidence, PolicyholderName: truncate(str(raw.PolicyholderName), 120),
		ContractStart: str(raw.ContractStart), AnnualPremium: num(raw.AnnualPremium),
		BasisShareAmount: num(raw.BasisShareAmount), HaftpflichtPart: num(raw.HaftpflichtPart),
		ArbeitsrechtPart: num(raw.ArbeitsrechtPart), RefundAmount: num(raw.RefundAmount)}
	if raw.Year != nil {
		out.Year = *raw.Year
	}
	if t := str(raw.PolicyRefTail); policyTail.MatchString(t) {
		r := []rune(t)
		if len(r) > 4 {
			t = string(r[len(r)-4:])
		}
		out.PolicyRefTail = t
	}
	return out, nil
}

func dateOrDash(d DocumentPurchase) string {
	if d.IssuedOn == nil {
		return "-"
	}
	return d.IssuedOn.Format("2006-01-02")
}
