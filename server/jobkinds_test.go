package server

import (
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/module/moduletest"
)

// jobKindsGrandfathered are job kinds outside their module's namespace that existed before the rule
// (ADR 0002 §2), per module. None did when it came; a new one cannot be added, and an entry whose
// kind is gone fails the test, so the table only shrinks.
var jobKindsGrandfathered = map[string][]string{}

// Every River job kind a module registers starts with "<module>.", as its event kinds do (the
// platform's own kinds, actions.* and events.dispatch, are registered by the root, outside the
// modules).
func TestJobKindsInTheirNamespace(t *testing.T) {
	e := newE2E(t)
	moduletest.CheckJobKinds(t, e.app.modules, jobKindsGrandfathered)
}
