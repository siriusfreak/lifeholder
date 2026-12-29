package pipelines

import (
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Bank feed guard (ARCHITECTURE.md §9.24): finance's health and debit watchdog events become
// to-dos. The rules are private, like every seeded rule, and a rule only sees events its owner may
// see: an alert about a private account reaches only its owner, one about a joint account each
// member (each gets their own private to-do). Titles read the account's or the booking's name
// through the finance subject facts, in the rule owner's scope. finance.duplicate_suspected stays
// an event (the review queue shows the duplicates).

func init() {
	BuiltinPayloads = append(BuiltinPayloads,
		PayloadSchema{Kind: "finance.balance_drift", Fields: Fields{"drift": FieldString, "currency": FieldString, "since": FieldTime}},
		PayloadSchema{Kind: "finance.sync_stale", Fields: Fields{"since": FieldTime}},
		PayloadSchema{Kind: "finance.sync_gap", Fields: Fields{"since": FieldTime, "days": FieldInt}},
		PayloadSchema{Kind: "finance.debit_alert", Fields: Fields{"reason": FieldString, "return_by": FieldTime,
			"amount": FieldString, "currency": FieldString, "with_mandate": FieldBool}},
	)
	SystemRules = append(SystemRules, feedGuardRules...)
}

// feedGuardRules are the seeded rules of the bank feed guard.
var feedGuardRules = []SystemRule{
	{
		Key: "finance.balance_drift",
		Draft: func(l string) Draft {
			return Draft{
				Name:        texts.Message("account_balance_differs_from_the_bookings").Pick(i18n.Locale(l)),
				TriggerKind: "finance.balance_drift",
				Visibility:  scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title": `="` + texts.Message("bank_the_balance_of").Pick(i18n.Locale(l)) + `" + account.name + "` +
						texts.Message("differs_from_the_bookings_by").Pick(i18n.Locale(l)) +
						`" + payload.drift + " " + payload.currency`,
					"notes":       texts.Message("the_bank_reports_a_different_balance").Pick(i18n.Locale(l)),
					"due":         "=day(addDays(today, 3))",
					"visibility":  "=event.visibility",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="feed.drift:" + event.subject_id + ":" + day(payload.since)`,
				}}},
			}
		},
	},
	{
		Key: "finance.sync_stale",
		Draft: func(l string) Draft {
			return Draft{
				Name:        texts.Message("account_not_synced_for_long_task").Pick(i18n.Locale(l)),
				TriggerKind: "finance.sync_stale",
				Visibility:  scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title": `="` + texts.Message("bank_account").Pick(i18n.Locale(l)) + `" + account.name + "` +
						texts.Message("has_not_synced_since").Pick(i18n.Locale(l)) + `" + day(payload.since)`,
					"notes":       texts.Message("no_successful_sync_for_more_than").Pick(i18n.Locale(l)),
					"due":         "=day(addDays(today, 1))",
					"visibility":  "=event.visibility",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="feed.stale:" + event.subject_id + ":" + day(payload.since)`,
				}}},
			}
		},
	},
	{
		Key: "finance.sync_gap",
		Draft: func(l string) Draft {
			return Draft{
				Name:        texts.Message("no_bookings_for_unusually_long_task").Pick(i18n.Locale(l)),
				TriggerKind: "finance.sync_gap",
				Visibility:  scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title": `="` + texts.Message("bank_no_bookings_on").Pick(i18n.Locale(l)) + `" + account.name + "` +
						texts.Message("since").Pick(i18n.Locale(l)) + `" + day(payload.since) + " (" + string(payload.days) + "` +
						texts.Message("days").Pick(i18n.Locale(l)) + `"`,
					"notes":       texts.Message("syncs_succeed_but_there_have_been").Pick(i18n.Locale(l)),
					"due":         "=day(addDays(today, 3))",
					"visibility":  "=event.visibility",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="feed.gap:" + event.subject_id + ":" + day(payload.since)`,
				}}},
			}
		},
	},
	{
		Key: "finance.debit_alert",
		Draft: func(l string) Draft {
			reason := `(payload.reason == "new_creditor" ? "` + texts.Message("new_creditor").Pick(i18n.Locale(l)) +
				`" : payload.reason == "new_mandate" ? "` + texts.Message("new_mandate").Pick(i18n.Locale(l)) +
				`" : "` + texts.Message("amount_above_usual").Pick(i18n.Locale(l)) + `")`
			return Draft{
				Name:        texts.Message("unusual_direct_debit_task").Pick(i18n.Locale(l)),
				TriggerKind: "finance.debit_alert",
				Visibility:  scope.Private,
				Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{
					"title": `="` + texts.Message("check_the_debit").Pick(i18n.Locale(l)) + `" + transaction.name + " " + payload.amount + " " + payload.currency + " — " + ` +
						reason + ` + "` + texts.Message("refund_possible_until").Pick(i18n.Locale(l)) + `" + day(payload.return_by)`,
					"notes": `=payload.with_mandate ? "` + texts.Message("sepa_direct_debit_under_a_mandate").Pick(i18n.Locale(l)) +
						`" : "` + texts.Message("a_debit_without_a_mandate_if").Pick(i18n.Locale(l)) + `"`,
					"due":         "=day(addDays(today, 7))",
					"visibility":  "=event.visibility",
					"source_kind": "=event.subject_kind",
					"source_id":   "=event.subject_id",
					"dedupe_key":  `="feed.debit:" + event.subject_id`,
				}}},
			}
		},
	},
}
