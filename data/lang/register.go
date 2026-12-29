package lang

import "github.com/siriusfreak/lifeholder/sdk/llm"

// The core hands its redaction words to the SDK's redaction layer when this package loads
// (roadmap F10b: sdk/llm reads no file of the core). A broken file stops the binary, naming the
// file and the entry, as it did when llm read them itself. Every binary and test that redacts with
// the core's words links this package: internal/platform/prompts imports it, and so does every
// core package that imports sdk/llm.
func init() {
	if err := llm.RegisterLanguages(Redaction, "data/lang"); err != nil {
		panic(err)
	}
}
