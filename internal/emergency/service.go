package emergency

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the periodic fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Source lists the candidates of one register in the caller's scope (server adapts the
// modules). Prefix is the source key prefix of every candidate it returns: when the source fails,
// the items with that prefix keep their snapshot instead of being marked gone.
type Source interface {
	Prefix() string
	Candidates(ctx context.Context, s scope.Scope) ([]Candidate, error)
}

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Event kinds and subjects. Ids only; an event has the visibility of what it is about.
const (
	KindUpdated  = "emergency.updated"
	KindReleased = "emergency.released"
	KindRelocked = "emergency.relocked"

	SubjectBinder  = "emergency_binder"
	SubjectRelease = "emergency_release"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindUpdated, SubjectKind: SubjectBinder,
			Description: "a member's emergency binder changed (subject is the member; household while their items are shared)"},
		{Kind: KindReleased, SubjectKind: SubjectRelease,
			Description: "the dead-man switch opened a member's marked items to the household"},
		{Kind: KindRelocked, SubjectKind: SubjectRelease,
			Description: "the member came back: their marked items are private again"},
	}
}

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	sources   []Source
	tasks     Tasks
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

// now is truncated to Postgres' precision, so a stored time compares equal to the one a job carries.
func (s *Service) now() time.Time { return s.clock.Now().Truncate(time.Microsecond) }

// today is the household day as a UTC date.
func (s *Service) today() time.Time { return civil(s.now().In(s.loc)) }

func (s *Service) localDay(t time.Time) time.Time { return civil(t.In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind, subject string, id uuid.UUID,
	v scope.Visibility, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subject, SubjectID: id, OwnerID: sc.UserID,
		HouseholdID: sc.HouseholdID, Visibility: v, Payload: json.RawMessage(`{}`), Origin: origin})
}

// changed publishes emergency.updated with the visibility the caller's items have now (household:
// the spouse's page refreshes too).
func (s *Service) changed(ctx context.Context, tx pgx.Tx, sc scope.Scope, st Settings, origin string) error {
	return s.publish(ctx, tx, sc, KindUpdated, SubjectBinder, sc.UserID, st.target(), origin)
}

// Overview is what the page shows.
type Overview struct {
	Settings Settings
	// Items: the caller's own (any visibility) and the other member's shared ones.
	Items []Item
	// Releases are the open dead-man releases the caller sees.
	Releases []Release
	// Partners are the other members of the household, in member order: the switch's recipients
	// (ADR 0008 §6a, every other adult).
	Partners []Member
	// ConfirmRecipients: the household has more than two adults, so arming the switch asks the
	// member to confirm the recipients first.
	ConfirmRecipients bool
	// ReviewDue is the next yearly review (nil: nothing marked yet).
	ReviewDue *time.Time
}

// Overview reads the caller's binder state.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	var o Overview
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if o.Settings, _, err = getSettings(ctx, tx, false); err != nil {
			return err
		}
		if o.Items, err = listItems(ctx, tx, sc.UserID, false); err != nil {
			return err
		}
		if o.Releases, err = openReleases(ctx, tx); err != nil {
			return err
		}
		if o.Partners, err = otherMembers(ctx, tx); err != nil {
			return err
		}
		o.ConfirmRecipients = len(o.Partners) > 1
		n, first, err := countOwnItems(ctx, tx)
		if err != nil || n == 0 {
			return err
		}
		due := reviewDue(o.Settings, *first, s.localDay, s.today())
		o.ReviewDue = &due
		return nil
	})
	return o, err
}

// CandidateView is a candidate the caller may mark, with their item if marked already.
type CandidateView struct {
	Candidate
	ItemID *uuid.UUID
}

// gather reads every source in the caller's scope; failed names the prefixes whose source failed.
func (s *Service) gather(ctx context.Context, sc scope.Scope) (map[string]Candidate, map[string]bool) {
	out := map[string]Candidate{}
	failed := map[string]bool{}
	for _, src := range s.sources {
		cs, err := src.Candidates(ctx, sc)
		if err != nil {
			failed[src.Prefix()] = true
			s.logger.WarnContext(ctx, "emergency: source failed", "source", src.Prefix(), "err", err)
			continue
		}
		for _, c := range cs {
			if c.SourceKey == "" || keyPrefix(c.SourceKey) != src.Prefix() || !validSourceKey(c.SourceKey) ||
				!c.Section.Valid() || c.Section == SectionContacts {
				continue
			}
			// Only own rows and household ones: a source returning another member's private row (it cannot
			// under RLS) is ignored all the same.
			if c.OwnerID != sc.UserID && !c.Shared {
				continue
			}
			c.Title = clip(strings.TrimSpace(c.Title), 200)
			if c.Title == "" || LooksSecret(c.Title) {
				continue
			}
			c.Fields = cleanFields(c.Fields)
			if _, dup := out[c.SourceKey]; !dup {
				out[c.SourceKey] = c
			}
		}
	}
	return out, failed
}

// Candidates lists what the caller may add to their binder, by section and title.
func (s *Service) Candidates(ctx context.Context, sc scope.Scope) ([]CandidateView, error) {
	cands, _ := s.gather(ctx, sc)
	marked := map[string]uuid.UUID{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		items, err := listItems(ctx, tx, sc.UserID, true)
		for _, it := range items {
			marked[it.SourceKey] = it.ID
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]CandidateView, 0, len(cands))
	for _, c := range cands {
		v := CandidateView{Candidate: c}
		if id, ok := marked[c.SourceKey]; ok {
			v.ItemID = &id
		}
		out = append(out, v)
	}
	sortCandidates(out)
	return out, nil
}

func sortCandidates(cs []CandidateView) {
	rank := func(sec Section) int { return slices.Index(Sections, sec) }
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if ra, rb := rank(a.Section), rank(b.Section); ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Title), strings.ToLower(b.Title); la != lb {
			return la < lb
		}
		return a.SourceKey < b.SourceKey
	})
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// cleanText trims a person's text and refuses one that looks like a credential.
func cleanText(s string, max int, what string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("%w: %s too long", ErrInvalid, what)
	}
	if LooksSecret(s) {
		return "", fmt.Errorf("%w: %s", ErrSecret, what)
	}
	return s, nil
}

func manualFields(in []Field) ([]Field, error) {
	out := make([]Field, 0, len(in))
	for _, f := range in {
		if !slices.Contains(ManualFieldKeys, f.Key) {
			return nil, fmt.Errorf("%w: field %s", ErrInvalid, f.Key)
		}
		v, err := cleanText(f.Value, maxFieldLen, f.Key)
		if err != nil {
			return nil, err
		}
		if v != "" {
			out = append(out, Field{Key: f.Key, Value: v})
		}
	}
	return cleanFields(out), nil
}

// AddItem marks a register row (or adds a manual entry) for the caller's binder. Marking a row
// already marked returns the existing item.
func (s *Service) AddItem(ctx context.Context, sc scope.Scope, in ItemInput) (Item, error) {
	note, err := cleanText(in.Note, 2000, "note")
	if err != nil {
		return Item{}, err
	}
	loc, err := cleanText(in.Location, 300, "location")
	if err != nil {
		return Item{}, err
	}
	it := Item{Note: note, Location: loc, AsOf: s.now()}
	switch {
	case in.Manual != nil && in.SourceKey == "":
		m := in.Manual
		if !m.Section.Valid() {
			return Item{}, fmt.Errorf("%w: section", ErrInvalid)
		}
		if it.Title, err = cleanText(m.Title, 200, "title"); err != nil {
			return Item{}, err
		}
		if it.Title == "" {
			return Item{}, fmt.Errorf("%w: title", ErrInvalid)
		}
		if it.Fields, err = manualFields(m.Fields); err != nil {
			return Item{}, err
		}
		it.Section, it.Manual, it.SourceKey = m.Section, true, SourceKey(PrefixManual, uuid.NewString())
	case in.Manual == nil && in.SourceKey != "":
		if !validSourceKey(in.SourceKey) || keyPrefix(in.SourceKey) == PrefixManual {
			return Item{}, fmt.Errorf("%w: source", ErrInvalid)
		}
		cands, _ := s.gather(ctx, sc)
		c, ok := cands[in.SourceKey]
		if !ok {
			// Not visible to the caller (another member's private row) or gone: nothing to mark.
			return Item{}, ErrNotFound
		}
		it.SourceKey, it.Section, it.Title, it.Fields = c.SourceKey, c.Section, c.Title, c.Fields
		it.Foreign = c.OwnerID != sc.UserID
	default:
		return Item{}, fmt.Errorf("%w: source or manual entry", ErrInvalid)
	}
	var id uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, _, err := getSettings(ctx, tx, false)
		if err != nil {
			return err
		}
		it.Visibility = st.target()
		var created bool
		if id, created, err = insertItem(ctx, tx, sc, it); err != nil || !created {
			return err
		}
		return s.changed(ctx, tx, sc, st, "user")
	})
	if err != nil {
		return Item{}, err
	}
	return s.item(ctx, sc, id)
}

func (s *Service) item(ctx context.Context, sc scope.Scope, id uuid.UUID) (Item, error) {
	var it Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		it, err = getItem(ctx, tx, sc.UserID, id, false)
		return err
	})
	return it, err
}

// UpdateItem changes the owner's note and location, and a manual item's title, section and fields.
// The spouse cannot change it (403).
func (s *Service) UpdateItem(ctx context.Context, sc scope.Scope, id uuid.UUID, p ItemPatch) (Item, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, sc.UserID, id, true)
		if err != nil {
			return err
		}
		if !it.Mine {
			return ErrForbidden
		}
		if p.Note != nil {
			if it.Note, err = cleanText(*p.Note, 2000, "note"); err != nil {
				return err
			}
		}
		if p.Location != nil {
			if it.Location, err = cleanText(*p.Location, 300, "location"); err != nil {
				return err
			}
		}
		if (p.Title != nil || p.Section != nil || p.Fields != nil) && !it.Manual {
			return fmt.Errorf("%w: only a manual entry's title, section and fields can be edited", ErrInvalid)
		}
		if p.Title != nil {
			if it.Title, err = cleanText(*p.Title, 200, "title"); err != nil {
				return err
			}
			if it.Title == "" {
				return fmt.Errorf("%w: title", ErrInvalid)
			}
		}
		if p.Section != nil {
			if !p.Section.Valid() {
				return fmt.Errorf("%w: section", ErrInvalid)
			}
			it.Section = *p.Section
		}
		if p.Fields != nil {
			if it.Fields, err = manualFields(*p.Fields); err != nil {
				return err
			}
		}
		if it.Manual {
			it.AsOf = s.now()
		}
		if err := updateItem(ctx, tx, it); err != nil {
			return err
		}
		st, _, err := getSettings(ctx, tx, false)
		if err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, st, "user")
	})
	if err != nil {
		return Item{}, err
	}
	return s.item(ctx, sc, id)
}

// DeleteItem takes an item out of the caller's binder (the register row is untouched).
func (s *Service) DeleteItem(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, sc.UserID, id, true)
		if err != nil {
			return err
		}
		if !it.Mine {
			return ErrForbidden
		}
		if _, err := deleteItem(ctx, tx, id); err != nil {
			return err
		}
		st, _, err := getSettings(ctx, tx, false)
		if err != nil {
			return err
		}
		// Published with the visibility the item had: the spouse's page drops it too.
		return s.publish(ctx, tx, sc, KindUpdated, SubjectBinder, sc.UserID, mostOpen(st.target(), it.Visibility), "user")
	})
}

func mostOpen(a, b scope.Visibility) scope.Visibility {
	if a == scope.Household || b == scope.Household {
		return scope.Household
	}
	return scope.Private
}

// The recipients of a fired switch (ADR 0008 §6a). The release makes the member's marked items
// household-visible, so its audience is every other adult of the household, and the release to-do
// goes to each of them. A smaller list needs hiding from some members (H6's restrictive policy),
// which this release does not have: it is refused, with the reason. In a household of more than
// two adults (a flatmate, an adult child) arming the switch asks the member to confirm the list.
var (
	// ErrSubsetRecipients refuses recipients that leave some other adult out.
	ErrSubsetRecipients = fmt.Errorf("%w: the binder opens to every other adult of the household; "+
		"leaving some of them out needs hiding from some members, which is not available yet", ErrInvalid)
	// ErrConfirmRecipients asks the member of a household of more than two adults to confirm the
	// recipients before arming the switch.
	ErrConfirmRecipients = fmt.Errorf("%w: confirm who receives the binder: every other adult of the household", ErrInvalid)
	// ErrNoRecipients refuses to arm the switch of a member who is alone in the household.
	ErrNoRecipients = fmt.Errorf("%w: nobody else is in the household to receive the binder", ErrInvalid)
)

// SwitchInput arms or disarms the dead-man switch.
type SwitchInput struct {
	// DeadmanDays: nil switches it off.
	DeadmanDays *int
	// Recipients are whom the member names (nil: every other adult); they must be every other
	// adult (ErrSubsetRecipients).
	Recipients []uuid.UUID
	// ConfirmRecipients is the member's confirmation of the recipients, which a household of more
	// than two adults needs to arm the switch (ErrConfirmRecipients).
	ConfirmRecipients bool
}

// checkRecipients checks in against the other members of the caller's household and answers the
// recipients a fired switch would have.
func checkRecipients(in SwitchInput, others []Member) ([]Member, error) {
	if in.DeadmanDays == nil {
		return others, nil
	}
	if len(others) == 0 {
		return nil, ErrNoRecipients
	}
	if in.Recipients != nil {
		named := map[uuid.UUID]bool{}
		for _, id := range in.Recipients {
			if !slices.ContainsFunc(others, func(m Member) bool { return m.ID == id }) {
				return nil, fmt.Errorf("%w: a recipient is not another member of the household", ErrInvalid)
			}
			named[id] = true
		}
		if len(named) < len(others) {
			return nil, ErrSubsetRecipients
		}
	}
	if len(others) > 1 && !in.ConfirmRecipients {
		return nil, ErrConfirmRecipients
	}
	return others, nil
}

// SaveSettings switches the dead-man switch (nil: off) for every other adult. The app asks the
// member of a household of more than two adults to confirm them before it calls (the request has
// no recipient list yet), so this path counts as confirmed; SaveSwitch is the rule in full.
func (s *Service) SaveSettings(ctx context.Context, sc scope.Scope, deadmanDays *int) (Settings, error) {
	return s.SaveSwitch(ctx, sc, SwitchInput{DeadmanDays: deadmanDays, ConfirmRecipients: true})
}

// SaveSwitch switches the dead-man switch, its recipients checked (checkRecipients). Saving counts
// as presence: the owner is here.
func (s *Service) SaveSwitch(ctx context.Context, sc scope.Scope, in SwitchInput) (Settings, error) {
	deadmanDays := in.DeadmanDays
	if !validDeadman(deadmanDays) {
		return Settings{}, fmt.Errorf("%w: dead-man days must be 7..365", ErrInvalid)
	}
	if deadmanDays != nil {
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			others, err := otherMembers(ctx, tx)
			if err != nil {
				return err
			}
			_, err = checkRecipients(in, others)
			return err
		}); err != nil {
			return Settings{}, err
		}
	}
	if err := s.Presence(ctx, sc); err != nil {
		return Settings{}, err
	}
	var st Settings
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st, err = ensureSettings(ctx, tx, sc); err != nil {
			return err
		}
		before := st.target()
		st.DeadmanDays = deadmanDays
		now := s.now()
		st.LastSeenAt = &now
		if deadmanDays == nil {
			st.ReleasedAt = nil
		}
		if err := saveSettings(ctx, tx, st); err != nil {
			return err
		}
		if _, err := applyVisibility(ctx, tx, st.target()); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, SubjectBinder, sc.UserID, mostOpen(before, st.target()), "user")
	})
	return st, err
}

// presenceEvery throttles presence writes.
const presenceEvery = 5 * time.Minute

// Presence records that the member opened or used the app. It closes a pending dead-man warning and,
// when the switch had fired, locks the member's items again and tells the other member.
func (s *Service) Presence(ctx context.Context, sc scope.Scope) error {
	now := s.now()
	var closeWarn string
	var relocked *time.Time
	var locale, spouses string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, found, err := getSettings(ctx, tx, false)
		if err != nil {
			return err
		}
		if found && st.LastSeenAt != nil && now.Sub(*st.LastSeenAt) < presenceEvery && st.ReleasedAt == nil && st.WarnKey == "" {
			return nil
		}
		if st, err = ensureSettings(ctx, tx, sc); err != nil {
			return err
		}
		st.LastSeenAt = &now
		closeWarn, st.WarnKey = st.WarnKey, ""
		if st.ReleasedAt != nil {
			relocked = st.ReleasedAt
			st.ReleasedAt = nil
			releaseID, err := endRelease(ctx, tx, now)
			if err != nil {
				return err
			}
			if _, err := applyVisibility(ctx, tx, st.target()); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, sc, KindRelocked, SubjectRelease, releaseID, scope.Household, "user"); err != nil {
				return err
			}
			ms, err := otherMembers(ctx, tx)
			if err != nil {
				return err
			}
			names := make([]string, 0, len(ms))
			for _, m := range ms {
				names = append(names, m.Name)
				if _, err := s.jobs.InsertTx(ctx, tx, NoticeArgs{ScopedArgs: scopedFor(m.ID, sc.HouseholdID), Owner: sc.UserID,
					Event: noticeRelocked, ReleasedAt: *relocked}, nil); err != nil {
					return err
				}
			}
			spouses = strings.Join(names, ", ")
			if _, locale, err = self(ctx, tx); err != nil {
				return err
			}
		}
		return saveSettings(ctx, tx, st)
	})
	if err != nil {
		return err
	}
	if closeWarn != "" {
		if _, err := s.tasks.CloseTask(ctx, sc, closeWarn); err != nil {
			s.logger.WarnContext(ctx, "emergency: closing the dead-man warning failed", "err", err)
		}
	}
	if relocked != nil {
		title, notes := returnedText(locale, spouses, s.localDay(*relocked))
		today := s.today()
		if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &today,
			SourceKind: SubjectBinder, SourceID: sc.UserID,
			DedupeKey: "emergency.returned:" + relocked.UTC().Format("20060102T150405")}); err != nil {
			s.logger.WarnContext(ctx, "emergency: the return to-do failed", "err", err)
		}
	}
	return nil
}

// RefreshResult counts what a refresh did: snapshots whose content changed, rows gone. An unchanged
// snapshot only has its as_of moved (at most daily) and publishes nothing.
type RefreshResult struct {
	Updated, Gone int
}

// Refresh rereads the caller's marked register rows: snapshots follow the registers, a row the
// registers no longer list is marked gone (its last snapshot stays). Manual items are untouched.
func (s *Service) Refresh(ctx context.Context, sc scope.Scope, origin string) (RefreshResult, error) {
	var res RefreshResult
	var own []Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		own, err = listItems(ctx, tx, sc.UserID, true)
		return err
	})
	if err != nil || !slices.ContainsFunc(own, func(it Item) bool { return !it.Manual }) {
		return res, err
	}
	cands, failed := s.gather(ctx, sc)
	now := s.now()
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range own {
			if it.Manual || failed[keyPrefix(it.SourceKey)] {
				continue
			}
			cur, err := getItem(ctx, tx, sc.UserID, it.ID, true)
			if err != nil {
				if err == ErrNotFound {
					continue // deleted meanwhile
				}
				return err
			}
			c, ok := cands[it.SourceKey]
			if !ok && cur.Foreign {
				// The other member's row is gone or private again: their data leaves this binder.
				if _, err := deleteItem(ctx, tx, cur.ID); err != nil {
					return err
				}
				res.Gone++
				continue
			}
			if !ok {
				if !cur.Gone {
					cur.Gone = true
					res.Gone++
					if err := updateItem(ctx, tx, cur); err != nil {
						return err
					}
				}
				continue
			}
			foreign := c.OwnerID != sc.UserID
			same := !cur.Gone && cur.Title == c.Title && cur.Section == c.Section && slices.Equal(cur.Fields, c.Fields) &&
				cur.Foreign == foreign
			if same && now.Sub(cur.AsOf) < 24*time.Hour {
				continue
			}
			cur.Gone, cur.Title, cur.Section, cur.Fields, cur.AsOf, cur.Foreign = false, c.Title, c.Section, c.Fields, now, foreign
			if err := updateItem(ctx, tx, cur); err != nil {
				return err
			}
			if !same {
				res.Updated++
			}
		}
		if res.Updated+res.Gone == 0 {
			return nil
		}
		st, _, err := getSettings(ctx, tx, false)
		if err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, st, origin)
	})
	return res, err
}

// Review records the yearly review: snapshots are refreshed, the review to-do closes and the next one
// is due a year from today.
func (s *Service) Review(ctx context.Context, sc scope.Scope) (Settings, error) {
	if _, err := s.Refresh(ctx, sc, "user"); err != nil {
		return Settings{}, err
	}
	var st Settings
	var key string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st, err = ensureSettings(ctx, tx, sc); err != nil {
			return err
		}
		today := s.today()
		st.ReviewedOn, key, st.ReviewKey = &today, st.ReviewKey, ""
		now := s.now()
		st.LastSeenAt = &now
		if err := saveSettings(ctx, tx, st); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc, st, "user")
	})
	if err == nil && key != "" {
		if _, cerr := s.tasks.CloseTask(ctx, sc, key); cerr != nil {
			s.logger.WarnContext(ctx, "emergency: closing the review to-do failed", "err", cerr)
		}
	}
	return st, err
}

// reviewDue is the yearly review's due day: a year after the last review (or the first marked
// item); a cycle more than eleven months overdue rolls to the next year, so a to-do ticked off in
// «Дела» without pressing «Проверено» still comes back a year later.
func reviewDue(st Settings, firstItem time.Time, localDay func(time.Time) time.Time, today time.Time) time.Time {
	anchor := localDay(firstItem)
	if st.ReviewedOn != nil {
		anchor = *st.ReviewedOn
	}
	due := anchor.AddDate(1, 0, 0)
	for today.After(due.AddDate(0, 11, 0)) {
		due = due.AddDate(1, 0, 0)
	}
	return due
}

// reviewLead opens the review to-do two weeks before it is due.
const reviewLead = 14
