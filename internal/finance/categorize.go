package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Extractor is the part of llm.Extractor the LLM step needs.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// CategorizeArgs runs the pipeline over one member's uncategorised transactions, in their scope.
type CategorizeArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (CategorizeArgs) Kind() string { return "finance.categorize" }

// InsertOpts implements river.JobArgsWithInsertOpts: one queued run per member is enough, it
// works through everything pending. Completed runs must not count (River's default ByState does):
// otherwise the run of the startup upkeep swallowed every import until River pruned the job a day
// later, and imported transactions stayed "categorising…".
func (CategorizeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// CategorizerConfig tunes the pipeline.
type CategorizerConfig struct {
	BatchSize     int     // transactions per run
	LLMBatch      int     // transactions per LLM call
	MaxLLMBatches int     // LLM calls per run (budget: the rest waits for the next run)
	KNNMin        float64 // minimum cosine similarity of a neighbour
	KNNShare      float64 // share of the neighbours' weight the winning category needs
	LLMModel      string  // "" = the extractor's default model
}

func (c CategorizerConfig) withDefaults() CategorizerConfig {
	if c.BatchSize <= 0 {
		c.BatchSize = 200
	}
	if c.LLMBatch <= 0 {
		c.LLMBatch = 40
	}
	if c.MaxLLMBatches <= 0 {
		c.MaxLLMBatches = 5
	}
	if c.KNNMin <= 0 {
		c.KNNMin = 0.9
	}
	if c.KNNShare <= 0 {
		c.KNNShare = 0.75
	}
	return c
}

// Categorizer is the pipeline (§3): hard rules → merchant normalisation → user rules → merchant
// knowledge → kNN over embeddings (when an embedder is configured) → LLM batch (when an extractor
// is configured, budget-aware) → review queue.
type Categorizer struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	embedder  embed.Embedder
	extractor Extractor
	clock     clock.Clock
	cfg       CategorizerConfig
	logger    *slog.Logger
}

// NewCategorizer builds the pipeline; embedder and extractor may be nil.
func NewCategorizer(db DB, pub events.Publisher, ins Inserter, e embed.Embedder, x Extractor, c clock.Clock,
	cfg CategorizerConfig, logger *slog.Logger) *Categorizer {
	return &Categorizer{db: db, publisher: pub, jobs: ins, embedder: e, extractor: x, clock: c, cfg: cfg.withDefaults(), logger: logger}
}

// errBudget tells the worker to wait for tomorrow's LLM budget.
var errBudget = errors.New("finance: llm budget exhausted")

// Run categorises one batch of sc's pending transactions; more reports that some are still
// pending afterwards (a full batch, the per-run LLM cap, or bookings that arrived meanwhile).
func (c *Categorizer) Run(ctx context.Context, sc scope.Scope) (more bool, err error) {
	var left []*pendingRow
	var all []*pendingRow
	err = c.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cands, err := pendingCandidates(ctx, tx, c.cfg.BatchSize)
		if err != nil {
			return err
		}
		if len(cands) == 0 {
			return nil
		}
		ibans, err := visibleIBANs(ctx, tx)
		if err != nil {
			return err
		}
		rules, err := activeRules(ctx, tx)
		if err != nil {
			return err
		}
		rules = orderRules(rules, sc.UserID)
		learned, err := learnedMerchants(ctx, tx)
		if err != nil {
			return err
		}
		accounts, err := pairAccounts(ctx, tx)
		if err != nil {
			return err
		}
		connected := connectedInstitutions(accounts)
		noauto, err := loadNoAuto(ctx, tx) // §9.66
		if err != nil {
			return err
		}
		hits := map[uuid.UUID]int{}
		now := c.clock.Now()
		for i := range cands {
			p := &cands[i]
			if m, ok := normalizeMerchant(p.Counterparty, p.Purpose); ok {
				p.Merchant, p.HasMerchant = m, true
				if err := setMerchant(ctx, tx, p.ID, m); err != nil {
					return err
				}
			}
			all = append(all, p)
			if noauto.blocks(p.candidate) {
				// «Never guess automatically»: the person's rules or the review queue, no guess.
				d, ok := explicitOnly(p.candidate, ibans, rules)
				if !ok {
					if err := markReview(ctx, tx, p.ID, decision{}, now); err != nil {
						return err
					}
					continue
				}
				if d.RuleID != nil {
					hits[*d.RuleID]++
				}
				if err := c.apply(ctx, tx, sc, p, d, now); err != nil {
					return err
				}
				continue
			}
			d, ok := deterministicWithCards(p.candidate, ibans, rules, learned, connected)
			if !ok {
				left = append(left, p)
				continue
			}
			if d.RuleID != nil {
				hits[*d.RuleID]++
			}
			if err := c.apply(ctx, tx, sc, p, d, now); err != nil {
				return err
			}
		}
		return countRuleHits(ctx, tx, hits)
	})
	if err != nil {
		return false, err
	}
	if len(all) == 0 {
		_, err := c.requeue(ctx, sc)
		return false, err
	}
	if left, err = c.knn(ctx, sc, all, left); err != nil {
		return false, err
	}
	if err := c.llm(ctx, sc, left); err != nil {
		return false, err
	}
	if _, err := c.requeue(ctx, sc); err != nil {
		return false, err
	}
	err = c.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transactions WHERE owner_id = lh_user_id()
			AND category_source IS NULL AND NOT needs_review)`).Scan(&more)
	})
	return more, err
}

// maxRequeue bounds the queued bookings one run looks at again.
const maxRequeue = 1000

// requeue looks at the review queue again with what the pipeline knows now: a merchant learned
// after its bookings were queued (one batch teaches the merchant from a newer booking while the
// older ones of the same merchant went to the queue), or a rule added since. Only the
// deterministic steps run (no model call); a person's category is never touched. It is its own
// backfill: idempotent, a queued booking nothing decides stays queued.
func (c *Categorizer) requeue(ctx context.Context, sc scope.Scope) (int, error) {
	n := 0
	err := c.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cands, err := queuedCandidates(ctx, tx, maxRequeue)
		if err != nil || len(cands) == 0 {
			return err
		}
		ibans, err := visibleIBANs(ctx, tx)
		if err != nil {
			return err
		}
		rules, err := activeRules(ctx, tx)
		if err != nil {
			return err
		}
		rules = orderRules(rules, sc.UserID)
		learned, err := learnedMerchants(ctx, tx)
		if err != nil {
			return err
		}
		accounts, err := pairAccounts(ctx, tx)
		if err != nil {
			return err
		}
		connected := connectedInstitutions(accounts)
		noauto, err := loadNoAuto(ctx, tx) // §9.66
		if err != nil {
			return err
		}
		now := c.clock.Now()
		for i := range cands {
			p := &cands[i]
			if m, ok := normalizeMerchant(p.Counterparty, p.Purpose); ok {
				p.Merchant, p.HasMerchant = m, true
			}
			var d decision
			var ok bool
			if noauto.blocks(p.candidate) {
				d, ok = explicitOnly(p.candidate, ibans, rules)
			} else {
				d, ok = deterministicWithCards(p.candidate, ibans, rules, learned, connected)
			}
			if !ok {
				continue
			}
			applied, err := applyQueued(ctx, tx, p.ID, d, now)
			if err != nil {
				return err
			}
			if !applied {
				continue
			}
			n++
			if err := c.publisher.Publish(ctx, tx, events.Event{Kind: KindTxCategorized, SubjectKind: SubjectTransaction,
				SubjectID: p.ID, OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: p.vis, Origin: "system",
				Payload: json.RawMessage(`{"category":` + strconv.Quote(d.Category) + `,"source":"` + string(d.Source) + `"}`)}); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

func (c *Categorizer) apply(ctx context.Context, tx pgx.Tx, sc scope.Scope, p *pendingRow, d decision, now time.Time) error {
	applied, err := applyPending(ctx, tx, p.ID, d, now)
	if err != nil || !applied {
		return err
	}
	p.applied = true
	return c.publisher.Publish(ctx, tx, events.Event{Kind: KindTxCategorized, SubjectKind: SubjectTransaction, SubjectID: p.ID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: p.vis, Origin: "system",
		Payload: json.RawMessage(`{"category":` + strconv.Quote(d.Category) + `,"source":"` + string(d.Source) + `"}`)})
}

func embeddingText(p *pendingRow) string {
	return strings.TrimSpace(strings.Join([]string{p.Merchant.Name, p.Counterparty, truncate(p.Purpose, 300)}, " | "))
}

func vectorLiteral(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', 7, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// knn embeds the transactions of the batch that have no embedding yet (so later ones find them as
// neighbours) and decides the undecided ones by their labelled neighbours. An unavailable embedder
// only skips the step.
func (c *Categorizer) knn(ctx context.Context, sc scope.Scope, all, left []*pendingRow) ([]*pendingRow, error) {
	if c.embedder == nil {
		return left, nil
	}
	var todo []*pendingRow
	var texts []string
	for _, p := range all {
		if !p.embedded {
			todo = append(todo, p)
			texts = append(texts, embeddingText(p))
		}
	}
	var vecs [][]float32
	if len(todo) > 0 {
		var err error
		vecs, err = c.embedder.EmbedDocuments(ctx, texts)
		if err != nil || len(vecs) != len(todo) {
			c.logger.WarnContext(ctx, "finance: embedding failed; kNN step skipped", "error", err)
			return left, nil
		}
	}
	var rest []*pendingRow
	err := c.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for i, p := range todo {
			if err := setEmbedding(ctx, tx, p.ID, vectorLiteral(vecs[i])); err != nil {
				return err
			}
			p.embedded = true
		}
		now := c.clock.Now()
		for _, p := range left {
			ns, err := nearestLabelled(ctx, tx, p.ID, 5)
			if err != nil {
				return err
			}
			if d, ok := vote(ns, c.cfg.KNNMin, c.cfg.KNNShare); ok {
				if err := c.apply(ctx, tx, sc, p, d, now); err != nil {
					return err
				}
				continue
			}
			rest = append(rest, p)
		}
		return nil
	})
	return rest, err
}

// vote picks the category of the close neighbours when they agree enough.
func vote(ns []neighbour, minSim, minShare float64) (decision, bool) {
	weight := map[string]float64{}
	best := map[string]float64{}
	total := 0.0
	for _, n := range ns {
		if n.Similarity < minSim {
			continue
		}
		weight[n.Category] += n.Similarity
		best[n.Category] = max(best[n.Category], n.Similarity)
		total += n.Similarity
	}
	winner, w := "", 0.0
	for cat, x := range weight {
		if x > w || (x == w && cat < winner) {
			winner, w = cat, x
		}
	}
	if winner == "" || w/total < minShare {
		return decision{}, false
	}
	conf := min(best[winner], w/total)
	if conf < confident {
		return decision{}, false
	}
	return decision{Category: winner, Source: SourceKNN, Confidence: conf, Transfer: guessedTransfer(winner)}, true
}

type llmAnswer struct {
	Items []struct {
		ID         string  `json:"id"`
		Category   string  `json:"category"`
		Confidence float64 `json:"confidence"`
	} `json:"items"`
}

// llmHidden are categories only evidence gives (the stories run): the model never guesses them.
var llmHidden = map[string]bool{catEquityWageTax: true}

func llmSchema() json.RawMessage {
	keys := make([]string, 0, len(Categories))
	for _, cat := range Categories {
		if !llmHidden[cat.Key] {
			keys = append(keys, cat.Key)
		}
	}
	enum, _ := json.Marshal(keys)
	return json.RawMessage(`{"type":"object","required":["items"],"additionalProperties":false,"properties":{"items":{"type":"array","items":{"type":"object","required":["id","category","confidence"],"additionalProperties":false,"properties":{"id":{"type":"string","maxLength":8},"category":{"type":"string","enum":` +
		string(enum) + `},"confidence":{"type":"number","minimum":0,"maximum":1}}}}}}`)
}

// categorizePrompt is finance_categorize's base prompt: country-neutral, the household's country in
// {{place}} (" in Germany"); the category list and the household's own examples follow it.
var categorizePrompt = prompts.Register(prompts.Base{
	Task: "finance_categorize",
	Text: map[string]string{"en": "You categorise the bank transactions of a private household{{place}}. For every input line " +
		"(id | booking date | amount | counterparty | merchant | purpose) return its id and the single best category key " +
		"from the list below. Negative amounts are money spent, positive ones money received. Give a confidence from 0 " +
		"to 1 and be honest: below 0.6 when the counterparty is a private person, the purpose says nothing or you do " +
		"not know the merchant. Use a parent key (without a dot) only when no child fits.\n\nCategories:\n"},
	Vars: []string{"place"},
})

// llmInstructions is the prompt for h's household with the examples of its own categorisations.
func llmInstructions(h prompts.Household, examples []string) prompts.Rendered {
	r := categorizePrompt.Render(h, i18n.EN, map[string]string{"place": h.Place("en")})
	var b strings.Builder
	b.WriteString(r.Text)
	for _, cat := range Categories {
		if !llmHidden[cat.Key] {
			fmt.Fprintf(&b, "%s — %s (%s)\n", cat.Key, cat.DE, cat.EN)
		}
	}
	if len(examples) > 0 {
		b.WriteString("\nHow this household categorised merchants before:\n")
		for _, e := range examples {
			b.WriteString(e + "\n")
		}
	}
	r.Text = b.String()
	return r
}

// fewShot returns merchant → category pairs the owner set by hand, from rows of one visibility
// only (§9.3: a batch never mixes visibilities). A hidden booking counts as private, also one hidden
// from some members only (hide.go).
func fewShot(ctx context.Context, tx pgx.Tx, vis scope.Visibility) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (merchant_key) merchant_name, category_key FROM transactions
		WHERE owner_id = lh_user_id() AND CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END = $1
		  AND category_source = 'user' AND merchant_key <> ''
		ORDER BY merchant_key, categorized_at DESC LIMIT 20`, string(vis))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var m, cat string
		err := r.Scan(&m, &cat)
		return truncate(m, 60) + " → " + cat, err
	})
}

// llm asks the model about what is left, in batches of one visibility, then sends everything it is
// unsure about (or that no model saw) to the review queue.
func (c *Categorizer) llm(ctx context.Context, sc scope.Scope, left []*pendingRow) error {
	if len(left) == 0 {
		return nil
	}
	if c.extractor == nil {
		return c.review(ctx, sc, left, nil)
	}
	groups := map[scope.Visibility][]*pendingRow{}
	for _, p := range left {
		groups[p.vis] = append(groups[p.vis], p)
	}
	calls := 0
	for _, vis := range []scope.Visibility{scope.Private, scope.Household} {
		group := groups[vis]
		for start := 0; start < len(group); start += c.cfg.LLMBatch {
			if calls == c.cfg.MaxLLMBatches {
				// Budget per run: the rest stays pending; the worker queues another run.
				return nil
			}
			calls++
			batch := group[start:min(start+c.cfg.LLMBatch, len(group))]
			if err := c.llmBatch(ctx, sc, vis, batch); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Categorizer) llmBatch(ctx context.Context, sc scope.Scope, vis scope.Visibility, batch []*pendingRow) error {
	var examples []string
	if err := c.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		examples, err = fewShot(ctx, tx, vis)
		return err
	}); err != nil {
		return err
	}
	var text strings.Builder
	for i, p := range batch {
		fmt.Fprintf(&text, "t%d | %s | %s | %s | %s\n", i+1, p.Amount.StringFixed(2)+" EUR",
			truncate(p.Counterparty, 140), truncate(p.Merchant.Name, 80), truncate(p.Purpose, 200))
	}
	prompt := llmInstructions(prompts.For(ctx, sc), examples)
	res, err := c.extractor.Extract(prompt.Context(ctx), llm.ExtractRequest{Task: "finance_categorize", Instructions: prompt.Text,
		Text: text.String(), Schema: llmSchema(), Policy: llm.Policy{AllowFallback: false}, Model: c.cfg.LLMModel})
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return errBudget
	}
	var verr *llm.ValidationError
	if errors.As(err, &verr) || errors.Is(err, llm.ErrRefused) {
		// The model cannot answer this batch; people can.
		return c.review(ctx, sc, batch, nil)
	}
	if err != nil {
		return jobs.Safe("llm categorisation failed", err)
	}
	var ans llmAnswer
	if err := json.Unmarshal(res.JSON, &ans); err != nil {
		return c.review(ctx, sc, batch, nil)
	}
	model := strings.Trim(res.Provider+"/"+res.Model, "/")
	guesses := map[*pendingRow]decision{}
	for _, it := range ans.Items {
		n, err := strconv.Atoi(strings.TrimPrefix(it.ID, "t"))
		if err != nil || n < 1 || n > len(batch) {
			continue
		}
		if _, ok := LookupCategory(it.Category); !ok {
			continue
		}
		guesses[batch[n-1]] = decision{Category: it.Category, Source: SourceLLM, Confidence: min(max(it.Confidence, 0), 1),
			Model: truncate(model, 120), Transfer: guessedTransfer(it.Category)}
	}
	return c.review(ctx, sc, batch, guesses)
}

// review stores LLM answers: confident ones as categories (and per merchant, so the merchant costs
// one call), the rest into the review queue with the guess as a suggestion.
func (c *Categorizer) review(ctx context.Context, sc scope.Scope, batch []*pendingRow, guesses map[*pendingRow]decision) error {
	return c.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		now := c.clock.Now()
		for _, p := range batch {
			d, ok := guesses[p]
			if ok && d.Confidence >= confident {
				if err := c.apply(ctx, tx, sc, p, d, now); err != nil {
					return err
				}
				if p.applied && p.HasMerchant && d.Confidence >= 0.85 && Top(d.Category) != "transfers" {
					if err := learnMerchant(ctx, tx, sc, p.Merchant, d.Category, "llm", d.Confidence); err != nil {
						return err
					}
				}
				continue
			}
			if err := markReview(ctx, tx, p.ID, d, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// CategorizeWorker runs CategorizeArgs.
type CategorizeWorker struct {
	river.WorkerDefaults[CategorizeArgs]
	c *Categorizer
}

// NewCategorizeWorker builds the worker.
func NewCategorizeWorker(c *Categorizer) *CategorizeWorker { return &CategorizeWorker{c: c} }

// Timeout implements river.Worker: up to MaxLLMBatches model calls.
func (w *CategorizeWorker) Timeout(*river.Job[CategorizeArgs]) time.Duration { return 10 * time.Minute }

// continueAfter spaces the runs of a long backlog.
const continueAfter = 2 * time.Second

// Work implements river.Worker. With work left the job snoozes instead of queueing another: the
// job is unique per member while it runs, so a second insert would be dropped.
func (w *CategorizeWorker) Work(ctx context.Context, job *river.Job[CategorizeArgs]) error {
	more, err := w.c.Run(ctx, job.Args.Scope())
	switch {
	case errors.Is(err, errBudget):
		return river.JobSnooze(time.Hour)
	case err != nil:
		return err
	case more:
		return river.JobSnooze(continueAfter)
	}
	return nil
}
