package cases

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// DB is the scoped database port.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Service holds the use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	refs      RefResolver
	src       Sources
	tasks     Tasks
	regions   region.Resolver // nil: the installation default
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
	// vocab checks the case kinds and item kinds a write stores (ADR 0002 §3; Module.UseVocabulary).
	vocab *vocab.Holder
}

// KindSpecs declares the event kinds.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindChanged, SubjectKind: SubjectCase, Description: "a case was created, edited, shared or its items changed (case's visibility)"},
		{Kind: KindDeleted, SubjectKind: SubjectCase, Description: "a case was deleted"},
	}
}

func (s *Service) today() time.Time {
	n := s.clock.Now().In(s.loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, c Case) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectCase, SubjectID: c.ID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: c.Visibility, Origin: "user"})
}

func clean(v string) string { return strings.TrimSpace(strings.ToValidUTF8(v, "")) }

func checkLen(what, v string, maxRunes int, required bool) error {
	n := utf8.RuneCountInString(v)
	if (required && n == 0) || n > maxRunes {
		return fmt.Errorf("%w: %s", ErrInvalid, what)
	}
	return nil
}

// normalize validates an input; create marks a new case (title required).
func (in Input) normalize(create bool) (Input, error) {
	if in.Title != nil || create {
		t := ""
		if in.Title != nil {
			t = clean(*in.Title)
		}
		if err := checkLen("title", t, MaxTitle, true); err != nil {
			return in, err
		}
		in.Title = &t
	}
	if in.Status != nil && !in.Status.Valid() {
		return in, fmt.Errorf("%w: status", ErrInvalid)
	}
	if in.Reference != nil {
		r := clean(*in.Reference)
		if err := checkLen("reference", r, MaxReference, false); err != nil {
			return in, err
		}
		in.Reference = &r
	}
	if in.Notes != nil {
		n := strings.TrimSpace(strings.ToValidUTF8(*in.Notes, ""))
		if err := checkLen("notes", n, MaxNotes, false); err != nil {
			return in, err
		}
		in.Notes = &n
	}
	if in.Visibility != nil && !in.Visibility.Valid() {
		return in, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	return in, nil
}

const caseColumns = `c.id, c.owner_id, c.visibility, c.title, c.kind, c.status, COALESCE(c.reference, ''), c.notes, c.opened_on,
	c.closed_on, c.created_at, c.updated_at`

func scanCase(row pgx.Row, extra ...any) (Case, error) {
	var c Case
	var vis, kind, status string
	dest := append([]any{&c.ID, &c.OwnerID, &vis, &c.Title, &kind, &status, &c.Reference, &c.Notes, &c.OpenedOn,
		&c.ClosedOn, &c.CreatedAt, &c.UpdatedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Case{}, ErrNotFound
		}
		return Case{}, err
	}
	c.Visibility, c.Kind, c.Status = scope.Visibility(vis), Kind(kind), Status(status)
	return c, nil
}

func getCase(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Case, error) {
	return scanCase(tx.QueryRow(ctx, `SELECT `+caseColumns+` FROM cases c WHERE c.id = $1`, id))
}

// List returns the cases the caller sees (own and household), open ones first.
func (s *Service) List(ctx context.Context, sc scope.Scope, status Status) ([]Case, error) {
	if status != "" && !status.Valid() {
		return nil, fmt.Errorf("%w: status", ErrInvalid)
	}
	var out []Case
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+caseColumns+` FROM cases c WHERE ($1 = '' OR c.status = $1)`, string(status))
		if err != nil {
			return err
		}
		for rows.Next() {
			c, err := scanCase(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// Count and date only the entries the caller's case view shows (items drops records the
		// viewer cannot see), so the list never hints at a private record of the other member.
		for i := range out {
			items, err := s.items(ctx, tx, sc, out[i].ID)
			if err != nil {
				return err
			}
			out[i].Items = len(items)
			out[i].LastActivity = out[i].UpdatedAt
			for _, it := range items {
				at := it.CreatedAt
				if it.OccurredOn != nil {
					at = *it.OccurredOn
				}
				if at.After(out[i].LastActivity) {
					out[i].LastActivity = at
				}
			}
		}
		slices.SortStableFunc(out, func(a, b Case) int {
			if ac, bc := a.Status == StatusClosed, b.Status == StatusClosed; ac != bc {
				if ac {
					return 1
				}
				return -1
			}
			if c := b.LastActivity.Compare(a.LastActivity); c != 0 {
				return c
			}
			return strings.Compare(a.ID.String(), b.ID.String())
		})
		return nil
	})
	return out, err
}

// Create makes a case owned by the caller.
func (s *Service) Create(ctx context.Context, sc scope.Scope, in Input) (Detail, error) {
	if err := s.checkKind(in.Kind); err != nil {
		return Detail{}, err
	}
	in, err := in.normalize(true)
	if err != nil {
		return Detail{}, err
	}
	var id uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := createCase(ctx, tx, sc, in, "", s.today())
		if err != nil {
			return err
		}
		id = c.ID
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, id)
}

func createCase(ctx context.Context, tx pgx.Tx, sc scope.Scope, in Input, suggestion string, today time.Time) (Case, error) {
	kind, vis, opened := KindGeneral, scope.Private, today
	if in.Kind != nil {
		kind = *in.Kind
	}
	if in.Visibility != nil {
		vis = *in.Visibility
	}
	if in.OpenedOn != nil {
		opened = *in.OpenedOn
	}
	status := StatusOpen
	if in.Status != nil {
		status = *in.Status
	}
	var closed any
	if status == StatusClosed {
		closed = today
	}
	ref, notes := "", ""
	if in.Reference != nil {
		ref = *in.Reference
	}
	if in.Notes != nil {
		notes = *in.Notes
	}
	var sugg any
	if suggestion != "" {
		sugg = suggestion
	}
	return scanCase(tx.QueryRow(ctx, `INSERT INTO cases AS c (owner_id, household_id, visibility, title, kind, status, reference,
			notes, opened_on, closed_on, suggestion)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8, $9, $10, $11) RETURNING `+caseColumns,
		sc.UserID, sc.HouseholdID, string(vis), *in.Title, string(kind), string(status), ref, notes, opened, closed, sugg))
}

// Get returns a case with its timeline as the caller sees it.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error) {
	var out Detail
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getCase(ctx, tx, id)
		if err != nil {
			return err
		}
		items, err := s.items(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		c.Items = len(items)
		out = Detail{Case: c, Items: items}
		return nil
	})
	return out, err
}

// items reads and resolves a case's items for the viewer, timeline order (oldest first).
func (s *Service) items(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID uuid.UUID) ([]Item, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, subject_kind, subject_id, note, occurred_on, origin, created_at
		FROM case_items WHERE case_id = $1 ORDER BY COALESCE(occurred_on, created_at::date), created_at, id LIMIT $2`, caseID, maxItems)
	if err != nil {
		return nil, err
	}
	var items []Item
	for rows.Next() {
		var it Item
		var vis string
		if err := rows.Scan(&it.ID, &it.OwnerID, &vis, &it.Kind, &it.SubjectID, &it.Note, &it.OccurredOn, &it.Origin,
			&it.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		it.Visibility = scope.Visibility(vis)
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var keys []refs.Key
	var kinds []string
	if s.refs != nil {
		kinds = s.refs.Kinds()
	}
	for _, it := range items {
		if it.SubjectID != nil && slices.Contains(kinds, it.Kind) {
			keys = append(keys, refs.Key{Kind: it.Kind, ID: *it.SubjectID})
		}
	}
	resolved := map[refs.Key]refs.Ref{}
	if len(keys) > 0 {
		rs, err := s.refs.Resolve(ctx, tx, keys)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			resolved[r.Key()] = r
		}
	}
	out := make([]Item, 0, len(items))
	for _, it := range items {
		if it.SubjectID == nil {
			out = append(out, it)
			continue
		}
		r, ok := resolved[refs.Key{Kind: it.Kind, ID: *it.SubjectID}]
		if !ok {
			// Gone, or not visible to the viewer: only the one who added it learns it is unavailable.
			if it.OwnerID != sc.UserID {
				continue
			}
			it.Unavailable = true
			out = append(out, it)
			continue
		}
		it.Title, it.URL = r.Title, r.URL
		out = append(out, it)
	}
	return out, nil
}

// Update edits a case: the owner, or either member of a household case (co-edit policy).
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (Detail, error) {
	in.Visibility = nil
	if err := s.checkKind(in.Kind); err != nil {
		return Detail{}, err
	}
	in, err := in.normalize(false)
	if err != nil {
		return Detail{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getCase(ctx, tx, id)
		if err != nil {
			return err
		}
		if c.OwnerID != sc.UserID && c.Visibility != scope.Household {
			return ErrForbidden
		}
		title, kind, status, ref, notes, opened := c.Title, c.Kind, c.Status, c.Reference, c.Notes, c.OpenedOn
		if in.Title != nil {
			title = *in.Title
		}
		if in.Kind != nil {
			kind = *in.Kind
		}
		if in.Status != nil {
			status = *in.Status
		}
		if in.Reference != nil {
			ref = *in.Reference
		}
		if in.Notes != nil {
			notes = *in.Notes
		}
		if in.OpenedOn != nil {
			opened = *in.OpenedOn
		}
		closed := c.ClosedOn
		switch {
		case status == StatusClosed && closed == nil:
			t := s.today()
			closed = &t
		case status != StatusClosed:
			closed = nil
		}
		tag, err := tx.Exec(ctx, `UPDATE cases SET title = $2, kind = $3, status = $4, reference = NULLIF($5, ''), notes = $6,
				opened_on = $7, closed_on = $8 WHERE id = $1`, id, title, string(kind), string(status), ref, notes, opened, closed)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrForbidden
		}
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, id)
}

// SetVisibility shares or unshares a case (owner only). Unsharing is refused while the other member
// has shared items in it (they would lose their own entries; their private entries, which the owner
// cannot see, stay with them and come back if the case is shared again); the owner's items follow the case, a shared
// item only where the record itself is visible to the household.
func (s *Service) SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Detail, error) {
	if !v.Valid() {
		return Detail{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getCase(ctx, tx, id)
		if err != nil {
			return err
		}
		if c.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if v == c.Visibility {
			return nil
		}
		if v == scope.Private {
			var others bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM case_items WHERE case_id = $1 AND owner_id <> $2)`,
				id, sc.UserID).Scan(&others); err != nil {
				return err
			}
			if others {
				return fmt.Errorf("%w: the other member has entries in this case", ErrConflict)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE cases SET visibility = $2 WHERE id = $1`, id, string(v)); err != nil {
			return err
		}
		if err := s.syncItemVisibility(ctx, tx, sc, id, v); err != nil {
			return err
		}
		c.Visibility = scope.Household // announce to both: the spouse must drop or pick it up
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, id)
}

// syncItemVisibility sets the caller's items of a case to what the case and their records allow.
func (s *Service) syncItemVisibility(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID uuid.UUID, caseVis scope.Visibility) error {
	rows, err := tx.Query(ctx, `SELECT id, subject_kind, subject_id, visibility FROM case_items
		WHERE case_id = $1 AND owner_id = $2`, caseID, sc.UserID)
	if err != nil {
		return err
	}
	type row struct {
		id   uuid.UUID
		kind string
		sub  *uuid.UUID
		vis  string
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.kind, &r.sub, &r.vis); err != nil {
			rows.Close()
			return err
		}
		rs = append(rs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range rs {
		want, err := s.itemVisibility(ctx, tx, caseVis, r.kind, r.sub)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if errors.Is(err, ErrNotFound) {
			want = scope.Private
		}
		if string(want) != r.vis {
			if _, err := tx.Exec(ctx, `UPDATE case_items SET visibility = $2 WHERE id = $1`, r.id, string(want)); err != nil {
				return err
			}
		}
	}
	return nil
}

// itemVisibility is what an item may be: household only in a household case and when the record is
// household (resolved in the caller's scope); an email or a dunning letter never. ErrNotFound: the caller cannot see it.
func (s *Service) itemVisibility(ctx context.Context, tx pgx.Tx, caseVis scope.Visibility, kind string, id *uuid.UUID) (scope.Visibility, error) {
	if id == nil {
		return caseVis, nil
	}
	if s.refs == nil || !slices.Contains(s.refs.Kinds(), kind) {
		return "", fmt.Errorf("%w: unknown kind", ErrInvalid)
	}
	rs, err := s.refs.Resolve(ctx, tx, []refs.Key{{Kind: kind, ID: *id}})
	if err != nil {
		return "", err
	}
	if len(rs) == 0 {
		return "", ErrNotFound
	}
	if caseVis == scope.Household && rs[0].Visibility == scope.Household && !s.privateOnly(kind) {
		return scope.Household, nil
	}
	return scope.Private, nil
}

// Delete removes a case (owner only); the records it points at stay.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getCase(ctx, tx, id)
		if err != nil {
			return err
		}
		if c.OwnerID != sc.UserID {
			return ErrForbidden
		}
		// Items of the other member go with the case (FK cascade runs without RLS).
		if _, err := tx.Exec(ctx, `DELETE FROM cases WHERE id = $1`, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindDeleted, c)
	})
}

// AddItem adds a record or a note to a visible case. The record must be visible to the caller.
func (s *Service) AddItem(ctx context.Context, sc scope.Scope, caseID uuid.UUID, in ItemInput) (Detail, error) {
	if !s.knownItemKind(in.Kind) || (in.Kind == ItemNote) != (in.SubjectID == nil) {
		return Detail{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	in.Note = strings.TrimSpace(strings.ToValidUTF8(in.Note, ""))
	if err := checkLen("note", in.Note, MaxNote, in.Kind == ItemNote); err != nil {
		return Detail{}, err
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getCase(ctx, tx, caseID)
		if err != nil {
			return err
		}
		if err := s.addItem(ctx, tx, sc, c, in, "manual"); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, caseID)
}

// addItem inserts one item (idempotent per adder and record).
func (s *Service) addItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, c Case, in ItemInput, origin string) error {
	vis, err := s.itemVisibility(ctx, tx, c.Visibility, in.Kind, in.SubjectID)
	if err != nil {
		return err
	}
	if err := s.checkItemVisibility(in.Kind, vis); err != nil {
		return err
	}
	day := in.OccurredOn
	if day == nil && in.Kind == ItemDocument && s.src.Documents != nil {
		if day, err = s.src.Documents.DocumentDate(ctx, sc, *in.SubjectID); err != nil {
			day = nil // the date is a nicety; the item stands without it
		}
	}
	if day == nil {
		t := s.today()
		day = &t
	}
	_, err = tx.Exec(ctx, `INSERT INTO case_items (owner_id, household_id, visibility, case_id, subject_kind, subject_id, note,
			occurred_on, origin)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (case_id, owner_id, subject_kind, subject_id) WHERE subject_id IS NOT NULL DO NOTHING`,
		sc.UserID, sc.HouseholdID, string(vis), c.ID, in.Kind, in.SubjectID, in.Note, *day, origin)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return ErrNotFound
	}
	return err
}

// RemoveItem removes an item: the one who added it, or either member for a household item.
func (s *Service) RemoveItem(ctx context.Context, sc scope.Scope, caseID, itemID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getCase(ctx, tx, caseID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM case_items WHERE id = $1 AND case_id = $2`, itemID, caseID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
}

// ForSubject lists the visible cases holding a record (the document viewer's «в деле»).
func (s *Service) ForSubject(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) ([]Case, error) {
	var out []Case
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+caseColumns+` FROM cases c
			WHERE EXISTS (SELECT 1 FROM case_items i WHERE i.case_id = c.id AND i.subject_kind = $1 AND i.subject_id = $2)
			ORDER BY c.status = 'closed', c.updated_at DESC`, kind, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCase(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// NewTask is a to-do made from a case.
type NewTask struct {
	Title string
	Notes string
	Due   *time.Time
}

// taskKey is the dedupe key of a case to-do: at most 200 bytes, cut on a rune boundary so a long
// Cyrillic title stays valid UTF-8.
func taskKey(caseID uuid.UUID, title string) string {
	key := fmt.Sprintf("case.%s.%s", caseID, strings.ToLower(title))
	if len(key) <= 200 {
		return key
	}
	n := 0
	for i := range key {
		if i > 200 {
			break
		}
		n = i
	}
	return key[:n]
}

// AddTask creates a to-do about the case (tasks port: notify and the calendar feed pick it up) and
// puts it on the timeline. The to-do has the case's visibility.
func (s *Service) AddTask(ctx context.Context, sc scope.Scope, caseID uuid.UUID, t NewTask) (Detail, error) {
	t.Title = clean(t.Title)
	if err := checkLen("title", t.Title, 300, true); err != nil {
		return Detail{}, err
	}
	if s.tasks == nil {
		return Detail{}, fmt.Errorf("%w: tasks are not available", ErrInvalid)
	}
	var c Case
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		c, err = getCase(ctx, tx, caseID)
		return err
	})
	if err != nil {
		return Detail{}, err
	}
	key := taskKey(c.ID, t.Title)
	taskID, _, err := s.tasks.CreateTask(ctx, sc, taskNew(c, t, key))
	if err != nil {
		return Detail{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.addItem(ctx, tx, sc, c, ItemInput{Kind: ItemTask, SubjectID: &taskID, OccurredOn: t.Due}, "created"); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, caseID)
}
