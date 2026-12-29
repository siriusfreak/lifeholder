package server

import (
	"errors"
	"net/http"

	"github.com/siriusfreak/lifeholder/internal/budget"
	"github.com/siriusfreak/lifeholder/internal/calendar"
	"github.com/siriusfreak/lifeholder/internal/cases"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/drive"
	driveport "github.com/siriusfreak/lifeholder/internal/drive/port"
	"github.com/siriusfreak/lifeholder/internal/dunning"
	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/forecast"
	"github.com/siriusfreak/lifeholder/internal/fx"
	"github.com/siriusfreak/lifeholder/internal/home"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/inventory"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/mail"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/networth"
	"github.com/siriusfreak/lifeholder/internal/notify"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/internal/receivables"
	"github.com/siriusfreak/lifeholder/internal/rent"
	"github.com/siriusfreak/lifeholder/internal/reports"
	"github.com/siriusfreak/lifeholder/internal/retention"
	"github.com/siriusfreak/lifeholder/internal/search"
	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/taxbescheid"
	"github.com/siriusfreak/lifeholder/internal/taxextras"
	"github.com/siriusfreak/lifeholder/internal/taxinsurance"
	"github.com/siriusfreak/lifeholder/internal/taxpurchases"
	"github.com/siriusfreak/lifeholder/internal/taxtrips"
	"github.com/siriusfreak/lifeholder/internal/taxunterhalt"
	"github.com/siriusfreak/lifeholder/internal/taxworkroom"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/packs/de/health"
	"github.com/siriusfreak/lifeholder/packs/de/pension"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// component is one core module as an entry of the component graph (ADR 0001 §5): build calls the
// module's wire<Module> function with what it requires, bind does what needs a unit built later
// (the late bindings of the hand-ordered root before it). Requires, wants and uses are the
// dependency map of the composition root: a component reads only the modules it names (host.Require
// refuses any other), required ones in build and bind, wanted ones in build, used ones in bind or
// through Lazy (ADR 0001 §5-6).
type component struct {
	name string
	// requires are hard: a disabled one disables this component too (planUnits).
	requires []string
	// wants are soft edges read in build: built before this component when the process builds them
	// (a requires edge of the graph then), left out when it does not; build reads them with use and
	// goes on without one, «not connected».
	wants []string
	// uses are soft edges read in bind or through Lazy; a used unit that is not built leaves the
	// hook unset.
	uses []string
	// optional components may be disabled (LIFEHOLDER_DISABLE); the others may not (ADR 0001 §6).
	optional bool
	build    func(h *hostImpl) (module.Module, error)
	bind     func(h *hostImpl) error
	// plugin is the definition of a plugin's component (plugins.go); nil for the core's.
	plugin *plugin.Def
	// pack is the id of the country pack a pack module belongs to (ADR 0004 §6; the module's Pack()):
	// the process builds it only when pack.Startup enabled that pack (unitPlan.withPacks). "" for
	// the core's own modules.
	pack string
}

// agentTools and opsTools are the platform's two tool registries as ports (each its own type): the
// chat agent's and MCP's tools, and MCP's operator tools (§9.67).
type (
	agentTools struct{ *agenttools.Registry }
	opsTools   struct{ *agenttools.Registry }
)

// need reads a required unit's module: host.Require.
func need[T any](h host.Node) T { return host.Require[T](h) }

// use reads a unit's module as a soft dependency (ADR 0001 §6): false when no enabled unit
// provides it, and the consumer goes on without it, as «not connected». A bind reads its used
// units with it, so a disabled one leaves the consumer's hook unset instead of failing the start.
func use[T any](h host.Node) (T, bool) { return host.Use[T](h) }

// lazyOf is a used unit's port read through a Lazy getter: get's answer once the unit is built, the
// zero value before (a nil service, which the callers treat as «not there yet»).
func lazyOf[M, T any](h host.Node, get func(M) T) func() T {
	m := host.Lazy[M](h)
	return func() T {
		v, ok := m()
		if !ok {
			var zero T
			return zero
		}
		return get(v)
	}
}

// composeUnits builds the core's component graph and binds it: every module plan enables, in the
// order of components (their start order), built in dependency order. What the platform builds
// from the modules afterwards (the refs registry, chunkers, tool registries, decision engine,
// run_job triggers, mail scope) reaches the units through Lazy getters once newApp publishes it
// (host.Publish); the taint table the agent holds from its construction on is published first.
// pluginNet answers the plugins' HTTP clients behind their egress check (nil: they dial; tests
// hand in a fake API).
func composeUnits(d wireDeps, plan unitPlan, taint agenttools.SourceTable, pluginNet http.RoundTripper) (*host.Graph, error) {
	comps := plan.comps
	if comps == nil {
		comps = components()
	}
	g, err := host.NewGraph(plan.graphComponents(comps)...)
	if err != nil {
		return nil, err
	}
	// The decision engine exists only once the modules' actions are collected: a Lazy of the
	// platform's port for every module built before it.
	proposer := &lateProposer{proposals: host.Lazy[*actions.Proposals](g)}
	d.Planner = toolProposals{p: proposer}
	host.Publish(g.Ports(), taint)
	if err := g.Build(func(unit string) host.Host {
		return &hostImpl{unit: unit, ports: g.Ports(), deps: d, proposer: proposer, pluginNet: pluginNet}
	}); err != nil {
		return nil, err
	}
	if err := g.Bind(); err != nil {
		return nil, err
	}
	return g, nil
}

// components are the core modules in their start order (module.Set: start, routes, the
// capabilities' module order) with their edges. The list is static: what a build needs at run time
// comes from its host (wireDeps), so the units can be planned before anything is built.
func components() []component {
	return []component{
		{name: "identity", build: func(h *hostImpl) (module.Module, error) {
			// The household settings cache follows identity.household_updated from every process
			// (UpdateHousehold drops it only in its own).
			h.supply(module.Handlers{h.deps.Identity.Service().EventHandler()})
			// The household's persons and relationships (ADR 0008 §1), for the units that derive
			// tax units or name members from them (T8, H5).
			host.Provide[identport.Persons](h, h.deps.Identity.Service())
			// Where each household lives (K2): the units that read a household's settings in its
			// scope, such as the DHL plugin's recipient postcode.
			if h.deps.Households != nil {
				host.Provide[identport.Settings](h, h.deps.Households)
			}
			// Invites and relationship changes in a household with other members are plans the
			// others decide (ADR 0008 §8, owner decisions 21, 22): the decision engine, built after
			// the modules whose actions it runs.
			h.deps.Identity.Service().UsePlanner(identityPlanner(host.Lazy[*actions.Proposals](h)))
			return h.deps.Identity, nil
		}},
		{name: "documents", uses: []string{"tasks", "cases"},
			build: func(h *hostImpl) (module.Module, error) {
				d := h.deps
				m := documents.NewModule(d.DocConfig, documents.Deps{DB: d.Pools.ScopedOnly(), Blobs: d.Blobs,
					Publisher: d.Publisher, Jobs: d.Jobs, Extractor: d.Extractor,
					Related:   []documents.RelatedSource{mailSourceRecords{}, einvoicePayments{}},
					Refs:      lazyRefs(later[*refs.Registry](h)),
					Proposals: toolProposals{p: h.proposer}, Planner: d.Planner, Records: []documents.RecordDocuments{payrollDocuments{}},
					PublicOrigin: d.Cfg.PublicOrigin, Location: d.Loc, Logger: d.Logger})
				host.Contribute(h, emergency.Part{Rank: emergencyRankDocuments, Source: emergencyDocuments{docs: m.Service()}})
				return m, nil
			},
			bind: func(h *hostImpl) error {
				m := need[*documents.Module](h)
				// Paper work on documents (§9.49-§9.51): PDF passwords, to-dos, the GiroCode backfill.
				if t, ok := use[*tasks.Module](h); ok {
					m.UsePaper(documentsPaper(h.deps, t.Service()))
				}
				// documents_plan_meta puts documents into cases (without cases it refuses a case link).
				if c, ok := use[*cases.Module](h); ok {
					m.UseCases(caseLinks{svc: c.Service()})
				}
				return nil
			}},
		{name: "mail", requires: []string{"documents", "shipments"}, uses: []string{"calendar"},
			build: func(h *hostImpl) (module.Module, error) {
				docs := need[*documents.Module](h).Service()
				m, err := wireMail(h.deps, mailDocumentSink{docs: docs}, need[*shipments.Module](h).Service(), h.proposer, nil, nil)
				if err != nil {
					return nil, err
				}
				// The member's own mail, read in their scope from the mail tables.
				host.Contribute(h, export.Part{Rank: exportRankMail, Source: exportMail{db: h.deps.Pools.ScopedOnly(), loc: h.deps.Loc}})
				return m, nil
			},
			// The workday rules plugins contribute (mail.WorkdayRule, ADR 0001 §4). The Google sign-in and
			// the mailbox API (mailport.AccountLink, mailport.MailboxLink: plugins google and gmail, one of
			// each at most). New mail evidence → calendar refresh (§9.73); without the calendar the
			// evidence waits.
			bind: func(h *hostImpl) error {
				ml := need[*mail.Module](h)
				ml.UseWorkdayRules(host.All[mail.WorkdayRule](h)...)
				if err := ml.UseAccountProvider(host.All[mailport.AccountLink](h)...); err != nil {
					return err
				}
				if err := ml.UseMailbox(host.All[mailport.MailboxLink](h)...); err != nil {
					return err
				}
				if !ml.LinkingConfigured() {
					h.deps.Logger.Info("mail: the google plugin is not configured (GOOGLE_CLIENT_ID/GOOGLE_CLIENT_SECRET); Google linking is off")
				}
				if c, ok := use[*calendar.Module](h); ok {
					need[*mail.Module](h).WithWorkdayListener(c.Service())
				}
				return nil
			}},
		{name: "drive", requires: []string{"mail", "documents"},
			build: func(h *hostImpl) (module.Module, error) {
				return wireDrive(h.deps, need[*mail.Module](h).Tokens(), driveDocumentSink{docs: need[*documents.Module](h).Service()})
			},
			// The Drive API (driveport.FolderLink: plugin gdrive, one at most).
			bind: func(h *hostImpl) error {
				return need[*drive.Module](h).UseFolders(host.All[driveport.FolderLink](h)...)
			}},
		// invest before finance: the pairing links bank transfers to broker deposits (invest/port).
		{name: "finance", requires: []string{"mail", "tasks", "invest", "documents"}, uses: []string{"fx"},
			build: func(h *hostImpl) (module.Module, error) {
				ml, inv := need[*mail.Module](h), need[*invest.Module](h)
				m, err := wireFinance(h.deps, nil, ml.Payables(), need[*tasks.Module](h).Service(), inv.Service(),
					financeDocumentSource{docs: need[*documents.Module](h).Service()}, ml.KlarnaMails(), jobPlans{p: h.proposer})
				if err != nil {
					return nil, err
				}
				// The purchase register's reads: tax, receivables, budget, reports and settle take them.
				purchases, ok := m.TaxReader().(finport.TaxPurchases)
				if !ok {
					return nil, errors.New("finance: the tax reader does not offer the purchase register's reads")
				}
				host.Provide(h, purchases)
				svc := m.Service()
				host.Contribute(h, export.Part{Rank: exportRankFinance, Source: exportFinance{svc: svc}})
				host.Contribute(h, emergency.Part{Rank: emergencyRankAccounts, Source: emergencyAccounts{fin: svc}})
				host.Contribute(h, notify.SubjectSource{Kind: finance.SubjectConnection, Reader: notifyConnections{finance: svc}})
				host.Contribute(h, home.Card{Money: homeMoney{svc: svc}})
				// Balances on a date for the tax engine (ADR 0006 §5): the bank's, invest's
				// valuations of broker accounts, and the values people enter or take from an annual
				// statement, which win. No German rule asks for them; a system that does gathers them.
				balances := finance.NewBalances(h.deps.Pools.ForModule())
				host.Contribute[taxsys.FactSource](h, tax.BalanceFacts{Bank: balances, Brokers: inv.Service(), Statements: balances})
				h.supply(financeSubjectFacts(svc))
				return m, nil
			},
			bind: func(h *hostImpl) error {
				if r, ok := use[*fx.Module](h); ok {
					need[*finance.Module](h).Service().UseFX(r.Service()) // pairing across currencies
				}
				// The statement formats (amex, paypal) and the lump-debit splitter (klarna) of plugins, roadmap X7.
				if err := bindFinanceContributions(need[*finance.Module](h), host.All[finance.StatementFormat](h),
					host.All[finance.LumpDebitSplitter](h)); err != nil {
					return err
				}
				// The bank provider of a plugin (enablebanking), roadmap X4.
				return bindFinanceBanks(h.deps, need[*finance.Module](h), host.All[finport.BankLink](h))
			}},
		{name: "invest", requires: []string{"documents"}, uses: []string{"payroll", "fx"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireInvest(h.deps, investDocumentSink{docs: need[*documents.Module](h).Service()})
				if err != nil {
					return nil, err
				}
				host.Contribute(h, export.Part{Rank: exportRankInvest, Source: exportInvest{svc: m.Service()}})
				host.Contribute(h, emergency.Part{Rank: emergencyRankBrokers, Source: emergencyBrokers{inv: m.Service()}})
				return m, nil
			},
			bind: func(h *hostImpl) error {
				svc := need[*invest.Module](h).Service()
				// RSU/ESPP vests on payslips become lot suggestions for depot transfers (payroll/port).
				if p, ok := use[*payroll.Module](h); ok {
					svc.WithEquity(p.Service())
				}
				// EquatePlus imports convert plan currencies (USD) with the ECB rates of their days (fx/port).
				if r, ok := use[*fx.Module](h); ok {
					svc.UseFX(r.Service())
				}
				// The broker plugins (ibkr, traderepublic, equateplus), roadmap X5.
				return bindInvestBrokers(h.deps, need[*invest.Module](h), host.All[invest.BrokerSource](h))
			}},
		{name: "shipments", uses: []string{"mail", "finance", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				d := h.deps
				m, err := newShipments(d.Getenv, d.Pools.ForModule(), d.Publisher, d.Jobs, d.Now, d.Regions, d.Logger)
				if err != nil {
					return nil, err
				}
				m.BindPlanner(d.Planner) // shipments_plan_change
				h.supply(shipmentSubjectFacts(m.Service()))
				return m, nil
			},
			// The carrier adapters: what the carrier plugins contribute (shipments.Adapter) and the
			// optional ones an overlay's plugins contribute (shipments.AdapterFactory, ADR 0001 §4).
			// Orders, returns and warranties read the order mail, the refund credits and make to-dos:
			// all three, or the purchases stay unbound.
			bind: func(h *hostImpl) error {
				d := h.deps
				if err := bindCarriers(need[*shipments.Module](h), host.All[shipments.Adapter](h), host.All[shipments.AdapterFactory](h), d.Getenv,
					d.Tracer, d.Now, d.Loc, d.Logger); err != nil {
					return err
				}
				ml, okMail := use[*mail.Module](h)
				fin, okFin := use[*finance.Module](h)
				todo, okTasks := use[*tasks.Module](h)
				if okMail && okFin && okTasks {
					need[*shipments.Module](h).BindPurchases(shipments.PurchaseSources{Mail: ml.PurchaseMail(),
						Bookings: fin.Bookings(), Tasks: todo.Service(), Location: h.deps.Loc})
				}
				return nil
			}},
		{name: "payroll", requires: []string{"documents", "tasks", "finance"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wirePayroll(h.deps, payrollDocumentReader{docs: need[*documents.Module](h).Service()},
					need[*tasks.Module](h).Service(), need[*finance.Module](h).Bookings())
				if err != nil {
					return nil, err
				}
				d, svc := h.deps, m.Service()
				host.Contribute(h, export.Part{Rank: exportRankPayroll, Source: exportPayroll{svc: svc}})
				host.Contribute(h, emergency.Part{Rank: emergencyRankEmployers, Source: emergencyEmployers{pay: svc, now: d.Now, loc: d.Loc}})
				host.Contribute(h, emergency.Part{Rank: emergencyRankPensionPayslips, Source: emergencyPension{pay: svc, now: d.Now, loc: d.Loc}})
				return m, nil
			}},
		{name: "calendar", requires: []string{"mail"}, uses: []string{"payroll"},
			build: func(h *hostImpl) (module.Module, error) {
				ml := need[*mail.Module](h)
				return wireCalendar(h.deps, ml.Tokens(), ml.WorkdayMail(), toolProposals{p: h.proposer})
			},
			// The time-off sources and session plugins contribute (wire_calendar.go, ADR 0001 §4). The
			// caller's own payslip vacation counters next to the calendar's days (list_workdays, §9.80).
			bind: func(h *hostImpl) error {
				if err := bindCalendarSources(h); err != nil {
					return err
				}
				if p, ok := use[*payroll.Module](h); ok {
					need[*calendar.Module](h).UseVacationCounters(calendarVacation{wages: p.Service()})
				}
				// The Calendar API (calendar.EventsLink: plugin gcalendar, one at most).
				return need[*calendar.Module](h).UseEvents(host.All[calendar.EventsLink](h)...)
			}},
		{name: "tax", optional: true, requires: []string{"payroll", "calendar", "invest", "documents", "subscriptions", "mail", "finance",
			"shipments", "fx", "tasks"}, uses: []string{"health", "rent", "taxpurchases", "taxinsurance", "taxtrips", "taxbescheid"},
			build: buildTax, bind: bindTax},
		// The registers serve the core's handlers of their RPCs; four also register the core's agent
		// tools and plan actions of theirs (tax.RegisterAgent), so a disabled one has none (ADR 0001 §6).
		// taxworkroom: plan_arbeitszimmer's action (ARCH §4.3).
		{name: "taxworkroom", optional: true, requires: []string{"tax"}, pack: taxworkroom.PackID, build: func(h *hostImpl) (module.Module, error) {
			m := need[*tax.Module](h)
			ag, err := m.ArbeitszimmerAgent()
			if err != nil {
				return nil, err
			}
			return taxworkroom.NewModule(m.Service(), tax.NewArbeitszimmerRPC(m.Service()), ag.Tools), nil
		}},
		{name: "taxpurchases", optional: true, requires: []string{"tax"}, build: func(h *hostImpl) (module.Module, error) {
			m := need[*tax.Module](h)
			ag, err := m.PurchasesAgent()
			if err != nil {
				return nil, err
			}
			return taxpurchases.NewModule(tax.NewPurchaseRPC(m.Service()), ag.Tools, ag.Actions), nil
		}},
		{name: "taxinsurance", optional: true, requires: []string{"tax"}, build: func(h *hostImpl) (module.Module, error) {
			m := need[*tax.Module](h)
			ag, err := m.InsuranceAgent()
			if err != nil {
				return nil, err
			}
			return taxinsurance.NewModule(tax.NewInsuranceRPC(m.Service()), ag.Tools, ag.Actions), nil
		}},
		{name: "taxextras", optional: true, requires: []string{"tax"}, pack: taxextras.PackID, build: func(h *hostImpl) (module.Module, error) {
			svc := need[*tax.Module](h).Service()
			return taxextras.NewModule(tax.NewNebenkostenRPC(svc), tax.NewMedicalRPC(svc)), nil
		}},
		{name: "taxunterhalt", optional: true, requires: []string{"tax"}, pack: taxunterhalt.PackID, build: func(h *hostImpl) (module.Module, error) {
			return taxunterhalt.NewModule(tax.NewUnterhaltRPC(need[*tax.Module](h).Service())), nil
		}},
		{name: "taxbescheid", optional: true, requires: []string{"tax"}, build: func(h *hostImpl) (module.Module, error) {
			h.supply(module.Derived{Documents: []module.DocumentFollower{taxbescheid.NoticeDerived{}},
				Transactions: []module.TransactionFollower{taxbescheid.NoticePaymentDerived{}}})
			return taxbescheid.NewModule(tax.NewNoticeRPC(need[*tax.Module](h).Service())), nil
		}},
		{name: "taxtrips", optional: true, requires: []string{"tax"}, build: func(h *hostImpl) (module.Module, error) {
			m := need[*tax.Module](h)
			ag, err := m.TripsAgent()
			if err != nil {
				return nil, err
			}
			return taxtrips.NewModule(tax.NewTripRPC(m.Service()), ag.Tools, ag.Actions), nil
		}},
		{name: "search", build: func(h *hostImpl) (module.Module, error) {
			m, err := wireSearch(h.deps, later[map[string]index.Chunker](h), later[*refs.Registry](h))
			if err != nil {
				return nil, err
			}
			ix := m.Index()
			h.supply(module.HealthSources{{Key: "embeddings", Kinds: []string{"search.embed", "search.embed_sweep"}}},
				module.Derived{Documents: []module.DocumentFollower{ix}, Transactions: []module.TransactionFollower{ix},
					Mail: []module.MailFollower{ix}},
				taintOf(search.ToolName, agenttools.SourceScan, agenttools.SourceStatement, agenttools.SourceUser),
				module.Handlers{m.EventHandler()})
			return m, nil
		}},
		{name: "agent", build: func(h *hostImpl) (module.Module, error) {
			tools := later[agentTools](h)
			m, err := wireAgent(h.deps, func() *agenttools.Registry { return tools().Registry }, later[*refs.Registry](h),
				later[*actions.Proposals](h), need[agenttools.SourceTable](h))
			if err != nil {
				return nil, err
			}
			h.supply(taintOf("web_search", agenttools.SourceWeb))
			return m, nil
		}},
		// Its subject facts are collected from the modules (pipelines.SubjectFactsProvider): newApp
		// hands them over with UseFacts before Bind.
		{name: "pipelines", build: func(h *hostImpl) (module.Module, error) {
			return wirePipelines(h.deps, toolProposals{p: h.proposer})
		}},
		// tasks only needs the pipelines' cause type, so it is built early: finance creates invoice
		// to-dos. Its deadlines list reads subscriptions, tax and finance's open invoices, which need
		// tasks themselves (Lazy).
		{name: "tasks", requires: []string{"documents"}, uses: []string{"subscriptions", "tax", "finance"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireTasks(h.deps, pipelines.Causes{},
					taskDocumentSource{docs: need[*documents.Module](h).Service(), db: h.deps.Pools.ScopedOnly()},
					subscriptionDeadlines{get: lazyOf(h, (*subscriptions.Module).Service)},
					taxDeadlines{get: lazyOf(h, (*tax.Module).Service)},
					invoiceDeadlines{get: lazyOf(h, (*finance.Module).Forecast)})
				if err != nil {
					return nil, err
				}
				svc := m.Service()
				host.Contribute(h, export.Part{Rank: exportRankTasks, Source: exportTasks{svc: svc}})
				host.Contribute(h, notify.SubjectSource{Kind: tasks.SubjectKind, Reader: notifyTasks{tasks: svc}})
				h.supply(module.Derived{Documents: []module.DocumentFollower{tasks.DocumentDerived{}},
					Transactions: []module.TransactionFollower{tasks.TransactionDerived{}}},
					module.Handlers{m.EventHandler()}) // nil without the documents port: skipped
				return m, nil
			},
			// The Rundfunkbeitrag check reads shared bookings (without them it checks nothing).
			bind: func(h *hostImpl) error {
				if f, ok := use[*finance.Module](h); ok {
					need[*tasks.Module](h).UseBookings(f.Bookings())
				}
				return nil
			}},
		{name: "subscriptions", requires: []string{"finance", "mail", "documents", "tasks"}, uses: []string{"receivables", "utilities"},
			build: func(h *hostImpl) (module.Module, error) {
				ml := need[*mail.Module](h)
				m, err := wireSubscriptions(h.deps, need[*finance.Module](h).Bookings(), ml.Payables(), ml.SubscriptionMail(),
					subscriptionDocumentReader{docs: need[*documents.Module](h).Service()}, need[*tasks.Module](h).Service(), h.proposer)
				if err != nil {
					return nil, err
				}
				svc := m.Service()
				host.Contribute(h, export.Part{Rank: exportRankSubscriptions, Source: exportContracts{svc: svc}})
				host.Contribute(h, emergency.Part{Rank: emergencyRankSubscriptions, Source: emergencySubscriptions{subs: svc}})
				host.Contribute(h, notify.SubjectSource{Kind: subscriptions.SubjectSubscription, Reader: notifySubscriptions{subs: svc}})
				h.supply(module.Derived{Documents: []module.DocumentFollower{subscriptions.DocumentDerived{}}},
					module.Handlers{m.EventHandler()})
				return m, nil
			},
			bind: func(h *hostImpl) error {
				svc := need[*subscriptions.Module](h).Service()
				// A Neukundenbonus from the promo watch becomes a proposed receivable.
				if r, ok := use[*receivables.Module](h); ok {
					svc.WithBonusReceivables(promoBonusReceivables{p: r.Service()})
				}
				// A debit after a utility contract's supply end goes to the utilities' alert.
				if u, ok := use[*utilities.Module](h); ok {
					svc.WithSupplyEnds(u.SupplyEnds())
				}
				return nil
			}},
		{name: "health", optional: true, requires: []string{"payroll", "calendar", "finance", "tasks"}, pack: health.PackID,
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireHealth(h.deps, need[*payroll.Module](h).Service(), need[*calendar.Module](h).Service(),
					need[*finance.Module](h).Bookings(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				d := h.deps
				host.Contribute(h, emergency.Part{Rank: emergencyRankHealth, Source: emergencyHealth{health: m.Service(), now: d.Now, loc: d.Loc}})
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "forecast", requires: []string{"finance", "payroll", "subscriptions", "invest", "documents", "tasks", "receivables"},
			uses: []string{"budget", "fx"},
			build: func(h *hostImpl) (module.Module, error) {
				fin := need[*finance.Module](h)
				m, err := wireForecast(h.deps, fin.Forecast(), fin.FeedHealth(), fin.Bookings(), need[*payroll.Module](h).Service(),
					need[*subscriptions.Module](h).Service(), need[*invest.Module](h).Service(), need[*documents.Module](h).Service(),
					need[*tasks.Module](h).Service(), need[*receivables.Module](h).Service())
				if err != nil {
					return nil, err
				}
				host.Contribute(h, home.Card{Forecast: homeForecast{svc: m.Service()}})
				return m, nil
			},
			// The forecast reads the budgets' planned spend (budget/port) and converts with the ECB rates.
			bind: func(h *hostImpl) error {
				m := need[*forecast.Module](h)
				if b, ok := use[*budget.Module](h); ok {
					m.UseBudget(b.Service())
				}
				if r, ok := use[*fx.Module](h); ok {
					m.UseFX(r.Service())
				}
				return nil
			}},
		{name: "reports", requires: []string{"finance", "payroll", "invest", "subscriptions", "tasks"}, uses: []string{"fx"},
			build: func(h *hostImpl) (module.Module, error) {
				return wireReports(h.deps, need[finport.TaxPurchases](h), need[*payroll.Module](h).Service(),
					need[*invest.Module](h).Service(), need[*subscriptions.Module](h).Service(), need[*tasks.Module](h).Service())
			},
			bind: func(h *hostImpl) error {
				if r, ok := use[*fx.Module](h); ok {
					need[*reports.Module](h).UseFX(r.Service())
				}
				return nil
			}},
		// Budgets read bookings (with the stories' netting), balances, salary matches.
		{name: "budget", requires: []string{"finance", "payroll", "tasks"}, uses: []string{"fx"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireBudget(h.deps, need[finport.TaxPurchases](h), need[*finance.Module](h).Forecast(),
					need[*payroll.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			},
			bind: func(h *hostImpl) error {
				if r, ok := use[*fx.Module](h); ok {
					need[*budget.Module](h).UseFX(r.Service())
				}
				return nil
			}},
		{name: "notify", requires: []string{"tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireNotify(h.deps, need[*tasks.Module](h).Service(), h.proposer)
				if err != nil {
					return nil, err
				}
				// The decision engine is the platform's: notify reads its proposals itself.
				host.Contribute(h, notify.SubjectSource{Kind: actions.SubjectProposal, Reader: notifyProposals{proposals: h.proposer.get}})
				return m, nil
			},
			// The subjects of the allowlisted events and the channel plugins' push channels.
			bind: bindNotify},
		{name: "receivables", requires: []string{"finance", "subscriptions", "calendar", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				fin := need[*finance.Module](h)
				m, err := wireReceivables(h.deps, fin.Bookings(), fin.Service(), need[finport.TaxPurchases](h),
					need[*subscriptions.Module](h).Service(), need[*calendar.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				host.Contribute(h, export.Part{Rank: exportRankReceivables, Source: exportReceivables{svc: m.Service()}})
				host.Contribute(h, emergency.Part{Rank: emergencyRankReceivables, Source: emergencyReceivables{recv: m.Service()}})
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "mcp", build: func(h *hostImpl) (module.Module, error) {
			tools, ops := later[agentTools](h), later[opsTools](h)
			return wireMCP(h.deps, func() *agenttools.Registry { return tools().Registry },
				func() *agenttools.Registry { return ops().Registry })
		}},
		{name: "networth", requires: []string{"finance", "invest", "receivables", "tasks"}, uses: []string{"fx"},
			build: func(h *hostImpl) (module.Module, error) {
				fin := need[*finance.Module](h)
				m, err := wireNetworth(h.deps, fin.Forecast(), fin.FeedHealth(), fin.Bookings(), need[*invest.Module](h).Service(),
					need[*receivables.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			},
			bind: func(h *hostImpl) error {
				r, ok := use[*fx.Module](h)
				if !ok {
					return nil
				}
				m, rates := need[*networth.Module](h), r.Service()
				m.UseFX(rates)
				// Once the history is stored, the net-worth months written before it are recomputed.
				rates.OnHistoryLoaded(m.RequestFullSnapshots)
				return nil
			}},
		{name: "inventory", optional: true, requires: []string{"tax", "finance", "shipments", "documents", "subscriptions", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireInventory(h.deps, need[*tax.Module](h).Service(), need[*finance.Module](h).Bookings(),
					need[*shipments.Module](h).Service(), need[*documents.Module](h).Service(), need[*subscriptions.Module](h).Service(),
					need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				host.Contribute(h, export.Part{Rank: exportRankInventory, Source: exportInventory{svc: m.Service()}})
				h.supply(module.Derived{Documents: []module.DocumentFollower{inventory.DocumentDerived{}}}, module.Handlers{m.EventHandler()})
				return m, nil
			}},
		// Cases (Vorgänge) and the price history (§9.44).
		{name: "cases", optional: true, requires: []string{"documents", "finance", "mail", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireCases(h.deps, need[*documents.Module](h).Service(), need[*finance.Module](h).Bookings(),
					need[*mail.Module](h).Payables(), need[*tasks.Module](h).Service(), later[*refs.Registry](h))
				if err != nil {
					return nil, err
				}
				h.supply(module.Derived{Documents: []module.DocumentFollower{cases.DocumentDerived{}},
					Transactions: []module.TransactionFollower{cases.TransactionDerived{}}})
				return m, nil
			}},
		{name: "prices", optional: true, requires: []string{"documents", "mail", "finance"},
			build: func(h *hostImpl) (module.Module, error) {
				return wirePrices(h.deps, need[*documents.Module](h).Service(), need[*mail.Module](h).Payables(),
					need[*finance.Module](h).PaymentCategories())
			}},
		{name: "dunning", optional: true, requires: []string{"documents", "mail", "subscriptions", "finance", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				ml := need[*mail.Module](h)
				m, err := wireDunning(h.deps, need[*documents.Module](h).Service(), ml.DunningMail(), ml.Payables(),
					need[*subscriptions.Module](h).Service(), need[*finance.Module](h).Bookings(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "rent", optional: true, requires: []string{"finance", "subscriptions", "tax", "documents", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireRent(h.deps, need[*finance.Module](h).Bookings(), need[*subscriptions.Module](h).Service(),
					need[*tax.Module](h).Service(), need[*documents.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				d := h.deps
				host.Contribute(h, emergency.Part{Rank: emergencyRankRent, Source: emergencyRent{r: m.Service(), now: d.Now, loc: d.Loc}})
				h.supply(module.Derived{Documents: []module.DocumentFollower{rent.DocumentDerived{}}}, module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "pension", optional: true, requires: []string{"documents", "tax", "payroll", "tasks"}, pack: pension.PackID,
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wirePension(h.deps, need[*documents.Module](h).Service(), need[*tax.Module](h).Service(),
					need[*payroll.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				// The pension module's DRV entry (with the newest letter's date) wins over the payslip one.
				host.Contribute(h, emergency.Part{Rank: emergencyRankPension, Source: emergencyPensionModule{p: m.Service()}})
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "permits", optional: true, requires: []string{"documents", "calendar", "payroll", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wirePermits(h.deps, need[*documents.Module](h).Service(), need[*calendar.Module](h).Service(),
					need[*payroll.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				host.Contribute(h, emergency.Part{Rank: emergencyRankPermits, Source: emergencyPermits{p: m.Service()}})
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "emergency", optional: true, requires: []string{"tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireEmergency(h.deps, need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				host.Contribute(h, export.Part{Rank: exportRankEmergency, Summaries: exportBinder{emergency: m.Service()}})
				return m, nil
			},
			// The registers a member may mark items from, each read by the unit that owns it.
			bind: func(h *hostImpl) error {
				return need[*emergency.Module](h).UseParts(host.All[emergency.Part](h)...)
			}},
		{name: "cash", requires: []string{"finance", "documents"},
			build: func(h *hostImpl) (module.Module, error) {
				return wireCash(h.deps, need[*finance.Module](h).CashBook(), need[*documents.Module](h).Service())
			}},
		// Without dunning the audit leaves the letters' fees out.
		{name: "fees", optional: true, requires: []string{"finance", "invest", "subscriptions", "tasks", "fx"}, wants: []string{"dunning"},
			build: func(h *hostImpl) (module.Module, error) {
				var letters *dunning.Service
				if d, ok := use[*dunning.Module](h); ok {
					letters = d.Service()
				}
				m, err := wireFees(h.deps, need[*finance.Module](h).FeeBookings(), need[*invest.Module](h).Service(),
					need[*subscriptions.Module](h).Service(), letters, need[*tasks.Module](h).Service(),
					need[*fx.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		// Without emergency or tax the links offer no binder or no filling sheet.
		{name: "share", requires: []string{"documents", "tasks"}, wants: []string{"emergency", "tax"},
			build: func(h *hostImpl) (module.Module, error) {
				var em *emergency.Service
				if m, ok := use[*emergency.Module](h); ok {
					em = m.Service()
				}
				var tx *tax.Service
				if m, ok := use[*tax.Module](h); ok {
					tx = m.Service()
				}
				return wireShare(h.deps, need[*documents.Module](h).Service(), em, tx, need[*tasks.Module](h).Service())
			}},
		{name: "history", build: func(h *hostImpl) (module.Module, error) { return wireHistory(h.deps) }},
		// The ECB rates reach the money views through their binds (finance, invest, networth, budget,
		// reports, forecast) and fees and tax at their build.
		{name: "fx", build: func(h *hostImpl) (module.Module, error) { return wireFX(h.deps) }},
		{name: "syshealth", requires: []string{"finance", "tasks", "shipments"},
			build: func(h *hostImpl) (module.Module, error) {
				mailScope := later[module.MailScope](h)
				m, err := wireSyshealth(h.deps, need[*finance.Module](h).FeedHealth(), need[*tasks.Module](h).Service(),
					later[*jobctl.Set](h), func(kind string) bool { return mailScope().Job(kind) }, need[*shipments.Module](h))
				if err != nil {
					return nil, err
				}
				host.Contribute(h, home.Card{Sources: homeSources{svc: m.Service()}})
				return m, nil
			}},
		// Without pension the schedule has no Kontenklärung state to keep the records until.
		{name: "retention", optional: true, requires: []string{"documents", "receivables"}, wants: []string{"pension"},
			build: func(h *hostImpl) (module.Module, error) {
				var pen *pension.Service
				if m, ok := use[*pension.Module](h); ok {
					pen = m.Service()
				}
				m, err := wireRetention(h.deps, need[*documents.Module](h).Service(), pen, need[*receivables.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Derived{Documents: []module.DocumentFollower{retention.DocumentDerived{}}})
				return m, nil
			}},
		{name: "utilities", optional: true, requires: []string{"finance", "documents", "tasks", "receivables", "subscriptions"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireUtilities(h.deps, need[*finance.Module](h).Bookings(), need[*documents.Module](h).Service(),
					need[*tasks.Module](h).Service(), need[*receivables.Module](h).Service(), need[*subscriptions.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Prefixes{"/api/utilities/scan"},
					module.Derived{Documents: []module.DocumentFollower{utilities.DocumentDerived{}}}, module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "settle", optional: true, requires: []string{"finance", "payroll", "tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireSettle(h.deps, need[*finance.Module](h).Service(), need[finport.TaxPurchases](h),
					need[*payroll.Module](h).Service(), need[*tasks.Module](h).Service())
				if err != nil {
					return nil, err
				}
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		{name: "llmlog", build: func(h *hostImpl) (module.Module, error) {
			m, err := wireLLMLog(h.deps)
			if err != nil {
				return nil, err
			}
			host.Contribute(h, export.Part{Rank: exportRankLLMLog, Source: exportLLMLog{svc: m.Service()}})
			return m, nil
		}},
		{name: "comments", requires: []string{"tasks"},
			build: func(h *hostImpl) (module.Module, error) {
				m, err := wireComments(h.deps, need[*tasks.Module](h).Service(), later[*refs.Registry](h))
				if err != nil {
					return nil, err
				}
				host.Contribute(h, export.Part{Rank: exportRankComments, Source: exportComments{svc: m.Service()}})
				h.supply(module.Handlers{m.EventHandler()})
				return m, nil
			}},
		// Without tax the archive offers no tax years (its tax part is tax's contribution).
		{name: "export", requires: []string{"tasks", "documents"}, wants: []string{"tax"},
			build: func(h *hostImpl) (module.Module, error) {
				var tx *tax.Service
				if m, ok := use[*tax.Module](h); ok {
					tx = m.Service()
				}
				return wireExport(h.deps, tx, need[*documents.Module](h).Service(), need[*tasks.Module](h).Service())
			},
			// The tables and summaries of the archive, each from the unit that keeps the records.
			bind: func(h *hostImpl) error {
				return need[*export.Module](h).UseParts(host.All[export.Part](h)...)
			}},
	}
}

// buildTax builds the tax module over its sources and the hooks the tax service needs right away;
// the purchase register follows extractions and documents as derived rows and their events.
func buildTax(h *hostImpl) (module.Module, error) {
	d := h.deps
	docs, fin, ml := need[*documents.Module](h).Service(), need[*finance.Module](h), need[*mail.Module](h)
	pay, inv, subs := need[*payroll.Module](h).Service(), need[*invest.Module](h).Service(), need[*subscriptions.Module](h).Service()
	tasksSvc := need[*tasks.Module](h).Service()
	outflows := taxOutflows{finance: need[finport.TaxPurchases](h)}
	m, err := wireTax(d, tax.Sources{Wages: taxWages{wages: pay, equity: pay},
		Workdays:      taxWorkdays{days: need[*calendar.Module](h).Service()},
		Documents:     taxDocumentSource{docs: docs},
		Subscriptions: taxSubscriptions{subs: subs}, MailPurchases: taxMailPurchases{payables: ml.Payables()},
		DocPurchases: taxDocumentPurchases{docs: docs}, Outflows: outflows, ReceiptMatches: outflows,
		OrderRefunds:       taxOrderRefunds{refunds: need[*shipments.Module](h).Service()},
		InsuranceSubs:      taxInsuranceSubs{subs: subs},
		InsuranceContracts: taxInsuranceSubs{subs: subs},
		Nebenkosten:        taxNebenkosten{docs: docs},
		Applications:       taxApplications{mail: ml.ApplicationMail(), loc: d.Loc}, Rents: taxRents{subs: subs},
		Reimbursements: taxReimbursements{mail: ml.TripReimbursementMail()},
		FX:             need[*fx.Module](h).Service()}, // ECB rates for foreign-currency purchases without an EUR booking (§9.72)
		lazyRefs(later[*refs.Registry](h)), ml.ExtractionSharer())
	if err != nil {
		return nil, err
	}
	svc := m.Service()
	// de:capital_kap from the German capital-tax ledger (ADR 0006 §5), in place of a capital
	// source: invest's KAP / KAP-INV figures per person and broker, its loss-certificate and
	// Freistellungsauftrag checks. It moves to the German pack's Registrar.CapitalTax once a pack
	// can reach the invest service.
	if err := svc.UseCapitalTax(inv.CapitalTax()); err != nil {
		return nil, err
	}
	svc.WithNebenkostenTasks(tasksSvc)                                                 // §556 BGB / Bescheinigung to-dos (§9.34)
	svc.WithFiledEvidence(taxFiledEvidence{bookings: fin.BookingStates(), docs: docs}) // §9.56
	// The Unterhalt checklist and Zuwendungsbestätigung to-dos are the owner's private tasks (§9.35).
	svc.WithUnterhaltTasks(tasksSvc)
	// Steuerbescheid check (§9.37): own notice documents, bank bookings, the Einspruch to-do.
	m.UseBescheid(tax.BescheidDeps{Documents: taxNoticeDocuments{docs: docs}, Bookings: fin.Bookings(), Tasks: tasksSvc})
	svc.WithElster(ml.ElsterMail(), d.Loc) // ELSTER notice mails → the owner's to-do (§9.64, private)
	svc.WithEquityBasis(inv)               // R133: RSU vests vs. the depots' lots (invest/port)
	host.Contribute(h, export.Part{Rank: exportRankTax, Source: exportTax{svc: svc}, Summaries: exportTaxSheets{tax: svc}})
	host.Contribute(h, notify.SubjectSource{Kind: tax.SubjectYear, Reader: notifyTaxYears{tax: svc}})
	h.supply(module.Derived{Documents: []module.DocumentFollower{taxDocumentDerived(), tax.NebenkostenDerived{NK: taxextras.Store{}}},
		Transactions: []module.TransactionFollower{tax.DonationDerived{Donations: taxunterhalt.Store{}}},
		Extractions:  []module.ExtractionFollower{taxExtractionDerived()}},
		// The ELSTER notice watcher's per-owner refresh and nightly fan-out read the owner's mail
		// (§9.64; its run_job trigger is a mail trigger).
		module.MailScope{JobKinds: []string{tax.ElsterRefreshArgs{}.Kind(), tax.ElsterRefreshAllArgs{}.Kind()}},
		module.Handlers{m.EventHandler(), m.BescheidEventHandler(), m.FiledGuardHandler()})
	return m, nil
}

// taintOf is the legacy taint entry of one tool: what its results can carry (list 6).
func taintOf(tool string, untrusted ...string) module.Taint {
	return module.Taint{tool: {Untrusted: untrusted}}
}

// bindTax hands tax what the units it uses offer: the bonus payouts (§9.36: bonus vs §10 Abs. 2b)
// and the tenancies and statements of the Arbeitszimmer (§9.74). Without health the medical
// findings leave the bonus check out; without rent the Arbeitszimmer has no housing costs to read.
func bindTax(h *hostImpl) error {
	// The registers whose unit is not built end their jobs without doing anything (K10b): the
	// core's event handler and triggers still insert those kinds, River needs a worker for each.
	_, purchases := use[*taxpurchases.Module](h)
	_, insurances := use[*taxinsurance.Module](h)
	_, trips := use[*taxtrips.Module](h)
	_, notices := use[*taxbescheid.Module](h)
	if err := need[*tax.Module](h).UseRegisters(map[string]bool{taxsys.RegisterPurchases: purchases,
		taxsys.RegisterInsurances: insurances, taxsys.RegisterTrips: trips, taxsys.RegisterNotices: notices}); err != nil {
		return err
	}
	svc := need[*tax.Module](h).Service()
	// The fact providers units contribute (taxsys.FactSource: finance's balances on a date); the
	// engine gathers a kind only when the year's system needs it.
	if err := svc.UseFactSources(host.All[taxsys.FactSource](h)...); err != nil {
		return err
	}
	if m, ok := use[*health.Module](h); ok {
		svc.WithBonusPayouts(taxBonus{payouts: m.Service()})
	}
	if m, ok := use[*rent.Module](h); ok {
		svc.WithHousing(taxHousing{rent: m.Service()})
	}
	return nil
}
