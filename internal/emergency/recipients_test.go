package emergency

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// recipientsFixture is newFixture over a household of adults (ADR 0008 §6a).
func recipientsFixture(t *testing.T, adults int) (*fixture, dbtest.HouseholdN) {
	t.Helper()
	f := newFixture(t, at("2026-03-01"))
	h := f.db.SeedHouseholdN(t, adults, 0)
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: f.db, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs,
		Sources: []Source{f.accounts}, Tasks: f.tasks, Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f, h
}

// Three adults: arming asks for the confirmation of every other adult, a subset is refused with its reason,
// and the release opens the binder to both other adults, each with their notice.
func TestReleaseToEveryOtherAdult(t *testing.T) {
	ctx := context.Background()
	f, h := recipientsFixture(t, 3)
	a, b, c := h.Adults[0], h.Adults[1], h.Adults[2]
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Girokonto", false))
	if _, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:a1"}); err != nil {
		t.Fatal(err)
	}
	if o := overview(t, f, a); !o.ConfirmRecipients || len(o.Partners) != 2 {
		t.Fatalf("overview %+v", o)
	}
	days := ptr(14)
	if _, err := f.svc.SaveSwitch(ctx, a, SwitchInput{DeadmanDays: days}); !errors.Is(err, ErrConfirmRecipients) {
		t.Fatalf("unconfirmed: %v", err)
	}
	if _, err := f.svc.SaveSwitch(ctx, a, SwitchInput{DeadmanDays: days, Recipients: []uuid.UUID{b.UserID}, ConfirmRecipients: true}); !errors.Is(err, ErrSubsetRecipients) ||
		!strings.Contains(err.Error(), "not available yet") {
		t.Fatalf("a subset: %v", err)
	}
	if _, err := f.svc.SaveSwitch(ctx, a, SwitchInput{DeadmanDays: days, Recipients: []uuid.UUID{b.UserID, uuid.New()}, ConfirmRecipients: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a stranger: %v", err)
	}
	if st, _, _ := getSettingsOf(t, f, a); st.Armed() {
		t.Fatal("a refused arming armed the switch")
	}
	st, err := f.svc.SaveSwitch(ctx, a, SwitchInput{DeadmanDays: days, Recipients: []uuid.UUID{c.UserID, b.UserID}, ConfirmRecipients: true})
	if err != nil || !st.Armed() {
		t.Fatalf("arm: %+v %v", st, err)
	}
	f.clock.Advance(15 * 24 * time.Hour)
	if res, err := f.svc.Check(ctx, a); err != nil || !res.Released {
		t.Fatalf("release: %+v %v", res, err)
	}
	for _, other := range []scope.Scope{b, c} {
		if o := overview(t, f, other); len(o.Items) != 1 || len(o.Releases) != 1 {
			t.Fatalf("%s sees %+v", other.UserID, o)
		}
	}
	var got []uuid.UUID
	for _, n := range f.jobs.notices() {
		if n.Event == noticeReleased {
			got = append(got, n.UserID)
		}
	}
	if len(got) != 2 || !slices.Contains(got, b.UserID) || !slices.Contains(got, c.UserID) {
		t.Fatalf("notices to %v", got)
	}
	// Switching off needs no confirmation.
	if _, err := f.svc.SaveSwitch(ctx, a, SwitchInput{}); err != nil {
		t.Fatal(err)
	}
}

// Two adults: the other one is the recipient without a confirmation (the existing households' case); alone
// in the household, the switch has nobody to open to.
func TestRecipientsOfSmallHouseholds(t *testing.T) {
	ctx := context.Background()
	f, h := recipientsFixture(t, 2)
	if o := overview(t, f, h.Adults[0]); o.ConfirmRecipients {
		t.Fatal("two adults asked to confirm")
	}
	if _, err := f.svc.SaveSwitch(ctx, h.Adults[0], SwitchInput{DeadmanDays: ptr(30)}); err != nil {
		t.Fatal(err)
	}
	f1, one := recipientsFixture(t, 1)
	if _, err := f1.svc.SaveSettings(ctx, one.Owner(), ptr(30)); !errors.Is(err, ErrNoRecipients) {
		t.Fatalf("alone: %v", err)
	}
}

func getSettingsOf(t *testing.T, f *fixture, s scope.Scope) (Settings, bool, error) {
	t.Helper()
	var st Settings
	var found bool
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		st, found, err = getSettings(context.Background(), tx, false)
		return err
	})
	return st, found, err
}
