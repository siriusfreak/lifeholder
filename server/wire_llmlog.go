package server

import (
	"github.com/siriusfreak/lifeholder/internal/llmlog"
)

// wireLLMLog builds «Какая модель что видела» (§9.62) and hooks it into the LLM provider: every
// call made under a member's scope lands in that member's log, and the redaction layer reads the
// member's per-class switches from it. Models handed out before this ran read the hooks per call.
func wireLLMLog(d wireDeps) (*llmlog.Module, error) {
	m, err := llmlog.New(llmlog.Deps{DB: d.Pools.ScopedOnly(), Clock: clockFunc(d.Now), Logger: d.Logger})
	if err != nil {
		return nil, err
	}
	if d.Provider != nil {
		d.Provider.UseCallLog(m.Service())
		d.Provider.UseRedactionPrefs(m.Service())
	}
	return m, nil
}
