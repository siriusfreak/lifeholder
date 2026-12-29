package emergency

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckResult says what one member's run did.
type CheckResult struct {
	Refresh  RefreshResult
	Warned   bool
	Released bool
	Review   bool
}

func warnKeyFor(lastSeen time.Time) string {
	return "emergency.deadman_warn:" + lastSeen.UTC().Format("20060102T150405")
}

// Check is one member's run (in their scope): refresh the snapshots, then the dead-man switch (warn
// the owner, then release), then the yearly review to-do.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	var err error
	if res.Refresh, err = s.Refresh(ctx, sc, "system"); err != nil {
		return res, err
	}
	if res.Warned, res.Released, err = s.deadman(ctx, sc); err != nil {
		return res, err
	}
	res.Review, err = s.reviewTask(ctx, sc)
	return res, err
}

// deadman warns the owner a few days before the switch fires and fires it when they stayed away the
// whole period. Nothing happens without marked items (there is nothing to open, and the spouse need
// not learn that the member was away).
func (s *Service) deadman(ctx context.Context, sc scope.Scope) (warned, released bool, err error) {
	now := s.now()
	var warn *tasksport.NewTask
	var warnKey string
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, found, err := getSettings(ctx, tx, true)
		if err != nil || !found || !st.Armed() || st.LastSeenAt == nil {
			return err
		}
		n, _, err := countOwnItems(ctx, tx)
		if err != nil || n == 0 {
			return err
		}
		releaseAt, warnAt := *st.ReleaseAt(), *st.WarnAt()
		ms, err := otherMembers(ctx, tx)
		if err != nil {
			return err
		}
		if !now.Before(releaseAt) {
			st.ReleasedAt = &now
			if err := saveSettings(ctx, tx, st); err != nil {
				return err
			}
			id, err := openRelease(ctx, tx, sc, now, *st.LastSeenAt, *st.DeadmanDays)
			if err != nil {
				return err
			}
			if _, err := applyVisibility(ctx, tx, scope.Household); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, sc, KindReleased, SubjectRelease, id, scope.Household, "system"); err != nil {
				return err
			}
			for _, m := range ms {
				if _, err := s.jobs.InsertTx(ctx, tx, NoticeArgs{ScopedArgs: scopedFor(m.ID, sc.HouseholdID), Owner: sc.UserID,
					Event: noticeReleased, ReleasedAt: now}, nil); err != nil {
					return err
				}
			}
			released = true
			return nil
		}
		warnKey = warnKeyFor(*st.LastSeenAt)
		if now.Before(warnAt) || st.WarnKey == warnKey {
			return nil
		}
		_, locale, err := self(ctx, tx)
		if err != nil {
			return err
		}
		names := make([]string, 0, len(ms))
		for _, m := range ms {
			names = append(names, m.Name)
		}
		day := s.localDay(releaseAt)
		title, notes := warnText(locale, strings.Join(names, ", "), day, *st.DeadmanDays)
		warn = &tasksport.NewTask{Title: title, Notes: notes, Due: &day, SourceKind: SubjectBinder, SourceID: sc.UserID,
			DedupeKey: warnKey}
		st.WarnKey = warnKey
		return saveSettings(ctx, tx, st)
	})
	if err != nil || warn == nil {
		return false, released, err
	}
	if _, _, err := s.tasks.CreateTask(ctx, sc, *warn); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// reviewTask opens the yearly review to-do two weeks before it is due (one per cycle).
func (s *Service) reviewTask(ctx context.Context, sc scope.Scope) (bool, error) {
	today := s.today()
	var task *tasksport.NewTask
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		n, first, err := countOwnItems(ctx, tx)
		if err != nil || n == 0 {
			return err
		}
		st, err := ensureSettings(ctx, tx, sc)
		if err != nil {
			return err
		}
		due := reviewDue(st, *first, s.localDay, today)
		key := "emergency.review:" + due.Format("2006-01-02")
		if today.Before(due.AddDate(0, 0, -reviewLead)) || st.ReviewKey == key {
			return nil
		}
		_, locale, err := self(ctx, tx)
		if err != nil {
			return err
		}
		title, notes := reviewText(locale)
		task = &tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectBinder, SourceID: sc.UserID,
			DedupeKey: key}
		st.ReviewKey = key
		return saveSettings(ctx, tx, st)
	})
	if err != nil || task == nil {
		return false, err
	}
	_, _, err = s.tasks.CreateTask(ctx, sc, *task)
	return err == nil, err
}

// Notice events.
const (
	noticeReleased = "released"
	noticeRelocked = "relocked"
)

func scopedFor(user, household uuid.UUID) jobs.ScopedArgs {
	return jobs.Scoped(scope.Scope{UserID: user, HouseholdID: household})
}

func releasedKey(owner uuid.UUID, at time.Time) string {
	return "emergency.released:" + owner.String() + ":" + at.UTC().Format("20060102T150405")
}

// Notice gives the other member (sc) the to-do that the owner's binder opened, or closes it when the
// owner came back. It names the owner and the period only: never an item, mail or anything unmarked.
func (s *Service) Notice(ctx context.Context, sc scope.Scope, owner uuid.UUID, event string, releasedAt time.Time) error {
	key := releasedKey(owner, releasedAt)
	if event == noticeRelocked {
		_, err := s.tasks.CloseTask(ctx, sc, key)
		return err
	}
	var name, locale string
	var days int
	var still bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if name, err = userName(ctx, tx, owner); err != nil {
			return err
		}
		if _, locale, err = self(ctx, tx); err != nil {
			return err
		}
		rs, err := openReleases(ctx, tx)
		for _, r := range rs {
			if r.OwnerID == owner && r.ReleasedAt.Equal(releasedAt) {
				still, days = true, r.Days
			}
		}
		return err
	})
	if err != nil || !still {
		return err // the owner came back before the job ran: nothing to say
	}
	title, notes := releasedText(locale, name, days)
	today := s.today()
	_, _, err = s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &today,
		SourceKind: SubjectBinder, SourceID: owner, DedupeKey: key})
	return err
}
