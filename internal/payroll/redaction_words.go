package payroll

// The core hands its redaction words (data/lang/<tag>/redact.yaml) to sdk/llm when lifeholder/data/lang
// loads (roadmap F10b): this package calls the LLM through sdk/llm, so it links them, and its tests
// and every binary that links it redact with them (archtest TestRedactionWordsLinked).
import _ "github.com/siriusfreak/lifeholder/data/lang"
