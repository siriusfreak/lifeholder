package calendar

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	calendarv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/calendar/v1"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The sets hold exactly the values the closed CHECKs listed before F5.
func TestVocabularyIsTodaysSources(t *testing.T) {
	reg := vocabtest.Registry(t, vocabtest.Owner("calendar", &Module{}))
	keys := func(set string) []string {
		var out []string
		for _, e := range reg.Keys(set) {
			out = append(out, e.Key)
		}
		return out
	}
	for set, want := range map[string][]string{
		SetEvidenceSource: {"hibob", "mail"},
		SetEvidenceOrigin: {"file", "ics", "mail"},
		SetDaySource:      {"calendar", "default", "hibob", "mail", "rule", "user"},
	} {
		if got := keys(set); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", set, got, want)
		}
	}
}

// A time-off plugin's source and origin are stored once registered; before that the write paths
// refuse them with the vocabulary's error. The database checks the shape only.
func TestWorkdayVocabularyWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	row := Evidence{Source: "personio", Origin: "api", Ref: "leave-1", Kind: KindVacation,
		From: time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)}
	if err := f.svc.checkEvidence("api", []Evidence{row}); !errors.Is(err, vocab.ErrUnknown) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered origin: %v", err)
	}
	if err := f.svc.checkEvidence(OriginICS, []Evidence{row}); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered source: %v", err)
	}
	if err := f.svc.checkDays([]Day{{Source: "personio"}}, nil); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered day source: %v", err)
	}
	if _, err := f.svc.applyLeavesInScope(ctx, f, "api"); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("leaves of an unregistered origin: %v", err)
	}
	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocabtest.Owner("calendar", &Module{}),
		vocab.Declared{Unit: "personio", Entries: append(vocab.Values(SetEvidenceSource, "personio"),
			append(vocab.Values(SetEvidenceOrigin, "api"), vocab.Values(SetDaySource, "personio")...)...)}))
	if err := f.svc.checkEvidence("api", []Evidence{row}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.checkDays([]Day{{Source: "personio"}, {Source: SourceRule}, {}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.applyLeavesInScope(ctx, f, "api"); err != nil {
		t.Fatal(err)
	}
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error { return upsertEvidence(ctx, tx, f.hh.A, row) })
	if err != nil {
		t.Fatalf("a plugin's evidence row: %v", err)
	}
	f.db.MustExec(t, f.hh.A, `INSERT INTO workday_log (owner_id, household_id, day, kind, source)
		VALUES ($1, $2, '2026-03-02', 'vacation', 'personio')`, f.hh.A.UserID, f.hh.A.HouseholdID)

	// The plugin is left out later (LIFEHOLDER_DISABLE): its stored rows still decide days, and the
	// log still fills; a source no stored row carries is still refused.
	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocabtest.Owner("calendar", &Module{})))
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if err := f.svc.checkDays([]Day{{Source: "personio"}, {Source: "personio"}}, storedEvidenceSource(ctx, tx)); err != nil {
			t.Errorf("a left-out plugin's stored source: %v", err)
		}
		if err := f.svc.checkDays([]Day{{Source: "nosuch"}}, storedEvidenceSource(ctx, tx)); !errors.Is(err, vocab.ErrUnknown) {
			t.Errorf("a source nothing stores: %v", err)
		}
		return f.svc.fillLog(ctx, tx, f.hh.A, true)
	}); err != nil {
		t.Fatalf("the log after the plugin is left out: %v", err)
	}
	// B's rows are not A's: the stored check reads only the caller's evidence (RLS).
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		if err := f.svc.checkDays([]Day{{Source: "personio"}}, storedEvidenceSource(ctx, tx)); !errors.Is(err, vocab.ErrUnknown) {
			t.Errorf("another member's stored source: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// applyLeavesInScope stores one HiBob leave of origin in A's scope.
func (s *Service) applyLeavesInScope(ctx context.Context, f *fixture, origin string) (bool, error) {
	var changed bool
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var err error
		changed, err = s.applyLeaves(ctx, tx, f.hh.A, origin, SourceHiBob, []Leave{{Ref: "hb-1", Kind: KindVacation,
			From: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)}}, false)
		return err
	})
	return changed, err
}

func TestSourceKeysInAnswers(t *testing.T) {
	core, plugin := dayToProto(Day{Source: SourceHiBob}), dayToProto(Day{Source: "personio"})
	if core.GetSource() != calendarv1.DaySource_DAY_SOURCE_HIBOB || core.GetSourceKey() != "hibob" {
		t.Errorf("core day: %v %q", core.GetSource(), core.GetSourceKey())
	}
	if plugin.GetSource() != calendarv1.DaySource_DAY_SOURCE_UNSPECIFIED || plugin.GetSourceKey() != "personio" {
		t.Errorf("plugin day: %v %q", plugin.GetSource(), plugin.GetSourceKey())
	}
	ev := sourcesToProto(Sources{Evidence: []Evidence{{Source: "personio", Origin: "api"}, {Source: SourceMail, Origin: OriginMail}}}).GetEvidence()
	if ev[0].GetSource() != calendarv1.EvidenceSource_EVIDENCE_SOURCE_UNSPECIFIED || ev[0].GetSourceKey() != "personio" ||
		ev[0].GetOriginKey() != "api" || ev[1].GetSourceKey() != "mail" || ev[1].GetOriginKey() != "mail" ||
		ev[1].GetOrigin() != calendarv1.EvidenceOrigin_EVIDENCE_ORIGIN_MAIL {
		t.Errorf("evidence: %v", ev)
	}
}
