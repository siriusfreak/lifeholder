package actions

import "testing"

func TestStricterAndConditions(t *testing.T) {
	for _, c := range []struct{ a, b, want Mode }{
		{ModeAgentApply, ModeHumanInApp, ModeHumanInApp},
		{ModeForbidden, ModeAgentApply, ModeForbidden},
		{ModeHumanInApp, ModeHumanInApp, ModeHumanInApp},
		{"auto", ModeAgentApply, ModeForbidden}, // unknown: fail closed
	} {
		if got := Stricter(c.a, c.b); got != c.want {
			t.Errorf("Stricter(%s, %s) = %s", c.a, c.b, got)
		}
	}
	conf := 0.5
	for _, c := range []struct {
		name string
		cond Conditions
		rows []DiffRow
		want bool
	}{
		{"no conditions", Conditions{}, []DiffRow{{Amount: "9999.00", Shared: true}}, true},
		{"under the limit", Conditions{MaxAmount: "200.00"}, []DiffRow{{Amount: "-199.99", Currency: "EUR"}, {}}, true},
		{"over the limit", Conditions{MaxAmount: "200.00"}, []DiffRow{{Amount: "200.01", Currency: "EUR"}}, false},
		{"another currency", Conditions{MaxAmount: "200"}, []DiffRow{{Amount: "5", Currency: "USD"}}, false},
		{"unreadable amount", Conditions{MaxAmount: "200"}, []DiffRow{{Amount: "zwei"}}, false},
		{"no amounts", Conditions{MaxAmount: "200"}, []DiffRow{{Field: "status"}}, true},
		{"only own, own", Conditions{OnlyOwn: true}, []DiffRow{{}}, true},
		{"only own, shared", Conditions{OnlyOwn: true}, []DiffRow{{Shared: true}}, false},
		{"only own, unverified", Conditions{OnlyOwn: true}, []DiffRow{{Unverified: true}}, false},
		{"min confidence", Conditions{MinConfidence: &conf}, nil, false},
	} {
		if got := c.cond.met(c.rows); got != c.want {
			t.Errorf("%s: met = %v", c.name, got)
		}
	}
	p := Policy{Mode: ModeAgentApply, Conditions: Conditions{MaxAmount: "10"}}
	if p.effective([]DiffRow{{Amount: "11"}}) != ModeHumanInApp || p.effective(nil) != ModeAgentApply {
		t.Error("a failed condition must send agent_apply to the app")
	}
	p.Mode = ModeForbidden
	if p.effective(nil) != ModeForbidden {
		t.Error("conditions never loosen forbidden")
	}
}

// The plan's approval follows the verdict's mode, which includes the class and surface ceiling:
// a person's agent_apply policy does not lift a plan the ceiling keeps in the app.
func TestApplyPolicyUsesTheCeiling(t *testing.T) {
	a := Assessment{Class: RiskC1, Approval: ApprovalAgent, Reasons: []string{}}
	got := a.applyPolicy(policyVerdict{mode: ModeHumanInApp, policy: ModeAgentApply})
	if got.Approval != ApprovalApp {
		t.Fatalf("approval = %s", got.Approval)
	}
	if got := a.applyPolicy(policyVerdict{mode: ModeAgentApply, policy: ModeAgentApply}); got.Approval != ApprovalAgent {
		t.Fatalf("agent_apply everywhere = %s", got.Approval)
	}
	got = a.applyPolicy(policyVerdict{mode: ModeHumanInApp, policy: ModeHumanInApp, reasons: []string{ReasonPolicy}})
	if got.Approval != ApprovalApp || len(got.Reasons) != 1 {
		t.Fatalf("policy = %+v", got)
	}
}
