package mail

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	shipport "github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ClassifyArgs classifies one email and extracts its entities, in its owner's scope. The queue is
// chosen at insert time: llm_live for new mail, llm_bulk for the backfill.
type ClassifyArgs struct {
	jobs.ScopedArgs
	EmailID uuid.UUID `json:"email_id"`
}

// Kind implements river.JobArgs.
func (ClassifyArgs) Kind() string { return "mail.classify" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ClassifyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMLive, MaxAttempts: 4, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// Extractor is the part of llm.Extractor the classifier needs.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// ShipmentRecorder hands parcels found in mail to the shipments module; it has exactly the shape
// of shipments/port.Recorder, which the integrator passes in directly.
type ShipmentRecorder = shipport.Recorder

// ClassificationTask names the schema version in logs and provenance. v2 (K8, ADR 0009 §3): the
// language enum is the household's content languages and "other" (v1 listed de, ru, en).
const ClassificationTask = "mail_classification.v2"

const amountPattern = `^-?[0-9]+(\\.[0-9]{1,2})?$`
const datePattern = `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`

// ClassificationSchemaFor is mail_classification v2 (ClassificationTask) for the household h: its
// language enum is h's content languages and "other". Amounts are decimal strings, dates ISO; null
// stands for "not in the mail". Every object lists all properties as required (structured output).
func ClassificationSchemaFor(h prompts.Household) json.RawMessage {
	enum, _ := json.Marshal(h.LanguageEnum())
	return json.RawMessage(strings.Replace(classificationSchema, "{{languages}}", string(enum), 1))
}

// ClassificationSchema is the schema of a household with the default content languages.
var ClassificationSchema = ClassificationSchemaFor(prompts.Default())

const classificationSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["kind", "language", "merchant", "total", "currency", "date", "order_ref", "items", "discount", "tracking", "summary"],
  "properties": {
    "kind": {"type": "string", "enum": ["receipt", "order", "shipping", "offer", "discount", "invoice", "newsletter", "personal", "bank", "payslip_notice", "other"]},
    "language": {"type": "string", "enum": {{languages}}},
    "merchant": {"type": ["string", "null"], "maxLength": 200, "description": "Shop, company or sender brand, e.g. REWE, Amazon."},
    "total": {"type": ["string", "null"], "pattern": "` + amountPattern + `", "description": "Total paid or due, decimal string with a dot."},
    "currency": {"type": ["string", "null"], "pattern": "^[A-Z]{3}$"},
    "date": {"type": ["string", "null"], "pattern": "` + datePattern + `", "description": "Purchase, order or invoice date, YYYY-MM-DD."},
    "order_ref": {"type": ["string", "null"], "maxLength": 64},
    "items": {"type": "array", "maxItems": 50, "items": {
      "type": "object", "additionalProperties": false, "required": ["desc", "qty", "amount"],
      "properties": {"desc": {"type": "string", "maxLength": 200}, "qty": {"type": ["number", "null"]}, "amount": {"type": ["string", "null"], "pattern": "` + amountPattern + `"}}
    }},
    "discount": {
      "type": "object", "additionalProperties": false, "required": ["code", "description", "valid_until"],
      "properties": {
        "code": {"type": ["string", "null"], "maxLength": 64},
        "description": {"type": ["string", "null"], "maxLength": 300, "description": "What the offer gives, e.g. 25 % on ICE trips."},
        "valid_until": {"type": ["string", "null"], "pattern": "` + datePattern + `"}
      }
    },
    "tracking": {"type": "array", "maxItems": 10, "items": {
      "type": "object", "additionalProperties": false, "required": ["number", "carrier", "status"],
      "properties": {
        "number": {"type": "string", "maxLength": 40},
        "carrier": {"type": "string", "enum": ["dhl", "deutsche_post", "hermes", "dpd", "gls", "ups", "amazon_logistics", "fedex", "other", "unknown"]},
        "status": {"type": "string", "enum": ["pending", "in_transit", "out_for_delivery", "ready_for_pickup", "delivered", "exception", "returned", "unknown"]}
      }
    }},
    "summary": {"type": "string", "maxLength": 200, "description": "One line: what this mail is about."}
  }
}`

// classifyPrompt is mail_classification's base prompt: {{household}} is the mailbox's household
// ("a household's"; the German pack: "a German household's").
var classifyPrompt = prompts.Register(prompts.Base{
	Task:  "mail_classification",
	Text:  map[string]string{"en": classifyInstructions},
	Slots: map[string]map[string]string{"household": {"en": "a household's"}},
})

const classifyInstructions = "You classify one e-mail of {{household}} private mailbox and extract facts from it. " +
	"kind: receipt = proof of a completed purchase or payment; order = order confirmation; shipping = parcel dispatch or " +
	"delivery notice; offer = advertising with a concrete offer; discount = a voucher or discount code for the recipient; " +
	"invoice = a bill to pay; newsletter = other bulk mail; personal = written by a person; bank = from a bank or broker; " +
	"payslip_notice = a payroll portal says a payslip is available; other = anything else. " +
	"Use null for anything the mail does not state; never guess amounts, dates, codes or tracking numbers. " +
	"total and currency are what was charged; item amounts are in that same currency: when the mail lists the items " +
	"in another currency than the charged total (a USD price paid in EUR via PayPal or a card), give the items with " +
	"amount null. " +
	"Copy tracking numbers and discount codes exactly as printed. Amounts are decimal strings with a dot."

// maxClassifyInput bounds what one mail sends to the model.
const maxClassifyInput = 20_000

// classification is the validated LLM answer.
type classification struct {
	Kind     Kind    `json:"kind"`
	Language string  `json:"language"`
	Merchant *string `json:"merchant"`
	Total    *string `json:"total"`
	Currency *string `json:"currency"`
	Date     *string `json:"date"`
	OrderRef *string `json:"order_ref"`
	Items    []Item  `json:"items"`
	Discount struct {
		Code        *string `json:"code"`
		Description *string `json:"description"`
		ValidUntil  *string `json:"valid_until"`
	} `json:"discount"`
	Tracking []struct {
		Number  string `json:"number"`
		Carrier string `json:"carrier"`
		Status  string `json:"status"`
	} `json:"tracking"`
	Summary string `json:"summary"`
}

// Classifier runs the two-stage classification of one email.
type Classifier struct {
	db              DB
	extractor       Extractor
	shipments       ShipmentRecorder
	pub             events.Publisher
	model           string
	secondaryModel  string
	fallbackEnabled bool
	logger          *slog.Logger
}

// ClassifierDeps are the classifier's ports.
type ClassifierDeps struct {
	DB        DB
	Extractor Extractor
	Shipments ShipmentRecorder
	Publisher events.Publisher
	// Model, SecondaryModel and FallbackEnabled come from Config (MAIL_LLM_MODEL,
	// MAIL_SECONDARY_MODEL, MAIL_LLM_FALLBACK).
	Model           string
	SecondaryModel  string
	FallbackEnabled bool
	Logger          *slog.Logger
}

// NewClassifier builds the classifier.
func NewClassifier(d ClassifierDeps) *Classifier {
	return &Classifier{db: d.DB, extractor: d.Extractor, shipments: d.Shipments, pub: d.Publisher, model: d.Model,
		secondaryModel: d.SecondaryModel, fallbackEnabled: d.FallbackEnabled, logger: d.Logger}
}

// errSkip says the email needs no (more) work.
var errSkip = errors.New("mail: nothing to classify")

// Classify classifies email id in scope s. It is idempotent: a classified email is skipped.
func (c *Classifier) Classify(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	var e Email
	var prefs ownerPrefs
	err := c.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		if e, err = getEmail(ctx, tx, id, true); err != nil {
			return err
		}
		if e.Kind != nil {
			return errSkip
		}
		// The messages inside it are read as part of it, like an inline forward (§9.85).
		parts, err := listParts(ctx, tx, id)
		if err != nil {
			return err
		}
		e.BodyText = withParts(e.BodyText, parts)
		prefs = loadOwnerPrefs(ctx, tx, e.OwnerID)
		return nil
	})
	if errors.Is(err, errSkip) {
		return nil
	}
	if err != nil {
		return err
	}

	rule := classifyByRules(ruleInput{FromAddr: e.FromAddr, Subject: e.Subject, Body: e.BodyText, Labels: e.Labels,
		ListUnsubscribe: e.ListUnsubscribe, SenderVerified: e.SenderVerified})
	if rule.Final {
		return c.store(ctx, s, e, rule.Kind, ByRule, nil, "", "")
	}
	ph := prompts.For(ctx, s)
	prompt := classifyPrompt.Render(ph, i18n.EN, nil)
	res, err := c.extractor.Extract(prompt.Context(ctx), llm.ExtractRequest{
		Task:         ClassificationTask,
		Instructions: prompt.Text,
		Text:         promptText(e, rule),
		Schema:       ClassificationSchemaFor(ph),
		Policy:       c.policy(prefs),
		Model:        c.model,
	})
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return river.JobSnooze(time.Hour)
	}
	var verr *llm.ValidationError
	if errors.Is(err, llm.ErrRefused) || errors.As(err, &verr) || errors.Is(err, llm.ErrNotConfigured) {
		// The model cannot answer this mail (or no LLM provider is configured); keep the rule's
		// hint (or other) so it is not retried forever, and record that no LLM result exists.
		c.logger.WarnContext(ctx, "mail: classification gave up", "email_id", e.ID)
		kind := rule.Kind
		if kind == "" {
			kind = KindOther
		}
		return c.store(ctx, s, e, kind, ByRule, nil, "", "")
	}
	if err != nil {
		return jobs.Safe("mail: classification failed", err)
	}
	var cl classification
	if err := json.Unmarshal(res.JSON, &cl); err != nil || !cl.Kind.Valid() {
		return river.JobCancel(jobs.Safe("mail: classification answer unusable", err))
	}
	if err := c.recordParcels(ctx, s, e, cl); err != nil {
		return err
	}
	return c.store(ctx, s, e, cl.Kind, ByLLM, &cl, res.Provider, res.Model)
}

// policy routes one mail by its mailbox owner's own opt-in (prefs are loaded for e.OwnerID, never
// the caller's or the spouse's): opted in and enabled, triage runs on the secondary LLM provider
// first with the primary as its stand-in; otherwise on the primary alone (§9.3, §9.11).
func (c *Classifier) policy(prefs ownerPrefs) llm.Policy {
	if !c.fallbackEnabled || !prefs.llmFallback {
		return llm.Policy{}
	}
	return llm.Policy{AllowFallback: true, PreferFallback: true, FallbackModel: c.secondaryModel}
}

// promptText is the untrusted input: headers that help classification plus the body. The
// extractor fences it as data.
func promptText(e Email, r ruleResult) string {
	var b strings.Builder
	b.WriteString("From: " + e.FromName + " <" + e.FromAddr + ">\n")
	b.WriteString("Date: " + e.InternalAt.Format(time.RFC3339) + "\n")
	b.WriteString("Subject: " + e.Subject + "\n")
	if r.Merchant != "" {
		b.WriteString("Known sender: " + r.Merchant + "\n")
	}
	if len(e.Labels) > 0 {
		b.WriteString("Gmail labels: " + strings.Join(e.Labels, ", ") + "\n")
	}
	b.WriteString("\n")
	b.WriteString(truncateRunes(e.BodyText, maxClassifyInput))
	return b.String()
}

// recordParcels hands tracking numbers to shipments (idempotent per mail on their side).
func (c *Classifier) recordParcels(ctx context.Context, s scope.Scope, e Email, cl classification) error {
	if c.shipments == nil || len(cl.Tracking) == 0 {
		return nil
	}
	shop, orderRef := "", ""
	if cl.OrderRef != nil && cl.Merchant != nil {
		shop, orderRef = *cl.Merchant, *cl.OrderRef
	}
	items := make([]string, 0, len(cl.Items))
	for _, it := range cl.Items {
		items = append(items, it.Desc)
	}
	at := e.InternalAt
	for _, t := range cl.Tracking {
		m := shipport.MailShipment{TrackingNumber: t.Number, EmailID: e.ID, At: &at, Shop: shop, OrderRef: orderRef, Items: items}
		if t.Carrier != "unknown" {
			m.Carrier = t.Carrier
		}
		if t.Status != "unknown" {
			m.Status = t.Status
		}
		if cl.Total != nil && cl.Currency != nil {
			m.Total, m.Currency = *cl.Total, *cl.Currency
		}
		if _, err := c.shipments.RecordFromMail(ctx, s, m); err != nil {
			// A number shipments rejects (bad format) must not block the mail's classification.
			c.logger.WarnContext(ctx, "mail: parcel not recorded", "email_id", e.ID, "error_class", errClass(err))
		}
	}
	return nil
}

// store records the kind, the extracted entities and the events in one transaction.
func (c *Classifier) store(ctx context.Context, s scope.Scope, e Email, kind Kind, by ClassifiedBy, cl *classification, provider, model string) error {
	return c.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var raw json.RawMessage
		if cl != nil {
			b, err := json.Marshal(cl)
			if err != nil {
				return err
			}
			raw = b
		}
		if err := storeClassification(ctx, tx, e.ID, kind, by, raw, provider, model); err != nil {
			return err
		}
		if err := publish(ctx, c.pub, tx, KindEmailClassified, SubjectEmail, e.ID, s, scope.Private, "ingest",
			map[string]string{"email_id": e.ID.String(), "kind": string(kind)}); err != nil {
			return err
		}
		if cl == nil {
			return nil
		}
		for _, n := range entitiesOf(*cl, e, provider, model) {
			xid, vis, err := upsertExtraction(ctx, tx, s, e.ID, n)
			if err != nil {
				return err
			}
			if err := publish(ctx, c.pub, tx, extractedKind(n.kind), SubjectExtraction, xid, s, vis, "ingest",
				map[string]string{"email_id": e.ID.String(), "kind": string(n.kind)}); err != nil {
				return err
			}
		}
		return nil
	})
}

// entitiesOf maps a classification to the shareable entities it yields.
func entitiesOf(cl classification, e Email, provider, model string) []newExtraction {
	base := newExtraction{merchant: e.FromName, total: cl.Total, currency: cl.Currency, items: cl.Items,
		provider: provider, model: model, occurredOn: parseDate(cl.Date)}
	if cl.Merchant != nil && strings.TrimSpace(*cl.Merchant) != "" {
		base.merchant = strings.TrimSpace(*cl.Merchant)
	}
	if base.merchant == "" {
		_, base.merchant, _ = strings.Cut(e.FromAddr, "@")
	}
	base.merchant = truncateRunes(base.merchant, 200)
	if cl.OrderRef != nil {
		base.orderRef = truncateRunes(strings.TrimSpace(*cl.OrderRef), 64)
	}
	if base.total == nil || base.currency == nil {
		base.total, base.currency = nil, nil
	}
	var out []newExtraction
	add := func(k ExtractionKind) {
		n := base
		n.kind = k
		out = append(out, n)
	}
	switch cl.Kind {
	case KindReceipt:
		add(ExtractReceipt)
	case KindInvoice:
		add(ExtractInvoice)
	case KindOrder:
		add(ExtractOrder)
	case KindShipping:
		if base.orderRef != "" {
			add(ExtractOrder)
		}
	case KindOffer, KindDiscount:
		n := base
		n.kind = ExtractOffer
		n.discountCode = truncateRunes(strings.TrimSpace(deref(cl.Discount.Code)), 64)
		n.discountText = truncateRunes(strings.TrimSpace(deref(cl.Discount.Description)), 300)
		if n.discountText == "" {
			n.discountText = truncateRunes(cl.Summary, 300)
		}
		n.validUntil = parseDate(cl.Discount.ValidUntil)
		out = append(out, n)
	}
	return out
}

func parseDate(s *string) *time.Time {
	if s == nil {
		return nil
	}
	t, err := time.Parse(time.DateOnly, *s)
	if err != nil {
		return nil
	}
	return &t
}

// errClass names an error's type for logs without its (possibly content-bearing) message.
func errClass(err error) string {
	return jobs.Redact(err).Error()
}

// ClassifyWorker runs ClassifyArgs.
type ClassifyWorker struct {
	river.WorkerDefaults[ClassifyArgs]
	classifier *Classifier
}

// Timeout implements river.Worker. Room for the worst case on the preferred secondary provider:
// two attempts there, each bounded by llm.DefaultPreferredTimeout, then two on the primary.
func (w *ClassifyWorker) Timeout(*river.Job[ClassifyArgs]) time.Duration { return 5 * time.Minute }

// NextRetry waits longer than River's default: provider outages last minutes.
func (w *ClassifyWorker) NextRetry(job *river.Job[ClassifyArgs]) time.Time {
	return time.Now().Add(time.Duration(job.Attempt*job.Attempt) * time.Minute)
}

// Work implements river.Worker.
func (w *ClassifyWorker) Work(ctx context.Context, job *river.Job[ClassifyArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	err = w.classifier.Classify(ctx, s, job.Args.EmailID)
	if errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("email not found", err))
	}
	return err
}
