//go:build dev

package server

import (
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// devBuild unlocks the local-only switches: in-memory blobs and the fake LLM.
const devBuild = true

// fakeLLM returns the scripted model when LLM_FAKE is set, for `make run-dev` and the manual
// end-to-end check without an Anthropic key.
func fakeLLM(getenv func(string) string) (llm.Builder, bool) {
	if getenv("LLM_FAKE") != "true" {
		return nil, false
	}
	return fakeModelBuilder(), true
}
