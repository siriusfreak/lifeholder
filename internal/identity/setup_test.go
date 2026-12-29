package identity

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1/identityv1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The first-run setup on real RLS (ADR 0004 §4, ADR 0008 §8): a fresh installation's owner chooses the country
// pack once, the process is asked to restart, and the next start's pack selection enables the chosen pack; a
// household from before the setup existed never sees it.

// setupPack is a manifest-only pack of a test registry.
type setupPack struct{ m pack.Manifest }

func (p setupPack) Manifest() pack.Manifest            { return p.m }
func (p setupPack) Contribute(r *pack.Registrar) error { return nil }

func setupRegistry(t *testing.T) *pack.Registry {
	t.Helper()
	r := pack.NewRegistry()
	r.Register(setupPack{pack.Manifest{ID: "de", Country: "DE", Version: "1", Regions: []pack.Region{{Code: "DE-BE", Name: "Berlin"}},
		Defaults:  pack.Defaults{Region: "DE-BE", TimeZone: "Europe/Berlin", Currency: "EUR", Locale: "de", AddressFormat: "de", FTSLanguage: "de"},
		Languages: []string{"de"}, LegalTerms: "de", Disclaimer: "pack.de.disclaimer"}})
	r.Register(setupPack{pack.Manifest{ID: "nl", Country: "NL", Version: "1", Regions: []pack.Region{{Code: "NL", Name: "Nederland"}},
		Defaults:  pack.Defaults{Region: "NL", TimeZone: "Europe/Amsterdam", Currency: "EUR", Locale: "nl", AddressFormat: "nl", FTSLanguage: "nl"},
		Languages: []string{"nl"}, LegalTerms: "nl", Disclaimer: "pack.nl.disclaimer"}})
	return r
}

// setupPacks are r's packs as the composition root hands them to identity.
func setupPacks(r *pack.Registry) []SetupPack {
	var out []SetupPack
	for _, m := range r.Compiled() {
		out = append(out, SetupPack{ID: m.ID, Country: m.Country, Region: m.Defaults.Region, Timezone: m.Defaults.TimeZone,
			Currency: m.Defaults.Currency})
	}
	return out
}

// start is one start of the process on d as the composition root runs it: the packs chosen from the
// households (and the setup's "no country pack"), then identity's seeding and fill with the setup offered.
type setupStart struct {
	svc      *Service
	enabled  []string
	restarts int
}

func startWithSetup(t *testing.T, d DB, r *pack.Registry, offer bool) *setupStart {
	t.Helper()
	ctx := context.Background()
	none, err := NoPackChosen(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pack.LoadConfig(func(k string) string {
		if k == pack.EnvPacks && none {
			return "none"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	var countries []string
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT coalesce(country, '') FROM households`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return err
			}
			countries = append(countries, c)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	sel, err := r.Select(cfg, countries, "DE")
	if err != nil {
		t.Fatal(err)
	}
	st := &setupStart{enabled: sel.IDs}
	st.svc = NewService(d, Config{Members: []string{owner, spouse}, HouseholdName: "Test"}, clock.System{}, discard,
		WithSetup(SetupConfig{Offer: offer, Packs: setupPacks(r), Enabled: sel.IDs, Restart: func() { st.restarts++ }}))
	if err := st.svc.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.svc.FillSettings(ctx); err != nil {
		t.Fatal(err)
	}
	return st
}

func signIn(t *testing.T, svc *Service, email string) scope.Scope {
	t.Helper()
	sc, err := svc.ResolveUser(context.Background(), httpx.Claims{Subject: "sub-" + email, Email: email, EmailVerified: true})
	if err != nil || !sc.Valid() {
		t.Fatalf("sign in %s: %v", email, err)
	}
	return sc
}

func TestSetupRestartEnablesTheChosenPack(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	r := setupRegistry(t)

	first := startWithSetup(t, d, r, true)
	if len(first.enabled) != 1 || first.enabled[0] != "de" {
		t.Fatalf("first start enabled %v, want the default de", first.enabled)
	}
	own, sp := signIn(t, first.svc, owner), signIn(t, first.svc, spouse)
	v, err := first.svc.GetSetup(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Pending || !v.CanComplete || len(v.Packs) != 2 || !v.Restarts || v.Country != "DE" {
		t.Fatalf("owner's setup = %+v", v)
	}
	if v, err := first.svc.GetSetup(ctx, sp); err != nil || !v.Pending || v.CanComplete {
		t.Fatalf("member's setup = %+v, %v", v, err)
	}
	if _, err := first.svc.CompleteSetup(ctx, sp, SetupChoice{Pack: "nl"}); !errors.Is(err, ErrOwnerOnly) {
		t.Fatalf("member's choice: %v, want ErrOwnerOnly", err)
	}
	var ve *ValidationError
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "fr"}); !errors.As(err, &ve) {
		t.Fatalf("an unknown pack: %v", err)
	}
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "nl", Country: "DE"}); !errors.As(err, &ve) {
		t.Fatalf("a pack with a country of its own: %v", err)
	}
	res, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "nl"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.RestartNeeded || !res.Restarting || first.restarts != 1 || res.Setup.Pending {
		t.Fatalf("choice = %+v, restarts %d", res, first.restarts)
	}
	if hh := res.Me.Household.Settings; hh.Country != "NL" || hh.Region != "NL" || hh.Timezone != "Europe/Amsterdam" {
		t.Fatalf("household after the choice = %+v", hh)
	}
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "de"}); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("a second choice: %v, want ErrSetupClosed", err)
	}

	// The restart: the next start enables the chosen pack, and the form is gone.
	next := startWithSetup(t, d, r, true)
	if len(next.enabled) != 1 || next.enabled[0] != "nl" {
		t.Fatalf("after the restart enabled %v, want nl", next.enabled)
	}
	if v, err := next.svc.GetSetup(ctx, signIn(t, next.svc, owner)); err != nil || v.Pending {
		t.Fatalf("setup after the restart = %+v, %v", v, err)
	}
}

func TestSetupWithoutACountryPack(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	r := setupRegistry(t)
	first := startWithSetup(t, d, r, true)
	own := signIn(t, first.svc, owner)
	var ve *ValidationError
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Country: "XX", Timezone: "Mars/Olympus"}); !errors.As(err, &ve) ||
		len(ve.Fields) != 2 {
		t.Fatalf("bad country and zone: %v", err)
	}
	// Germany without the German pack: the owner's choice, not the country's pack.
	res, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Country: "de", Timezone: "Europe/Berlin"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.RestartNeeded || first.restarts != 1 {
		t.Fatalf("choice = %+v", res)
	}
	if hh := res.Me.Household.Settings; hh.Country != "DE" || hh.Region != "DE" || hh.Currency != "EUR" {
		t.Fatalf("household = %+v", hh)
	}
	next := startWithSetup(t, d, r, true)
	if len(next.enabled) != 0 {
		t.Fatalf("after the restart enabled %v, want none", next.enabled)
	}
}

func TestSetupKeepingTheRunningPackNeedsNoRestart(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	first := startWithSetup(t, d, setupRegistry(t), true)
	res, err := first.svc.CompleteSetup(ctx, signIn(t, first.svc, owner), SetupChoice{Pack: "de"})
	if err != nil {
		t.Fatal(err)
	}
	if res.RestartNeeded || res.Restarting || first.restarts != 0 {
		t.Fatalf("choice = %+v, restarts %d", res, first.restarts)
	}
}

// The owner's existing installation: its household was seeded before the setup existed (or by a start that
// offered none), so a start that offers the setup asks nobody.
func TestSetupNeverAsksAnExistingHousehold(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	r := setupRegistry(t)
	old := startWithSetup(t, d, r, false)
	if v, err := old.svc.GetSetup(ctx, signIn(t, old.svc, owner)); err != nil || v.Pending {
		t.Fatalf("setup without the offer = %+v, %v", v, err)
	}
	upgraded := startWithSetup(t, d, r, true)
	own := signIn(t, upgraded.svc, owner)
	if v, err := upgraded.svc.GetSetup(ctx, own); err != nil || v.Pending {
		t.Fatalf("setup of an existing household = %+v, %v", v, err)
	}
	if _, err := upgraded.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "nl"}); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("a choice for an existing household: %v", err)
	}
	if upgraded.restarts != 0 || len(upgraded.enabled) != 1 || upgraded.enabled[0] != "de" {
		t.Fatalf("restarts %d, enabled %v", upgraded.restarts, upgraded.enabled)
	}
}

// An installation whose operator chose in the configuration later: the pending setup is not shown.
func TestSetupWithdrawnByTheOperator(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	r := setupRegistry(t)
	startWithSetup(t, d, r, true)
	later := startWithSetup(t, d, r, false)
	own := signIn(t, later.svc, owner)
	if v, err := later.svc.GetSetup(ctx, own); err != nil || v.Pending {
		t.Fatalf("setup = %+v, %v", v, err)
	}
	if _, err := later.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "nl"}); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("choice: %v", err)
	}
}

// The setup RPCs over the use cases: answers and codes.
func TestSetupRPC(t *testing.T) {
	d := dbtest.New(t)
	first := startWithSetup(t, d, setupRegistry(t), true)
	who := signIn(t, first.svc, spouse)
	srv := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(first.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(first.svc)).Register(s.Public) })

	var got identityv1.GetSetupResponse
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceGetSetupProcedure, &identityv1.GetSetupRequest{}, &got); code != http.StatusOK ||
		!got.GetSetup().GetPending() || got.GetSetup().GetCanComplete() {
		t.Fatalf("member's setup: %d %s %+v", code, reason, &got)
	}
	var done identityv1.CompleteSetupResponse
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceCompleteSetupProcedure,
		&identityv1.CompleteSetupRequest{Pack: "nl"}, &done); code != http.StatusForbidden || reason != "forbidden" {
		t.Fatalf("member's choice: %d %s", code, reason)
	}
	who = signIn(t, first.svc, owner)
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceGetSetupProcedure, &identityv1.GetSetupRequest{}, &got); code != http.StatusOK ||
		!got.GetSetup().GetCanComplete() || len(got.GetSetup().GetPacks()) != 2 || got.GetSetup().GetPacks()[1].GetTimezone() != "Europe/Amsterdam" ||
		len(got.GetSetup().GetEnabledPacks()) != 1 {
		t.Fatalf("owner's setup: %d %s %+v", code, reason, &got)
	}
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceCompleteSetupProcedure,
		&identityv1.CompleteSetupRequest{Pack: "DE"}, &done); code != http.StatusBadRequest || reason != "invalid_argument" {
		t.Fatalf("a malformed pack id: %d %s", code, reason)
	}
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceCompleteSetupProcedure,
		&identityv1.CompleteSetupRequest{Country: "NL"}, &done); code != http.StatusBadRequest || reason != "invalid_argument" {
		t.Fatalf("no pack and no zone: %d %s", code, reason)
	}
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceCompleteSetupProcedure,
		&identityv1.CompleteSetupRequest{Pack: "nl"}, &done); code != http.StatusOK || !done.GetRestarting() || !done.GetRestartNeeded() ||
		done.GetSetup().GetPending() || done.GetMe().GetHousehold().GetCountry() != "NL" {
		t.Fatalf("owner's choice: %d %s %+v", code, reason, &done)
	}
	if code, reason := rpctest.Call(t, srv, identityv1connect.IdentityServiceCompleteSetupProcedure,
		&identityv1.CompleteSetupRequest{Pack: "nl"}, &done); code != http.StatusConflict {
		t.Fatalf("a second choice: %d %s", code, reason)
	}
}

// A household the operator created before the owner chose (`lifeholder household create`): a choice the next
// start could not run with is refused, the pack of that household's country passes.
func TestSetupKeepsOtherHouseholdsRunnable(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	first := startWithSetup(t, d, setupRegistry(t), true)
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO households (name, country, region, timezone) VALUES ('Other', 'DE', 'DE-BE', 'Europe/Berlin')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	own := signIn(t, first.svc, owner)
	var ve *ValidationError
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "nl"}); !errors.As(err, &ve) || ve.Fields[0].Field != "pack" {
		t.Fatalf("a second pack: %v", err)
	}
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Country: "FR", Timezone: "Europe/Paris"}); !errors.As(err, &ve) {
		t.Fatalf("no country pack: %v", err)
	}
	if v, err := first.svc.GetSetup(ctx, own); err != nil || !v.Pending {
		t.Fatalf("a refused choice closed the setup: %+v, %v", v, err)
	}
	if res, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "de"}); err != nil || res.RestartNeeded {
		t.Fatalf("the other household's pack: %+v, %v", res, err)
	}
	// A household that waits for no choice learns nothing of the others (the system-role read comes after the
	// pending and owner checks).
	if _, err := first.svc.CompleteSetup(ctx, own, SetupChoice{Pack: "nl"}); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("a choice after the setup closed: %v", err)
	}

	multi := dbtest.New(t)
	st := startWithSetup(t, multi, setupRegistry(t), true)
	st.svc.setup.MultiCountry = true
	if err := multi.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO households (name, country, region, timezone) VALUES ('Other', 'DE', 'DE-BE', 'Europe/Berlin')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.svc.CompleteSetup(ctx, signIn(t, st.svc, owner), SetupChoice{Pack: "nl"}); err != nil {
		t.Fatalf("a second pack with LIFEHOLDER_MULTI_COUNTRY=1: %v", err)
	}
}
