package actions

import (
	"slices"
	"strings"
)

// Risk is the class of what a plan does (AGENT-FIRST §1.2): R reads, P proposes, C1 a small change
// of one's own records, C2 shared or many records, C3 structural (rules, merges), X an effect
// outside lifeholder or one that cannot be taken back. An action declares only its kind's base
// class; the server computes a plan's class from its stored diff and session and only ever raises
// it.
type Risk string

// Risk classes, lowest first.
const (
	RiskR  Risk = "R"
	RiskP  Risk = "P"
	RiskC1 Risk = "C1"
	RiskC2 Risk = "C2"
	RiskC3 Risk = "C3"
	RiskX  Risk = "X"
)

var riskOrder = []Risk{RiskR, RiskP, RiskC1, RiskC2, RiskC3, RiskX}

func (r Risk) rank() int { return slices.Index(riskOrder, r) }

// Valid reports whether r is a known class.
func (r Risk) Valid() bool { return r.rank() >= 0 }

// atLeast is the higher of r and floor (an unknown r counts as the floor).
func (r Risk) atLeast(floor Risk) Risk {
	if r.rank() < floor.rank() {
		return floor
	}
	return r
}

// RiskClasser declares the base class of an action kind. Without it: X for mail kinds, C1 for
// kinds an MCP client may apply, C2 for everything else.
type RiskClasser interface{ BaseRisk() Risk }

// BaseRisk is the declared class of kind.
func (r *Registry) BaseRisk(kind string) Risk {
	if isMailKind(kind) {
		return RiskX
	}
	a, ok := r.actions[kind]
	if !ok {
		return RiskX
	}
	if rc, ok := a.(RiskClasser); ok && rc.BaseRisk().Valid() {
		return rc.BaseRisk()
	}
	if _, ok := a.(MCPApplicable); ok {
		return RiskC1
	}
	return RiskC2
}

// Approval says who may apply a plan.
type Approval string

const (
	// ApprovalAgent: an MCP client may apply it after the person agreed in its conversation.
	ApprovalAgent Approval = "agent_apply"
	// ApprovalApp: only its author, in the app (the plan's exact text is shown there).
	ApprovalApp Approval = "human_in_app"
)

// Consent is how an applied plan was agreed to (§1.1).
type Consent string

const (
	// ConsentApp: the person pressed approve in the app; the server saw it.
	ConsentApp Consent = "app"
	// ConsentConversation: an MCP client called apply_changes after a "yes" in its own chat, which
	// the server did not see.
	ConsentConversation Consent = "conversation"
	// ConsentPolicy: applied by an autonomy policy (none exists yet).
	ConsentPolicy Consent = "policy"
)

// Why a plan's class or approval is what it is.
const (
	ReasonShared       = "shared_record"       // touches a record the spouse sees: at least C2
	ReasonManyRecords  = "many_records"        // more than ManyRecords records: at least C2
	ReasonFreeText     = "free_text_untrusted" // writes free text in a session that read untrusted text
	ReasonMailShared   = "mail_taint_shared"   // a mail-tainted session writes what the spouse sees
	ReasonNotAgentKind = "app_only_kind"       // the kind is never applied by an agent
	ReasonSecond       = "second_approval"     // C3 on shared records: other members approve too (the quorum asks some)
	ReasonUnverified   = "visibility_unknown"  // the server could not tell who sees a record: at least C2
	ReasonNoDiff       = "no_diff"             // the server could not show what the plan changes
)

// ManyRecords is the record count above which a plan is at least C2.
const ManyRecords = 20

// Provenance is what the server knows about the text behind a plan: copied from its session when
// the plan is made (an agent's own claims are not part of it).
type Provenance struct {
	ReadUntrusted bool     `json:"read_untrusted"`
	Sources       []string `json:"sources"`
	MailTaint     bool     `json:"mail_taint"`
}

// merge is the union of p and q: marks only go up.
func (p Provenance) merge(q Provenance) Provenance {
	out := Provenance{ReadUntrusted: p.ReadUntrusted || q.ReadUntrusted, MailTaint: p.MailTaint || q.MailTaint}
	out.Sources = append(append([]string{}, p.Sources...), q.Sources...)
	slices.Sort(out.Sources)
	out.Sources = slices.Compact(out.Sources)
	return out
}

// Assessment is a plan's computed class and approval.
type Assessment struct {
	Class       Risk
	Approval    Approval
	Reasons     []string
	NeedsSecond bool // other members approve too; never set by assess (Proposals.applyQuorum)
	Shared      bool // some record is household-visible
	OnlyShared  bool // every record is
	// Quorum: C3 on shared records, the plans the household's approval quorum governs (ADR 0008
	// §2); a one-member household's quorum asks nobody, so NeedsSecond follows the quorum.
	Quorum bool
}

// assess computes a plan's class from its base class, diff and provenance. applicable says the
// kind may be applied by an MCP client at all.
func assess(base Risk, applicable bool, rows []DiffRow, prov Provenance) Assessment {
	a := Assessment{Class: base, Approval: ApprovalApp, Reasons: []string{}}
	if !a.Class.Valid() {
		a.Class = RiskX
	}
	reason := func(r string) {
		if !slices.Contains(a.Reasons, r) {
			a.Reasons = append(a.Reasons, r)
		}
	}
	freeText, unverified := false, false
	a.OnlyShared = len(rows) > 0
	for _, r := range rows {
		if r.Shared {
			a.Shared = true
		} else {
			a.OnlyShared = false
		}
		if r.Unverified {
			unverified = true
		}
		if r.FreeText {
			freeText = true
		}
	}
	if a.Shared {
		a.Class = a.Class.atLeast(RiskC2)
		reason(ReasonShared)
	}
	// Fail closed: a record whose visibility the server could not check may be the spouse's.
	if unverified {
		a.Class = a.Class.atLeast(RiskC2)
		reason(ReasonUnverified)
	}
	appOnly := !applicable
	if recordCount(rows) > ManyRecords {
		a.Class = a.Class.atLeast(RiskC2)
		reason(ReasonManyRecords)
	}
	if !applicable {
		reason(ReasonNotAgentKind)
	}
	if freeText && prov.ReadUntrusted {
		appOnly = true
		reason(ReasonFreeText)
	}
	if prov.MailTaint && (a.Shared || unverified) {
		appOnly = true
		reason(ReasonMailShared)
	}
	if a.Class == RiskC3 && a.Shared {
		a.Quorum = true
	}
	if a.Class == RiskC1 && !appOnly {
		a.Approval = ApprovalAgent
	}
	return a
}

// raise keeps what was stored when it is stricter: a class, an approval or a second approval
// never goes down after the plan was made.
func (a Assessment) raise(class Risk, approval Approval, reasons []string, second bool) Assessment {
	if class.Valid() {
		a.Class = a.Class.atLeast(class)
	}
	if approval == ApprovalApp {
		a.Approval = ApprovalApp
	}
	if a.Class != RiskC1 {
		a.Approval = ApprovalApp
	}
	for _, r := range reasons {
		if !slices.Contains(a.Reasons, r) {
			a.Reasons = append(a.Reasons, r)
		}
	}
	a.NeedsSecond = a.NeedsSecond || second
	a.Quorum = a.Class == RiskC3 && a.Shared
	return a
}

// recordCount is the number of distinct records the rows change.
func recordCount(rows []DiffRow) int {
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.recordKey()] = true
	}
	return len(seen)
}

// batchable says why a plan cannot be approved with others ("" when it can): only C1 and C2, and
// never free text of an untrusted session, mail on shared records, a second approval or a plan
// whose diff the server could not build.
func batchable(class Risk, reasons []string) string {
	if class != RiskC1 && class != RiskC2 {
		return "class_" + strings.ToLower(string(class))
	}
	for _, r := range []string{ReasonFreeText, ReasonMailShared, ReasonSecond, ReasonNoDiff} {
		if slices.Contains(reasons, r) {
			return r
		}
	}
	return ""
}
