package server

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/internal/cases"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/fees"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/identity"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/mail"
	"github.com/siriusfreak/lifeholder/internal/prices"
	"github.com/siriusfreak/lifeholder/internal/retention"
	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// installUnits is identity's Units port, GetMe's enabled_modules and packs (ADR 0001 §10, ADR 0004
// §4): the modules the unit plan builds and the packs pack.Startup enabled. One process serves one
// installation of one country (owner decision 2), so every household reads the same set until
// per-household selection (K11). Packs does not read the household's own settings: identity asks
// for them while it computes those settings (the default content languages), so a household of a
// country without an enabled pack, which the start warns about, still lists the installation's.
type installUnits struct {
	plan  unitPlan
	packs *pack.Set
	// absent are the units the graph left out after the plan (nil: none).
	absent *absentUnits
}

var _ identity.Units = installUnits{}

func (u installUnits) EnabledModules(ctx context.Context, sc scope.Scope) []string {
	out := u.plan.EnabledModules(ctx, sc)
	if u.absent != nil {
		out = slices.DeleteFunc(out, u.absent.has)
	}
	return out
}

// absentUnits are the units the graph left out (host.Absent), set once the graph is built.
type absentUnits struct {
	units atomic.Pointer[map[string]bool]
}

func (a *absentUnits) set(absent []host.Absent) {
	m := make(map[string]bool, len(absent))
	for _, x := range absent {
		m[x.Unit] = true
	}
	a.units.Store(&m)
}

func (a *absentUnits) has(unit string) bool {
	m := a.units.Load()
	return m != nil && (*m)[unit]
}

func (u installUnits) Packs(context.Context, scope.Scope) []string {
	ids := u.packs.IDs()
	if ids == nil {
		ids = []string{}
	}
	return ids
}

// householdPacks is the pack resolver over the households' own settings (host.Packs, ADR 0004 §1):
// the enabled pack of the household's country, none for a country without one (logged once per
// household), the installation's only pack for a household without a country or whose settings
// cannot be read (logged).
func householdPacks(packs *pack.Set, settings identport.Settings, logger *slog.Logger) pack.Resolver {
	return packs.Household(func(ctx context.Context, sc scope.Scope) (string, error) {
		hh, err := settings.Settings(ctx, sc)
		return hh.Country, err
	}, logger)
}

// syncPackLanguages hands identity the languages of the enabled packs (identity.PackLanguages: a
// household's default content languages start with its packs', ADR 0009 §1). It writes the
// process-wide map only for a pack it does not know yet or knows otherwise, so an installation of
// the German pack, whose languages identity already has, never writes it.
func syncPackLanguages(packs *pack.Set) {
	langs := packs.Languages()
	if !slices.ContainsFunc(slices.Collect(maps.Keys(langs)), func(id string) bool {
		known, ok := identity.PackLanguages[id]
		return !ok || !slices.Equal(known, langs[id])
	}) {
		return
	}
	merged := maps.Clone(identity.PackLanguages)
	maps.Copy(merged, langs)
	identity.PackLanguages = merged
}

// installCatalogs hands the enabled packs' data catalogues to the modules that read them as the
// installation's (ADR 0004 §3, K6): finance's statement profiles, MT940 dialect, category labels,
// tax tags and booking rules, the merchant catalogue of finance, prices and subscriptions, and the
// subscription rules. With no pack they get the country-neutral ones. It runs right after
// pack.Startup, before any module is built (finance's importers take the statement profiles when
// the service is constructed); a refused entry stops the start, naming the file and the entry.
func installCatalogs(packs *pack.Set) error {
	var set *catalog.Set
	for _, p := range packs.Packs() {
		set = set.Merge(p.Catalogs())
	}
	return errors.Join(finance.UseCatalogs(set), prices.UseCatalogs(set), subscriptions.UseCatalogs(set))
}

// bindCatalogs hands the core modules that read country data without a household (K7: mail,
// documents, tasks, retention, cases, emergency, fees, shipments) the catalogues of the
// installation's pack: the only enabled pack's, none without a pack or with several (their
// country-neutral defaults). One process serves one installation of one country (owner decision
// 2); per-household selection (K11) replaces this with lookups through the household's pack.
func bindCatalogs(packs *pack.Set) error {
	var cats *catalog.Set
	if p, ok := packs.Only(); ok {
		cats = p.Catalogs()
	}
	for _, use := range []func(*catalog.Set) error{mail.UseCatalogs, documents.UseCatalogs, tasks.UseCatalogs,
		retention.UseCatalogs, cases.UseCatalogs, emergency.UseCatalogs, fees.UseCatalogs, shipments.UseCatalogs} {
		if err := use(cats); err != nil {
			return err
		}
	}
	return nil
}
