package documents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DuplexArgs asks the detector to look for a scan's duplex partner (§9.69): queued by the pages
// job for scanner output and by «найти пару» (Manual). Whichever half arrives second finds the
// other. Ids only.
type DuplexArgs struct {
	jobs.ScopedArgs
	DocumentID uuid.UUID `json:"document_id"`
	Manual     bool      `json:"manual,omitempty"`
}

// Kind implements river.JobArgs.
func (DuplexArgs) Kind() string { return "documents.duplex" }

// InsertOpts implements river.JobArgsWithInsertOpts: the bulk queue, once per document and hour.
func (DuplexArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMBulk, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// DuplexWorker runs DuplexArgs.
type DuplexWorker struct {
	river.WorkerDefaults[DuplexArgs]
	svc *Service
}

// NewDuplexWorker builds the worker (tests and the module).
func NewDuplexWorker(svc *Service) *DuplexWorker { return &DuplexWorker{svc: svc} }

// Timeout implements river.Worker.
func (w *DuplexWorker) Timeout(*river.Job[DuplexArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *DuplexWorker) Work(ctx context.Context, job *river.Job[DuplexArgs]) error {
	_, err := w.svc.detectDuplex(ctx, job.Args.Scope(), job.Args.DocumentID, job.Args.Manual)
	if errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("document not found", err))
	}
	if errors.Is(err, parsebox.ErrStopped) && job.Attempt >= job.MaxAttempts {
		return nil // a candidate's file kills its parse worker every time: it is too large
	}
	if err != nil {
		return jobs.Safe("duplex detection", err)
	}
	return nil
}

// scanDoc is a candidate scan with its time and facts.
type scanDoc struct {
	Document
	at     time.Time
	byName bool
	live   bool
	facts  *PageFacts
	paired bool // in an open or merged pair
}

// candidateSQL lists the caller's scans around a time (the caller keeps those whose name is
// scanner output): own PDFs of the profile's sources that were ingested (not made by a split or a merge), with whether each is in an open or merged pair.
const candidateSQL = `SELECT ` + summaryColumns + `, page_facts,
	EXISTS (SELECT 1 FROM document_duplex_pairs p WHERE p.state IN ('proposed', 'merged')
	        AND (p.fronts_id = d.id OR p.backs_id = d.id OR p.merged_id = d.id))
	FROM documents d
	WHERE d.owner_id = lh_user_id() AND d.mime_type = 'application/pdf' AND d.source = ANY($1)
	  AND d.created_at BETWEEN $2::timestamptz - interval '2 days' AND $2::timestamptz + interval '2 days'
	  AND NOT EXISTS (SELECT 1 FROM evidence_links l WHERE l.from_kind = 'document' AND l.from_id = d.id
	                  AND l.role IN ('split_from', 'merged_from'))
	ORDER BY d.created_at, d.id LIMIT 400`

func liveScan(d Document) bool {
	return d.Status != StatusSplit && d.Status != StatusMerged && d.Status != StatusNeedsPassword
}

// detectDuplex looks for id's partner and records a proposal; the pair is returned when one was
// made (nil otherwise).
func (s *Service) detectDuplex(ctx context.Context, sc scope.Scope, id uuid.UUID, manual bool) (*DuplexPair, error) {
	var prof ScanProfile
	var scans []scanDoc
	var self *scanDoc
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := getDocument(ctx, tx, id, false, false)
		if err != nil {
			return err
		}
		if d.OwnerID != sc.UserID {
			return nil
		}
		if prof, err = loadProfile(ctx, tx); err != nil {
			return err
		}
		if !prof.Enabled && !manual {
			return nil
		}
		if !manual && !prof.isScan(d) {
			return nil
		}
		srcs := make([]string, 0, len(prof.Sources)+1)
		for _, x := range prof.Sources {
			srcs = append(srcs, string(x))
		}
		if manual && !slices.Contains(prof.Sources, d.Source) {
			srcs = append(srcs, string(d.Source))
		}
		rows, err := tx.Query(ctx, candidateSQL, srcs, d.CreatedAt)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw json.RawMessage
			var c scanDoc
			c.Document, err = scanDocument(rows, false, &raw, &c.paired)
			if err != nil {
				return err
			}
			// Only scanner output by name pairs on its own; «найти пару» looks at every PDF of
			// the sources (the person vouches for the pair).
			if !manual && !prof.isScan(c.Document) {
				continue
			}
			c.facts = factsOf(raw)
			c.at, c.byName = prof.scanTime(c.Document)
			c.live = liveScan(c.Document)
			scans = append(scans, c)
		}
		return rows.Err()
	})
	if err != nil || len(scans) == 0 {
		return nil, err
	}
	sort.SliceStable(scans, func(i, j int) bool {
		if !scans[i].at.Equal(scans[j].at) {
			return scans[i].at.Before(scans[j].at)
		}
		return scans[i].CreatedAt.Before(scans[j].CreatedAt)
	})
	at := slices.IndexFunc(scans, func(c scanDoc) bool { return c.ID == id })
	if at < 0 {
		return nil, nil // not a scan by the profile (derived, another type)
	}
	self = &scans[at]
	if !self.live || self.paired {
		return nil, nil
	}
	type cand struct {
		fronts, backs *scanDoc
		score         Score
	}
	var best *cand
	var stopped error
	for _, k := range []int{at - 1, at + 1} {
		if k < 0 || k >= len(scans) {
			continue
		}
		f, b := &scans[min(at, k)], &scans[max(at, k)]
		other := &scans[k]
		if !other.live || other.paired {
			continue
		}
		gap, ok := scanGap(prof, f, b)
		if !ok {
			continue
		}
		known, err := s.pairKnown(ctx, sc, f.ID, b.ID)
		if err != nil {
			return nil, err
		}
		if known {
			continue
		}
		for _, x := range []*scanDoc{f, b} {
			if x.facts == nil {
				fs, err := s.computeFacts(ctx, sc, x.Document)
				if errors.Is(err, parsebox.ErrStopped) {
					stopped = err
					continue
				}
				if err != nil {
					return nil, err
				}
				x.facts = fs
			}
		}
		if f.facts == nil || b.facts == nil {
			continue
		}
		f.facts, b.facts = withProposalBlanks(f.Document, f.facts), withProposalBlanks(b.Document, b.facts)
		n := len(f.facts.Pages)
		if n != len(b.facts.Pages) || n < minDuplexPages || n > maxDuplexPages || len(f.facts.blanks()) > 0 {
			continue
		}
		prior, strong := prof.prior()
		sco := scorePair(scoreInput{fronts: f.facts.Pages, backs: b.facts.Pages, gap: gap, prior: prior,
			strongPrior: strong, backsModel: b.facts.Model})
		if sco.Pair < minPairScore || !sco.BacksEvidence {
			continue
		}
		if best == nil || sco.Pair > best.score.Pair {
			best = &cand{fronts: f, backs: b, score: sco}
		}
	}
	if best == nil {
		// A pair missed because a parse worker was killed is looked for again (the job retries).
		return nil, stopped
	}
	origin := OriginAuto
	if manual {
		origin = OriginManual
	}
	p, err := s.recordPair(ctx, sc, best.fronts.Document, best.backs.Document, *best.fronts.facts, *best.backs.facts,
		best.score, origin, false)
	if errors.Is(err, ErrPairExists) {
		return nil, nil // the other half's run won
	}
	return p, err
}

// scanGap is the time between fronts and backs by the profile: the filename times when both names
// carry one, else the import times. ok is false when the gap is outside the window.
func scanGap(prof ScanProfile, f, b *scanDoc) (time.Duration, bool) {
	if f.byName && b.byName {
		g := b.at.Sub(f.at)
		return g, g >= 0 && g <= time.Duration(prof.WindowS)*time.Second
	}
	g := b.CreatedAt.Sub(f.CreatedAt)
	if g < 0 {
		g = -g
	}
	return g, g <= time.Duration(prof.CreatedWindowS)*time.Second
}

// pairKnown: the caller has a pair of these two in any state (a dismissal sticks).
func (s *Service) pairKnown(ctx context.Context, sc scope.Scope, fronts, backs uuid.UUID) (bool, error) {
	var known bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM document_duplex_pairs WHERE owner_id = lh_user_id()
			AND ((fronts_id = $1 AND backs_id = $2) OR (fronts_id = $2 AND backs_id = $1)))`, fronts, backs).Scan(&known)
	})
	return known, err
}

// computeFacts reads a PDF's deterministic page facts (an old document the pages job never saw,
// or one whose model call failed) and keeps them; nil for a file that cannot be read, and
// parsebox.ErrStopped when its parse worker was killed (which may be the pod's pressure).
func (s *Service) computeFacts(ctx context.Context, sc scope.Scope, d Document) (*PageFacts, error) {
	data, err := s.readBlob(ctx, d.BlobKey)
	if err != nil {
		return nil, err
	}
	pages, err := parsebox.Pages(ctx, data, parsebox.PageOptions{Ink: true, InkMaxPages: maxScanPages})
	if errors.Is(err, parsebox.ErrStopped) {
		return nil, err
	}
	if errors.Is(err, pdfops.ErrTooLarge) || errors.Is(err, pdfops.ErrUnreadable) || errors.Is(err, pdfops.ErrNeedsPassword) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	blank := map[int]bool{}
	for _, p := range pages {
		if len(pages) <= maxScanPages && pdfops.Blank(p) {
			blank[p.N] = true
		}
	}
	f := factsFromPages(pages, blank)
	js, err := f.marshal()
	if err != nil {
		return nil, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET page_facts = $2, page_count = COALESCE(page_count, $3)
			WHERE id = $1 AND blob_key = $4 AND page_facts IS NULL`, d.ID, js, len(pages), d.BlobKey)
		return err
	})
	return &f, err
}

// defaultDrops are the backs to leave out: the blank ones and those the backs' own clean-up
// proposal drops (when one is waiting).
func defaultDrops(backs Document, facts PageFacts) []int {
	drop := facts.blanks()
	if backs.PagesState != nil && *backs.PagesState == PagesProposed {
		if prop := proposalOf(backs.PagesProposal); prop != nil {
			drop = append(drop, prop.Drop...)
		}
	}
	slices.Sort(drop)
	drop = slices.Compact(drop)
	return slices.DeleteFunc(drop, func(p int) bool { return p < 1 || p > len(facts.Pages) })
}

// recordPair stores a proposal (reopen: a dismissed, undone or stale pair of these two becomes a
// proposal again — a person or the agent asked for it). ErrPairExists when either document is in
// another open or merged pair.
func (s *Service) recordPair(ctx context.Context, sc scope.Scope, fronts, backs Document, ff, bf PageFacts, sco Score,
	origin string, reopen bool) (*DuplexPair, error) {
	sig, err := json.Marshal(sco.Signals)
	if err != nil {
		return nil, err
	}
	drops := defaultDrops(backs, bf)
	if len(drops) >= len(bf.Pages)+len(ff.Pages) {
		drops = nil
	}
	rot := sco.RotateBacks
	if rot == nil {
		rot = []int{}
	}
	var out DuplexPair
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := pairBusy(ctx, tx, sc, fronts.ID, backs.ID); err != nil {
			return err
		}
		q := `INSERT INTO document_duplex_pairs (owner_id, household_id, fronts_id, backs_id, fronts_sha, backs_sha, origin,
				back_order, drop_backs, rotate_backs, pages, pair_score, order_score, confidence, signals)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
			ON CONFLICT (owner_id, fronts_id, backs_id) DO `
		if reopen {
			q += `UPDATE SET state = 'proposed', origin = $7, fronts_sha = $5, backs_sha = $6, back_order = $8, drop_backs = $9,
				rotate_backs = $10, pages = $11, pair_score = $12, order_score = $13, confidence = $14, signals = $15,
				merged_id = NULL, prev = NULL, decided_at = NULL, decided_by = NULL, proposal_id = NULL
				WHERE document_duplex_pairs.state IN ('dismissed', 'undone', 'stale')`
		} else {
			q += `NOTHING`
		}
		q += ` RETURNING ` + pairColumns
		p, err := scanPair(tx.QueryRow(ctx, q, sc.UserID, sc.HouseholdID, fronts.ID, backs.ID,
			hex.EncodeToString(fronts.SHA256), hex.EncodeToString(backs.SHA256), origin, sco.Chosen, nonNil(drops), rot,
			len(ff.Pages), sco.Pair, sco.Order, sco.Confidence, sig))
		if errors.Is(err, ErrNotFound) {
			// Known already (any state, or open for a reopen): return it as it stands.
			p, err = scanPair(tx.QueryRow(ctx, `SELECT `+pairColumns+` FROM document_duplex_pairs
				WHERE owner_id = $1 AND fronts_id = $2 AND backs_id = $3`, sc.UserID, fronts.ID, backs.ID))
			if err != nil {
				return err
			}
			if !reopen {
				return ErrPairExists
			}
		} else if err != nil {
			return err
		} else if err := s.announcePair(ctx, tx, p); err != nil {
			return err
		}
		out = p
		return fillPairDocs(ctx, tx, &out)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// pairBusy serializes the caller's pairing (two detector runs on the bulk queue, or the agent's
// approval beside one, must not put one document into two open pairs: the partial unique indexes
// cover a document as fronts and as backs separately, not a document that is the backs of one pair
// and the fronts of another) and answers ErrPairExists when fronts or backs is in another open or
// merged pair.
func pairBusy(ctx context.Context, tx pgx.Tx, sc scope.Scope, fronts, backs uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('documents.duplex:' || $1::text, 0))`,
		sc.UserID); err != nil {
		return err
	}
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM document_duplex_pairs WHERE state IN ('proposed', 'merged')
			AND (fronts_id = ANY($1) OR backs_id = ANY($1)) AND NOT (fronts_id = $2 AND backs_id = $3))`,
		[]uuid.UUID{fronts, backs}, fronts, backs).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrPairExists
	}
	return nil
}

func nonNil(xs []int) []int {
	if xs == nil {
		return []int{}
	}
	return xs
}

// DetectDuplex queues the detector for an own scan on request (it runs even when the profile would
// not have picked the document).
func (s *Service) DetectDuplex(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := s.lockPDF(ctx, tx, sc, id, ""); err != nil {
			return err
		}
		_, err := s.jobs.InsertTx(ctx, tx, DuplexArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: id, Manual: true}, nil)
		return err
	})
}

// CreateDuplex pairs two own PDFs by hand (fronts first): scored like a detected pair but proposed
// whatever the score, as the owner says they belong together. Equal page counts are required (a
// jammed sheet needs a manual mapping, not offered yet).
func (s *Service) CreateDuplex(ctx context.Context, sc scope.Scope, frontsID, backsID uuid.UUID, origin string) (*DuplexPair, error) {
	if frontsID == backsID {
		return nil, fmt.Errorf("%w: pick two different documents", ErrInvalid)
	}
	var f, b Document
	var ff, bf *PageFacts
	var prof ScanProfile
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if f, err = s.lockPDF(ctx, tx, sc, frontsID, ""); err != nil {
			return err
		}
		if b, err = s.lockPDF(ctx, tx, sc, backsID, ""); err != nil {
			return err
		}
		if prof, err = loadProfile(ctx, tx); err != nil {
			return err
		}
		for _, x := range []struct {
			id  uuid.UUID
			dst **PageFacts
		}{{frontsID, &ff}, {backsID, &bf}} {
			var raw json.RawMessage
			if err := tx.QueryRow(ctx, `SELECT page_facts FROM documents WHERE id = $1`, x.id).Scan(&raw); err != nil {
				return err
			}
			*x.dst = factsOf(raw)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if ff == nil {
		if ff, err = s.computeFacts(ctx, sc, f); err != nil && !errors.Is(err, parsebox.ErrStopped) {
			return nil, err
		}
	}
	if bf == nil {
		if bf, err = s.computeFacts(ctx, sc, b); err != nil && !errors.Is(err, parsebox.ErrStopped) {
			return nil, err
		}
	}
	if ff == nil || bf == nil {
		return nil, fmt.Errorf("%w: the PDF cannot be read", ErrInvalid)
	}
	ff, bf = withProposalBlanks(f, ff), withProposalBlanks(b, bf)
	n := len(ff.Pages)
	if n != len(bf.Pages) || n < 1 || n > maxDuplexPages {
		return nil, fmt.Errorf("%w: fronts and backs need the same number of pages (1..%d)", ErrInvalid, maxDuplexPages)
	}
	fa, fb := prof.scanTime(f)
	ba, bb := prof.scanTime(b)
	gap := ba.Sub(fa)
	if !fb || !bb {
		gap = b.CreatedAt.Sub(f.CreatedAt)
	}
	if gap < 0 {
		gap = -gap
	}
	prior, strong := prof.prior()
	sco := scorePair(scoreInput{fronts: ff.Pages, backs: bf.Pages, gap: gap, prior: prior, strongPrior: strong, backsModel: bf.Model})
	return s.recordPair(ctx, sc, f, b, *ff, *bf, sco, origin, true)
}
