package documents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PagesArgs queues the clean-up proposal of one PDF (§9.50): blank pages, and for a scanned stack
// the letter boundaries. Manual is a person's request; the automatic run (a Drive scan) never
// overrides a decision the owner made. Ids only (§9.2).
type PagesArgs struct {
	jobs.ScopedArgs
	DocumentID uuid.UUID `json:"document_id"`
	Manual     bool      `json:"manual,omitempty"`
}

// Kind implements river.JobArgs.
func (PagesArgs) Kind() string { return "documents.pages" }

// InsertOpts implements river.JobArgsWithInsertOpts: the bulk LLM queue (nobody waits for it),
// once per document and request kind.
func (PagesArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMBulk, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PagesTask names the boundary schema. v2 (§9.69) adds the printed page numbers, mid-sentence
// starts and ends and upside-down pages the duplex detector reads.
const PagesTask = "document_pages.v2"

// Boundaries are read by the model only for stacks of this many pages (a two-page letter with a
// blank back needs no model) and up to maxModelPages (a bigger PDF is a booklet, not a stack).
const (
	minModelPages = 3
	maxModelPages = 40
	// maxScanPages bounds the pages looked at for blank detection.
	maxScanPages = 120
)

// pagesPrompt is document_pages's base prompt and schema: the examples of a first page and of a
// printed page number are the pack's language's (the German pack: «Seite 1 von», 'Seite 2 von 4'),
// English without a pack. The model sees the whole PDF once (cheaper than a call per page) and only
// answers short facts, one verdict per page; no transcription.
var pagesPrompt = prompts.Register(prompts.Base{
	Task: "document_pages",
	Text: map[string]string{"en": "The PDF is a stack of scanned paper that may hold several letters, with blank back sides " +
		"from duplex scanning. For every page answer whether it is blank, whether it starts a new letter or document " +
		"(a new letterhead, sender or date, {{first_page_marker}}, a new salutation), and for a first page the sender, the date " +
		"printed on it (YYYY-MM-DD) and a short title. Also give the printed page number and total ({{page_of}}, " +
		"«2/4»), whether the page starts or ends in the middle of a sentence, and whether it is upside down. Use null " +
		"for anything not printed. Do not transcribe."},
	Slots: map[string]map[string]string{
		"first_page_marker":     {"en": "«Page 1 of»"},
		"page_of":               {"en": "«Page 2 of 4»"},
		"first_page_example":    {"en": "'Page 1'"},
		"printed_page_example":  {"en": "'Page 2 of 4'"},
		"printed_total_example": {"en": "'of 4'"},
	},
	Schema: `{
  "type": "object", "additionalProperties": false, "required": ["pages"],
  "properties": {"pages": {"type": "array", "items": {
    "type": "object", "additionalProperties": false,
    "required": ["page", "blank", "first_page", "sender", "date", "title", "printed_page", "printed_total",
      "starts_mid_sentence", "ends_mid_sentence", "upside_down"],
    "properties": {
      "page": {"type": "integer", "description": "1-based page number."},
      "blank": {"type": "boolean", "description": "The page carries nothing (an empty back side, scanner noise only)."},
      "first_page": {"type": "boolean", "description": "The page starts a new letter or document: a new letterhead, sender, date or {{first_page_example}}."},
      "sender": {"type": ["string", "null"], "maxLength": 80},
      "date": {"type": ["string", "null"], "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
      "title": {"type": ["string", "null"], "maxLength": 100, "description": "Short title of the letter this page starts, in its language."},
      "printed_page": {"type": ["integer", "null"], "description": "The page number printed on the page ({{printed_page_example}}, '2/4'), else null."},
      "printed_total": {"type": ["integer", "null"], "description": "The page total printed with it ({{printed_total_example}}, '/4'), else null."},
      "starts_mid_sentence": {"type": "boolean", "description": "The page's first line continues a sentence from an earlier page."},
      "ends_mid_sentence": {"type": "boolean", "description": "The page's last line breaks off mid-sentence."},
      "upside_down": {"type": "boolean", "description": "The page content is upside down."}
    }
  }}}
}`,
})

// PagesSchema is the schema of a household without a pack (pagesPrompt.RenderSchema).
var PagesSchema = pagesPrompt.RenderSchema(prompts.Default())

// PagesWorker runs PagesArgs.
type PagesWorker struct {
	river.WorkerDefaults[PagesArgs]
	db              DB
	blobs           Blobs
	extractor       Extractor
	publisher       events.Publisher
	jobs            Inserter
	fallbackEnabled bool
	logger          *slog.Logger
}

// NewPagesWorker builds the worker (for tests and main).
func NewPagesWorker(db DB, blobs Blobs, ex Extractor, pub events.Publisher, logger *slog.Logger) *PagesWorker {
	return &PagesWorker{db: db, blobs: blobs, extractor: ex, publisher: pub, logger: logger}
}

// Timeout implements river.Worker.
func (w *PagesWorker) Timeout(*river.Job[PagesArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *PagesWorker) Work(ctx context.Context, job *river.Job[PagesArgs]) error {
	var doc Document
	var prefs ownerPrefs
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		if doc, err = getDocument(ctx, tx, job.Args.DocumentID, false, false); err != nil {
			return err
		}
		prefs = loadOwnerPrefs(ctx, tx, doc.OwnerID)
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("document not found", err))
	}
	if err != nil {
		return err
	}
	switch {
	case doc.OwnerID != job.Args.Scope().UserID, doc.MIMEType != "application/pdf",
		doc.Status == StatusSplit, doc.Status == StatusMerged, doc.Status == StatusNeedsPassword:
		return nil
	case !job.Args.Manual && doc.PagesState != nil:
		// The owner decided (or a proposal is waiting): an automatic run never overrides it.
		return nil
	}
	data, err := readAll(ctx, w.blobs, doc.BlobKey)
	if err != nil {
		return jobs.Safe("read document file", err)
	}
	pages, err := parsebox.Pages(ctx, data, parsebox.PageOptions{Ink: true, InkMaxPages: maxScanPages})
	if errors.Is(err, parsebox.ErrStopped) && job.Attempt < job.MaxAttempts {
		// A killed worker may be the pod's pressure, not the file: try again before giving up.
		return jobs.Safe("read pdf pages", err)
	}
	if errors.Is(err, pdfops.ErrTooLarge) || errors.Is(err, pdfops.ErrUnreadable) || errors.Is(err, pdfops.ErrNeedsPassword) {
		return nil
	}
	if err != nil {
		return jobs.Safe("read pdf pages", err)
	}
	n := len(pages)
	prop := PageProposal{Pages: n, Source: "blank", CreatedAt: time.Now().UTC()}
	blank := map[int]bool{}
	for _, p := range pages {
		if n <= maxScanPages && pdfops.Blank(p) {
			blank[p.N] = true
		}
	}
	starts := map[int]PagePart{1: {}}
	var verdicts []pageVerdict
	if w.extractor != nil && n >= minModelPages && n <= maxModelPages && (job.Args.Manual || doc.Source == SourceDrive) {
		vs, res, err := w.askModel(ctx, data, prefs)
		switch {
		case errors.Is(err, llm.ErrBudgetExceeded):
			return river.JobSnooze(time.Hour)
		case err != nil:
			var verr *llm.ValidationError
			if errors.Is(err, llm.ErrRefused) || errors.As(err, &verr) || errors.Is(err, llm.ErrNotConfigured) ||
				job.Attempt >= job.MaxAttempts {
				w.logger.WarnContext(ctx, "documents: page boundaries not read; blank pages only", "document_id", doc.ID)
			} else {
				return jobs.Safe("page boundaries", err)
			}
		default:
			verdicts = vs
			prop.Source, prop.Provider, prop.Model = "llm", res.Provider, res.Model
			for _, v := range verdicts {
				if v.Page < 1 || v.Page > n {
					continue
				}
				if v.Blank && !hasText(pages, v.Page) {
					blank[v.Page] = true
				}
				if v.FirstPage && !blank[v.Page] {
					starts[v.Page] = PagePart{Title: deref(v.Title), Sender: deref(v.Sender), Date: deref(v.Date)}
				}
			}
		}
	}
	prop.Parts, prop.Drop, prop.Blank = buildParts(n, starts, blank)
	trivial := len(prop.Parts) <= 1 && len(prop.Drop) == 0
	// The per-page facts are kept on every run, a trivial one included (§9.69).
	facts := factsFromPages(pages, blank)
	if verdicts != nil {
		facts.withVerdicts(verdicts)
	}
	factsJS, err := facts.marshal()
	if err != nil {
		return err
	}
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		cur, err := getDocument(ctx, tx, doc.ID, false, true)
		if err != nil {
			return err
		}
		if cur.BlobKey != doc.BlobKey {
			return nil // changed meanwhile
		}
		if !job.Args.Manual && cur.PagesState != nil {
			// Decided meanwhile: the proposal stays as it is, the facts are still worth keeping.
			_, err := tx.Exec(ctx, `UPDATE documents SET page_facts = $2, page_count = COALESCE(page_count, $3) WHERE id = $1`,
				doc.ID, factsJS, n)
			return err
		}
		if err := w.queueDuplex(ctx, tx, cur); err != nil {
			return err
		}
		if trivial {
			_, err := tx.Exec(ctx, `UPDATE documents SET page_count = $2, page_facts = $4,
					pages_state = CASE WHEN $3 THEN NULL ELSE pages_state END, pages_proposal = NULL WHERE id = $1`,
				doc.ID, n, job.Args.Manual, factsJS)
			if err == nil && job.Args.Manual {
				err = publishSystem(ctx, w.publisher, tx, cur, KindUpdated)
			}
			return err
		}
		js, err := json.Marshal(prop)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET page_count = $2, pages_state = 'proposed', pages_proposal = $3,
				page_facts = $4 WHERE id = $1`, doc.ID, n, js, factsJS); err != nil {
			return err
		}
		return publishSystem(ctx, w.publisher, tx, cur, KindUpdated)
	})
}

// queueDuplex asks the duplex detector to look for this scan's partner (§9.69) when the document
// is scanner output by its owner's profile. Without a job inserter (tests) nothing is queued.
func (w *PagesWorker) queueDuplex(ctx context.Context, tx pgx.Tx, d Document) error {
	if w.jobs == nil {
		return nil
	}
	prof, err := loadProfile(ctx, tx)
	if err != nil {
		return err
	}
	if !prof.isScan(d) {
		return nil
	}
	_, err = w.jobs.InsertTx(ctx, tx, DuplexArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: d.OwnerID, HouseholdID: d.HouseholdID}),
		DocumentID: d.ID}, nil)
	return err
}

func hasText(pages []pdfops.Page, n int) bool {
	for _, p := range pages {
		if p.N == n {
			return p.Text
		}
	}
	return false
}

// buildParts cuts n pages at the starts; blank pages are dropped (a part of blank pages only
// disappears), and a stack that is all blank keeps its first page.
func buildParts(n int, starts map[int]PagePart, blank map[int]bool) (parts []PagePart, drop, blanks []int) {
	var cur *PagePart
	for p := 1; p <= n; p++ {
		if blank[p] {
			blanks = append(blanks, p)
			drop = append(drop, p)
			continue
		}
		if s, ok := starts[p]; ok || cur == nil {
			parts = append(parts, PagePart{Title: s.Title, Sender: s.Sender, Date: s.Date})
			cur = &parts[len(parts)-1]
		}
		cur.Pages = append(cur.Pages, p)
	}
	if len(parts) == 0 && n > 0 {
		parts = []PagePart{{Pages: []int{1}}}
		drop = slices.DeleteFunc(drop, func(p int) bool { return p == 1 })
	}
	if drop == nil {
		drop = []int{}
	}
	if blanks == nil {
		blanks = []int{}
	}
	return parts, drop, blanks
}

type pageVerdict struct {
	Page         int     `json:"page"`
	Blank        bool    `json:"blank"`
	FirstPage    bool    `json:"first_page"`
	Sender       *string `json:"sender"`
	Date         *string `json:"date"`
	Title        *string `json:"title"`
	PrintedPage  *int    `json:"printed_page"`
	PrintedTotal *int    `json:"printed_total"`
	StartsMid    *bool   `json:"starts_mid_sentence"`
	EndsMid      *bool   `json:"ends_mid_sentence"`
	UpsideDown   *bool   `json:"upside_down"`
}

func (w *PagesWorker) askModel(ctx context.Context, data []byte, prefs ownerPrefs) ([]pageVerdict, *llm.Extraction, error) {
	ph := prompts.FromContext(ctx)
	prompt := pagesPrompt.Render(ph, i18n.EN, nil)
	res, err := w.extractor.Extract(prompt.Context(ctx), llm.ExtractRequest{
		Task: PagesTask, Instructions: prompt.Text, Schema: pagesPrompt.RenderSchema(ph),
		Attachments: []llm.Attachment{{MIMEType: "application/pdf", Data: data}},
		Policy:      llm.Policy{AllowFallback: w.fallbackEnabled && prefs.llmFallback},
	})
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Pages []pageVerdict `json:"pages"`
	}
	if err := json.Unmarshal(res.JSON, &out); err != nil {
		return nil, nil, &llm.ValidationError{Task: PagesTask}
	}
	for i := range out.Pages {
		for _, p := range []**string{&out.Pages[i].Sender, &out.Pages[i].Date, &out.Pages[i].Title} {
			if *p != nil && strings.TrimSpace(**p) == "" {
				*p = nil
			}
		}
	}
	return out.Pages, res, nil
}

func readAll(ctx context.Context, blobs Blobs, key uuid.UUID) ([]byte, error) {
	body, _, err := blobs.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return readLimited(body, pdfops.MaxBytes)
}
