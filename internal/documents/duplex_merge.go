package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectCarrier is implemented by a Derived whose rows a person made about a document and that
// should follow it into a duplex merge instead of being dropped when the source is retired (the
// owner's own case items). Carry moves the owner's rows of from to to and returns their ids with
// the visibility each had; Return moves exactly those rows back to to (the undo) with that
// visibility, private when v is.
type SubjectCarrier interface {
	CarrierName() string
	CarrySubject(ctx context.Context, tx pgx.Tx, kind string, from, to uuid.UUID, v scope.Visibility) (map[uuid.UUID]scope.Visibility, error)
	ReturnSubject(ctx context.Context, tx pgx.Tx, kind string, items map[uuid.UUID]scope.Visibility, to uuid.UUID, v scope.Visibility) error
}

// TaskReopener is implemented by the Derived that dismisses a document's open to-dos on
// DeleteSubject (tasks): the merge records which ones it dismisses, the undo reopens exactly
// those that are still dismissed from that moment.
type TaskReopener interface {
	OpenSubjectTasks(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) ([]uuid.UUID, error)
	ReopenDismissed(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, at time.Time) (int, error)
}

// DuplexPlan is how the owner accepts a pair: the back order, the backs to drop and to turn
// (backs file numbering; nil = as proposed) and the files they looked at ("" = do not check).
type DuplexPlan struct {
	Order       string
	DropBacks   []int
	RotateBacks []int
	FrontsSHA   string
	BacksSHA    string
	// proposal: the approved agent proposal whose merge job runs this (uuid.Nil = the owner).
	proposal uuid.UUID
}

// duplexPrev is what the merge changed on the sources, for the undo.
type duplexPrev struct {
	At     time.Time `json:"at"`
	Reused bool      `json:"reused,omitempty"`
	// Proposal is the agent proposal whose merge job made this merge (its revert undoes only that).
	Proposal *uuid.UUID `json:"proposal,omitempty"`
	Fronts   srcPrev    `json:"fronts"`
	Backs    srcPrev    `json:"backs"`
}

type movedLink struct {
	ID   uuid.UUID `json:"id"`
	Side string    `json:"side"` // from | to
	Vis  string    `json:"vis"`
}

type srcPrev struct {
	ID            uuid.UUID       `json:"id"`
	PagesState    *string         `json:"pages_state"`
	PagesProposal json.RawMessage `json:"pages_proposal,omitempty"`
	Links         []movedLink     `json:"links,omitempty"`
	// Carried are the carriers' moved rows with their visibility before the merge (CarriedIDs: the
	// older record without it, returned capped at the source's visibility).
	Carried    map[string]map[uuid.UUID]scope.Visibility `json:"carried_vis,omitempty"`
	CarriedIDs map[string][]uuid.UUID                    `json:"carried,omitempty"`
	Tasks      []uuid.UUID                               `json:"tasks,omitempty"`
	// Its own predecessor, moved to the merged document.
	Supersedes     *uuid.UUID `json:"supersedes,omitempty"`
	VersionSource  *string    `json:"version_source,omitempty"`
	VersionsLocked bool       `json:"versions_locked,omitempty"`
	// The newer version that pointed at it, now at the merged document.
	SupersededBy *uuid.UUID `json:"superseded_by,omitempty"`
}

func (p DuplexPlan) check(n int) (DuplexPlan, error) {
	if p.Order != OrderReversed && p.Order != OrderSame {
		return p, fmt.Errorf("%w: order", ErrInvalid)
	}
	for _, xs := range []*[]int{&p.DropBacks, &p.RotateBacks} {
		v := slices.Clone(*xs)
		slices.Sort(v)
		v = slices.Compact(v)
		for _, b := range v {
			if b < 1 || b > n {
				return p, fmt.Errorf("%w: back %d out of range", ErrInvalid, b)
			}
		}
		*xs = nonNil(v)
	}
	return p, nil
}

func (p DuplexPlan) refs(n int) []pdfops.Ref {
	seq := duplexSequence(n, p.Order, p.DropBacks, p.RotateBacks)
	out := make([]pdfops.Ref, len(seq))
	for i, r := range seq {
		src := 0
		if r.Src == srcBacks {
			src = 1
		}
		out[i] = pdfops.Ref{Src: src, Page: r.Page, Rotate: r.Rotate}
	}
	return out
}

// MergeDuplex merges a proposed pair into one document (§9.69): front 1, back 1, front 2, …,
// with the dropped backs left out and the turned ones rotated by 180°. The sources become
// «merged» (kept, linked, recoverable); the owner's manual links, case items and version links move
// to the merged document; the backs' blank-pages proposal is consumed; the merged document is read
// once and its letter boundaries proposed. Idempotent: a merged pair answers its document
// (created false), also to a concurrent second accept.
func (s *Service) MergeDuplex(ctx context.Context, sc scope.Scope, pairID uuid.UUID, plan DuplexPlan) (Document, bool, error) {
	plan.proposal = uuid.Nil
	return s.mergeDuplex(ctx, sc, pairID, plan)
}

func (s *Service) mergeDuplex(ctx context.Context, sc scope.Scope, pairID uuid.UUID, plan DuplexPlan) (Document, bool, error) {
	var pair DuplexPair
	var f, b Document
	var ff, bf *PageFacts
	var done *Document
	staleErr := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if pair, err = getPair(ctx, tx, pairID, true); err != nil {
			return err
		}
		if pair.OwnerID != sc.UserID {
			return ErrNotFound
		}
		switch pair.State {
		case PairMerged:
			if pair.MergedID == nil {
				return ErrPairState
			}
			d, err := getDocument(ctx, tx, *pair.MergedID, true, false)
			if err != nil {
				return err
			}
			done = &d
			return nil
		case PairProposed:
		default:
			return ErrPairState
		}
		if f, err = s.lockMergeable(ctx, tx, sc, pair.FrontsID); err != nil {
			return err
		}
		if b, err = s.lockMergeable(ctx, tx, sc, pair.BacksID); err != nil {
			return err
		}
		if f.MIMEType != "application/pdf" || b.MIMEType != "application/pdf" {
			return ErrNotPDF
		}
		fs, bs := hex.EncodeToString(f.SHA256), hex.EncodeToString(b.SHA256)
		if fs != pair.FrontsSHA || bs != pair.BacksSHA ||
			(plan.FrontsSHA != "" && !strings.EqualFold(plan.FrontsSHA, fs)) ||
			(plan.BacksSHA != "" && !strings.EqualFold(plan.BacksSHA, bs)) {
			staleErr = fs != pair.FrontsSHA || bs != pair.BacksSHA
			return ErrStale
		}
		for _, x := range []struct {
			id  uuid.UUID
			dst **PageFacts
		}{{f.ID, &ff}, {b.ID, &bf}} {
			var raw json.RawMessage
			if err := tx.QueryRow(ctx, `SELECT page_facts FROM documents WHERE id = $1`, x.id).Scan(&raw); err != nil {
				return err
			}
			*x.dst = factsOf(raw)
		}
		return nil
	})
	if errors.Is(err, ErrStale) && staleErr {
		s.markStale(ctx, sc, pairID)
	}
	if err != nil {
		return Document{}, false, err
	}
	if done != nil {
		return *done, false, nil
	}
	if plan.Order == "" {
		plan.Order = pair.Order
	}
	if plan.DropBacks == nil {
		plan.DropBacks = pair.DropBacks
	}
	if plan.RotateBacks == nil {
		plan.RotateBacks = pair.RotateBacks
	}
	plan, err = plan.check(pair.Pages)
	if err != nil {
		return Document{}, false, err
	}
	fdata, err := s.readBlob(ctx, f.BlobKey)
	if err != nil {
		return Document{}, false, err
	}
	bdata, err := s.readBlob(ctx, b.BlobKey)
	if err != nil {
		return Document{}, false, err
	}
	out, err := parsebox.Interleave(ctx, fdata, bdata, plan.refs(pair.Pages))
	if err != nil {
		return Document{}, false, pdfErr(err)
	}
	info, err := parsebox.Inspect(ctx, out)
	if err != nil {
		return Document{}, false, pdfErr(err)
	}
	obj, err := s.blobs.Put(ctx, bytes.NewReader(out), "application/pdf")
	if err != nil {
		return Document{}, false, fmt.Errorf("documents: store file: %w", err)
	}
	sum := sha256.Sum256(out)
	vis := scope.Private
	if f.Visibility == scope.Household && b.Visibility == scope.Household {
		vis = scope.Household
	}
	var res Document
	reused, raced := false, false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cp, err := getPair(ctx, tx, pairID, true)
		if err != nil {
			return err
		}
		if cp.State == PairMerged && cp.MergedID != nil {
			// A concurrent accept merged it meanwhile: answer its document.
			raced = true
			res, err = getDocument(ctx, tx, *cp.MergedID, true, false)
			return err
		}
		if cp.State != PairProposed {
			return ErrPairState
		}
		cf, err := s.lockMergeable(ctx, tx, sc, f.ID)
		if err != nil {
			return err
		}
		cb, err := s.lockMergeable(ctx, tx, sc, b.ID)
		if err != nil {
			return err
		}
		if cf.BlobKey != f.BlobKey || cb.BlobKey != b.BlobKey {
			return ErrStale
		}
		prev := duplexPrev{Fronts: srcPrev{ID: cf.ID, PagesState: cf.PagesState, PagesProposal: cf.PagesProposal},
			Backs: srcPrev{ID: cb.ID, PagesState: cb.PagesState, PagesProposal: cb.PagesProposal}}
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&prev.At); err != nil {
			return err
		}
		if plan.proposal != uuid.Nil {
			prev.Proposal = &plan.proposal
		}
		doc, created, err := insertDocument(ctx, tx, newRow{scope: sc, visibility: vis, blobKey: obj.Key, sha256: sum[:],
			mimeType: "application/pdf", size: int64(len(out)),
			filename: cleanFilename(filenameBase(cf.Filename, "scan") + "-duplex.pdf"), title: cf.Title, source: cf.Source})
		if err != nil {
			return err
		}
		if !created {
			// The owner holds these bytes already (merged before and the merge undone by hand, say):
			// that document stands for the merge.
			reused, prev.Reused = true, true
			if doc, err = getBySHA(ctx, tx, sc.UserID, sum[:]); err != nil {
				return err
			}
		} else {
			place := cf.OriginalLocation
			if place == nil || *place == "" {
				place = cb.OriginalLocation
			}
			facts := mergedFacts(ff, bf, plan, pair.Pages)
			var factsJS []byte
			if facts != nil {
				if factsJS, err = facts.marshal(); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE documents SET page_count = $2, original_location = $3, page_facts = $4 WHERE id = $1`,
				doc.ID, info.Pages, place, factsJS); err != nil {
				return err
			}
		}
		for _, src := range []struct {
			d    Document
			prev *srcPrev
		}{{cf, &prev.Fronts}, {cb, &prev.Backs}} {
			if err := linkDocuments(ctx, tx, sc, doc, src.d.ID, RoleMergedFrom); err != nil {
				return err
			}
			if err := s.carryOver(ctx, tx, src.d, doc, src.prev); err != nil {
				return err
			}
			if err := s.retire(ctx, tx, src.d, StatusMerged); err != nil {
				return err
			}
		}
		// The backs' blank-pages proposal is consumed by the merge.
		if _, err := tx.Exec(ctx, `UPDATE documents SET pages_state = 'accepted' WHERE id = $1 AND pages_state = 'proposed'`, cb.ID); err != nil {
			return err
		}
		prevJS, err := json.Marshal(prev)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'merged', merged_id = $2, back_order = $3,
				drop_backs = $4, rotate_backs = $5, prev = $6, decided_at = now(), decided_by = $7 WHERE id = $1`,
			pairID, doc.ID, plan.Order, plan.DropBacks, plan.RotateBacks, prevJS, sc.UserID); err != nil {
			return err
		}
		// Only the owner's own accepts teach the profile (an approved agent proposal was not
		// looked at for its order).
		if plan.proposal == uuid.Nil {
			if err := bumpProfile(ctx, tx, sc, plan.Order != cp.Order); err != nil {
				return err
			}
		}
		if created {
			if err := s.publish(ctx, tx, doc, KindCreated, doc.Visibility); err != nil {
				return err
			}
			if _, err := s.jobs.InsertTx(ctx, tx, ExtractArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: doc.ID}, nil); err != nil {
				return err
			}
			// Blank backs are gone: the page model now only proposes letter boundaries of the stack.
			if _, err := s.jobs.InsertTx(ctx, tx, PagesArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: doc.ID}, nil); err != nil {
				return err
			}
		} else if err := s.publish(ctx, tx, doc, KindUpdated, doc.Visibility); err != nil {
			return err
		}
		res, err = getDocument(ctx, tx, doc.ID, true, false)
		return err
	})
	if err != nil || reused || raced {
		s.dropBlob(ctx, obj.Key)
	}
	if err != nil {
		return Document{}, false, err
	}
	return res, !raced, nil
}

func (s *Service) markStale(ctx context.Context, sc scope.Scope, id uuid.UUID) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'stale' WHERE id = $1 AND state = 'proposed'`, id)
		return err
	})
	if err != nil {
		s.logger.WarnContext(ctx, "documents: duplex pair not marked stale", "pair_id", id, "error", err)
	}
}

// mergedFacts assembles the merged document's page facts from its sources' (nil when either is
// unknown), so the pages job need not read the file again for the detector.
func mergedFacts(ff, bf *PageFacts, plan DuplexPlan, n int) *PageFacts {
	if ff == nil || bf == nil || len(ff.Pages) != n || len(bf.Pages) != n {
		return nil
	}
	out := &PageFacts{V: pageFactsVersion, Model: ff.Model && bf.Model}
	for _, r := range duplexSequence(n, plan.Order, plan.DropBacks, plan.RotateBacks) {
		src := ff
		if r.Src == srcBacks {
			src = bf
		}
		p := src.Pages[r.Page-1]
		p.N = len(out.Pages) + 1
		if r.Rotate != 0 {
			p.Rot = (p.Rot + r.Rotate) % 360
			p.UpsideDown = nil
		}
		out.Pages = append(out.Pages, p)
	}
	return out
}

// carryOver moves what the owner made about src to merged before src is retired (which would drop
// or dismiss it): manual evidence links (either direction), the carriers' rows (own case items),
// version links; and records the to-dos retiring will dismiss.
func (s *Service) carryOver(ctx context.Context, tx pgx.Tx, src, merged Document, prev *srcPrev) error {
	for _, side := range []string{"from", "to"} {
		other := "to"
		if side == "to" {
			other = "from"
		}
		// The owner's manual links, not the lineage ones; a link the merged document has already
		// (from the other source) stays where it is.
		rows, err := tx.Query(ctx, fmt.Sprintf(`UPDATE evidence_links l SET %[1]s_id = $2,
				visibility = CASE WHEN $3 = 'private' AND '%[1]s' = 'from' THEN 'private' ELSE l.visibility END
			FROM evidence_links o
			WHERE o.id = l.id AND l.owner_id = lh_user_id() AND l.manual AND l.%[1]s_kind = 'document' AND l.%[1]s_id = $1
			  AND l.role NOT IN ('split_from', 'merged_from')
			  AND NOT EXISTS (SELECT 1 FROM evidence_links d WHERE d.owner_id = l.owner_id AND d.%[1]s_kind = 'document'
			                  AND d.%[1]s_id = $2 AND d.%[2]s_kind = l.%[2]s_kind AND d.%[2]s_id = l.%[2]s_id AND d.role = l.role)
			RETURNING l.id, o.visibility`, side, other), src.ID, merged.ID, string(merged.Visibility))
		if err != nil {
			return err
		}
		moved, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (movedLink, error) {
			m := movedLink{Side: side}
			return m, r.Scan(&m.ID, &m.Vis)
		})
		if err != nil {
			return err
		}
		prev.Links = append(prev.Links, moved...)
	}
	for _, h := range s.derived {
		if c, ok := h.(SubjectCarrier); ok {
			items, err := c.CarrySubject(ctx, tx, SubjectKind, src.ID, merged.ID, merged.Visibility)
			if err != nil {
				return fmt.Errorf("documents: carry %s: %w", c.CarrierName(), err)
			}
			if len(items) > 0 {
				if prev.Carried == nil {
					prev.Carried = map[string]map[uuid.UUID]scope.Visibility{}
				}
				prev.Carried[c.CarrierName()] = items
			}
		}
		if r, ok := h.(TaskReopener); ok {
			ids, err := r.OpenSubjectTasks(ctx, tx, SubjectKind, src.ID)
			if err != nil {
				return fmt.Errorf("documents: open to-dos: %w", err)
			}
			prev.Tasks = append(prev.Tasks, ids...)
		}
	}
	// Version links (§9.44): the merged document takes the source's place in the chain.
	var older *uuid.UUID
	var vsrc *string
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT supersedes_id, version_source, versions_locked FROM documents WHERE id = $1`, src.ID).
		Scan(&older, &vsrc, &locked); err != nil {
		return err
	}
	if older != nil && *older != merged.ID {
		// One predecessor per document: the first source's link wins, the other keeps its own.
		var hasOwn bool
		if err := tx.QueryRow(ctx, `SELECT supersedes_id IS NOT NULL FROM documents WHERE id = $1`, merged.ID).Scan(&hasOwn); err != nil {
			return err
		}
		if !hasOwn {
			if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = NULL WHERE id = $1`, src.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2, version_source = $3, versions_locked = $4 WHERE id = $1`,
				merged.ID, *older, vsrc, locked); err != nil {
				return err
			}
			prev.Supersedes, prev.VersionSource, prev.VersionsLocked = older, vsrc, locked
		}
	}
	newer, err := supersededBy(ctx, tx, src.ID)
	if err != nil {
		return err
	}
	if newer != nil && *newer != merged.ID {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE supersedes_id = $1)`, merged.ID).Scan(&taken); err != nil {
			return err
		}
		if !taken {
			if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2 WHERE id = $1`, *newer, merged.ID); err != nil {
				return err
			}
			prev.SupersededBy = newer
		}
	}
	return nil
}

// UndoDuplex splits a merged pair back into its two scans (§9.69): the merged document is deleted
// (its derived rows and file), both sources become live again with their own extraction, the
// backs' blank-pages proposal returns, and what the merge moved or dismissed goes back. The pair
// becomes «undone» and is never proposed again. Refused (ErrHasParts) while the merged document
// has split children.
func (s *Service) UndoDuplex(ctx context.Context, sc scope.Scope, pairID uuid.UUID) ([]Document, error) {
	var drop []uuid.UUID
	var out []Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getPair(ctx, tx, pairID, true)
		if err != nil {
			return err
		}
		if p.OwnerID != sc.UserID {
			return ErrNotFound
		}
		if p.State == PairUndone {
			out, err = pairSources(ctx, tx, p)
			return err
		}
		if p.State != PairMerged {
			return ErrPairState
		}
		if drop, _, err = s.undoTx(ctx, tx, sc, p, false); err != nil {
			return err
		}
		out, err = pairSources(ctx, tx, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, k := range drop {
		s.dropBlob(ctx, k)
	}
	return out, nil
}

// undoTx undoes the merged pair p (locked) inside tx and returns the blobs to drop after commit
// and whether it deleted the merged document (not when the merge reused a document the owner held
// before: that one stays). byDelete: the owner deletes the merged document by hand, which goes
// ahead even while it has split parts (like any delete); what the merge moved and dismissed still
// goes back.
func (s *Service) undoTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, p DuplexPair, byDelete bool) ([]uuid.UUID, bool, error) {
	var drop []uuid.UUID
	deleted := false
	var prev duplexPrev
	if len(p.prev) > 0 {
		if err := json.Unmarshal(p.prev, &prev); err != nil {
			return nil, false, err
		}
	}
	srcs := map[uuid.UUID]Document{}
	for _, id := range []uuid.UUID{p.FrontsID, p.BacksID} {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return nil, false, fmt.Errorf("%w: a source of the merge is gone", ErrPairState)
		}
		srcs[id] = d
	}
	var merged *Document
	if p.MergedID != nil {
		m, err := s.lockOwned(ctx, tx, sc, *p.MergedID)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return nil, false, err
		default:
			merged = &m
		}
	}
	if merged != nil && !byDelete {
		var parts bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM evidence_links l JOIN documents d ON d.id = l.from_id
			WHERE l.to_kind = $2 AND l.to_id = $1 AND l.from_kind = $2 AND l.role = $3)`, merged.ID, SubjectKind, RoleSplitFrom).Scan(&parts); err != nil {
			return nil, false, err
		}
		if parts {
			return nil, false, ErrHasParts
		}
	}
	// Moved rows go back before the merged document's derived rows are deleted.
	for _, sp := range []srcPrev{prev.Fronts, prev.Backs} {
		src, ok := srcs[sp.ID]
		if !ok || merged == nil {
			continue
		}
		if err := s.returnCarried(ctx, tx, sp, src, *merged); err != nil {
			return nil, false, err
		}
	}
	if merged != nil && !prev.Reused {
		k, err := s.deleteTx(ctx, tx, sc, *merged)
		if err != nil {
			return nil, false, err
		}
		drop, deleted = k, true
	} else if merged != nil {
		// A document the owner held before the merge stays; only the lineage goes.
		if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE from_kind = $1 AND from_id = $2 AND to_kind = $1
			AND to_id = ANY($3) AND role = $4`, SubjectKind, merged.ID, []uuid.UUID{p.FrontsID, p.BacksID}, RoleMergedFrom); err != nil {
			return nil, false, err
		}
	}
	if err := s.reactivateOrphans(ctx, tx, sc, []uuid.UUID{p.FrontsID, p.BacksID}); err != nil {
		return nil, false, err
	}
	for _, sp := range []srcPrev{prev.Fronts, prev.Backs} {
		if sp.ID == uuid.Nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET pages_state = $2, pages_proposal = $3 WHERE id = $1`,
			sp.ID, sp.PagesState, nullJSON(sp.PagesProposal)); err != nil {
			return nil, false, err
		}
		if len(sp.Tasks) > 0 {
			for _, h := range s.derived {
				if r, ok := h.(TaskReopener); ok {
					if _, err := r.ReopenDismissed(ctx, tx, sp.Tasks, prev.At); err != nil {
						return nil, false, fmt.Errorf("documents: reopen to-dos: %w", err)
					}
				}
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'undone', decided_at = now(), decided_by = $2
		WHERE id = $1`, p.ID, sc.UserID); err != nil {
		return nil, false, err
	}
	if err := s.announcePair(ctx, tx, p); err != nil {
		return nil, false, err
	}
	return drop, deleted, nil
}

// mergedPairOf locks the caller's merged pair whose merged document is id (nil when none).
func mergedPairOf(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*DuplexPair, error) {
	var pid uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM document_duplex_pairs WHERE merged_id = $1 AND state = 'merged'
		AND owner_id = lh_user_id()`, id).Scan(&pid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := getPair(ctx, tx, pid, true)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func nullJSON(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return []byte(raw)
}

func pairSources(ctx context.Context, tx pgx.Tx, p DuplexPair) ([]Document, error) {
	var out []Document
	for _, id := range []uuid.UUID{p.FrontsID, p.BacksID} {
		d, err := getDocument(ctx, tx, id, true, false)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// returnCarried moves what carryOver moved from src back to it.
func (s *Service) returnCarried(ctx context.Context, tx pgx.Tx, sp srcPrev, src, merged Document) error {
	for _, l := range sp.Links {
		col := "from_id"
		if l.Side == "to" {
			col = "to_id"
		}
		if _, err := tx.Exec(ctx, `UPDATE evidence_links SET `+col+` = $2, visibility = $3 WHERE id = $1 AND `+col+` = $4`,
			l.ID, src.ID, l.Vis, merged.ID); err != nil {
			return err
		}
	}
	for _, h := range s.derived {
		c, ok := h.(SubjectCarrier)
		if !ok {
			continue
		}
		items := sp.Carried[c.CarrierName()]
		if ids := sp.CarriedIDs[c.CarrierName()]; len(ids) > 0 && items == nil {
			items = map[uuid.UUID]scope.Visibility{}
			for _, id := range ids {
				items[id] = src.Visibility
			}
		}
		if len(items) > 0 {
			if err := c.ReturnSubject(ctx, tx, SubjectKind, items, src.ID, src.Visibility); err != nil {
				return fmt.Errorf("documents: return %s: %w", c.CarrierName(), err)
			}
		}
	}
	if sp.Supersedes != nil {
		if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = NULL WHERE id = $1 AND supersedes_id = $2`,
			merged.ID, *sp.Supersedes); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2, version_source = $3, versions_locked = $4
			WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM documents WHERE supersedes_id = $2)`,
			src.ID, *sp.Supersedes, sp.VersionSource, sp.VersionsLocked); err != nil {
			return err
		}
	}
	if sp.SupersededBy != nil {
		if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2 WHERE id = $1 AND supersedes_id = $3`,
			*sp.SupersededBy, src.ID, merged.ID); err != nil {
			return err
		}
	}
	return nil
}

// deleteTx removes a locked document like Delete does inside tx and returns the blobs to drop
// after commit.
func (s *Service) deleteTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, d Document) ([]uuid.UUID, error) {
	sources, err := retiredSources(ctx, tx, d.ID)
	if err != nil {
		return nil, err
	}
	for _, h := range s.derived {
		if err := h.DeleteSubject(ctx, tx, SubjectKind, d.ID); err != nil {
			return nil, fmt.Errorf("documents: derived delete: %w", err)
		}
	}
	// A pair whose merged document goes by hand is undone (its sources come back below).
	if _, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'undone', decided_at = now()
		WHERE merged_id = $1 AND state = 'merged'`, d.ID); err != nil {
		return nil, err
	}
	if err := deleteDocument(ctx, tx, d.ID); err != nil {
		return nil, err
	}
	if err := s.publish(ctx, tx, d, KindDeleted, d.Visibility); err != nil {
		return nil, err
	}
	if err := s.reactivateOrphans(ctx, tx, sc, sources); err != nil {
		return nil, err
	}
	keys := []uuid.UUID{d.BlobKey}
	if d.originalBlob != nil {
		keys = append(keys, *d.originalBlob)
	}
	return keys, nil
}
