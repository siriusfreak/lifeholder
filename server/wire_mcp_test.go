package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/mail"
	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// propose_rule refuses rules that act on mail for a caller without mail by these prefixes
// (pipelines.RuleParams.touchesMail); the mail module's actions must carry them.
func TestMailActionsCarryThePrefix(t *testing.T) {
	for _, a := range []string{mail.ActionLabel, mail.ActionArchive} {
		if !strings.HasPrefix(a, pipelines.MailActionPrefix) {
			t.Errorf("mail action %q lacks the prefix %q", a, pipelines.MailActionPrefix)
		}
	}
}

// The read-write MCP (§9.67) in the composed app: the run_job allow-list holds every P0 trigger and
// nothing that syncs a bank, unlocks or touches mail; the operator registry holds exactly the five
// operator tools and none of them reaches the chat agent's registry; every correction's action is
// MCP-applicable and none of them is a mail kind.
func TestMCPWriteComposition(t *testing.T) {
	e := newE2E(t)
	a := e.app
	names := a.triggers.Names()
	for _, want := range []string{"finance.upkeep", "finance.match_receipts", "finance.pair_transfers", "payroll.reparse",
		"payroll.parse_document", "payroll.salary_check", "tax.evaluate", "tax.purchases_backfill", "tax.refresh_notices",
		"tax.refresh_nebenkosten", "tax.refresh_trips", "tax.refresh_unterhalt", "tax.refresh_elster", "tax.refresh_purchase_fx", "invest.ibkr_sync", "invest.ibkr_backfill",
		"subscriptions.detect", "receivables.check", "dunning.check", "settle.run", "syshealth.scan", "documents.find_duplex",
		"utilities.run", "utilities.letters_backfill"} {
		if !slices.Contains(names, want) {
			t.Errorf("trigger %s missing from %v", want, names)
		}
	}
	for _, n := range names {
		if strings.HasPrefix(n, "mail.") || strings.HasPrefix(n, "gmail.") || strings.Contains(n, "sync_account") ||
			strings.Contains(n, "unlock") {
			t.Errorf("trigger %s must not be on the allow-list", n)
		}
	}
	// Wave g (§9.61–§9.66): the ELSTER watcher reads notice mails, so it needs allow_mail; an export
	// is requested in the app (its ticks and mail confirmation are the person's), never by run_job.
	if tr, ok := a.triggers.Get("tax.refresh_elster"); !ok || !tr.Mail {
		t.Errorf("tax.refresh_elster must be a mail trigger (found %v, mail %v)", ok, tr.Mail)
	}
	if got := a.triggers.Covering("tax.elster_refresh"); got != "tax.refresh_elster" {
		t.Errorf("tax.elster_refresh is covered by %q", got)
	}
	for _, n := range names {
		if strings.HasPrefix(n, "export.") || strings.HasPrefix(n, "comments.") {
			t.Errorf("trigger %s must not be on the allow-list", n)
		}
	}
	ops := a.ops.Names()
	if !slices.Equal(ops, []string{"apply_changes", "discard_plans", "list_changes", "retry_jobs", "revert_change", "run_job"}) {
		t.Fatalf("ops = %v", ops)
	}
	for _, n := range ops {
		if slices.Contains(a.tools.Names(), n) {
			t.Errorf("operator tool %s is in the chat registry", n)
		}
	}
	corrections := a.tools.NamesWhere(agenttools.IsCorrection)
	for _, want := range []string{"plan_transactions_edit", "plan_receipt_resolution", "plan_tax_findings", "plan_task_update",
		"plan_subscription_change", "plan_insurance_update", "plan_arbeitszimmer", "plan_tax_purchases", "plan_workdays", "plan_trip",
		"plan_tax_items", "plan_fund_type", "plan_tax_person", "plan_job_applications", "budget_plan_change"} {
		if !slices.Contains(corrections, want) {
			t.Errorf("correction %s missing from %v", want, corrections)
		}
	}
	reg, err := a.modules.ActionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"finance.bulk_edit", "finance.receipt_resolve", "tax.finding_status", "tasks.update", "subscriptions.change",
		"tax.insurance_set", "tax.arbeitszimmer_set", "tax.purchase_decide", "calendar.workdays_set", "tax.trip_plan", "tax.item_decide",
		"invest.fund_type_set", "tax.person_commute", "tax.applications_plan", "budget.change"} {
		if !reg.Applicable(kind) {
			t.Errorf("%s is not MCP-applicable", kind)
		}
	}
	for _, kind := range reg.Kinds() {
		if reg.Applicable(kind) && (strings.HasPrefix(kind, "gmail.") || strings.HasPrefix(kind, "mail.") ||
			kind == "pipeline.create_rule" || kind == "calendar.create_event") {
			t.Errorf("%s must be approved in the app", kind)
		}
	}
	// Duplex scans (§9.69): find_duplex_scans is a plain read, propose_duplex_merge a proposer whose
	// merge the person approves in the app (the order preview and flip live there; the merge's file
	// work runs in a job after the apply, so a plan's dry run could not show it).
	if reg.Applicable("documents.duplex_merge") || !slices.Contains(reg.Kinds(), "documents.duplex_merge") {
		t.Error("documents.duplex_merge must be registered and approved in the app")
	}
	if slices.Contains(corrections, "propose_duplex_merge") || !slices.Contains(a.tools.Names(), "propose_duplex_merge") ||
		!slices.Contains(a.tools.Names(), "find_duplex_scans") {
		t.Errorf("duplex tools: %v", a.tools.Names())
	}
	for _, kind := range []string{"mail.sync_account", "gmail.label"} {
		if !a.mailScope.Job(kind) {
			t.Errorf("%s is not a mail job kind", kind)
		}
	}
	// Every job a mail trigger re-runs is a mail kind too, so retry_jobs and system_status gate it
	// like run_job does.
	for _, n := range names {
		if tr, _ := a.triggers.Get(n); tr.Mail {
			for _, k := range tr.Covers {
				if !a.mailScope.Job(k) {
					t.Errorf("%s (covered by mail trigger %s) is not a mail job kind", k, n)
				}
			}
		}
	}
	if !a.mailScope.Job("tax.elster_refresh_all") {
		t.Error("the ELSTER fan-out is not a mail job kind")
	}
	if a.mailScope.Job("finance.match_receipts") || a.mailScope.Job("tax.notices_refresh") {
		t.Error("finance is a mail kind")
	}
}
