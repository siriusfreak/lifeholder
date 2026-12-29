package pipelines

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SystemRule is a built-in rule, seeded for every member (private, enabled) the first time the
// engine or the rules list sees them. Owners can switch it off but not edit or delete it.
type SystemRule struct {
	Key string
	// Draft returns the rule in the owner's locale ("ru" or "en"): names and task titles are user
	// facing (§9.8).
	Draft func(locale string) Draft
}

// SystemRules are the built-in rules. A rule whose trigger kind is not declared by any wired module
// (or whose facts are not wired) is skipped at Bind with a log line, so seeding never depends on
// every module being present.
var SystemRules = []SystemRule{
	{
		// §9.6: re-link reminder 14 days before the Enable Banking consent ends.
		Key: "finance.consent_expiring",
		Draft: func(l string) Draft {
			return Draft{
				Name:        texts.Message("bank_consent_expiring_task_14_days").Pick(i18n.Locale(l)),
				TriggerKind: "finance.consent_expiring",
				Visibility:  scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title":       texts.Message("reconnect_the_bank_consent_expires").Pick(i18n.Locale(l)),
					"due":         "=day(payload.expires_at)",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="consent:" + event.subject_id + ":" + day(payload.expires_at)`,
				}}},
			}
		},
	},
	{
		// §9.9: a parcel waits at a pickup point; shops keep it about a week. The facts provider
		// gives days_since_event (server/wire_pipelines.go).
		Key: "shipment.ready_for_pickup",
		Draft: func(l string) Draft {
			return Draft{
				Name:        texts.Message("parcel_at_pickup_point_task").Pick(i18n.Locale(l)),
				TriggerKind: "shipment.status_changed",
				// Only fresh news: a pickup status read from an old mail (a re-ingest) is long over.
				Condition:  `shipment.status == "ready_for_pickup" && shipment.days_since_event <= 10`,
				Visibility: scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title": `="` + texts.Message("pick_up_the_parcel").Pick(i18n.Locale(l)) +
						`: " + (shipment.label != "" ? shipment.label : shipment.carrier) + (shipment.pickup_point != "" ? " · " + shipment.pickup_point : "")`,
					"due":         "=day(addDays(today, 7))",
					"visibility":  "=event.visibility",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="pickup:" + event.subject_id`,
				}}},
			}
		},
	},
	{
		// Tax deadlines (Abgabefrist, Antragsveranlagung, Verlustbescheinigung bis 15.12., §39a bis
		// 30.11., Vorauszahlungen) become tasks.
		Key: "tax.deadline_upcoming",
		Draft: func(l string) Draft {
			return Draft{
				Name:        texts.Message("tax_deadline_task").Pick(i18n.Locale(l)),
				TriggerKind: "tax.deadline_upcoming",
				Visibility:  scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title":       "=" + taxDeadlineTitle(l),
					"notes":       "=" + taxDeadlineNotes(l),
					"due":         "=day(payload.due)",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="tax:" + payload.deadline_kind + ":" + string(payload.year)`,
				}}},
			}
		},
	},
}

// seeder seeds the usable system rules once per user and process.
type seeder struct {
	db     DB
	rules  []SystemRule // filtered at Bind
	logger *slog.Logger
	mu     sync.Mutex
	done   map[uuid.UUID]bool
}

// usableSeeds keeps the system rules that compile against the wired catalog.
func usableSeeds(c *Compiler, all []SystemRule, logger *slog.Logger) []SystemRule {
	var out []SystemRule
	for _, r := range all {
		if err := compilesInAllLocales(c, r); err != nil {
			logger.Info("pipelines: built-in rule not available", "rule", r.Key, "reason", err.Error())
			continue
		}
		out = append(out, r)
	}
	return out
}

// compilesInAllLocales compiles the rule's draft in en, ru and every locale members may choose
// (de since I4): a translation lands inside the rule's expressions, so each one is checked.
func compilesInAllLocales(c *Compiler, r SystemRule) error {
	locales := []string{"ru", "en"}
	for _, l := range i18n.Default().Locales() {
		if !slices.Contains(locales, string(l)) {
			locales = append(locales, string(l))
		}
	}
	for _, l := range locales {
		if _, err := c.Compile(r.Draft(l)); err != nil {
			return err
		}
	}
	return nil
}

func (s *seeder) ensure(ctx context.Context, sc scope.Scope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done[sc.UserID] {
		return nil
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		locale, err := userLocale(ctx, tx)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		for _, r := range s.rules {
			if err := upsertSystemRule(ctx, tx, sc, r.Key, r.Draft(locale)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.done[sc.UserID] = true
	return nil
}

// taxDeadlineKinds are the tax.deadline_upcoming kinds with a label in task titles, catalogue key
// tax_deadline_<kind> (German terms stay German). A label ending in "/" is joined to the year.
var taxDeadlineKinds = []string{"filing", "advisor", "voluntary", "verlustbesch", "lst_ermaessigung", "vz_q1", "vz_q2", "vz_q3", "vz_q4", "basisrente"}

// taxDeadlineTitle is the title expression: the kind's label and the year; an unknown kind
// keeps the generic «Tax deadline: <kind> <year>».
func taxDeadlineTitle(l string) string {
	expr := `"` + texts.Message("tax_deadline").Pick(i18n.Locale(l)) + `" + payload.deadline_kind + " "`
	for i := len(taxDeadlineKinds) - 1; i >= 0; i-- {
		kind := taxDeadlineKinds[i]
		label := texts.Message("tax_deadline_" + kind).Pick(i18n.Locale(l))
		sep := " "
		if strings.HasSuffix(label, "/") {
			sep = ""
		}
		expr = `payload.deadline_kind == "` + kind + `" ? "` + label + sep + `" : (` + expr + `)`
	}
	return `(` + expr + `) + string(payload.year)`
}

// taxDeadlineNotes explains the deadlines whose title alone does not say when they matter.
func taxDeadlineNotes(l string) string {
	return `payload.deadline_kind == "basisrente" ? "` + texts.Message("a_basisrente_contribution_lowers_the_tax").Pick(i18n.Locale(l)) +
		`" + string(payload.room_eur) + "` + texts.Message("using_all_of_it_saves_about").Pick(i18n.Locale(l)) +
		`" + string(payload.effect_eur) + "` + texts.Message("in_tax_estimate_details_in_findings").Pick(i18n.Locale(l)) +
		`" : payload.deadline_kind == "lst_ermaessigung" ? "` + texts.Message("a_freibetrag_for_the_running_year").Pick(i18n.Locale(l)) +
		`" : payload.deadline_kind == "voluntary" ? "` + texts.Message("for_an_antragsveranlagung_no_obligation_to").Pick(i18n.Locale(l)) +
		`" : ""`
}
