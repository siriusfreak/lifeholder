package retention

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service is the module's use cases. Rules are computed on read in the caller's scope, so each list
// shows only the documents the caller sees.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	docs      Documents
	locations Locations
	pension   Pension
	deposits  Deposits
	regions   region.Resolver // nil: the installation default
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

// Shred is the record of a shredded paper original.
type Shred struct {
	On     time.Time
	ByID   uuid.UUID
	ByName string
	Rule   string
}

// Item is one document with its decision.
type Item struct {
	Doc      Document
	Decision Decision
	Shred    *Shred
}

// Overview is the page: what may go, what never goes, what is kept until when, what was shredded.
type Overview struct {
	Today    time.Time
	MayShred []Item
	Never    []Item
	Keep     []Item
	Shredded []Item
	// NoRule counts paper originals no rule covers; NoCopy paper originals without a digital copy.
	NoRule, NoCopy int
	// NoPaper counts documents a rule covers but with no paper location recorded: they stay out of
	// «may shred» and «keep» until the place is noted (the page says so, or both look empty).
	NoPaper int
}

// context reads what the rules need besides the documents.
func (s *Service) ruleContext(ctx context.Context, sc scope.Scope, docs []Document) (Context, error) {
	c := Context{Viewer: sc.UserID, Bescheide: map[int]Bescheid{}}
	_, c.Rules = region.Resolve(ctx, s.regions, sc)
	for _, d := range docs {
		if y, b, ok := IsBescheid(d); ok {
			if old, seen := c.Bescheide[y]; !seen || b.Issued.After(old.Issued) {
				c.Bescheide[y] = b
			}
		}
	}
	if s.pension != nil {
		k, err := s.pension.KontenStatus(ctx, sc)
		if err != nil {
			return c, err
		}
		c.Konten = &k
	}
	if s.deposits != nil {
		ds, err := s.deposits.Deposits(ctx, sc)
		if err != nil {
			return c, err
		}
		c.Deposits = ds
	}
	return c, nil
}

func (s *Service) items(ctx context.Context, sc scope.Scope) ([]Item, error) {
	if s.docs == nil {
		return nil, nil
	}
	docs, err := s.docs.RetentionDocuments(ctx, sc)
	if err != nil {
		return nil, err
	}
	c, err := s.ruleContext(ctx, sc, docs)
	if err != nil {
		return nil, err
	}
	shreds := map[uuid.UUID]Shred{}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.document_id, r.shredded_on, r.shredded_by,
				COALESCE(NULLIF(u.display_name, ''), u.email), r.rule
			FROM retention_shreds r JOIN users u ON u.id = r.shredded_by`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var sh Shred
			if err := rows.Scan(&id, &sh.On, &sh.ByID, &sh.ByName, &sh.Rule); err != nil {
				return err
			}
			shreds[id] = sh
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(docs))
	for _, d := range docs {
		it := Item{Doc: d, Decision: Decide(d, c)}
		if sh, ok := shreds[d.ID]; ok {
			it.Shred = &sh
		}
		out = append(out, it)
	}
	return out, nil
}

// Overview sorts the documents the caller sees into the page's lists.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	today := s.today()
	all, err := s.items(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Today: today, MayShred: []Item{}, Never: []Item{}, Keep: []Item{}, Shredded: []Item{}}
	for _, it := range all {
		dec := it.Decision
		switch {
		case it.Shred != nil:
			o.Shredded = append(o.Shredded, it)
		case dec.Never():
			o.Never = append(o.Never, it)
		case it.Doc.OriginalLocation == "":
			// No paper recorded (or born digital): nothing to shred or keep. Counted when a rule would apply.
			if dec.Rule != "" {
				o.NoPaper++
			}
		case dec.Rule == "":
			o.NoRule++
		case !it.Doc.HasCopy:
			o.NoCopy++
		case dec.Shreddable(today):
			o.MayShred = append(o.MayShred, it)
		default:
			o.Keep = append(o.Keep, it)
		}
	}
	byUntil := func(a, b Item) int {
		ua, ub := a.Decision.KeepUntil, b.Decision.KeepUntil
		switch {
		case ua == nil && ub == nil:
		case ua == nil:
			return 1
		case ub == nil:
			return -1
		default:
			if c := ua.Compare(*ub); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.Doc.Title, b.Doc.Title)
	}
	slices.SortStableFunc(o.MayShred, byUntil)
	slices.SortStableFunc(o.Keep, byUntil)
	slices.SortStableFunc(o.Never, func(a, b Item) int { return cmp.Compare(a.Doc.Title, b.Doc.Title) })
	slices.SortStableFunc(o.Shredded, func(a, b Item) int { return b.Shred.On.Compare(a.Shred.On) })
	return o, nil
}

// MarkShredded records that the caller shredded a document's paper original. It must be in «may shred
// now» (a rule allows it, a digital copy exists, the paper location is recorded). The owner's paper
// location is cleared (at once for the owner; through the owner's job when the spouse shredded a shared
// document); the digital copy stays.
func (s *Service) MarkShredded(ctx context.Context, sc scope.Scope, docID uuid.UUID) error {
	all, err := s.items(ctx, sc)
	if err != nil {
		return err
	}
	today := s.today()
	i := slices.IndexFunc(all, func(it Item) bool { return it.Doc.ID == docID })
	if i < 0 {
		return ErrNotFound
	}
	it := all[i]
	if it.Shred != nil {
		// Already marked: a retry still clears the owner's paper location if the first clear failed.
		if it.Doc.OwnerID == sc.UserID && it.Doc.OriginalLocation != "" && s.locations != nil {
			return s.locations.ClearOriginalLocation(ctx, sc, docID)
		}
		return nil
	}
	if !it.Decision.Shreddable(today) || !it.Doc.HasCopy || it.Doc.OriginalLocation == "" {
		return ErrConflict
	}
	owner := scope.Scope{UserID: it.Doc.OwnerID, HouseholdID: sc.HouseholdID}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO retention_shreds (owner_id, household_id, visibility, document_id, shredded_by,
				shredded_on, rule) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (document_id) DO NOTHING`,
			it.Doc.OwnerID, sc.HouseholdID, string(it.Doc.Visibility), docID, sc.UserID, today, it.Decision.Rule)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if it.Doc.OwnerID != sc.UserID {
			if _, err := s.jobs.InsertTx(ctx, tx, ClearArgs{ScopedArgs: jobs.Scoped(owner), DocumentID: docID}, nil); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, sc, docID, it.Doc.Visibility)
	})
	if err != nil {
		return err
	}
	if it.Doc.OwnerID == sc.UserID && s.locations != nil {
		return s.locations.ClearOriginalLocation(ctx, sc, docID)
	}
	return nil
}

// UndoShredded removes the mark (a shared document's: either member). The paper location stays cleared.
func (s *Service) UndoShredded(ctx context.Context, sc scope.Scope, docID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var vis string
		err := tx.QueryRow(ctx, `DELETE FROM retention_shreds WHERE document_id = $1 RETURNING visibility`, docID).Scan(&vis)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, docID, scope.Visibility(vis))
	})
}

// clearLocation is the owner's job after the spouse shredded a shared paper.
func (s *Service) clearLocation(ctx context.Context, sc scope.Scope, docID uuid.UUID) error {
	var shredded bool
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM retention_shreds WHERE document_id = $1 AND owner_id = lh_user_id())`,
			docID).Scan(&shredded)
	}); err != nil || !shredded || s.locations == nil {
		return err
	}
	return s.locations.ClearOriginalLocation(ctx, sc, docID)
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, docID uuid.UUID, vis scope.Visibility) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectDocument, SubjectID: docID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: "user"})
}
