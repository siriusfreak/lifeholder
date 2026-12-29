package documents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ExtractArgs queues the LLM extraction of one document in its owner's scope. Ids only (§9.2).
type ExtractArgs struct {
	jobs.ScopedArgs
	DocumentID uuid.UUID `json:"document_id"`
	// Rerun is a fresh nonce on a re-extraction request (a password added, pages changed, a source
	// reactivated). Uniqueness is by args and covers completed jobs for 24 hours, so without it a
	// second request for the same document would be skipped silently and the document would stay
	// "uploaded". Empty on the first extraction, which keeps "a double upload never pays twice".
	Rerun uuid.UUID `json:"rerun,omitzero"`
}

// reextractArgs queues another extraction of a document that was extracted (or tried) before.
func reextractArgs(sc scope.Scope, id uuid.UUID) ExtractArgs {
	return ExtractArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: id, Rerun: uuid.New()}
}

// Kind implements river.JobArgs.
func (ExtractArgs) Kind() string { return "documents.extract" }

// InsertOpts implements river.JobArgsWithInsertOpts: the live LLM queue (a user is waiting for the
// tile to fill in), unique per document so a double upload or retry never pays twice.
func (ExtractArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMLive, MaxAttempts: 4, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// Extractor is the part of llm.Extractor the worker needs.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// BlobReader is the part of the blob store the worker needs.
type BlobReader interface {
	Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, blob.Object, error)
}

// ExtractionTask names the schema version in logs and in extraction provenance. v3 (K8, ADR 0009
// §3): the language enum is the household's content languages and "other", and
// tax_relevance.category lists the categories of the household's country pack (the German pack: the
// seven of v2), or only none without a pack; the answer's shape is v2's.
const ExtractionTask = "document_extraction.v3"

// Whom a document concerns (tax_relevance.person of document_extraction v2, ADR 0008 §6): the member
// it belongs to, another member of the household, several members together, or nobody it says.
// document_extraction v1 said owner and spouse for the first two; NormalizeTaxPerson reads both.
const (
	TaxPersonSelf        = "self"
	TaxPersonOtherMember = "other_member"
	TaxPersonJoint       = "joint"
	TaxPersonUnknown     = "unknown"
)

// NormalizeTaxPerson reads tax_relevance.person of any schema version as v2's value: v1's owner is
// self, spouse other_member; anything unknown is unknown.
func NormalizeTaxPerson(v string) string {
	switch v {
	case TaxPersonSelf, "owner":
		return TaxPersonSelf
	case TaxPersonOtherMember, "spouse":
		return TaxPersonOtherMember
	case TaxPersonJoint:
		return TaxPersonJoint
	}
	return TaxPersonUnknown
}

// ExtractionSchemaFor is document_extraction v3 for the household h (ingest report §3.1; v2:
// tax_relevance.person names members, not spouses; v3: the language and tax-category enums are
// h's). Amounts are decimal strings so no float ever represents money; every object lists all its
// properties as required and forbids others, as structured output demands, with null standing for
// "not on the document".
func ExtractionSchemaFor(h prompts.Household) json.RawMessage {
	langs, _ := json.Marshal(h.LanguageEnum())
	cats := h.Enum(extractionPrompt.Task, "tax_relevance.category", []string{TaxCategoryNone})
	if !slices.Contains(cats, TaxCategoryNone) {
		cats = append(cats, TaxCategoryNone)
	}
	categories, _ := json.Marshal(cats)
	return json.RawMessage(strings.NewReplacer("{{languages}}", string(langs), "{{tax_categories}}", string(categories)).
		Replace(extractionSchema))
}

// TaxCategoryNone is tax_relevance.category of a document without tax relevance: every household's.
const TaxCategoryNone = "none"

// ExtractionSchema is the schema of a household with the default content languages and no pack.
var ExtractionSchema = ExtractionSchemaFor(prompts.Default())

const extractionSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["doc_type", "language", "title", "issuer", "date", "amounts", "line_items", "tax_relevance", "deadline", "action_required", "full_text", "summary"],
  "properties": {
    "doc_type": {"type": "string", "enum": ["receipt", "invoice", "bank_letter", "tax_notice", "insurance", "contract", "payslip", "broker_statement", "other"]},
    "language": {"type": "string", "enum": {{languages}}},
    "title": {"type": "string", "maxLength": 120, "description": "Short title naming issuer and subject, in the document's language."},
    "issuer": {
      "type": "object", "additionalProperties": false, "required": ["name", "vat_id"],
      "properties": {"name": {"type": ["string", "null"]}, "vat_id": {"type": ["string", "null"]}}
    },
    "date": {"type": ["string", "null"], "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$", "description": "Document date, YYYY-MM-DD."},
    "amounts": {
      "type": "object", "additionalProperties": false, "required": ["total", "currency", "vat"],
      "properties": {
        "total": {"type": ["string", "null"], "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$", "description": "Decimal string with a dot, e.g. 123.45."},
        "currency": {"type": ["string", "null"], "pattern": "^[A-Z]{3}$"},
        "vat": {"type": "array", "items": {
          "type": "object", "additionalProperties": false, "required": ["rate", "amount"],
          "properties": {"rate": {"type": "number"}, "amount": {"type": "string", "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$"}}
        }}
      }
    },
    "line_items": {"type": "array", "items": {
      "type": "object", "additionalProperties": false, "required": ["desc", "qty", "amount"],
      "properties": {"desc": {"type": "string"}, "qty": {"type": ["number", "null"]}, "amount": {"type": ["string", "null"], "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$"}}
    }},
    "tax_relevance": {
      "type": "object", "additionalProperties": false, "required": ["category", "person", "year"],
      "properties": {
        "category": {"type": "string", "enum": {{tax_categories}}},
        "person": {"type": "string", "enum": ["self", "other_member", "joint", "unknown"], "description": "Whom the document concerns: self (one person; the household's records decide which member), other_member (one person the document itself calls another member of the household), joint (several people of the household together, e.g. spouses), unknown (nobody named)."},
        "year": {"type": ["integer", "null"]}
      }
    },
    "deadline": {"type": ["string", "null"], "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
    "action_required": {"type": ["string", "null"]},
    "full_text": {"type": "string", "description": "Verbatim transcription of the whole document."},
    "summary": {"type": "string", "description": "Two sentences at most."}
  }
}`

// extractionPrompt is document_extraction's base prompt: whose records ({{records}}; the German
// pack: "a German household's records and tax return"), the pack's legal-terms rule
// ({{legal_terms}}) and the language of the summary ({{answer_language}}, the reader's).
var extractionPrompt = prompts.Register(prompts.Base{
	Task: "document_extraction",
	Text: map[string]string{"en": "You extract structured data from one household document (a scan, photo, PDF or text export) for a " +
		"{{records}}. Transcribe the full text verbatim into full_text. Use null " +
		"for anything that is not printed on the document; never guess amounts, dates or ids. Amounts are decimal " +
		"strings with a dot.{{legal_terms}} In tax_relevance.person, answer self when the document " +
		"concerns one person, joint when it concerns several people of the household together, unknown when it " +
		"names nobody; the household's records decide which member a named person is. Write summary and " +
		"action_required in {{answer_language}}."},
	Slots: map[string]map[string]string{
		"records":     {"en": "household's records"},
		"legal_terms": {"en": ""},
	},
	Vars: []string{"answer_language"},
})

// instructions is the prompt for h's household, the summary in the language of locale (English for
// a locale the model is not asked to write in).
func instructions(locale string, h prompts.Household) prompts.Rendered {
	lang := "English"
	if loc, err := i18n.Parse(locale); err == nil && loc.Language() != i18n.EN {
		lang = prompts.LanguageEN(string(loc.Language()))
	}
	return extractionPrompt.Render(h, i18n.EN, map[string]string{"answer_language": lang})
}

// maxTextInput bounds how much of a text file is sent to the model.
const maxTextInput = 200_000

// ExtractWorker runs ExtractArgs.
type ExtractWorker struct {
	river.WorkerDefaults[ExtractArgs]
	db        DB
	blobs     Blobs
	extractor Extractor
	publisher events.Publisher
	logger    *slog.Logger
	// fallbackEnabled is the process-wide kill switch (DOCUMENTS_LLM_FALLBACK). The fallback is
	// used for a document only when this is on AND its owner opted in (§9.3, users.llm_fallback_private).
	fallbackEnabled bool
	// paper: stored PDF passwords and to-dos (§9.49); nil or empty = none.
	paper *paperKit
}

// NewExtractWorker builds the worker; fallbackEnabled=false keeps every document on the primary
// provider whatever its owner chose.
func NewExtractWorker(db DB, blobs Blobs, ex Extractor, pub events.Publisher, fallbackEnabled bool, logger *slog.Logger) *ExtractWorker {
	return &ExtractWorker{db: db, blobs: blobs, extractor: ex, publisher: pub, fallbackEnabled: fallbackEnabled, logger: logger}
}

// Timeout implements river.Worker: a long PDF with thinking can take minutes.
func (w *ExtractWorker) Timeout(*river.Job[ExtractArgs]) time.Duration { return 5 * time.Minute }

// NextRetry waits longer than River's default first retries: provider outages last minutes.
func (w *ExtractWorker) NextRetry(job *river.Job[ExtractArgs]) time.Time {
	return time.Now().Add(time.Duration(job.Attempt*job.Attempt) * time.Minute)
}

// Work implements river.Worker.
func (w *ExtractWorker) Work(ctx context.Context, job *river.Job[ExtractArgs]) error {
	var doc Document
	var prefs ownerPrefs
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		doc, err = getDocument(ctx, tx, job.Args.DocumentID, false, true)
		if err != nil {
			return err
		}
		if doc.Status == StatusExtracted || doc.Status == StatusSplit || doc.Status == StatusMerged {
			return nil
		}
		prefs = loadOwnerPrefs(ctx, tx, doc.OwnerID)
		return setStatus(ctx, tx, doc.ID, StatusExtracting)
	})
	if errors.Is(err, ErrNotFound) {
		// Deleted meanwhile, or not visible in the job's scope: nothing to retry.
		return river.JobCancel(jobs.Safe("document not found", err))
	}
	if err != nil {
		return err
	}
	if doc.Status == StatusExtracted || doc.Status == StatusSplit || doc.Status == StatusMerged {
		return nil
	}

	data, err := w.read(ctx, doc)
	if err != nil {
		return w.fail(ctx, job, doc, err, false)
	}
	// A locked PDF is opened with the owner's stored passwords first (§9.49); without a fitting
	// one it waits for the owner, with a to-do, and costs no LLM call.
	if doc.MIMEType == "application/pdf" && pdfops.MaybeEncrypted(data) {
		var locked bool
		data, locked, err = w.unlock(ctx, job.Args.Scope(), doc, data, prefs.locale)
		if err != nil {
			return w.fail(ctx, job, doc, err, false)
		}
		if locked {
			return nil
		}
	}
	// An e-invoice carries its data as XML: exact amounts and no LLM call. Anything wrong with it
	// falls back to the LLM below, with the reason logged.
	r, ok, err := w.fromEInvoice(ctx, doc, data, prefs.locale)
	if err != nil {
		return w.fail(ctx, job, doc, err, false)
	}
	if ok {
		r.epc, r.epcUnchecked = w.findEPC(ctx, doc, data)
		return w.store(ctx, doc, r)
	}
	req, prompt := w.request(prompts.For(ctx, job.Args.Scope()), doc, data, prefs)
	res, err := w.extractor.Extract(prompt.Context(ctx), req)
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return river.JobSnooze(time.Hour)
	}
	if err != nil {
		var verr *llm.ValidationError
		// No LLM provider configured: a retry cannot help, so the document says failed at once
		// instead of staying in extracting (it can be re-run once a provider is set up).
		permanent := errors.Is(err, llm.ErrRefused) || errors.As(err, &verr) || errors.Is(err, llm.ErrNotConfigured)
		return w.fail(ctx, job, doc, err, permanent)
	}

	var head struct {
		DocType string `json:"doc_type"`
	}
	if err := json.Unmarshal(res.JSON, &head); err != nil {
		return w.fail(ctx, job, doc, err, true)
	}
	var docType *string
	if head.DocType != "" {
		docType = &head.DocType
	}
	r = extractionResult{json: res.JSON, docType: docType, provider: res.Provider, model: res.Model}
	r.epc, r.epcUnchecked = w.findEPC(ctx, doc, data)
	return w.store(ctx, doc, r)
}

// store saves the extraction and announces it.
func (w *ExtractWorker) store(ctx context.Context, doc Document, r extractionResult) error {
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		cur, err := getDocument(ctx, tx, doc.ID, false, true)
		if err != nil {
			return err
		}
		if cur.Status != StatusExtracting {
			// Changed while this job read it (pages deleted, file restored): the newer job queued
			// with that change extracts the current file; storing this result would be stale.
			w.logger.InfoContext(ctx, "documents: extraction superseded", "document_id", doc.ID)
			return nil
		}
		if r.provider != EInvoiceProvider {
			if r.json, err = matchTaxPerson(ctx, tx, cur, r.json); err != nil {
				return err
			}
		}
		if err := storeExtraction(ctx, tx, doc.ID, r); err != nil {
			return err
		}
		w.linkVersions(ctx, tx, doc.ID, r.docType)
		return w.publish(ctx, tx, cur, KindExtracted)
	})
}

// linkVersions runs the version detection over the owner's documents once a versionable one is
// extracted (§9.44). It runs in a savepoint: a failure is logged and never fails the extraction.
func (w *ExtractWorker) linkVersions(ctx context.Context, tx pgx.Tx, id uuid.UUID, docType *string) {
	if docType == nil || !slices.Contains(versionDocTypes, *docType) {
		return
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		w.logger.WarnContext(ctx, "document versions: savepoint", "document_id", id, "error", err)
		return
	}
	if _, err := detectVersions(ctx, sp); err != nil {
		_ = sp.Rollback(ctx)
		w.logger.WarnContext(ctx, "document versions: detection failed", "document_id", id, "error", err)
		return
	}
	if err := sp.Commit(ctx); err != nil {
		w.logger.WarnContext(ctx, "document versions: release savepoint", "document_id", id, "error", err)
	}
}

// read loads the document's file.
func (w *ExtractWorker) read(ctx context.Context, doc Document) ([]byte, error) {
	body, _, err := w.blobs.Get(ctx, doc.BlobKey)
	if err != nil {
		return nil, jobs.Safe("read document file", err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, jobs.Safe("read document file", err)
	}
	return data, nil
}

// fromEInvoice maps an embedded or standalone e-invoice to the extraction. ok=false means the LLM
// runs as before: no e-invoice (silently), or one that cannot be trusted (reason logged, ids and a
// machine reason only — never content). An error (no parse worker could be started, the ctx
// ended) is no answer about the file: the job tries again rather than pay the LLM for an invoice
// whose XML holds the exact amounts.
func (w *ExtractWorker) fromEInvoice(ctx context.Context, doc Document, data []byte, locale string) (extractionResult, bool, error) {
	inv, err := parseEInvoice(ctx, doc.MIMEType, data)
	if errors.Is(err, parsebox.ErrUnavailable) || (err != nil && ctx.Err() != nil) {
		return extractionResult{}, false, jobs.Safe("read e-invoice", err)
	}
	if err != nil {
		if reason := einvoice.Reason(err); reason != "" {
			w.logger.WarnContext(ctx, "e-invoice not used; falling back to LLM extraction",
				"document_id", doc.ID, "reason", reason)
		}
		return extractionResult{}, false, nil
	}
	js, err := einvoiceExtraction(inv, locale)
	if err != nil {
		w.logger.WarnContext(ctx, "e-invoice not used; falling back to LLM extraction",
			"document_id", doc.ID, "reason", "encode")
		return extractionResult{}, false, nil
	}
	docType := "invoice"
	w.logger.InfoContext(ctx, "document extracted from e-invoice", "document_id", doc.ID,
		"format", string(inv.Format), "profile", inv.Profile, "container", string(inv.Container))
	return extractionResult{json: js, docType: &docType, provider: EInvoiceProvider, model: inv.Label()}, true, nil
}

func (w *ExtractWorker) request(h prompts.Household, doc Document, data []byte, prefs ownerPrefs) (llm.ExtractRequest, prompts.Rendered) {
	prompt := instructions(prefs.locale, h)
	req := llm.ExtractRequest{
		Task:         ExtractionTask,
		Instructions: prompt.Text,
		Schema:       ExtractionSchemaFor(h),
		Policy:       llm.Policy{AllowFallback: w.fallbackEnabled && prefs.llmFallback},
	}
	switch {
	case doc.MIMEType == "application/pdf" || strings.HasPrefix(doc.MIMEType, "image/"):
		req.Attachments = []llm.Attachment{{MIMEType: doc.MIMEType, Data: data}}
	default:
		if len(data) > maxTextInput {
			data = data[:maxTextInput]
		}
		req.Text = strings.ToValidUTF8(string(data), "")
	}
	return req, prompt
}

// fail records a failed extraction when there is nothing left to try, so the UI shows "failed"
// instead of "extracting" forever; otherwise it hands the error to River for a retry.
func (w *ExtractWorker) fail(ctx context.Context, job *river.Job[ExtractArgs], doc Document, cause error, permanent bool) error {
	last := permanent || job.Attempt >= job.MaxAttempts
	safe := jobs.Safe("document extraction failed", cause)
	if !last {
		return safe
	}
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		cur, err := getDocument(ctx, tx, doc.ID, false, true)
		if err != nil {
			return err
		}
		if cur.Status != StatusExtracting {
			return nil // superseded by a newer request, as in store
		}
		if err := setStatus(ctx, tx, doc.ID, StatusFailed); err != nil {
			return err
		}
		return w.publish(ctx, tx, cur, KindExtractionFailed)
	})
	if err != nil {
		return errors.Join(safe, err)
	}
	w.logger.WarnContext(ctx, "document extraction gave up", "document_id", doc.ID, "attempt", job.Attempt, "permanent", permanent)
	if permanent {
		return river.JobCancel(safe)
	}
	return safe
}

func (w *ExtractWorker) publish(ctx context.Context, tx pgx.Tx, d Document, kind string) error {
	return w.publisher.Publish(ctx, tx, events.Event{
		Kind: kind, SubjectKind: SubjectKind, SubjectID: d.ID,
		OwnerID: d.OwnerID, HouseholdID: d.HouseholdID, Visibility: d.Visibility, Origin: "system",
	})
}

// matchTaxPerson matches the person a model's extraction names against the household's members (ADR
// 0008 §6): when the model says the document concerns one person and exactly one member's display name
// is printed in its transcription or title, that member decides tax_relevance.person (self for the
// document's owner, other_member for another) and is recorded as person_member_id. Otherwise the
// model's answer stays. Members are read in the job's scope (users is a foundation table).
func matchTaxPerson(ctx context.Context, tx pgx.Tx, doc Document, raw []byte) ([]byte, error) {
	var x struct {
		Title        string                     `json:"title"`
		FullText     string                     `json:"full_text"`
		TaxRelevance map[string]json.RawMessage `json:"tax_relevance"`
	}
	if json.Unmarshal(raw, &x) != nil || x.TaxRelevance == nil {
		return raw, nil
	}
	var person string
	if json.Unmarshal(x.TaxRelevance["person"], &person) != nil ||
		(person != TaxPersonSelf && person != TaxPersonOtherMember) {
		return raw, nil
	}
	rows, err := tx.Query(ctx, `SELECT id, display_name FROM users WHERE household_id = $1 ORDER BY created_at, id`, doc.HouseholdID)
	if err != nil {
		return nil, err
	}
	members, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (namedMember, error) {
		var m namedMember
		err := r.Scan(&m.id, &m.name)
		return m, err
	})
	if err != nil {
		return nil, err
	}
	id, ok := memberNamed(members, x.Title+"\n"+x.FullText)
	if !ok {
		return raw, nil
	}
	person = TaxPersonOtherMember
	if id == doc.OwnerID {
		person = TaxPersonSelf
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw, nil
	}
	x.TaxRelevance["person"], _ = json.Marshal(person)
	x.TaxRelevance["person_member_id"], _ = json.Marshal(id.String())
	tr, err := json.Marshal(x.TaxRelevance)
	if err != nil {
		return nil, err
	}
	obj["tax_relevance"] = tr
	return json.Marshal(obj)
}

// namedMember is a member and their display name.
type namedMember struct {
	id   uuid.UUID
	name string
}

// memberNamed is the one member whose display name text prints: every word of the name (two letters or
// more) as a word of the text, case and accents aside. ok is false for none or several.
func memberNamed(members []namedMember, text string) (uuid.UUID, bool) {
	words := map[string]bool{}
	for _, w := range nameWords(text) {
		words[w] = true
	}
	var found uuid.UUID
	n := 0
	for _, m := range members {
		ws := nameWords(m.name)
		if len(ws) == 0 {
			continue
		}
		all := true
		for _, w := range ws {
			all = all && words[w]
		}
		if all {
			found = m.id
			n++
		}
	}
	return found, n == 1
}

// nameWords are the words of s of two letters or more, lower-cased, umlauts and ß spelt out (Müller,
// Mueller and MÜLLER are one word).
func nameWords(s string) []string {
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "ae", "Ö", "oe", "Ü", "ue", "ẞ", "ss").Replace(s)
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if utf8.RuneCountInString(w) >= 2 {
			out = append(out, w)
		}
	}
	return out
}
