package server

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/networth"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/internal/platform/verify"
	"github.com/siriusfreak/lifeholder/internal/retention"
	"github.com/siriusfreak/lifeholder/internal/settle"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// verifyUsage is `lifeholder verify -h`.
const verifyUsage = `usage:
  lifeholder verify [--at DATE] [--out FILE] [--only SECTIONS] [--household ID]
  lifeholder verify --diff A.json B.json [--allow FILE]... [--format text|json] [--strict]

The first form writes a read-only snapshot of what the application computes (ADR 0011 §3) as
canonical JSON: per household and member the tax estimates, findings and sheets, wage summaries,
invest ledger totals, retention decisions, task and deadline due dates, settle balances and
net-worth totals, the enabled units, and the migration ledgers. It reads the server's own
environment, connects read-only (every transaction is read-only on the server) and never migrates.
Exit status 1 when a section failed (the snapshot holds {"error": ...} there), also when a read path
logged a read-only refusal and went on without the write.

The second form compares two snapshots taken with the same --at. Exit status 0 when every
difference is explained by an allowlist, 1 when one is not (or, with --strict, when a rule explained
nothing), 2 on trouble. An allowlist is YAML (details: internal/platform/verify, Allowlist):

  allow:
    - path: /households/*/members/*/tax/*/findings/*/rule_id   # JSON Pointer; * one segment, ** any
      kind: changed                                            # added, removed, changed or any
      replace: {regexp: '^', with: 'de:'}                      # or from: / to: regular expressions
      reason: rule ids carry their pack prefix                 # required

`

// runVerifyCommand runs `lifeholder verify`; ok is false when args name another command.
func runVerifyCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 || args[0] != "verify" {
		return 0, false
	}
	return verifyMain(ctx, args[1:], getenv, stdout, stderr), true
}

// stringList is a repeatable flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func verifyMain(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, verifyUsage)
		fs.PrintDefaults()
	}
	diff := fs.Bool("diff", false, "compare two snapshots (A.json B.json) instead of taking one")
	var allow stringList
	fs.Var(&allow, "allow", "allowlist of expected differences (YAML; repeatable), with --diff")
	format := fs.String("format", "text", "report format with --diff: text or json")
	strict := fs.Bool("strict", false, "with --diff: an allowlist rule that explained nothing is a failure too")
	at := fs.String("at", "", "the snapshot's today: a date (12:00 in HOUSEHOLD_TZ) or an RFC 3339 time; default today")
	out := fs.String("out", "", "write the snapshot to this file (mode 0600) instead of standard output")
	only := fs.String("only", "", "comma-separated sections to compute (default all)")
	household := fs.String("household", "", "only this household (id)")
	positional, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	// A flag of the other form would be ignored without a word: refuse it.
	var misplaced []string
	fs.Visit(func(f *flag.Flag) {
		diffFlag := f.Name == "allow" || f.Name == "format" || f.Name == "strict"
		if f.Name != "diff" && diffFlag != *diff {
			misplaced = append(misplaced, "--"+f.Name)
		}
	})
	if len(misplaced) > 0 {
		if *diff {
			fmt.Fprintf(stderr, "verify --diff: %s take a snapshot, not a diff\n", strings.Join(misplaced, " "))
		} else {
			fmt.Fprintf(stderr, "verify: %s go with --diff\n", strings.Join(misplaced, " "))
		}
		return 2
	}
	if *diff {
		if len(positional) != 2 {
			fmt.Fprintln(stderr, "verify --diff: two snapshot files, A.json B.json")
			return 2
		}
		return verifyDiff(positional[0], positional[1], allow, *format, *strict, stdout, stderr)
	}
	if len(positional) > 0 {
		fmt.Fprintf(stderr, "verify: unexpected %q (snapshot files go with --diff)\n", strings.Join(positional, " "))
		return 2
	}
	o := verifyOptions{at: *at, out: *out, household: *household}
	for n := range strings.SplitSeq(*only, ",") {
		if n = strings.TrimSpace(n); n != "" {
			o.only = append(o.only, n)
		}
	}
	if err := verifySnapshot(ctx, o, getenv, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "verify:", err)
		return 1
	}
	return 0
}

// parseInterspersed parses flags wherever they stand (verify --diff a.json b.json --allow x.yaml)
// and returns the other arguments in order; "--" ends the flags.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		if len(args) > len(rest) && args[len(args)-len(rest)-1] == "--" {
			return append(positional, rest...), nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

// verifyDiff compares snapshot files a and b against the allowlists.
func verifyDiff(a, b string, allowFiles []string, format string, strict bool, stdout, stderr io.Writer) int {
	if format != "text" && format != "json" {
		fmt.Fprintf(stderr, "verify --format %q: text or json\n", format)
		return 2
	}
	al, err := verify.LoadAllowlists(allowFiles...)
	if err != nil {
		fmt.Fprintln(stderr, "verify:", err)
		return 2
	}
	ta, err := verify.Load(a)
	if err != nil {
		fmt.Fprintln(stderr, "verify:", err)
		return 2
	}
	tb, err := verify.Load(b)
	if err != nil {
		fmt.Fprintln(stderr, "verify:", err)
		return 2
	}
	fa, fb := field(ta, "format"), field(tb, "format")
	if fa != fb {
		fmt.Fprintf(stderr, "verify: %s has format %s, %s format %s: not comparable\n", a, fa, b, fb)
		return 2
	}
	// Every date-dependent figure moves with the snapshot's today: compare like with like.
	if aa, ab := field(ta, "as_of"), field(tb, "as_of"); aa != ab {
		fmt.Fprintf(stderr, "verify: %s is as of %s, %s as of %s: take both with the same --at\n", a, aa, b, ab)
		return 2
	}
	rep := al.Explain(verify.Diff(ta, tb))
	if format == "json" {
		err = rep.WriteJSON(stdout)
	} else {
		err = rep.WriteText(stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "verify:", err)
		return 2
	}
	if len(rep.Unexplained) > 0 || (strict && len(rep.Unused()) > 0) {
		return 1
	}
	return 0
}

// field is a top-level field of a snapshot as text ("<nil>" when missing).
func field(tree any, name string) string {
	if m, ok := tree.(map[string]any); ok {
		return fmt.Sprint(m[name])
	}
	return "<nil>"
}

type verifyOptions struct {
	at, out, household string
	only               []string
}

// verifySnapshot takes a snapshot with the server's configuration on read-only pools.
func verifySnapshot(ctx context.Context, o verifyOptions, getenv func(string) string, stdout, stderr io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	// Every module logs through refusals: a read-only refusal a read path logged and went on from
	// fails the section it happened in (the figures are not what the server computes).
	refusals := verify.NewRefusals(observability.NewLogger(stderr, cfg.LogLevel).Handler())
	logger := slog.New(refusals)
	var hid uuid.UUID
	if o.household != "" {
		if hid, err = uuid.Parse(o.household); err != nil {
			return fmt.Errorf("--household: %w", err)
		}
	}
	// The system role is for the fan-out alone: a module that uses it on a read path reads past the
	// member's scope, which the snapshot names (the server does the same; nothing is refused).
	var mu sync.Mutex
	outside := map[string]bool{}
	pools, err := verify.Open(ctx, cfg.DatabaseURL, cfg.SystemDatabaseURL, logger, func(reason string) {
		if !strings.HasPrefix(reason, verify.SystemReasonPrefix) {
			mu.Lock()
			outside[reason] = true
			mu.Unlock()
		}
	})
	if err != nil {
		return err
	}
	defer pools.Close()
	// The packs and the zone as the server chooses them (pack.Startup only reads the households'
	// countries), so both compute with the same calendars.
	householdDefaults, err := identity.LoadDefaults(getenv)
	if err != nil {
		return err
	}
	startEnv, err := firstRunPacksEnv(ctx, getenv, verifySystem{pools}, logger)
	if err != nil {
		return err
	}
	packs, err := pack.Startup(ctx, startEnv, verifySystem{pools}, householdDefaults.Country, logger)
	if err != nil {
		return err
	}
	syncPackLanguages(packs)
	if err := installCatalogs(packs); err != nil {
		return err
	}
	if err := bindCatalogs(packs); err != nil {
		return err
	}
	loc, err := time.LoadLocation(envOr(getenv, "HOUSEHOLD_TZ", packs.Defaults().TimeZone))
	if err != nil {
		return fmt.Errorf("HOUSEHOLD_TZ: %w", err)
	}
	at, err := verify.ParseAt(o.at, loc, time.Now())
	if err != nil {
		return err
	}
	logger.Info("verify: snapshot", "as_of", at.Format(time.RFC3339), "version", version)
	vm, err := newVerifyModules(cfg, getenv, pools, at, loc, packs, householdDefaults, logger)
	if err != nil {
		return err
	}
	snap, err := verify.Run(ctx, verify.Options{DB: pools, At: at, Members: vm.memberSections(), Households: vm.householdSections(),
		Only: o.only, Household: hid, Omit: []string{"email"}, Logger: logger, Refusals: refusals})
	if err != nil {
		return err
	}
	if err := writeSnapshot(snap, o.out, stdout); err != nil {
		return err
	}
	mu.Lock()
	reasons := slices.Sorted(maps.Keys(outside))
	mu.Unlock()
	if len(reasons) > 0 {
		logger.Warn("verify: the system role was used outside the fan-out", "reasons", strings.Join(reasons, "; "))
	}
	if len(snap.Failed) > 0 {
		for _, f := range snap.Failed {
			fmt.Fprintf(stderr, "verify: %s: %s\n", cmp.Or(f.Path, "(run)"), f.Err)
		}
		return fmt.Errorf("%d section(s) failed; the snapshot holds their errors", len(snap.Failed))
	}
	return nil
}

// writeSnapshot writes to path through a temporary file (a reader never sees half a snapshot),
// readable by its owner only: a snapshot holds the household's figures.
func writeSnapshot(snap *verify.Snapshot, path string, stdout io.Writer) error {
	if path == "" {
		return snap.Write(stdout)
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := snap.Write(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// verifyModules are the services a snapshot reads, wired as newApp wires them but never started:
// no migration, no identity seed, no River, no event hub, no LLM, no files. Every clock returns the
// snapshot's time. Jobs and events have no backend (a read that queues or publishes fails), and the
// pools are read-only.
type verifyModules struct {
	db       db.Scoped
	at       time.Time
	overlay  string
	modules  []string
	packs    *pack.Set
	identity *identity.Service
	tax      *tax.Service
	payroll  *payroll.Service
	invest   *invest.Service
	ret      *retention.Service
	tasks    *tasks.Service
	settle   *settle.Service
	networth *networth.Service
}

func newVerifyModules(cfg config.Config, getenv func(string) string, pools *db.Pools, at time.Time,
	loc *time.Location, packs *pack.Set, householdDefaults identity.Defaults, logger *slog.Logger) (*verifyModules, error) {
	now := func() time.Time { return at }
	sealer, err := crypto.NewSealer(cfg.SealKeys, cfg.SealActiveKey)
	if err != nil {
		return nil, err
	}
	// No model: nothing a snapshot computes asks one, and an answer would not repeat.
	provider := llm.NewProvider(llm.Backend{})
	meter, err := llm.NewPromMeter(observability.NewRegistry())
	if err != nil {
		return nil, err
	}
	inserter := &jobs.Deferred{}      // never bound: a read that queues a job fails
	publisher := &deferredPublisher{} // never bound: a read that publishes an event fails
	if err := configureLocales(getenv); err != nil {
		return nil, err
	}
	// Every unit of the build, LIFEHOLDER_DISABLE or not: a snapshot covers what the data holds,
	// and two builds compared on one copy compose the same units.
	plan, err := planUnits(allComponents(plugin.Registered()), profileOfficial, "")
	if err != nil {
		return nil, err
	}
	// As in the server: the deployment's household defaults, the plan's modules as
	// Me.enabled_modules and the enabled packs as Me.packs.
	identitySvc := identity.NewService(pools.ForModule(), identity.Config{Members: cfg.HouseholdMembers, CacheTTL: 30 * time.Second,
		Defaults: householdDefaults},
		clockFunc(now), logger, identity.WithPublisher(publisher), identity.WithUnits(installUnits{plan: plan, packs: packs}))
	docCfg, err := documents.LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	ext := overlay()
	tp := noop.NewTracerProvider()
	wd := wireDeps{Getenv: getenv, Cfg: cfg, Pools: pools, Blobs: noBlobs{}, Sealer: sealer, Publisher: publisher, Ext: ext,
		Identity: identity.NewModule(identitySvc, logger), DocConfig: docCfg,
		Jobs: inserter, Provider: provider, Extractor: llm.NewExtractor(provider, "", logger),
		Accountant: llm.NewAccountant(meter, nil, 0, now), HistoryStart: identitySvc, Households: identitySvc,
		Regions: householdRegions(identitySvc, logger), Packs: householdPacks(packs, identitySvc, logger), Tracer: tp, Now: now, Loc: loc,
		Logger: logger, Calls: actions.NewCallLog(pools.ScopedOnly(), now, logger), Limiter: actions.NewRateLimiter(pools.ScopedOnly()),
		PackSet: packs}
	g, err := composeUnits(wd, plan, agenttools.SourceTable{}, nil)
	if err != nil {
		return nil, err
	}
	set, err := module.NewSet(g.Modules()...)
	if err != nil {
		return nil, err
	}
	// Evidence titles and links resolve through the refs registry, as in the server.
	refsReg, err := set.RefRegistry()
	if err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), refsReg)
	kinds, err := recordKinds(set)
	if err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), kinds)
	chunkers, err := set.Chunkers()
	if err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), chunkers)
	names := set.Names()
	slices.Sort(names)
	return &verifyModules{db: pools.ScopedOnly(), at: at, overlay: ext.name, modules: names, packs: packs, identity: identitySvc,
		tax: host.Require[*tax.Module](g).Service(), payroll: host.Require[*payroll.Module](g).Service(),
		invest: host.Require[*invest.Module](g).Service(), ret: host.Require[*retention.Module](g).Service(),
		tasks: host.Require[*tasks.Module](g).Service(), settle: host.Require[*settle.Module](g).Service(),
		networth: host.Require[*networth.Module](g).Service()}, nil
}

// noBlobs is the snapshot's file store: nothing it computes reads a file, and it writes none.
type noBlobs struct{}

var errNoBlobs = errors.New("verify: no file access in a snapshot")

func (noBlobs) Put(context.Context, io.Reader, string) (blob.Object, error) {
	return blob.Object{}, errNoBlobs
}
func (noBlobs) Get(context.Context, uuid.UUID) (io.ReadCloser, blob.Object, error) {
	return nil, blob.Object{}, errNoBlobs
}
func (noBlobs) Delete(context.Context, uuid.UUID) error { return errNoBlobs }

// verifyYears are the years whose wage summaries a snapshot lists: the snapshot's year and the six
// before it (the payslips' retention period).
func verifyYears(at time.Time) []int {
	var out []int
	for y := at.Year() - 6; y <= at.Year(); y++ {
		out = append(out, y)
	}
	return out
}

// memberSections are the parts of a member's snapshot, each in the member's scope.
func (vm *verifyModules) memberSections() []verify.Section {
	return []verify.Section{
		{Name: "identity", Collect: vm.collectIdentity},
		{Name: "tax", Collect: vm.collectTax},
		{Name: "payroll", Collect: vm.collectPayroll},
		{Name: "invest", Collect: vm.collectInvest},
		{Name: "retention", Collect: vm.collectRetention},
		{Name: "tasks", Collect: vm.collectTasks},
		{Name: "settle", Collect: vm.collectSettle},
		{Name: "networth", Collect: vm.collectNetworth},
	}
}

// householdSections are the parts that are the same for every member of a household.
func (vm *verifyModules) householdSections() []verify.HouseholdSection {
	return []verify.HouseholdSection{{Name: "units", Collect: vm.collectUnits}}
}

// collectUnits: the units enabled for the household: every module of the build (a snapshot
// composes them all, LIFEHOLDER_DISABLE or not) and the enabled pack of the household's country
// (none for a country without one).
func (vm *verifyModules) collectUnits(ctx context.Context, h verify.Household) (any, error) {
	mods := map[string]any{}
	for _, n := range vm.modules {
		mods[n] = "enabled"
	}
	packs := map[string]any{}
	if len(h.Members) > 0 {
		hh, err := vm.identity.Settings(ctx, scope.Scope{UserID: h.Members[0], HouseholdID: h.ID})
		if err != nil {
			return nil, err
		}
		country := hh.Country
		if country == "" {
			country = pack.LegacyCountry
		}
		if p, ok := vm.packs.ForCountry(country); ok {
			packs[p.ID()] = "enabled"
		}
	}
	return map[string]any{"modules": mods, "packs": packs, "overlay": vm.overlay}, nil
}

// verifySystem is the snapshot's pools for pack.Startup: its system transaction (the households'
// countries) is the snapshot's own, named so (verify.SystemReasonPrefix).
type verifySystem struct{ *db.Pools }

func (v verifySystem) AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error {
	return v.Pools.AsSystem(ctx, verify.SystemReasonPrefix+reason, fn)
}

// collectIdentity: the member's profile and household as the app shows them (GetMe), without
// e-mail addresses.
func (vm *verifyModules) collectIdentity(ctx context.Context, sc scope.Scope) (any, error) {
	me, err := vm.identity.Me(ctx, sc)
	if err != nil {
		return nil, err
	}
	members := map[string]any{}
	for _, m := range me.Household.Members {
		members[m.ID.String()] = verify.Value(m, verify.Omit("email"))
	}
	h := verify.Value(me.Household).(map[string]any)
	h["members"] = members
	out := verify.Value(me, verify.Omit("email")).(map[string]any)
	out["household"] = h
	return out, nil
}

// collectTax: per supported year the estimate (both assessments, the chosen and the cheaper one),
// the sheet, the year's settings and persons, its deadlines, items, every stored finding and the
// state of each source the estimate read. A source that failed (the overview logs it and goes on
// without it) fails the year: its estimate is not what the server computes.
func (vm *verifyModules) collectTax(ctx context.Context, sc scope.Scope) (any, error) {
	out := map[string]any{}
	var errs []error
	for _, y := range tax.SupportedYears() {
		key := strconv.Itoa(y)
		ov, err := vm.tax.Overview(ctx, sc, y)
		if err != nil {
			out[key] = failed(err)
			errs = append(errs, fmt.Errorf("tax %d: %w", y, err))
			continue
		}
		findings, _, err := vm.tax.Findings(ctx, sc, y, true)
		if err != nil {
			out[key] = failed(err)
			errs = append(errs, fmt.Errorf("tax %d findings: %w", y, err))
			continue
		}
		byID := map[string]any{}
		for _, f := range findings {
			byID[f.ID.String()] = f
		}
		items := map[string]any{}
		for _, it := range ov.Items {
			items[it.ID.String()] = it
		}
		sources := keyed{}
		var down []string
		for _, st := range ov.Facts.Status {
			sources.put(string(st.Name), st)
			if st.State == tax.SourceFailed {
				down = append(down, string(st.Name))
			}
		}
		year := map[string]any{
			"year":    ov.Year,
			"persons": ov.Persons,
			"estimate": map[string]any{"separate": ov.Result.Separate, "joint": ov.Result.Joint, "persons": ov.Result.Persons,
				"chosen": ov.Chosen.Kind, "best": ov.Result.Best().Kind},
			"sheet":     ov.Sheet,
			"deadlines": ov.Deadlines,
			"items":     items,
			"findings":  byID,
			"sources":   map[string]any(sources),
		}
		if len(down) > 0 {
			err := fmt.Errorf("tax %d: source(s) %s failed, the estimate lacks them (the log says why)", y, strings.Join(down, ", "))
			year["error"] = err.Error()
			errs = append(errs, err)
		}
		out[key] = year
	}
	return partial(out, errs)
}

// collectPayroll: the wage summaries (certificates or summed payslips) of every year that has one,
// keyed by person and employer.
func (vm *verifyModules) collectPayroll(ctx context.Context, sc scope.Scope) (any, error) {
	out := map[string]any{}
	var errs []error
	for _, y := range verifyYears(vm.at) {
		sums, err := vm.payroll.AnnualWageSummary(ctx, sc, y)
		if err != nil {
			out[strconv.Itoa(y)] = failed(err)
			errs = append(errs, fmt.Errorf("payroll %d: %w", y, err))
			continue
		}
		if len(sums) == 0 {
			continue
		}
		year := keyed{}
		for _, s := range sums {
			year.put(s.PersonID.String()+"/"+s.Employer, s)
		}
		out[strconv.Itoa(y)] = map[string]any(year)
	}
	return partial(out, errs)
}

// collectInvest: the ledger replay's totals per calendar year and the open positions with their lots.
func (vm *verifyModules) collectInvest(ctx context.Context, sc scope.Scope) (any, error) {
	years, err := vm.invest.Years(ctx, sc, invest.ListAll)
	if err != nil {
		return nil, err
	}
	positions, err := vm.invest.Positions(ctx, sc, invest.ListAll, nil)
	if err != nil {
		return nil, err
	}
	rows := map[string]any{}
	for _, r := range years.Rows {
		rows[strconv.Itoa(r.Year)] = r
	}
	pos := map[string]any{}
	for _, p := range positions {
		pos[p.ID.String()] = p
	}
	return map[string]any{"withholding": years.Withholding, "years": rows, "positions": pos}, nil
}

// collectRetention: each listed document's retention decision and list, and the counts of the
// documents no list shows.
func (vm *verifyModules) collectRetention(ctx context.Context, sc scope.Scope) (any, error) {
	ov, err := vm.ret.Overview(ctx, sc)
	if err != nil {
		return nil, err
	}
	docs := map[string]any{}
	for _, l := range []struct {
		name  string
		items []retention.Item
	}{{"may_shred", ov.MayShred}, {"keep", ov.Keep}, {"never", ov.Never}, {"shredded", ov.Shredded}} {
		for _, it := range l.items {
			docs[it.Doc.ID.String()] = map[string]any{"list": l.name, "decision": it.Decision, "shred": it.Shred}
		}
	}
	return map[string]any{"today": ov.Today, "documents": docs, "no_rule": ov.NoRule, "no_copy": ov.NoCopy,
		"no_paper": ov.NoPaper}, nil
}

// verifyTaskLimit is the most open tasks one list call returns.
const verifyTaskLimit = 200

// collectTasks: the open tasks (snoozed included) with their due dates, and the deadlines list over
// its longest horizon (tasks and the sources' upcoming deadlines).
func (vm *verifyModules) collectTasks(ctx context.Context, sc scope.Scope) (any, error) {
	open, err := vm.tasks.List(ctx, sc, tasks.ListFilter{Scope: tasks.ListAll, Open: true, Snoozed: true, Limit: verifyTaskLimit})
	if err != nil {
		return nil, err
	}
	items, today, err := vm.tasks.Deadlines(ctx, sc, tasks.MaxHorizonDays)
	if err != nil {
		return nil, err
	}
	byID := map[string]any{}
	for _, t := range open {
		byID[t.ID.String()] = t
	}
	deadlines := keyed{}
	for _, d := range items {
		deadlines.put(d.Key, d)
	}
	return map[string]any{"today": today, "open": byID, "open_truncated": len(open) == verifyTaskLimit,
		"deadlines": map[string]any(deadlines)}, nil
}

// collectSettle: the settlement page (balance, months, proposal, entries, accounts). The page's
// first read creates the household's settings (starting that day's month), which a read-only
// snapshot cannot do: a household that never opened it has no settlement yet and says so.
func (vm *verifyModules) collectSettle(ctx context.Context, sc scope.Scope) (any, error) {
	var started bool
	if err := vm.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM settle_settings)`).Scan(&started)
	}); err != nil {
		return nil, err
	}
	if !started {
		return map[string]any{"started": false}, nil
	}
	return vm.settle.Overview(ctx, sc)
}

// collectNetworth: the net worth in both views, items keyed by kind and id.
func (vm *verifyModules) collectNetworth(ctx context.Context, sc scope.Scope) (any, error) {
	out := map[string]any{}
	for _, view := range []networth.View{networth.ViewMine, networth.ViewHousehold} {
		ov, err := vm.networth.Overview(ctx, sc, view)
		if err != nil {
			return nil, fmt.Errorf("networth %s: %w", view, err)
		}
		items := keyed{}
		for _, it := range ov.Items {
			items.put(string(it.Key.Kind)+":"+it.Key.ID.String(), it)
		}
		v := verify.Value(ov).(map[string]any)
		v["items"] = map[string]any(items)
		out[string(view)] = v
	}
	return out, nil
}

// keyed is a collection as an object; a second record with the same key gets "#2", "#3", ... in
// the order the module listed them.
type keyed map[string]any

func (k keyed) put(key string, v any) {
	name := key
	for n := 2; ; n++ {
		if _, taken := k[name]; !taken {
			break
		}
		name = key + "#" + strconv.Itoa(n)
	}
	k[name] = v
}

// failed is a part of a section that could not be computed.
func failed(err error) map[string]any { return map[string]any{"error": err.Error()} }

// partial returns a section's value with the errors of its failed parts: the snapshot keeps the
// parts that worked and counts the section as failed.
func partial(v any, errs []error) (any, error) { return v, errors.Join(errs...) }
