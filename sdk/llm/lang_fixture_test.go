package llm

import "os"

// The tests read a language's words as the core hands its own in (RegisterLanguages): the Russian
// words of testdata/lang, a copy of the core's data/lang/ru/redact.yaml.
func init() {
	if err := RegisterLanguages(os.DirFS("testdata/lang"), "testdata/lang"); err != nil {
		panic(err)
	}
}
