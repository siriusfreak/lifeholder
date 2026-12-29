package server

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

const householdUsage = `usage: lifeholder household create --country <cc> --owner <email> [--name <name>] [--region <code>]
                              [--timezone <zone>] [--currency <ccy>] [--locale <tag>] [--owner-name <name>] [--days <n>]
       lifeholder household reinvite --owner <email> [--days <n>]`

// runHouseholdCommand is `lifeholder household create|reinvite` (ADR 0008 §8): the operator's commands for
// further households of an installation. create writes a household of the given country with an owner-role
// login for --owner and that owner's invite; the first sign-in of the address, verified by the provider, binds
// it, as every invite binds (identity.Service.AcceptInvite). reinvite gives such an owner who never signed in a
// fresh invite. Both print the invite link (PUBLIC_ORIGIN + /invite/<token>, the token shown once).
//
// They use DATABASE_URL (the household's own rows, under RLS) and SYSTEM_DATABASE_URL (the household and the
// login, before any scope exists) on a database the server of this release has migrated, and load no other
// configuration. create refuses a country that would stop the next start: with LIFEHOLDER_PACKS unset the
// installation enables the packs of its households' countries, and one country per installation is the rule
// unless LIFEHOLDER_MULTI_COUNTRY=1 (owner decision 2).
func runHouseholdCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 || args[0] != "household" {
		return 0, false
	}
	if len(args) < 2 || (args[1] != "create" && args[1] != "reinvite") {
		fmt.Fprintln(stderr, householdUsage)
		return 2, true
	}
	fs := flag.NewFlagSet("household "+args[1], flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, householdUsage)
		fs.PrintDefaults()
	}
	var in identity.NewHousehold
	owner := fs.String("owner", "", "the e-mail address the household's owner signs in with (verified by the sign-in provider)")
	days := fs.Int("days", identity.DefaultInviteDays, fmt.Sprintf("days the owner's invite stays open (1-%d)", identity.MaxInviteDays))
	if args[1] == "create" {
		fs.StringVar(&in.Country, "country", "", "ISO 3166-1 alpha-2 code of the household's country (DE)")
		fs.StringVar(&in.Name, "name", "Household", "the household's name")
		fs.StringVar(&in.Region, "region", "", "ISO 3166-2 code of its region; default: the country pack's")
		fs.StringVar(&in.Timezone, "timezone", "", "IANA time zone; default: the country pack's")
		fs.StringVar(&in.Currency, "currency", "", "ISO 4217 currency; default: the country pack's, else EUR")
		fs.StringVar(&in.Locale, "locale", "", "the household's default language (en, ru); default: the installation's")
		fs.StringVar(&in.OwnerName, "owner-name", "", "the owner's name until they sign in")
	}
	if err := fs.Parse(args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, true
		}
		return 2, true
	}
	if fs.NArg() != 0 || *owner == "" || (args[1] == "create" && in.Country == "") {
		fmt.Fprintln(stderr, householdUsage)
		return 2, true
	}
	in.OwnerEmail, in.Days = *owner, *days
	if err := householdCommand(ctx, args[1], in, getenv, stdout); err != nil {
		fmt.Fprintln(stderr, "household "+args[1]+":", err)
		return 1, true
	}
	return 0, true
}

func householdCommand(ctx context.Context, cmd string, in identity.NewHousehold, getenv func(string) string, stdout io.Writer) error {
	appDSN, systemDSN := getenv("DATABASE_URL"), getenv("SYSTEM_DATABASE_URL")
	if appDSN == "" || systemDSN == "" {
		return errors.New("DATABASE_URL and SYSTEM_DATABASE_URL must be set")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pools, err := db.Open(ctx, appDSN, systemDSN, logger, db.Options{AppMaxConns: 2, SystemMaxConns: 2})
	if err != nil {
		return err
	}
	defer pools.Close()
	if err := invitesMigrated(ctx, pools); err != nil {
		return err
	}
	defaults, err := identity.LoadDefaults(getenv)
	if err != nil {
		return err
	}
	if err := configureLocales(getenv); err != nil {
		return err
	}
	svc := identity.NewService(pools, identity.Config{Defaults: defaults}, clock.System{}, logger)
	var out identity.CreatedHousehold
	if cmd == "reinvite" {
		if out, err = svc.ReinviteOwner(ctx, in.OwnerEmail, in.Days); errors.Is(err, identity.ErrNotFound) {
			return errors.New("no owner login of that address waits for its first sign-in")
		}
	} else {
		var warn string
		if in, warn, err = packDefaults(ctx, pools, getenv, in); err != nil {
			return err
		}
		if warn != "" {
			fmt.Fprintln(stdout, "warning:", warn)
		}
		out, err = svc.CreateHousehold(ctx, in)
	}
	if err != nil {
		return err
	}
	if cmd == "create" {
		fmt.Fprintf(stdout, "household created: %s (%s, %s)\n", out.Household, strings.TrimSpace(in.Name), strings.ToUpper(in.Country))
	}
	fmt.Fprintf(stdout, "owner: %s signs in with this address; the sign-in provider must report it verified\n",
		strings.ToLower(strings.TrimSpace(in.OwnerEmail)))
	fmt.Fprintf(stdout, "invite: %s/invite/%s (open until %s; shown once)\n", strings.TrimRight(getenv("PUBLIC_ORIGIN"), "/"),
		out.Token, out.Invite.ExpiresAt.UTC().Format(time.RFC3339))
	return nil
}

// invitesMigrated refuses a database the server of this release has not migrated yet.
func invitesMigrated(ctx context.Context, d db.DB) error {
	var ok bool
	if err := d.AsSystem(ctx, "household command: is the schema migrated", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT to_regclass('public.household_invites') IS NOT NULL`).Scan(&ok)
	}); err != nil {
		return err
	}
	if !ok {
		return errors.New("the database is not migrated to this release: start the server of this release once first")
	}
	return nil
}

// packDefaults checks that a household of in.Country keeps the next start working (the packs the
// installation would enable then) and fills the settings left empty from the country's compiled pack. warn
// names a country that no compiled pack serves (its household runs on the country-neutral defaults).
func packDefaults(ctx context.Context, d db.DB, getenv func(string) string, in identity.NewHousehold) (identity.NewHousehold, string, error) {
	in.Country = strings.ToUpper(strings.TrimSpace(in.Country))
	cfg, err := pack.LoadConfig(getenv)
	if err != nil {
		return in, "", err
	}
	countries, err := pack.HouseholdCountries(ctx, d)
	if err != nil {
		return in, "", err
	}
	sel, err := pack.Select(cfg, append(countries, in.Country), "")
	if err != nil {
		return in, "", fmt.Errorf("a household of %s would stop the next start: %w", in.Country, err)
	}
	if slices.Contains(sel.Unserved, in.Country) {
		return in, fmt.Sprintf("no enabled country pack serves %s: the household runs on the country-neutral defaults", in.Country), nil
	}
	for _, m := range pack.Compiled() {
		if m.Country != in.Country {
			continue
		}
		in.Region = firstSet(in.Region, m.Defaults.Region)
		in.Timezone = firstSet(in.Timezone, m.Defaults.TimeZone)
		in.Currency = firstSet(in.Currency, m.Defaults.Currency)
	}
	return in, "", nil
}

// firstSet is a unless it is blank, else b.
func firstSet(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// identityPlanner is identity's Planner over the decision engine, which exists only once the modules'
// actions are collected (get is a Lazy of the port newApp publishes): nil before.
func identityPlanner(get func() (*actions.Proposals, bool)) func() identity.Planner {
	return func() identity.Planner {
		p, ok := get()
		if !ok || p == nil {
			return nil
		}
		return p
	}
}
