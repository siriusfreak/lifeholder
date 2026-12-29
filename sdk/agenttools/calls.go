package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Call is one tool call of an agent surface for the call journal (agent_calls, AGENT-FIRST §3.5):
// who called (token or conversation, the agent session), the tool, its arguments and result as the
// surface saw them (the journal keeps a summary of the arguments and only the size of the result),
// how it ended and how long it took.
type Call struct {
	Surface     string // SurfaceMCP or SurfaceChat
	TokenID     uuid.UUID
	ClientLabel string
	Session     uuid.UUID
	Tool        string
	// Risk is the tool's base class (ToolRisk).
	Risk   string
	Args   map[string]any
	Result map[string]any
	// ProposalIDs are the plans an operator call acted on (apply_changes, discard_plans,
	// revert_change); the plans a call made are read from Result.
	ProposalIDs []uuid.UUID
	// ErrorCode is the envelope's code of a failed call (Classify); "" when it succeeded.
	ErrorCode string
	Duration  time.Duration
	// MailTaint: the call ran for a mail token or session, or is a mail tool.
	MailTaint bool
	// Masked counts what the token's masking hid in the result, per class (MaskResult).
	Masked map[string]int
}

// CallLog stores tool calls in the person's call journal; it never fails the call (a write that
// fails is logged by the implementation). actions.CallLog implements it.
type CallLog interface {
	RecordCall(ctx context.Context, s scope.Scope, c Call)
}

// ToolRisk is the base class of a tool for the journal: the generated tool's own risk option,
// otherwise R for reads, P for plans and proposals, C1 for an operator tool that changes records
// and R for a read-only one.
func ToolRisk(t Tool) string {
	if spec, ok := ProtoSpec(t); ok {
		if r := spec.Tool.GetRisk(); r != agentv1.Risk_RISK_UNSPECIFIED {
			return riskName(r)
		}
	}
	if op, ok := Op(t); ok {
		if op.ReadOnly {
			return "R"
		}
		return "C1"
	}
	if t.Mutating() {
		return "P"
	}
	return "R"
}

func riskName(r agentv1.Risk) string {
	switch r {
	case agentv1.Risk_RISK_R:
		return "R"
	case agentv1.Risk_RISK_P:
		return "P"
	case agentv1.Risk_RISK_C1:
		return "C1"
	case agentv1.Risk_RISK_C2:
		return "C2"
	case agentv1.Risk_RISK_C3:
		return "C3"
	case agentv1.Risk_RISK_X:
		return "X"
	}
	return ""
}

// NeededScopes are the token scopes an MCP client needs for t (AGENT-FIRST §3.5): a generated
// tool's own scopes option; records:plan for a plan_* tool, the operator tool's OpSpec.Scope, and
// records:read for reads and proposals (which an app approval decides). Mail tools need
// mail:read:self on top, which the endpoint adds from its mail policy.
func NeededScopes(t Tool) []string {
	if spec, ok := ProtoSpec(t); ok && len(spec.Tool.GetScopes()) > 0 {
		return slices.Clone(spec.Tool.GetScopes())
	}
	if op, ok := Op(t); ok {
		switch {
		case op.Scope != "":
			return []string{op.Scope}
		case op.ReadOnly:
			return []string{ScopeRecordsPlan}
		}
		return []string{ScopeRecordsApply}
	}
	if IsCorrection(t) {
		return []string{ScopeRecordsPlan}
	}
	return []string{ScopeRecordsRead}
}

// Bounds of an argument summary.
const (
	summaryDepth   = 3
	summaryList    = 5
	summaryKeys    = 24
	summaryIDs     = 50
	summaryMaxText = 40
)

var (
	enumLike = regexp.MustCompile(`^[a-z][a-z0-9_.:-]{0,39}$`)
	dateLike = regexp.MustCompile(`^\d{4}-\d{2}(-\d{2})?(T[0-9:.+Z-]{1,20})?$`)
)

// SummarizeArgs is what the call journal keeps of a call's arguments: the keys, numbers, booleans,
// dates, ids and short lower-case enum values (mine, done, finance.upkeep); every other string —
// free text, names, amounts typed as text, anything mail or a scan may have put into the call — is
// replaced by its length, so the journal holds no secret and no untrusted text. Lists keep their
// length and their first items, objects at most 24 keys, three levels deep.
func SummarizeArgs(args map[string]any) map[string]any {
	out, _ := summarize(args, 0).(map[string]any)
	if out == nil {
		return map[string]any{}
	}
	return out
}

func summarize(v any, depth int) any {
	switch x := v.(type) {
	case nil, bool, float64, int, int64:
		return x
	case json.Number:
		return x
	case string:
		return summarizeString(x)
	case []any:
		if depth >= summaryDepth {
			return fmt.Sprintf("‹%d items›", len(x))
		}
		ids := true
		for _, e := range x {
			if s, ok := e.(string); !ok || uuid.Validate(s) != nil {
				ids = false
				break
			}
		}
		n := summaryList
		if ids {
			n = summaryIDs
		}
		out := make([]any, 0, min(len(x), n)+1)
		for i, e := range x {
			if i == n {
				out = append(out, fmt.Sprintf("‹+%d›", len(x)-n))
				break
			}
			out = append(out, summarize(e, depth+1))
		}
		return out
	case map[string]any:
		if depth >= summaryDepth {
			return fmt.Sprintf("‹%d keys›", len(x))
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := map[string]any{}
		for i, k := range keys {
			if i == summaryKeys {
				out["…"] = fmt.Sprintf("‹+%d keys›", len(keys)-summaryKeys)
				break
			}
			key := k
			if len(key) > summaryMaxText || !enumLike.MatchString(key) {
				key = fmt.Sprintf("‹key %d›", i)
			}
			out[key] = summarize(x[k], depth+1)
		}
		return out
	}
	return fmt.Sprintf("‹%T›", v)
}

func summarizeString(s string) any {
	switch {
	case s == "":
		return ""
	case uuid.Validate(s) == nil && len(s) == 36:
		return s
	case len(s) <= summaryMaxText && (enumLike.MatchString(s) || dateLike.MatchString(s)):
		return s
	}
	return fmt.Sprintf("‹text, %d chars›", len([]rune(s)))
}

// ResultPlanIDs are the plans a call made: every proposal_id in its result (a plan's
// {"result": {"proposal_id"}}, a proposal's {"proposal_id"}), at most 50. The result is read as its
// JSON, so typed values (a tool's output struct) count too.
func ResultPlanIDs(result map[string]any) []uuid.UUID {
	if result == nil {
		return nil
	}
	var generic any
	if b, err := json.Marshal(result); err != nil || json.Unmarshal(b, &generic) != nil {
		return nil
	}
	var out []uuid.UUID
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 3 || len(out) >= summaryIDs {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			if s, ok := x["proposal_id"].(string); ok {
				if id, err := uuid.Parse(s); err == nil && !slices.Contains(out, id) {
					out = append(out, id)
				}
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				if k != "proposal_id" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k], depth+1)
			}
		case []any:
			for _, c := range x {
				walk(c, depth+1)
			}
		}
	}
	walk(generic, 0)
	return out
}

// approvalClasses are the refusals of an apply that leave the plan to the person in the app.
var approvalClasses = []string{CodeNeedsApproval, "approve_in_app", "mail_never_applicable"}

// ResultNeedsApproval reports whether a call's result refused a plan because the person decides it
// in the app (apply_changes: {"status": "refused", "error_class": "needs_approval", "decide_url"}):
// the journal shows such a call as «нужно одобрение», not as done.
func ResultNeedsApproval(result map[string]any) bool {
	if result == nil {
		return false
	}
	var generic any
	if b, err := json.Marshal(result); err != nil || json.Unmarshal(b, &generic) != nil {
		return false
	}
	var walk func(v any, depth int) bool
	walk = func(v any, depth int) bool {
		if depth > 4 {
			return false
		}
		switch x := v.(type) {
		case map[string]any:
			if st, _ := x["status"].(string); st == "refused" {
				if ec, _ := x["error_class"].(string); slices.Contains(approvalClasses, ec) {
					return true
				}
			}
			for k, c := range x {
				if k != EnvelopeKey && walk(c, depth+1) {
					return true
				}
			}
		case []any:
			for _, c := range x {
				if walk(c, depth+1) {
					return true
				}
			}
		}
		return false
	}
	return walk(generic, 0)
}
