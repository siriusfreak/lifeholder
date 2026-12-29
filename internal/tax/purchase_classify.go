package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The LLM layer of the purchase classification (spec §3.2). One owner's lines, one visibility per
// batch (§9.3), up to 40 lines; identical texts are sent once. The prompt carries merchant, line
// text, qty, amount, currency, date, line source and the bank category, never an email or a
// document transcription.

// Extractor is the part of llm.Extractor the classifier needs.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// ClassifyConfig configures the LLM layer (TAX_CLASSIFY_*).
type ClassifyConfig struct {
	Enabled bool
	// Model is the classification model (TAX_CLASSIFY_MODEL, default claude-haiku-5-5).
	Model string
	// MaxLinesPerDay caps one owner's LLM-classified lines a day (TAX_CLASSIFY_MAX_LINES_PER_DAY).
	MaxLinesPerDay int
	// DailyBudgetUSD is LLM_DAILY_BUDGET_USD (0 = no limit), for the backfill estimate.
	DailyBudgetUSD float64
	// Pricing prices the estimate (nil = llm.DefaultPricing).
	Pricing llm.Pricing
}

// Defaults of the LLM layer.
const (
	DefaultClassifyModel      = "claude-haiku-5-5"
	DefaultClassifyMaxPerDay  = 1500
	classifyBatchSize         = 40
	classifyPickPerRun        = 200
	estimateInTokensPerLine   = 90
	estimateOutTokensPerLine  = 60
	estimateSystemTokensBatch = 1200
)

func (c ClassifyConfig) withDefaults() ClassifyConfig {
	if c.Model == "" {
		c.Model = DefaultClassifyModel
	}
	if c.MaxLinesPerDay <= 0 {
		c.MaxLinesPerDay = DefaultClassifyMaxPerDay
	}
	if c.Pricing == nil {
		c.Pricing = llm.DefaultPricing
	}
	return c
}

// SpendMeter reports today's estimated LLM spend (llm.Accountant).
type SpendMeter interface {
	SpentToday(ctx context.Context) float64
}

// ErrDailyCap is returned when the owner's daily classification cap is reached: the job snoozes
// to the next day.
var ErrDailyCap = errors.New("tax: daily purchase classification cap reached")

// KindPurchasesBackfill marks that the owner confirmed the cost estimate (§6.5); before that the
// incremental classification waits, so the first big run is always a confirmed one (§9.2).
const KindPurchasesBackfill = "tax.purchases_backfill_started"

// ClassifyResult says what a classification run did.
type ClassifyResult struct {
	Classified int // answered by the LLM
	Cached     int // copied from an identical, already classified text
	Failed     int // the model gave no usable answer
	Remaining  int // still waiting
	Calls      int
}

// classifyItem is one line on its way to the model.
type classifyItem struct {
	line       PurchaseLine
	purchase   Purchase
	finCat     string
	hint       string
	constraint string
}

// classifyAnswer is one result of the model.
type classifyAnswer struct {
	Ref         string   `json:"ref"`
	Category    string   `json:"category"`
	Subcategory string   `json:"subcategory"`
	Confidence  float64  `json:"confidence"`
	WorkShare   *float64 `json:"work_share"`
	LabourShare *float64 `json:"labour_share"`
	Reason      string   `json:"reason"`
}

var (
	llmCategories = []string{"none", "wk.arbeitsmittel", "wk.fortbildung", "wk.gewerkschaft", "wk.other", "sa.spende",
		"35a.haushaltsnah", "35a.handwerker", "agb.krankheit", "insurance"}
	llmSubcategories = []string{"computer", "peripheral", "software_cloud", "software_licence", "phone", "furniture",
		"literature", "clothing", "tools", "course", "exam", "union", subSteuerberatung, subTelecom, "application", "moving",
		"service_labour", "voucher", "cleaning", "gardening", "donation", "medical", "other", "none"}
	llmReasons = []string{"it_equipment", "office_furniture", "specialist_book", "work_software", "course",
		"typical_workwear", "craftsman_service", "household_service", "donation", "groceries", "consumer_goods",
		"entertainment", "clothing_private", "travel_private", "medical", "unclear"}
)

// classifySchema is the strict answer schema for one batch: refs are an enum of the batch's refs,
// so an unknown ref fails validation and the extractor retries once.
func classifySchema(refs []string) json.RawMessage {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	return json.RawMessage(`{"type":"object","additionalProperties":false,"required":["lines"],"properties":{"lines":` +
		`{"type":"array","items":{"type":"object","additionalProperties":false,` +
		`"required":["ref","category","subcategory","confidence","work_share","labour_share","reason"],"properties":{` +
		`"ref":{"type":"string","enum":` + enc(refs) + `,"description":"L<n> from the input"},` +
		`"category":{"type":"string","enum":` + enc(llmCategories) + `},` +
		`"subcategory":{"type":"string","enum":` + enc(llmSubcategories) + `},` +
		`"confidence":{"type":"number","minimum":0,"maximum":1,"description":"0..1"},` +
		`"work_share":{"type":["number","null"],"minimum":0,"maximum":1,"description":"default work-use share 0..1 for wk.*, null otherwise"},` +
		`"labour_share":{"type":["number","null"],"minimum":0,"maximum":1,"description":"§35a labour share of the line if stated, else null"},` +
		`"reason":{"type":"string","enum":` + enc(llmReasons) + `}}}}}}`)
}

// classifyPrompt renders the batch's input lines (fenced as untrusted data by the extractor).
func classifyPrompt(items []classifyItem) string {
	var b strings.Builder
	for i, it := range items {
		p, l := it.purchase, it.line
		qty := "1"
		if l.Qty != nil {
			qty = l.Qty.String()
		}
		amount, cur := "?", p.Currency
		if l.AmountOrig != nil {
			amount = l.AmountOrig.StringFixed(2)
		}
		fmt.Fprintf(&b, "L%d | %s | %s | %s | qty %s | %s %s | %s | fin:%s", i+1, p.LineSource, oneLine(p.Merchant),
			oneLine(l.Description), qty, amount, cur, p.PaidOn.Format(time.DateOnly), firstNonEmpty(it.finCat, "-"))
		if it.hint != "" {
			fmt.Fprintf(&b, " | hint:%s", it.hint)
		}
		if it.constraint == constraintWK {
			b.WriteString(" | only:wk")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "|", "/")), " ")
}

var modelIDChars = regexp.MustCompile(`[^a-z0-9.-]+`)

// llmClassifier is "llm:<model>" in the stored classifier's alphabet.
func llmClassifier(model string) string {
	m := strings.Trim(modelIDChars.ReplaceAllString(strings.ToLower(model), "-"), "-.")
	if m == "" {
		m = "unknown"
	}
	if len(m) > 60 {
		m = m[:60]
	}
	return "llm:" + m
}

// answerClass turns a validated answer into a line class (and the §35a labour share), with the
// local guards: a werbungskosten tag keeps the line in wk.*, goods are never §35a.
func answerClass(a classifyAnswer, it classifyItem, model string) (LineClass, *decimal.Decimal) {
	cat := LineCategory(a.Category)
	sub := a.Subcategory
	if !cat.Valid() || cat == LineUnclassified {
		cat = LineNone
	}
	if it.constraint == constraintWK && !strings.HasPrefix(string(cat), "wk.") {
		cat, sub = LineArbeitsmittel, "other"
	}
	if (cat == LineHaushaltsnah || cat == LineHandwerker) && !slices.Contains([]string{"service_labour", "cleaning", "gardening"}, sub) {
		cat, sub = LineNone, "none"
	}
	if sub == subTaxAdviceLegacy {
		sub = subSteuerberatung
	}
	if !slices.Contains(llmSubcategories, sub) {
		sub = "other"
	}
	// The two classes with rules of their own are wk.other (Kz 380) whatever wk.* the model chose;
	// a private answer stays private.
	if (sub == subSteuerberatung || sub == subTelecom) && strings.HasPrefix(string(cat), "wk.") {
		cat = LineWKOther
	}
	c := decimal.NewFromFloat(math.Max(0, math.Min(1, a.Confidence))).Round(3)
	reason := a.Reason
	if !slices.Contains(llmReasons, reason) {
		reason = "unclear"
	}
	class := LineClass{Category: cat, Subcategory: sub, Confidence: &c, Classifier: llmClassifier(model),
		Version: classVersion, Reason: reason}
	var labour *decimal.Decimal
	if (cat == LineHaushaltsnah || cat == LineHandwerker) && a.LabourShare != nil && it.line.AmountEUR != nil {
		share := decimal.NewFromFloat(math.Max(0, math.Min(1, *a.LabourShare)))
		v := it.line.AmountEUR.Mul(share).Round(2)
		labour = &v
	}
	return class, labour
}

// ClassifyPurchases classifies the caller's waiting lines with the LLM: one run handles up to 200
// lines; Remaining tells the job whether to loop. Only lines of purchases in years whose backfill
// estimate the owner confirmed are sent (bulk only picks the queue).
func (s *Service) ClassifyPurchases(ctx context.Context, sc scope.Scope, bulk bool) (ClassifyResult, error) {
	var res ClassifyResult
	cfg := s.classify
	if !cfg.Enabled || s.extractor == nil {
		return res, nil
	}
	var items []classifyItem
	var cached []struct {
		id    uuid.UUID
		class LineClass
	}
	fallback := false
	var confirmed []int
	txIDs := map[uuid.UUID]bool{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// Only years whose estimate the owner confirmed are classified (spec §6.5): a confirmed
		// 2025 backfill does not open 2024's lines to the LLM.
		var err error
		if confirmed, err = confirmedYears(ctx, tx); err != nil || len(confirmed) == 0 {
			return err
		}
		used, err := s.purchases.LLMLinesSince(ctx, tx, startOfDay(s.clock.Now()), ruleLLMFailed)
		if err != nil {
			return err
		}
		if used >= cfg.MaxLinesPerDay {
			return ErrDailyCap
		}
		lines, err := s.purchases.UnclassifiedLines(ctx, tx, classVersion, min(classifyPickPerRun, cfg.MaxLinesPerDay-used), confirmed)
		if err != nil || len(lines) == 0 {
			return err
		}
		if fallback, err = llmFallbackPrivate(ctx, tx); err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(lines))
		hashes := make([]string, 0, len(lines))
		for _, l := range lines {
			pids = append(pids, l.PurchaseID)
			hashes = append(hashes, l.TextHash)
		}
		ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{IDs: pids, OwnOnly: true, WithDetail: true})
		if err != nil {
			return err
		}
		byID := map[uuid.UUID]Purchase{}
		for _, p := range ps {
			byID[p.ID] = p
			for _, m := range p.Members {
				if m.SubjectKind == memberTransaction && m.Role == rolePayment {
					txIDs[m.SubjectID] = true
				}
			}
		}
		reuse, err := s.purchases.LinesByTextHash(ctx, tx, hashes)
		if err != nil {
			return err
		}
		prefs, err := s.purchases.ListPurchasePrefs(ctx, tx)
		if err != nil {
			return err
		}
		for _, l := range lines {
			p, ok := byID[l.PurchaseID]
			if !ok {
				continue
			}
			if c, ok := reuse[l.TextHash]; ok && c.Version == classVersion && c.Classifier != classifierUser &&
				(strings.HasPrefix(c.Classifier, "llm:") || c.Classifier == classifierPref) {
				cached = append(cached, struct {
					id    uuid.UUID
					class LineClass
				}{l.ID, c})
				continue
			}
			in := ruleInput{MerchantNorm: p.MerchantNorm, Desc: l.Description, LineNo: l.LineNo}
			if pr, ok := prefs[p.MerchantNorm]; ok {
				in.Pref = &pr
			}
			r := classifyDeterministic(in)
			items = append(items, classifyItem{line: l, purchase: p, hint: r.Hint, constraint: r.Constraint})
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	// The bank category and tax tag of the payment bookings (finance), for context and the tag rule.
	if len(txIDs) > 0 && s.sources.Outflows != nil && len(items) > 0 {
		ids := make([]uuid.UUID, 0, len(txIDs))
		for id := range txIDs {
			ids = append(ids, id)
		}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		outs, err := s.sources.Outflows.Outflows(ctx, sc, OutflowFilter{IDs: ids, WithInflows: true})
		if err != nil {
			return res, fmt.Errorf("tax: outflows for classification: %w", err)
		}
		byTx := map[uuid.UUID]Outflow{}
		for _, o := range outs {
			byTx[o.ID] = o
		}
		for i := range items {
			for _, m := range items[i].purchase.Members {
				o, ok := byTx[m.SubjectID]
				if !ok || m.Role != rolePayment {
					continue
				}
				if items[i].finCat == "" {
					items[i].finCat = o.CategoryKey
				}
				if r, ok := tagRule([]string{o.TaxTag}); ok && r.Constraint == constraintWK {
					items[i].constraint = constraintWK
				}
			}
		}
	}

	type stored struct {
		id     uuid.UUID
		class  LineClass
		labour *decimal.Decimal
	}
	var out []stored
	for _, c := range cached {
		out = append(out, stored{id: c.id, class: c.class})
		res.Cached++
	}
	var runErr error
	for _, batch := range classifyBatches(items) {
		uniq, dupes := dedupeByHash(batch)
		answers, model, err := s.classifyBatch(ctx, sc, uniq, fallback)
		res.Calls++
		var verr *llm.ValidationError
		switch {
		case errors.As(err, &verr) || errors.Is(err, llm.ErrRefused):
			// The model cannot answer this batch: park the lines as "none, failed" so they are
			// not retried forever; the user can reclassify one by hand.
			zero := decimal.Zero
			for _, it := range batch {
				out = append(out, stored{id: it.line.ID, class: LineClass{Category: LineNone, Subcategory: "none",
					Confidence: &zero, Classifier: ruleLLMFailed, Version: classVersion, Reason: "unclear"}})
				res.Failed++
			}
			continue
		case err != nil:
			runErr = err
		}
		if runErr != nil {
			break
		}
		for i, it := range uniq {
			a, ok := answers[fmt.Sprintf("L%d", i+1)]
			if !ok {
				continue
			}
			class, labour := answerClass(a, it, model)
			out = append(out, stored{id: it.line.ID, class: class, labour: labour})
			res.Classified++
			for _, d := range dupes[it.line.TextHash] {
				_, dl := answerClass(a, d, model)
				out = append(out, stored{id: d.line.ID, class: class, labour: dl})
				res.Classified++
			}
		}
	}
	years := map[int]bool{}
	for _, it := range items {
		years[it.purchase.Year] = true
		if it.purchase.AcquiredOn != nil {
			years[it.purchase.AcquiredOn.Year()] = true
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, o := range out {
			if _, err := s.purchases.SetLineClass(ctx, tx, o.id, o.class); err != nil {
				return err
			}
			if o.labour != nil {
				if err := s.purchases.SetLabourIfMissing(ctx, tx, o.id, *o.labour); err != nil {
					return err
				}
			}
		}
		n, err := s.purchases.CountUnclassified(ctx, tx, classVersion, confirmed)
		if err != nil {
			return err
		}
		res.Remaining = n
		if len(out) == 0 {
			return nil
		}
		ys := make([]int, 0, len(years))
		for y := range years {
			ys = append(ys, y)
		}
		slices.Sort(ys)
		for _, y := range ys {
			if err := s.queueEvaluate(ctx, tx, sc, y); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, runErr
}

// classifyBatches splits items by visibility (never mixed, §9.3) into batches of 40 distinct texts.
func classifyBatches(items []classifyItem) [][]classifyItem {
	var out [][]classifyItem
	for _, vis := range []scope.Visibility{scope.Private, scope.Household} {
		var cur []classifyItem
		seen := map[string]bool{}
		for _, it := range items {
			if it.line.Visibility != vis {
				continue
			}
			if !seen[it.line.TextHash] && len(seen) == classifyBatchSize {
				out = append(out, cur)
				cur, seen = nil, map[string]bool{}
			}
			seen[it.line.TextHash] = true
			cur = append(cur, it)
		}
		if len(cur) > 0 {
			out = append(out, cur)
		}
	}
	return out
}

// dedupeByHash keeps one item per text; the others get the same answer.
func dedupeByHash(batch []classifyItem) ([]classifyItem, map[string][]classifyItem) {
	var uniq []classifyItem
	dupes := map[string][]classifyItem{}
	seen := map[string]bool{}
	for _, it := range batch {
		if seen[it.line.TextHash] {
			dupes[it.line.TextHash] = append(dupes[it.line.TextHash], it)
			continue
		}
		seen[it.line.TextHash] = true
		uniq = append(uniq, it)
	}
	return uniq, dupes
}

// classifyBatch makes one call; answers are keyed by ref.
func (s *Service) classifyBatch(ctx context.Context, sc scope.Scope, items []classifyItem, fallback bool) (map[string]classifyAnswer, string, error) {
	refs := make([]string, len(items))
	for i := range items {
		refs[i] = fmt.Sprintf("L%d", i+1)
	}
	prompt, err := s.classifyInstructionsFor(ctx, sc)
	if err != nil {
		return nil, "", err
	}
	ex, err := s.extractor.Extract(prompt.Context(ctx), llm.ExtractRequest{Task: classifyTask, Instructions: prompt.Text,
		Text: classifyPrompt(items), Schema: classifySchema(refs), Policy: llm.Policy{AllowFallback: fallback},
		Model: s.classify.Model})
	if err != nil {
		return nil, "", err
	}
	var parsed struct {
		Lines []classifyAnswer `json:"lines"`
	}
	if err := json.Unmarshal(ex.JSON, &parsed); err != nil {
		return nil, "", &llm.ValidationError{Task: classifyTask, Detail: "answer is not the schema's shape"}
	}
	out := make(map[string]classifyAnswer, len(parsed.Lines))
	for _, a := range parsed.Lines {
		if !slices.Contains(refs, a.Ref) || a.Confidence < 0 || a.Confidence > 1 {
			return nil, "", &llm.ValidationError{Task: classifyTask, Detail: "unknown ref or confidence out of range"}
		}
		out[a.Ref] = a
	}
	model := firstNonEmpty(ex.Model, s.classify.Model)
	return out, model, nil
}

// backfillConfirmed reports whether the caller confirmed the backfill estimate of year (events of
// the owner).
func backfillConfirmed(ctx context.Context, tx pgx.Tx, year int) (bool, error) {
	years, err := confirmedYears(ctx, tx)
	return slices.Contains(years, year), err
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}
